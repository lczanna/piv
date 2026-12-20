package server

// SSAS XPRESS stream framing shared by every platform. The Windows-only
// compressor bindings live in xpress_windows.go, but the framing itself
// is pure Go and transport.go inspects blocks on all platforms (Linux CI
// runs these packages too), so it must build everywhere.

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

const (
	ssasXpressHeaderSize = 8
	// MS-SSAS compression blocks carry signed 32-bit sizes, but the XPRESS
	// stream rule caps each uncompressed block at 65,535 bytes.
	ssasXpressChunkSize = 65535
)

type ssasXpressBlock struct {
	originalSize int
	payload      []byte
	consumed     int
}

type xpressBlockCompressor func([]byte) ([]byte, error)

func parseSSASXpressBlock(payload []byte) (ssasXpressBlock, error) {
	if len(payload) < ssasXpressHeaderSize {
		return ssasXpressBlock{}, fmt.Errorf("xpress payload is too short")
	}
	originalSize := int(binary.LittleEndian.Uint32(payload[:4]))
	compressedSize := int(binary.LittleEndian.Uint32(payload[4:8]))
	if originalSize == 0 && compressedSize == 0 {
		return ssasXpressBlock{consumed: ssasXpressHeaderSize}, nil
	}
	if originalSize < 0 || compressedSize <= 0 || ssasXpressHeaderSize+compressedSize > len(payload) {
		return ssasXpressBlock{}, fmt.Errorf("invalid SSAS xpress block header")
	}
	return ssasXpressBlock{
		originalSize: originalSize,
		payload:      payload[ssasXpressHeaderSize : ssasXpressHeaderSize+compressedSize],
		consumed:     ssasXpressHeaderSize + compressedSize,
	}, nil
}

func compressSSASXpressStream(payload []byte, compressBlock xpressBlockCompressor, allowRawFallback bool) ([]byte, error) {
	if len(payload) == 0 {
		return wrapSSASXpressBlock(payload, nil, allowRawFallback), nil
	}
	var out bytes.Buffer
	for start := 0; start < len(payload); start += ssasXpressChunkSize {
		end := start + ssasXpressChunkSize
		if end > len(payload) {
			end = len(payload)
		}
		chunk := payload[start:end]
		block, err := compressBlock(chunk)
		if err != nil {
			return nil, err
		}
		out.Write(wrapSSASXpressBlock(chunk, block, allowRawFallback))
	}
	return out.Bytes(), nil
}

func wrapSSASXpressBlock(payload []byte, block []byte, allowRawFallback bool) []byte {
	if allowRawFallback && len(block) >= len(payload) {
		block = payload
	}
	wrapped := make([]byte, ssasXpressHeaderSize+len(block))
	binary.LittleEndian.PutUint32(wrapped[:4], uint32(len(payload)))
	binary.LittleEndian.PutUint32(wrapped[4:8], uint32(len(block)))
	copy(wrapped[ssasXpressHeaderSize:], block)
	return wrapped
}
