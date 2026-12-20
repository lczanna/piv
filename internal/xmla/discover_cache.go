package xmla

import (
	"sort"
	"strings"
)

type discoverCacheEntry struct {
	Key   string
	Value []byte
}

func (d *Dispatcher) discoverCacheKey(req *ParsedRequest) string {
	if d == nil || req == nil {
		return ""
	}
	var b strings.Builder
	// Key on the request type exactly as the handler matches it: folding case
	// or trimming here made "discover_properties" reuse the cached
	// DISCOVER_PROPERTIES answer, so the reply depended on request order.
	b.WriteString(req.RequestType)
	writeStringMapKey(&b, "r", req.Restrictions)
	writeStringMapKey(&b, "p", req.Properties)
	return b.String()
}

func writeStringMapKey(b *strings.Builder, prefix string, values map[string]string) {
	if len(values) == 0 {
		return
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		b.WriteByte('|')
		b.WriteString(prefix)
		b.WriteByte(':')
		b.WriteString(strings.ToUpper(strings.TrimSpace(key)))
		b.WriteByte('=')
		b.WriteString(strings.TrimSpace(values[key]))
	}
}

func (d *Dispatcher) getCachedDiscover(key string) ([]byte, bool) {
	if d == nil || d.discoverCacheSize <= 0 || key == "" {
		return nil, false
	}
	d.discoverCacheMu.Lock()
	defer d.discoverCacheMu.Unlock()
	elem, ok := d.discoverCache[key]
	if !ok {
		return nil, false
	}
	d.discoverCacheOrder.MoveToFront(elem)
	entry := elem.Value.(*discoverCacheEntry)
	out := make([]byte, len(entry.Value))
	copy(out, entry.Value)
	return out, true
}

func (d *Dispatcher) setCachedDiscover(key string, payload []byte) {
	if d == nil || d.discoverCacheSize <= 0 || key == "" || len(payload) == 0 {
		return
	}
	value := make([]byte, len(payload))
	copy(value, payload)
	d.discoverCacheMu.Lock()
	defer d.discoverCacheMu.Unlock()
	if elem, ok := d.discoverCache[key]; ok {
		entry := elem.Value.(*discoverCacheEntry)
		entry.Value = value
		d.discoverCacheOrder.MoveToFront(elem)
		return
	}
	elem := d.discoverCacheOrder.PushFront(&discoverCacheEntry{Key: key, Value: value})
	d.discoverCache[key] = elem
	for d.discoverCacheOrder.Len() > d.discoverCacheSize {
		tail := d.discoverCacheOrder.Back()
		if tail == nil {
			break
		}
		d.discoverCacheOrder.Remove(tail)
		entry := tail.Value.(*discoverCacheEntry)
		delete(d.discoverCache, entry.Key)
	}
}
