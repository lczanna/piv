package server

import (
	"io"
	"sync"
)

type asyncWriter struct {
	dst        io.Writer
	chunkBytes int
	coalesce   bool
	chunks     chan []byte
	done       chan struct{}

	closeOnce sync.Once
	mu        sync.Mutex
	closed    bool
	err       error
}

func newAsyncWriter(dst io.Writer, queueDepth int, chunkBytes int) *asyncWriter {
	return newAsyncWriterWithOptions(dst, queueDepth, chunkBytes, false)
}

func newCoalescingAsyncWriter(dst io.Writer, queueDepth int, chunkBytes int) *asyncWriter {
	return newAsyncWriterWithOptions(dst, queueDepth, chunkBytes, true)
}

func newAsyncWriterWithOptions(dst io.Writer, queueDepth int, chunkBytes int, coalesce bool) *asyncWriter {
	if queueDepth < 1 {
		queueDepth = 1
	}
	if chunkBytes < 1 {
		chunkBytes = 64 * 1024
	}
	w := &asyncWriter{
		dst:        dst,
		chunkBytes: chunkBytes,
		coalesce:   coalesce,
		chunks:     make(chan []byte, queueDepth),
		done:       make(chan struct{}),
	}
	go w.run()
	return w
}

func (w *asyncWriter) Write(p []byte) (int, error) {
	if w == nil {
		return 0, io.ErrClosedPipe
	}
	if err := w.currentErr(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}

	total := len(p)
	written := 0
	for len(p) > 0 {
		size := w.chunkBytes
		if size > len(p) {
			size = len(p)
		}
		chunk := make([]byte, size)
		copy(chunk, p[:size])

		select {
		case w.chunks <- chunk:
			written += size
			p = p[size:]
		case <-w.done:
			if err := w.currentErr(); err != nil {
				return written, err
			}
			return written, io.ErrClosedPipe
		}
	}
	return total, nil
}

func (w *asyncWriter) Close() error {
	if w == nil {
		return nil
	}
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()
		close(w.chunks)
	})
	return w.currentErr()
}

func (w *asyncWriter) Wait() error {
	if w == nil {
		return nil
	}
	<-w.done
	return w.currentErr()
}

func (w *asyncWriter) run() {
	defer close(w.done)
	var pending []byte
	for {
		var chunk []byte
		if pending != nil {
			chunk = pending
			pending = nil
		} else {
			next, ok := <-w.chunks
			if !ok {
				return
			}
			chunk = next
		}
		if w.coalesce {
			var overflow []byte
			chunk, overflow = w.coalescedChunk(chunk)
			pending = overflow
		}
		if err := writeAll(w.dst, chunk); err != nil {
			w.setErr(err)
			return
		}
	}
}

func (w *asyncWriter) coalescedChunk(first []byte) ([]byte, []byte) {
	if w == nil || w.chunkBytes <= 0 || len(first) >= w.chunkBytes {
		return first, nil
	}
	out := make([]byte, 0, w.chunkBytes)
	out = append(out, first...)
	for len(out) < w.chunkBytes {
		select {
		case next, ok := <-w.chunks:
			if !ok {
				return out, nil
			}
			if len(out)+len(next) > w.chunkBytes && len(out) > 0 {
				return out, next
			}
			out = append(out, next...)
		default:
			return out, nil
		}
	}
	return out, nil
}

func (w *asyncWriter) setErr(err error) {
	if err == nil {
		return
	}
	w.mu.Lock()
	if w.err == nil {
		w.err = err
	}
	w.mu.Unlock()
}

func (w *asyncWriter) currentErr() error {
	if w == nil {
		return io.ErrClosedPipe
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func writeAll(dst io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := dst.Write(p)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
