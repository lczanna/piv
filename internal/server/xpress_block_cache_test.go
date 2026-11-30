package server

import (
	"bytes"
	"strings"
	"testing"
)

func specStream(t *testing.T, payload []byte) []byte {
	t.Helper()
	out, err := compressSSASXpressStream(payload, func(chunk []byte) ([]byte, error) {
		return compressXpressSpecBlock(chunk), nil
	}, true)
	if err != nil {
		t.Fatalf("compressSSASXpressStream: %v", err)
	}
	return out
}

func TestXpressBlockCacheReplayIsByteIdenticalAndReusesBlocks(t *testing.T) {
	const oldGUID = "11111111-2222-3333-4444-555555555555"
	const newGUID = "99999999-8888-7777-6666-555555555555"
	var b strings.Builder
	b.WriteString("<Header><Session SessionId=\"" + oldGUID + "\"/></Header><Body>")
	for i := 0; b.Len() < 5*ssasXpressChunkSize; i++ {
		b.WriteString("<Member><UName>[Crimes].[Block].&amp;[")
		b.WriteString(strings.Repeat("x", i%37))
		b.WriteString("]</UName></Member>")
	}
	original := []byte(b.String())
	replay := bytes.Replace(original, []byte(oldGUID), []byte(newGUID), 1)

	cache := newXpressBlockCache(xpressBlockCacheMaxBytes)
	cache.warm(original)
	warmed := len(cache.entries)
	if warmed < 5 {
		t.Fatalf("expected every block cached, got %d", warmed)
	}

	var out bytes.Buffer
	profile := &streamWriteProfile{}
	if err := cache.writeStream(&out, replay, profile); err != nil {
		t.Fatalf("writeStream: %v", err)
	}
	if !bytes.Equal(out.Bytes(), specStream(t, replay)) {
		t.Fatalf("cached replay must be byte-identical to a fresh XPRESS stream")
	}
	// Only block 0 (holding the GUID) was new.
	if got := len(cache.entries) - warmed; got != 1 {
		t.Fatalf("expected exactly one recompressed block, got %d", got)
	}

	var empty bytes.Buffer
	if err := cache.writeStream(&empty, nil, nil); err != nil {
		t.Fatalf("empty writeStream: %v", err)
	}
	if !bytes.Equal(empty.Bytes(), specStream(t, nil)) {
		t.Fatalf("empty envelope framing differs from the streaming writer")
	}
}

func TestXpressBlockCacheEvictsPastBudget(t *testing.T) {
	cache := newXpressBlockCache(64)
	for i := 0; i < 10; i++ {
		cache.block(bytes.Repeat([]byte{byte('a' + i)}, 40))
	}
	if cache.bytes > 64 {
		t.Fatalf("cache exceeded its byte budget: %d", cache.bytes)
	}
}
