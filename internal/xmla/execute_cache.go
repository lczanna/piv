package xmla

import (
	"regexp"
	"strings"
	"unicode"
)

var collapseSpaceRE = regexp.MustCompile(`\s+`)

type executeCacheEntry struct {
	Key   string
	Value []byte
}

// CollapseMDXWhitespace collapses statement whitespace for cache keys.
func CollapseMDXWhitespace(in string) string {
	trimmed := strings.TrimSpace(in)
	if trimmed == "" {
		return ""
	}
	return collapseSpaceRE.ReplaceAllString(trimmed, " ")
}

func (d *Dispatcher) executeCacheKey(req *ParsedRequest, sessionID string) string {
	return d.executeCacheKeyFromParts(sessionID, req.Format, req.Statement)
}

func (d *Dispatcher) executeCacheKeyFromParts(sessionID string, format string, statement string) string {
	stmt := NormalizeMDXCacheKey(statement)
	if stmt == "" {
		return ""
	}
	scope := "global"
	if strings.TrimSpace(sessionID) != "" {
		scope = strings.TrimSpace(sessionID)
	}
	return scope + "|" + strings.ToLower(strings.TrimSpace(format)) + "|" + stmt
}

// NormalizeMDXCacheKey keeps identifiers/literals intact while making
// whitespace and keyword case stable for equivalent Excel-generated MDX.
func NormalizeMDXCacheKey(in string) string {
	trimmed := CollapseMDXWhitespace(in)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	inBracket := false
	inSingleQuote := false
	inDoubleQuote := false
	spacePending := false
	lastWasPunctuation := false
	for _, r := range trimmed {
		switch r {
		case '[':
			inBracket = true
			if spacePending && b.Len() > 0 && !lastWasPunctuation {
				b.WriteByte(' ')
			}
			spacePending = false
			b.WriteRune(r)
			lastWasPunctuation = false
			continue
		case ']':
			inBracket = false
			b.WriteRune(r)
			lastWasPunctuation = false
			continue
		case '\'':
			if !inDoubleQuote {
				inSingleQuote = !inSingleQuote
			}
			if spacePending && b.Len() > 0 && !lastWasPunctuation {
				b.WriteByte(' ')
			}
			spacePending = false
			b.WriteRune(r)
			lastWasPunctuation = false
			continue
		case '"':
			if !inSingleQuote {
				inDoubleQuote = !inDoubleQuote
			}
			if spacePending && b.Len() > 0 && !lastWasPunctuation {
				b.WriteByte(' ')
			}
			spacePending = false
			b.WriteRune(r)
			lastWasPunctuation = false
			continue
		}
		if r == ' ' && !inBracket && !inSingleQuote && !inDoubleQuote {
			spacePending = true
			continue
		}
		if strings.ContainsRune(",(){}.", r) && !inBracket && !inSingleQuote && !inDoubleQuote {
			spacePending = false
			b.WriteRune(r)
			lastWasPunctuation = true
			continue
		}
		if spacePending && b.Len() > 0 && !lastWasPunctuation {
			b.WriteByte(' ')
		}
		spacePending = false
		if inBracket || inSingleQuote || inDoubleQuote {
			b.WriteRune(r)
		} else {
			b.WriteRune(unicode.ToUpper(r))
		}
		lastWasPunctuation = false
	}
	return strings.TrimSpace(b.String())
}

func (d *Dispatcher) getCachedExecute(key string) ([]byte, bool) {
	if d.cacheSize <= 0 {
		return nil, false
	}

	d.cacheMu.Lock()
	defer d.cacheMu.Unlock()

	if payload, ok := d.pinnedCache[key]; ok {
		out := make([]byte, len(payload))
		copy(out, payload)
		return out, true
	}

	if elem, ok := d.executeCache[key]; ok {
		d.cacheOrder.MoveToFront(elem)
		entry := elem.Value.(*executeCacheEntry)
		value := entry.Value
		out := make([]byte, len(value))
		copy(out, value)
		return out, true
	}

	// Session-specific cache can fall back to global cache entries.
	if !strings.HasPrefix(key, "global|") {
		if ix := strings.Index(key, "|"); ix > 0 {
			globalKey := "global" + key[ix:]
			if payload, ok := d.pinnedCache[globalKey]; ok {
				out := make([]byte, len(payload))
				copy(out, payload)
				return out, true
			}
			if elem, ok := d.executeCache[globalKey]; ok {
				d.cacheOrder.MoveToFront(elem)
				entry := elem.Value.(*executeCacheEntry)
				value := entry.Value
				out := make([]byte, len(value))
				copy(out, value)
				return out, true
			}
		}
	}
	return nil, false
}

func (d *Dispatcher) setCachedExecute(key string, statement string, payload []byte) {
	if d.cacheSize <= 0 {
		return
	}

	value := make([]byte, len(payload))
	copy(value, payload)

	d.cacheMu.Lock()
	defer d.cacheMu.Unlock()

	if d.cachePinBase && isBaseCollapsedStatement(statement) {
		d.pinnedCache[key] = value
		return
	}

	if elem, ok := d.executeCache[key]; ok {
		entry := elem.Value.(*executeCacheEntry)
		entry.Value = value
		d.cacheOrder.MoveToFront(elem)
		return
	}

	elem := d.cacheOrder.PushFront(&executeCacheEntry{
		Key:   key,
		Value: value,
	})
	d.executeCache[key] = elem

	for d.cacheOrder.Len() > d.cacheSize {
		tail := d.cacheOrder.Back()
		if tail == nil {
			break
		}
		d.cacheOrder.Remove(tail)
		entry := tail.Value.(*executeCacheEntry)
		delete(d.executeCache, entry.Key)
	}
}

func isBaseCollapsedStatement(statement string) bool {
	text := strings.ToUpper(statement)
	return !strings.Contains(text, "DRILLDOWNMEMBER(") && !strings.Contains(text, "DRILLDOWNLEVEL(")
}

func (d *Dispatcher) shouldCacheExecutePayload(payloadSize int) bool {
	if d.streamCache {
		return true
	}
	if !d.streamingEnabled {
		return true
	}
	threshold := d.streamingMinBytes
	if threshold <= 0 {
		return false
	}
	return payloadSize < threshold
}
