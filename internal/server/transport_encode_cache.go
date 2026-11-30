package server

import (
	"crypto/sha256"
	"os"
	"strconv"
	"sync"
)

type transportEncodeCacheKey struct {
	mode   responseTransportMode
	size   int
	policy string
	sum    [32]byte
}

type transportEncodeCacheEntry struct {
	mode    responseTransportMode
	payload []byte
}

var transportEncodeCache = struct {
	mu      sync.Mutex
	entries map[transportEncodeCacheKey]transportEncodeCacheEntry
}{
	entries: map[transportEncodeCacheKey]transportEncodeCacheEntry{},
}

func encodeResponseForTransportCached(
	mode responseTransportMode,
	payload []byte,
	encode func(responseTransportMode, []byte) (responseTransportMode, []byte, error),
) (responseTransportMode, []byte, error) {
	if !shouldUseTransportEncodeCache(mode, payload) {
		return encode(mode, payload)
	}
	key := makeTransportEncodeCacheKey(mode, payload)
	transportEncodeCache.mu.Lock()
	if entry, ok := transportEncodeCache.entries[key]; ok {
		transportEncodeCache.mu.Unlock()
		return entry.mode, entry.payload, nil
	}
	transportEncodeCache.mu.Unlock()

	outMode, out, err := encode(mode, payload)
	if err != nil || !shouldStoreTransportEncodeCachePayload(payload, out) {
		return outMode, out, err
	}
	entry := transportEncodeCacheEntry{mode: outMode, payload: append([]byte(nil), out...)}
	maxEntries := 128
	if maxEntries <= 0 {
		return outMode, out, nil
	}
	transportEncodeCache.mu.Lock()
	if len(transportEncodeCache.entries) >= maxEntries {
		transportEncodeCache.entries = map[transportEncodeCacheKey]transportEncodeCacheEntry{}
	}
	transportEncodeCache.entries[key] = entry
	transportEncodeCache.mu.Unlock()
	return outMode, out, nil
}

func shouldUseTransportEncodeCache(mode responseTransportMode, payload []byte) bool {
	if !envBool("PIV_XMLA_TRANSPORT_ENCODE_CACHE", true) || len(payload) == 0 {
		return false
	}
	if os.Getenv("PIV_XMLA_TRANSPORT_ORACLE_RESPONSE_PATH") != "" {
		return false
	}
	switch mode {
	case responseTransportBinaryXML, responseTransportTextXpress, responseTransportBinaryXpress:
	default:
		return false
	}
	maxSourceBytes := envInt("PIV_XMLA_TRANSPORT_ENCODE_CACHE_MAX_SOURCE_BYTES", 1024*1024)
	return maxSourceBytes <= 0 || len(payload) <= maxSourceBytes
}

func shouldStoreTransportEncodeCachePayload(source []byte, encoded []byte) bool {
	if len(encoded) == 0 {
		return false
	}
	maxSourceBytes := envInt("PIV_XMLA_TRANSPORT_ENCODE_CACHE_MAX_SOURCE_BYTES", 1024*1024)
	if maxSourceBytes > 0 && len(source) > maxSourceBytes {
		return false
	}
	maxEncodedBytes := envInt("PIV_XMLA_TRANSPORT_ENCODE_CACHE_MAX_ENCODED_BYTES", 4*1024*1024)
	return maxEncodedBytes <= 0 || len(encoded) <= maxEncodedBytes
}

func makeTransportEncodeCacheKey(mode responseTransportMode, payload []byte) transportEncodeCacheKey {
	h := sha256.New()
	_, _ = h.Write([]byte(mode))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(payload)
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return transportEncodeCacheKey{
		mode:   mode,
		size:   len(payload),
		policy: transportEncodeCachePolicyKey(),
		sum:    sum,
	}
}

func transportEncodeCachePolicyKey() string {
	return "binary_all=" + boolCacheKey(binaryAllEnabled()) +
		";xpress_min=" + stringIntCacheKey(envInt("PIV_XMLA_XPRESS_MIN_BYTES", defaultXpressMinPayloadBytes)) +
		";xpress_compressor=" + os.Getenv("PIV_XMLA_XPRESS_COMPRESSOR") +
		";oracle=" + os.Getenv("PIV_XMLA_TRANSPORT_ORACLE_RESPONSE_PATH")
}

func boolCacheKey(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

func stringIntCacheKey(value int) string {
	return strconv.Itoa(value)
}
