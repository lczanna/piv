//go:build windows

package server

import (
	"fmt"
	"io"
	"runtime"
	"sync"
	"time"
)

type parallelXpressTask struct {
	seq   int
	chunk []byte
}

type parallelXpressResult struct {
	seq     int
	wrapped []byte
	stats   xpressStreamStats
	err     error
}

type parallelXpressBlockWriter struct {
	dst              io.Writer
	compressBlock    xpressBlockCompressor
	allowRawFallback bool
	workers          int

	tasks       chan parallelXpressTask
	results     chan parallelXpressResult
	writerDone  chan struct{}
	workersDone chan struct{}

	closeOnce sync.Once
	mu        sync.Mutex
	nextSeq   int
	closed    bool
	err       error
	stats     xpressStreamStats
}

func xpressParallelWorkerCount() int {
	if explicit := envInt("PIV_XMLA_XPRESS_PARALLEL_WORKERS", 0); explicit > 0 {
		return explicit
	}
	procs := runtime.GOMAXPROCS(0)
	if procs < 4 {
		return 1
	}
	workers := procs / 4
	if workers < 2 {
		workers = 2
	}
	if workers > 4 {
		workers = 4
	}
	return workers
}

func newParallelXpressBlockWriter(
	dst io.Writer,
	workers int,
	queueDepth int,
	compressBlock xpressBlockCompressor,
	allowRawFallback bool,
) (*parallelXpressBlockWriter, error) {
	if dst == nil {
		return nil, fmt.Errorf("parallel xpress writer requires a destination")
	}
	if compressBlock == nil {
		return nil, fmt.Errorf("parallel xpress writer requires a compressor")
	}
	if workers < 2 {
		workers = 2
	}
	if queueDepth < 1 {
		queueDepth = workers * 2
	}
	w := &parallelXpressBlockWriter{
		dst:              dst,
		compressBlock:    compressBlock,
		allowRawFallback: allowRawFallback,
		workers:          workers,
		tasks:            make(chan parallelXpressTask, queueDepth),
		results:          make(chan parallelXpressResult, queueDepth),
		writerDone:       make(chan struct{}),
		workersDone:      make(chan struct{}),
		stats: xpressStreamStats{
			ParallelWorkers: workers,
		},
	}

	var workerWG sync.WaitGroup
	workerWG.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer workerWG.Done()
			w.runWorker()
		}()
	}
	go func() {
		workerWG.Wait()
		close(w.workersDone)
		close(w.results)
	}()
	go w.runWriter()
	return w, nil
}

func (w *parallelXpressBlockWriter) WriteChunk(chunk []byte) error {
	return w.WriteOwnedChunk(append([]byte(nil), chunk...))
}

func (w *parallelXpressBlockWriter) WriteOwnedChunk(chunk []byte) error {
	if w == nil {
		return io.ErrClosedPipe
	}
	if err := w.currentErr(); err != nil {
		return err
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return io.ErrClosedPipe
	}
	seq := w.nextSeq
	w.nextSeq++
	w.mu.Unlock()

	select {
	case w.tasks <- parallelXpressTask{seq: seq, chunk: chunk}:
		return w.currentErr()
	case <-w.writerDone:
		if err := w.currentErr(); err != nil {
			return err
		}
		return io.ErrClosedPipe
	}
}

func (w *parallelXpressBlockWriter) Close() error {
	if w == nil {
		return nil
	}
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()
		close(w.tasks)
	})
	<-w.writerDone
	return w.currentErr()
}

func (w *parallelXpressBlockWriter) Stats() xpressStreamStats {
	if w == nil {
		return xpressStreamStats{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	stats := w.stats
	if stats.ParallelWorkers > 1 && stats.ParallelChunks > 0 {
		stats.CompressElapsed /= time.Duration(stats.ParallelWorkers)
	}
	return stats
}

func (w *parallelXpressBlockWriter) runWorker() {
	for task := range w.tasks {
		started := time.Now()
		block, err := w.compressBlock(task.chunk)
		elapsed := time.Since(started)
		result := parallelXpressResult{
			seq: task.seq,
			stats: xpressStreamStats{
				CompressElapsed: elapsed,
				Chunks:          1,
				InputBytes:      len(task.chunk),
				ParallelChunks:  1,
			},
			err: err,
		}
		if err == nil {
			result.wrapped = wrapSSASXpressBlock(task.chunk, block, w.allowRawFallback)
			result.stats.OutputBytes = len(result.wrapped)
		}
		w.results <- result
	}
}

func (w *parallelXpressBlockWriter) runWriter() {
	defer close(w.writerDone)
	pending := map[int]parallelXpressResult{}
	next := 0
	for result := range w.results {
		if result.err != nil {
			w.setErr(result.err)
			continue
		}
		pending[result.seq] = result
		for {
			ready, ok := pending[next]
			if !ok {
				break
			}
			if w.currentErr() == nil {
				if err := writeAll(w.dst, ready.wrapped); err != nil {
					w.setErr(err)
				}
			}
			w.addStats(ready.stats)
			delete(pending, next)
			next++
		}
	}
}

func (w *parallelXpressBlockWriter) addStats(stats xpressStreamStats) {
	w.mu.Lock()
	w.stats.CompressElapsed += stats.CompressElapsed
	w.stats.Chunks += stats.Chunks
	w.stats.InputBytes += stats.InputBytes
	w.stats.OutputBytes += stats.OutputBytes
	w.stats.ParallelChunks += stats.ParallelChunks
	w.mu.Unlock()
}

func (w *parallelXpressBlockWriter) setErr(err error) {
	if err == nil {
		return
	}
	w.mu.Lock()
	if w.err == nil {
		w.err = err
	}
	w.mu.Unlock()
}

func (w *parallelXpressBlockWriter) currentErr() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}
