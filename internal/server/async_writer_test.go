package server

import (
	"bytes"
	"errors"
	"testing"
)

func TestAsyncWriterCopiesChunksBeforeReturning(t *testing.T) {
	var out bytes.Buffer
	w := newAsyncWriter(&out, 1, 3)

	input := []byte("abcdef")
	n, err := w.Write(input)
	if err != nil {
		t.Fatalf("Write returned error: %v", err)
	}
	if n != len(input) {
		t.Fatalf("expected %d bytes written, got %d", len(input), n)
	}
	copy(input, []byte("XXXXXX"))
	if err := w.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
	if err := w.Wait(); err != nil {
		t.Fatalf("Wait returned error: %v", err)
	}
	if got := out.String(); got != "abcdef" {
		t.Fatalf("expected copied payload, got %q", got)
	}
}

func TestAsyncWriterReportsConsumerError(t *testing.T) {
	expected := errors.New("write failed")
	w := newAsyncWriter(errorWriter{err: expected}, 1, 3)

	_, _ = w.Write([]byte("abcdef"))
	_ = w.Close()
	if err := w.Wait(); !errors.Is(err, expected) {
		t.Fatalf("expected %v, got %v", expected, err)
	}
}

func TestCoalescedChunkPreservesOverflowOrder(t *testing.T) {
	w := &asyncWriter{
		chunkBytes: 5,
		chunks:     make(chan []byte, 2),
	}
	w.chunks <- []byte("cd")
	w.chunks <- []byte("ef")

	chunk, overflow := w.coalescedChunk([]byte("ab"))
	if got := string(chunk); got != "abcd" {
		t.Fatalf("expected coalesced prefix, got %q", got)
	}
	if got := string(overflow); got != "ef" {
		t.Fatalf("expected overflow to preserve next chunk, got %q", got)
	}
}

type errorWriter struct {
	err error
}

func (w errorWriter) Write([]byte) (int, error) {
	return 0, w.err
}
