//go:build windows

package server

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

type xpressStreamStats struct {
	CompressElapsed time.Duration
	Chunks          int
	InputBytes      int
	OutputBytes     int
	ParallelWorkers int
	ParallelChunks  int
}

type xpressStreamWriter struct {
	dst               io.Writer
	compressBlock     xpressBlockCompressor
	closeCompressor   func()
	allowRawFallback  bool
	buf               []byte
	wroteAny          bool
	err               error
	stats             xpressStreamStats
	parallelEligible  bool
	parallelWorkers   int
	parallelMinChunks int
	pendingChunks     [][]byte
	parallel          *parallelXpressBlockWriter
}

func newXpressStreamWriter(dst io.Writer) (*xpressStreamWriter, error) {
	compressorName := strings.ToLower(strings.TrimSpace(os.Getenv("PIV_XMLA_XPRESS_COMPRESSOR")))
	w := &xpressStreamWriter{dst: dst, allowRawFallback: true}
	switch compressorName {
	case "", "spec-xpress":
		w.compressBlock = func(chunk []byte) ([]byte, error) {
			return compressXpressSpecBlock(chunk), nil
		}
	case "cabinet-raw":
		handle, err := createCompressor(compressAlgorithmXpress | compressRaw)
		if err != nil {
			return nil, err
		}
		w.closeCompressor = func() { closeCompressor(handle) }
		w.compressBlock = func(chunk []byte) ([]byte, error) {
			size, err := compressWithHandle(handle, chunk, nil)
			if err != nil {
				return nil, err
			}
			out := make([]byte, size)
			_, err = compressWithHandle(handle, chunk, out)
			return out, err
		}
	case "rtl-xpress":
		compressBlock, err := newRTLBlockCompressor(rtlCompressionXpress)
		if err != nil {
			return nil, err
		}
		w.compressBlock = compressBlock
		w.allowRawFallback = false
	case "rtl-xpress-max":
		compressBlock, err := newRTLBlockCompressor(rtlCompressionXpress | rtlCompressionEngineMax)
		if err != nil {
			return nil, err
		}
		w.compressBlock = compressBlock
		w.allowRawFallback = false
	default:
		return nil, fmt.Errorf("unknown xpress compressor %q", os.Getenv("PIV_XMLA_XPRESS_COMPRESSOR"))
	}
	if compressorName == "" || compressorName == "spec-xpress" {
		w.parallelEligible = envBool("PIV_XMLA_XPRESS_PARALLEL", true)
		w.parallelWorkers = xpressParallelWorkerCount()
		w.parallelMinChunks = envInt("PIV_XMLA_XPRESS_PARALLEL_MIN_CHUNKS", 16)
		if w.parallelMinChunks < 1 {
			w.parallelMinChunks = 1
		}
		if w.parallelWorkers < 2 {
			w.parallelEligible = false
		}
	}
	return w, nil
}

func (w *xpressStreamWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	written := len(p)
	for len(p) > 0 {
		remaining := ssasXpressChunkSize - len(w.buf)
		if remaining > len(p) {
			remaining = len(p)
		}
		w.buf = append(w.buf, p[:remaining]...)
		p = p[remaining:]
		if len(w.buf) == ssasXpressChunkSize {
			if err := w.flushChunk(w.buf); err != nil {
				w.err = err
				return written - len(p), err
			}
			w.buf = w.buf[:0]
		}
	}
	return written, nil
}

func (w *xpressStreamWriter) Close() error {
	if w.closeCompressor != nil {
		defer w.closeCompressor()
	}
	if w.err != nil {
		return w.err
	}
	if len(w.buf) > 0 {
		if err := w.flushChunk(w.buf); err != nil {
			w.err = err
			return err
		}
		w.buf = w.buf[:0]
	}
	if w.parallel != nil {
		if err := w.parallel.Close(); err != nil {
			w.err = err
			return err
		}
		w.stats = w.parallel.Stats()
		w.wroteAny = w.stats.Chunks > 0
		return nil
	}
	if len(w.pendingChunks) > 0 {
		for _, chunk := range w.pendingChunks {
			if err := w.flushChunkSequential(chunk); err != nil {
				w.err = err
				return err
			}
		}
		w.pendingChunks = nil
	}
	if !w.wroteAny {
		if err := w.flushChunkSequential(nil); err != nil {
			w.err = err
			return err
		}
	}
	return nil
}

func (w *xpressStreamWriter) Stats() xpressStreamStats {
	if w == nil {
		return xpressStreamStats{}
	}
	return w.stats
}

func (w *xpressStreamWriter) flushChunk(chunk []byte) error {
	if w.parallelEligible && len(chunk) > 0 {
		return w.flushChunkMaybeParallel(chunk)
	}
	return w.flushChunkSequential(chunk)
}

func (w *xpressStreamWriter) flushChunkMaybeParallel(chunk []byte) error {
	if w.parallel != nil {
		return w.parallel.WriteChunk(chunk)
	}
	owned := append([]byte(nil), chunk...)
	w.pendingChunks = append(w.pendingChunks, owned)
	if len(w.pendingChunks) < w.parallelMinChunks {
		return nil
	}
	if err := w.startParallelWriter(); err != nil {
		return err
	}
	pending := w.pendingChunks
	w.pendingChunks = nil
	for _, pendingChunk := range pending {
		if err := w.parallel.WriteOwnedChunk(pendingChunk); err != nil {
			return err
		}
	}
	return nil
}

func (w *xpressStreamWriter) startParallelWriter() error {
	if w.parallel != nil {
		return nil
	}
	parallel, err := newParallelXpressBlockWriter(
		w.dst,
		w.parallelWorkers,
		0,
		func(chunk []byte) ([]byte, error) {
			return compressXpressSpecBlock(chunk), nil
		},
		w.allowRawFallback,
	)
	if err != nil {
		return err
	}
	w.parallel = parallel
	return nil
}

func (w *xpressStreamWriter) flushChunkSequential(chunk []byte) error {
	started := time.Now()
	block, err := w.compressBlock(chunk)
	w.stats.CompressElapsed += time.Since(started)
	if err != nil {
		return err
	}
	wrapped := wrapSSASXpressBlock(chunk, block, w.allowRawFallback)
	_, err = w.dst.Write(wrapped)
	if err != nil {
		return err
	}
	w.stats.Chunks++
	w.stats.InputBytes += len(chunk)
	w.stats.OutputBytes += len(wrapped)
	w.wroteAny = true
	return nil
}
