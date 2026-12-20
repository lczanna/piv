//go:build windows

package server

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestXpressRoundTrip(t *testing.T) {
	payload := bytes.Repeat([]byte("hello world "), 1024)
	for _, tc := range []struct {
		name           string
		compressor     string
		wantCompressed bool
	}{
		{name: "default", compressor: "", wantCompressed: true},
		{name: "cabinet-raw", compressor: "cabinet-raw"},
		{name: "rtl-xpress", compressor: "rtl-xpress"},
		{name: "rtl-xpress-max", compressor: "rtl-xpress-max"},
		{name: "spec-xpress", compressor: "spec-xpress", wantCompressed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PIV_XMLA_XPRESS_COMPRESSOR", tc.compressor)
			compressed, err := compressXpress(payload)
			if err != nil {
				t.Fatalf("compressXpress returned error: %v", err)
			}
			if len(compressed) <= 8 {
				t.Fatalf("expected compressed payload")
			}
			if got := int(binary.LittleEndian.Uint32(compressed[:4])); got != len(payload) {
				t.Fatalf("expected SSAS xpress original-size header %d, got %d", len(payload), got)
			}
			if got := int(binary.LittleEndian.Uint32(compressed[4:8])); got <= 0 || got > len(compressed)-8 {
				t.Fatalf("expected valid SSAS xpress compressed-size header, got %d", got)
			} else if tc.wantCompressed && got >= len(payload) {
				t.Fatalf("expected %s to compress repetitive payload, got compressed size %d original %d", tc.name, got, len(payload))
			}
			roundTrip, err := decompressXpress(compressed)
			if err != nil {
				t.Fatalf("decompressXpress returned error: %v", err)
			}
			if !bytes.Equal(roundTrip, payload) {
				t.Fatalf("round-trip mismatch")
			}
		})
	}
}

func TestXpressRoundTripChunksLargePayload(t *testing.T) {
	payload := bytes.Repeat([]byte("large xpress payload "), 5000)
	t.Setenv("PIV_XMLA_XPRESS_COMPRESSOR", "spec-xpress")

	compressed, err := compressXpress(payload)
	if err != nil {
		t.Fatalf("compressXpress returned error: %v", err)
	}
	if len(compressed) <= ssasXpressHeaderSize {
		t.Fatalf("expected compressed payload")
	}
	firstOriginalSize := int(binary.LittleEndian.Uint32(compressed[:4]))
	if firstOriginalSize != ssasXpressChunkSize {
		t.Fatalf("expected first chunk original-size header %d, got %d", ssasXpressChunkSize, firstOriginalSize)
	}
	for offset := 0; offset < len(compressed); {
		block, err := parseSSASXpressBlock(compressed[offset:])
		if err != nil {
			t.Fatalf("parseSSASXpressBlock returned error at offset %d: %v", offset, err)
		}
		if block.originalSize > ssasXpressChunkSize {
			t.Fatalf("chunk at offset %d exceeded SSAS XPRESS limit: %d", offset, block.originalSize)
		}
		if len(block.payload) > ssasXpressChunkSize {
			t.Fatalf("compressed chunk at offset %d exceeded SSAS XPRESS limit: %d", offset, len(block.payload))
		}
		offset += block.consumed
	}

	roundTrip, err := decompressXpress(compressed)
	if err != nil {
		t.Fatalf("decompressXpress returned error: %v", err)
	}
	if !bytes.Equal(roundTrip, payload) {
		t.Fatalf("round-trip mismatch")
	}
}

func TestXpressStreamWriterRoundTripChunksLargePayload(t *testing.T) {
	payload := bytes.Repeat([]byte("streamed xpress payload "), 5000)
	t.Setenv("PIV_XMLA_XPRESS_COMPRESSOR", "spec-xpress")

	var compressed bytes.Buffer
	w, err := newXpressStreamWriter(&compressed)
	if err != nil {
		t.Fatalf("newXpressStreamWriter returned error: %v", err)
	}
	for offset := 0; offset < len(payload); offset += 7000 {
		end := offset + 7000
		if end > len(payload) {
			end = len(payload)
		}
		if _, err := w.Write(payload[offset:end]); err != nil {
			t.Fatalf("stream Write returned error: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("stream Close returned error: %v", err)
	}

	roundTrip, err := decompressXpress(compressed.Bytes())
	if err != nil {
		t.Fatalf("decompressXpress returned error: %v", err)
	}
	if !bytes.Equal(roundTrip, payload) {
		t.Fatalf("round-trip mismatch")
	}
}

func TestXpressStreamWriterParallelMatchesSequential(t *testing.T) {
	payload := bytes.Repeat([]byte("parallel xpress payload with repeated XMLA-ish fragments <Cell><Value>123</Value></Cell> "), 12000)
	t.Setenv("PIV_XMLA_XPRESS_COMPRESSOR", "spec-xpress")

	t.Setenv("PIV_XMLA_XPRESS_PARALLEL", "0")
	sequential := encodeXpressStreamForTest(t, payload)

	t.Setenv("PIV_XMLA_XPRESS_PARALLEL", "1")
	t.Setenv("PIV_XMLA_XPRESS_PARALLEL_WORKERS", "4")
	t.Setenv("PIV_XMLA_XPRESS_PARALLEL_MIN_CHUNKS", "2")
	parallel := encodeXpressStreamForTest(t, payload)

	if !bytes.Equal(parallel, sequential) {
		t.Fatalf("parallel stream output changed SSAS XPRESS bytes")
	}
	roundTrip, err := decompressXpress(parallel)
	if err != nil {
		t.Fatalf("decompressXpress returned error: %v", err)
	}
	if !bytes.Equal(roundTrip, payload) {
		t.Fatalf("round-trip mismatch")
	}
}

func TestXpressStreamWriterParallelStats(t *testing.T) {
	payload := bytes.Repeat([]byte("parallel stats payload "), 20000)
	t.Setenv("PIV_XMLA_XPRESS_COMPRESSOR", "spec-xpress")
	t.Setenv("PIV_XMLA_XPRESS_PARALLEL", "1")
	t.Setenv("PIV_XMLA_XPRESS_PARALLEL_WORKERS", "3")
	t.Setenv("PIV_XMLA_XPRESS_PARALLEL_MIN_CHUNKS", "2")

	var compressed bytes.Buffer
	w, err := newXpressStreamWriter(&compressed)
	if err != nil {
		t.Fatalf("newXpressStreamWriter returned error: %v", err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatalf("stream Write returned error: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("stream Close returned error: %v", err)
	}
	stats := w.Stats()
	if stats.ParallelWorkers != 3 {
		t.Fatalf("expected 3 parallel workers, got %d", stats.ParallelWorkers)
	}
	if stats.ParallelChunks < 2 {
		t.Fatalf("expected multiple parallel chunks, got %d", stats.ParallelChunks)
	}
	if stats.InputBytes != len(payload) {
		t.Fatalf("expected stats input %d, got %d", len(payload), stats.InputBytes)
	}
}

func encodeXpressStreamForTest(t *testing.T, payload []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	w, err := newXpressStreamWriter(&compressed)
	if err != nil {
		t.Fatalf("newXpressStreamWriter returned error: %v", err)
	}
	for offset := 0; offset < len(payload); offset += 7000 {
		end := offset + 7000
		if end > len(payload) {
			end = len(payload)
		}
		if _, err := w.Write(payload[offset:end]); err != nil {
			t.Fatalf("stream Write returned error: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("stream Close returned error: %v", err)
	}
	return compressed.Bytes()
}

func BenchmarkXpressStreamWriter(b *testing.B) {
	payload := bytes.Repeat([]byte("benchmark xpress payload with repeated BINXML-ish fragments <Cell CellOrdinal=\"123\"><Value>456</Value></Cell> "), 160000)
	b.SetBytes(int64(len(payload)))
	for _, tc := range []struct {
		name     string
		parallel string
		workers  string
	}{
		{name: "sequential", parallel: "0"},
		{name: "parallel_4", parallel: "1", workers: "4"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.Setenv("PIV_XMLA_XPRESS_COMPRESSOR", "spec-xpress")
			b.Setenv("PIV_XMLA_XPRESS_PARALLEL", tc.parallel)
			b.Setenv("PIV_XMLA_XPRESS_PARALLEL_WORKERS", tc.workers)
			b.Setenv("PIV_XMLA_XPRESS_PARALLEL_MIN_CHUNKS", "2")
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var compressed bytes.Buffer
				w, err := newXpressStreamWriter(&compressed)
				if err != nil {
					b.Fatalf("newXpressStreamWriter returned error: %v", err)
				}
				if _, err := w.Write(payload); err != nil {
					b.Fatalf("stream Write returned error: %v", err)
				}
				if err := w.Close(); err != nil {
					b.Fatalf("stream Close returned error: %v", err)
				}
			}
		})
	}
}

func TestEncodeBinaryXpressDowngradesSmallPayload(t *testing.T) {
	payload := []byte("small binary XMLA response body with too little repetition to shrink")
	t.Setenv("PIV_XMLA_BINARY_ALL", "0")
	t.Setenv("PIV_XMLA_XPRESS_COMPRESSOR", "spec-xpress")

	mode, encoded, err := encodeBinaryResponseForTransport(responseTransportBinaryXpress, payload)
	if err != nil {
		t.Fatalf("encodeBinaryResponseForTransport returned error: %v", err)
	}
	if mode != responseTransportBinaryXML {
		t.Fatalf("expected small XPRESS response to downgrade to binary XML, got %q", mode)
	}
	if xpressStreamContainsRawBlock(encoded) {
		t.Fatalf("expected downgraded response to avoid raw XPRESS blocks")
	}
}

func TestDecompressXpressAtotiOracleFixture(t *testing.T) {
	compressed, err := os.ReadFile(filepath.Join("..", "..", "testdata", "binxml", "atoti_empty_execute_response_sxxpress.bin"))
	if err != nil {
		t.Fatalf("ReadFile compressed fixture returned error: %v", err)
	}
	want, err := os.ReadFile(filepath.Join("..", "..", "testdata", "binxml", "atoti_empty_execute_response.bin"))
	if err != nil {
		t.Fatalf("ReadFile oracle binxml returned error: %v", err)
	}
	got, err := decompressXpress(compressed)
	if err != nil {
		t.Fatalf("decompressXpress returned error: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("oracle xpress round-trip mismatch")
	}
}
