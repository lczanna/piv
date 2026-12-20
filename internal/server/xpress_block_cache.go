package server

import (
	"container/list"
	"hash/maphash"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// xpressBlockCache makes Execute response-cache hits cheap on the XPRESS
// transport. SSAS XPRESS streams are a sequence of independently compressed
// 65,535-byte blocks, so a cached envelope whose only difference is the
// patched session GUID compresses to the same blocks except the one(s)
// holding the GUID (block 0, in the SOAP header). Blocks are cached by
// content: a replay hashes each chunk, reuses the stored compressed block,
// and recompresses only what changed.
//
// The cache is warmed in the background right after a fresh response is
// stored in the envelope cache, so even the first replay only recompresses
// the GUID block.
type xpressBlockCache struct {
	mu       sync.Mutex
	seedA    maphash.Seed
	seedB    maphash.Seed
	entries  map[xpressBlockKey]*list.Element
	order    *list.List
	bytes    int
	maxBytes int
}

type xpressBlockKey struct {
	a, b uint64
	size int
}

type xpressBlockEntry struct {
	key     xpressBlockKey
	wrapped []byte
}

const xpressBlockCacheMaxBytes = 64 << 20

func newXpressBlockCache(maxBytes int) *xpressBlockCache {
	return &xpressBlockCache{
		seedA:    maphash.MakeSeed(),
		seedB:    maphash.MakeSeed(),
		entries:  map[xpressBlockKey]*list.Element{},
		order:    list.New(),
		maxBytes: maxBytes,
	}
}

// xpressBlockCacheUsable reports whether replayed blocks would be
// byte-identical to freshly written ones: only the default pure-Go spec
// compressor is deterministic and shared by every path.
func xpressBlockCacheUsable() bool {
	name := strings.ToLower(strings.TrimSpace(os.Getenv("PIV_XMLA_XPRESS_COMPRESSOR")))
	return name == "" || name == "spec-xpress"
}

// key uses two independently seeded 64-bit hashes plus the length, so a
// collision would need a simultaneous 128-bit match.
func (c *xpressBlockCache) key(chunk []byte) xpressBlockKey {
	return xpressBlockKey{a: maphash.Bytes(c.seedA, chunk), b: maphash.Bytes(c.seedB, chunk), size: len(chunk)}
}

func (c *xpressBlockCache) get(key xpressBlockKey) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(*xpressBlockEntry).wrapped, true
}

func (c *xpressBlockCache) put(key xpressBlockKey, wrapped []byte) {
	if len(wrapped) > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		c.order.MoveToFront(elem)
		return
	}
	c.entries[key] = c.order.PushFront(&xpressBlockEntry{key: key, wrapped: wrapped})
	c.bytes += len(wrapped)
	for c.bytes > c.maxBytes {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		entry := oldest.Value.(*xpressBlockEntry)
		c.order.Remove(oldest)
		delete(c.entries, entry.key)
		c.bytes -= len(entry.wrapped)
	}
}

func (c *xpressBlockCache) block(chunk []byte) (wrapped []byte, hit bool) {
	key := c.key(chunk)
	if wrapped, ok := c.get(key); ok {
		return wrapped, true
	}
	wrapped = wrapSSASXpressBlock(chunk, compressXpressSpecBlock(chunk), true)
	c.put(key, wrapped)
	return wrapped, false
}

// warm compresses every block of envelope into the cache. It is meant to run
// off the request path.
func (c *xpressBlockCache) warm(envelope []byte) {
	for start := 0; start < len(envelope); start += ssasXpressChunkSize {
		end := min(start+ssasXpressChunkSize, len(envelope))
		c.block(envelope[start:end])
	}
}

// writeStream writes envelope as an SSAS XPRESS stream, reusing cached
// blocks. The output is byte-identical to the streaming writer's.
func (c *xpressBlockCache) writeStream(dst io.Writer, envelope []byte, profile *streamWriteProfile) error {
	started := time.Now()
	var stats xpressStreamStats
	if len(envelope) == 0 {
		wrapped := wrapSSASXpressBlock(nil, compressXpressSpecBlock(nil), true)
		stats.Chunks, stats.OutputBytes = 1, len(wrapped)
		if profile != nil {
			profile.addXpressStats(stats)
		}
		return writeAll(dst, wrapped)
	}
	out := make([]byte, 0, len(envelope)/4+ssasXpressHeaderSize)
	for start := 0; start < len(envelope); start += ssasXpressChunkSize {
		end := min(start+ssasXpressChunkSize, len(envelope))
		wrapped, _ := c.block(envelope[start:end])
		out = append(out, wrapped...)
		stats.Chunks++
		stats.InputBytes += end - start
		stats.OutputBytes += len(wrapped)
	}
	stats.CompressElapsed = time.Since(started)
	if profile != nil {
		profile.addXpressStats(stats)
	}
	return writeAll(dst, out)
}
