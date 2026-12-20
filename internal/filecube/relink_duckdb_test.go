//go:build duckdb

package filecube

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMissingSourceReconnectionPreservesSavedCubeAndDimension(t *testing.T) {
	original, cache := replacementSetup(t, false)
	replacement := filepath.Join(filepath.Dir(original), "moved.csv")
	var chosen string
	var missing string
	d := NewDispatcher(Options{CacheDir: cache, ResolveMissing: func(string) string { return chosen }, Events: Events{SourceMissing: func(e Event) { missing = e.Path }}})
	if _, err := d.dispatcherForPath(context.Background(), original); err == nil || missing != original {
		t.Fatalf("missing path event lost: %q", missing)
	}
	fixtureB.write(t, replacement)
	chosen = replacement
	assertPivot(t, "redirected", cappedQuery(t, d, original, "Row Count"), fixtureB.expected(), "Row Count")
	if f := d.LoadedFiles(); len(f) != 1 || f[0].Path != replacement {
		t.Fatalf("tray should show actual source %v", f)
	}
	fixtureA.write(t, original)
	assertPivot(t, "restored", cappedQuery(t, d, original, "Row Count"), fixtureA.expected(), "Row Count")
}
