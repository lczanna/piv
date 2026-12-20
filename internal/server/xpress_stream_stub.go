//go:build !windows

package server

import (
	"fmt"
	"io"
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

type xpressStreamWriter struct{}

func newXpressStreamWriter(_ io.Writer) (*xpressStreamWriter, error) {
	return nil, fmt.Errorf("xpress compression is unavailable on this platform")
}

func (w *xpressStreamWriter) Write(p []byte) (int, error) {
	return 0, fmt.Errorf("xpress compression is unavailable on this platform")
}

func (w *xpressStreamWriter) Close() error {
	return fmt.Errorf("xpress compression is unavailable on this platform")
}

func (w *xpressStreamWriter) Stats() xpressStreamStats {
	return xpressStreamStats{}
}
