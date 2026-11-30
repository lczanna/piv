package xmla

import (
	"bytes"
	"container/list"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// executeResponseByteCache stores the uncompressed transport envelope of
// streamed Native Execute responses so a repeated identical request can skip
// planning, SQL, and rendering entirely; only the final compression runs per
// hit. Excel opens a fresh XMLA session for every refresh, so entries are
// keyed without the session ID: the envelope embeds the session GUID it was
// rendered under, and hits patch that GUID (fixed length, UTF-8 or UTF-16LE)
// to the requesting session before replay.
//
// The cache lives on one Dispatcher: the tray creates a fresh Dispatcher
// whenever the source file size/mtime changes, so entries cannot outlive the
// data they were built from. The key additionally folds in a stat signature
// of the backing data file to protect long-lived dev `piv serve` sessions,
// plus a TTL as a final backstop.
type executeResponseByteCache struct {
	mu         sync.Mutex
	order      *list.List
	entries    map[string]*list.Element
	totalBytes int

	maxBytes      int
	maxEntryBytes int
	ttl           time.Duration
}

type executeResponseByteCacheEntry struct {
	key       string
	envelope  []byte
	sessionID string
	storedAt  time.Time
}

func newExecuteResponseByteCache() *executeResponseByteCache {
	if !envBool("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE", true) {
		return nil
	}
	maxBytes := envInt("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_MAX_BYTES", 64*1024*1024)
	maxEntryBytes := envInt("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_MAX_ENTRY_BYTES", 32*1024*1024)
	ttlSeconds := envInt("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_TTL_SECONDS", 600)
	if maxBytes <= 0 || maxEntryBytes <= 0 || ttlSeconds <= 0 {
		return nil
	}
	return &executeResponseByteCache{
		order:         list.New(),
		entries:       map[string]*list.Element{},
		maxBytes:      maxBytes,
		maxEntryBytes: maxEntryBytes,
		ttl:           time.Duration(ttlSeconds) * time.Second,
	}
}

func (c *executeResponseByteCache) get(key string) (*executeResponseByteCacheEntry, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	entry := elem.Value.(*executeResponseByteCacheEntry)
	if time.Since(entry.storedAt) > c.ttl {
		c.removeLocked(elem)
		return nil, false
	}
	c.order.MoveToFront(elem)
	return entry, true
}

func (c *executeResponseByteCache) put(key string, sessionID string, envelope []byte) {
	if c == nil || key == "" || len(envelope) == 0 || len(envelope) > c.maxEntryBytes {
		return
	}
	stored := append([]byte(nil), envelope...)
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		c.removeLocked(elem)
	}
	elem := c.order.PushFront(&executeResponseByteCacheEntry{
		key:       key,
		envelope:  stored,
		sessionID: sessionID,
		storedAt:  time.Now(),
	})
	c.entries[key] = elem
	c.totalBytes += len(stored)
	for c.totalBytes > c.maxBytes {
		tail := c.order.Back()
		if tail == nil {
			return
		}
		c.removeLocked(tail)
	}
}

func (c *executeResponseByteCache) removeLocked(elem *list.Element) {
	entry := elem.Value.(*executeResponseByteCacheEntry)
	c.order.Remove(elem)
	delete(c.entries, entry.key)
	c.totalBytes -= len(entry.envelope)
}

// patchSessionGUID swaps every occurrence of the entry's session GUID for the
// requesting session's GUID, covering both the UTF-8 and UTF-16LE encodings a
// transport envelope can carry. GUIDs have a fixed textual length, so the
// patch never shifts surrounding bytes. Returns false when the swap is not
// possible (length mismatch or the stored GUID does not appear).
func patchSessionGUID(envelope []byte, fromSession string, toSession string) ([]byte, bool) {
	if fromSession == toSession {
		return envelope, true
	}
	if len(fromSession) != len(toSession) || fromSession == "" {
		return nil, false
	}
	patched := false
	out := envelope
	if from := []byte(fromSession); bytes.Contains(out, from) {
		out = bytes.ReplaceAll(out, from, []byte(toSession))
		patched = true
	}
	fromUTF16 := utf16LEBytes(fromSession)
	if bytes.Contains(out, fromUTF16) {
		out = bytes.ReplaceAll(out, fromUTF16, utf16LEBytes(toSession))
		patched = true
	}
	return out, patched
}

func utf16LEBytes(value string) []byte {
	encoded := utf16.Encode([]rune(value))
	out := make([]byte, 0, len(encoded)*2)
	for _, unit := range encoded {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return out
}

// executeResponseCacheRequest extracts the cacheable identity of a streamed
// Native Execute request, or ok=false when the request must not be cached.
// BeginSession responses embed a newly allocated session ID and session-less
// requests have no stable identity, so neither participates.
func (d *Dispatcher) executeResponseCacheRequest(payload []byte, transport string) (key string, sessionID string, ok bool) {
	if d == nil || d.executeResponseBytes == nil {
		return "", "", false
	}
	req, err := ParseSOAPRequest(payload)
	if err != nil || req == nil || !req.IsExecute || req.HasBeginSession {
		return "", "", false
	}
	statement := strings.Join(strings.Fields(req.Statement), " ")
	sessionID = strings.TrimSpace(req.SessionID)
	if statement == "" || sessionID == "" {
		return "", "", false
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "native"
	}
	if format != "native" {
		return "", "", false
	}
	sum := sha1.Sum([]byte(strings.Join([]string{
		statement,
		strings.TrimSpace(transport),
		d.executeResponseSourceSignature(),
	}, "\x00")))
	return hex.EncodeToString(sum[:]), sessionID, true
}

// executeResponseSourceSignature stats the primary cube's backing data file so
// cached responses cannot survive an in-place data change for long-lived
// single-cube dispatchers such as `piv serve`.
func (d *Dispatcher) executeResponseSourceSignature() string {
	if d == nil || d.Config == nil || len(d.Config.Cubes) == 0 {
		return ""
	}
	source := d.Config.Cubes[0].Source.DuckDB
	if source == nil {
		return ""
	}
	for _, key := range []string{"source_path", "path"} {
		raw, ok := source[key]
		if !ok {
			continue
		}
		path := strings.TrimSpace(fmt.Sprintf("%v", raw))
		if path == "" || path == ":memory:" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return key + ":stat-error"
		}
		return fmt.Sprintf("%s:%d:%d", key, info.Size(), info.ModTime().UnixNano())
	}
	return ""
}

// LookupExecuteResponseBytes returns the uncompressed transport envelope for
// an identical streamed Native Execute request, patched to the requesting
// session. The caller still runs the final transport encoding (XPRESS).
func (d *Dispatcher) LookupExecuteResponseBytes(payload []byte, transport string) ([]byte, bool) {
	key, sessionID, ok := d.executeResponseCacheRequest(payload, transport)
	if !ok {
		return nil, false
	}
	entry, ok := d.executeResponseBytes.get(key)
	if !ok {
		return nil, false
	}
	return patchSessionGUID(entry.envelope, entry.sessionID, sessionID)
}

// StoreExecuteResponseBytes records the uncompressed transport envelope
// written for a streamed Native Execute response. Envelopes that do not embed
// the session GUID cannot be patched for other sessions and are skipped.
func (d *Dispatcher) StoreExecuteResponseBytes(payload []byte, transport string, envelope []byte) {
	key, sessionID, ok := d.executeResponseCacheRequest(payload, transport)
	if !ok {
		return
	}
	if !bytes.Contains(envelope, []byte(sessionID)) && !bytes.Contains(envelope, utf16LEBytes(sessionID)) {
		return
	}
	d.executeResponseBytes.put(key, sessionID, envelope)
}
