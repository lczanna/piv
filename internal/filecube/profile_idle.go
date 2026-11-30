package filecube

import (
	"errors"
	"sync"
	"time"

	"piv/internal/sql"
)

// The profiler yields between statements. A running DuckDB statement finishes
// normally so foreground requests never wait on a profiler-owned Go lock.
type profileActivity struct {
	mu     sync.Mutex
	active int
	last   time.Time
	done   chan struct{}
}

func newProfileActivity() *profileActivity {
	return &profileActivity{last: time.Now(), done: make(chan struct{})}
}

func (a *profileActivity) begin() func() {
	a.mu.Lock()
	a.active++
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		a.active--
		a.last = time.Now()
		a.mu.Unlock()
	}
}

func (a *profileActivity) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	select {
	case <-a.done:
	default:
		close(a.done)
	}
}

func (a *profileActivity) wait() error {
	for {
		a.mu.Lock()
		delay := time.Until(a.last.Add(time.Second))
		if a.active > 0 {
			delay = 100 * time.Millisecond
		}
		a.mu.Unlock()
		select {
		case <-a.done:
			return errors.New("file closed during metadata profiling")
		default:
		}
		if delay <= 0 {
			return nil
		}
		select {
		case <-a.done:
			return errors.New("file closed during metadata profiling")
		case <-time.After(delay):
		}
	}
}

type idleProfileBackend struct {
	sql.Backend
	activity *profileActivity
}

func (b *idleProfileBackend) Execute(query string) ([]sql.Row, error) {
	if err := b.activity.wait(); err != nil {
		return nil, err
	}
	return b.Backend.Execute(query)
}

func (b *metadataBackend) Execute(query string) ([]sql.Row, error) {
	if b.activity != nil {
		defer b.activity.begin()()
	}
	return b.Backend.Execute(query)
}

func (b *metadataBackend) ExecuteArrow(query string) (*sql.ColumnarResult, error) {
	if b.activity != nil {
		defer b.activity.begin()()
	}
	return b.Backend.ExecuteArrow(query)
}

func (b *metadataBackend) ExecuteArrowColumns(query string, columns []string) (*sql.ColumnarResult, error) {
	if b.activity != nil {
		defer b.activity.begin()()
	}
	return b.Backend.ExecuteArrowColumns(query, columns)
}
