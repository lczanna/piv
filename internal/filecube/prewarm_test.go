package filecube

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestPrewarmAndRequestShareOneConversion(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	// Copy the fixture so the conversion is genuinely cold.
	data, err := os.ReadFile(filepath.Join(root, "testdata", "sample_sales.csv"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	source := filepath.Join(t.TempDir(), "sales.csv")
	if err := os.WriteFile(source, data, 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	var conversions atomic.Int32
	d := NewDispatcher(Options{
		CacheDir: t.TempDir(),
		Events: Events{CSVOptimizationStarted: func(Event) {
			conversions.Add(1)
		}},
	})
	if err := d.Prewarm(source); err != nil {
		t.Fatalf("Prewarm error: %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = d.dispatcherForPath(context.Background(), source)
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil && strings.Contains(err.Error(), "duckdb") {
			t.Skip("duckdb build tag not enabled")
		}
		if err != nil {
			t.Fatalf("load error: %v", err)
		}
	}
	if got := conversions.Load(); got != 1 {
		t.Fatalf("expected exactly one CSV conversion for concurrent loads, got %d", got)
	}
	if loaded := d.LoadedFiles(); len(loaded) != 1 {
		t.Fatalf("expected one loaded file, got %#v", loaded)
	}
}

func TestPrewarmRejectsUnsupportedOrMissingFiles(t *testing.T) {
	d := NewDispatcher(Options{CacheDir: t.TempDir()})
	if err := d.Prewarm(filepath.Join(t.TempDir(), "missing.csv")); err == nil {
		t.Fatalf("expected error for a missing file")
	}
	other := filepath.Join(t.TempDir(), "notes.txt")
	_ = os.WriteFile(other, []byte("x"), 0o644)
	if err := d.Prewarm(other); err == nil {
		t.Fatalf("expected error for an unsupported extension")
	}
}
