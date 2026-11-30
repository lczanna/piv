package filecube

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeCacheFile(t *testing.T, dir string, name string, size int, age time.Duration) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	stamp := time.Now().Add(-age)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatalf("chtimes %s: %v", name, err)
	}
}

func TestPruneCacheDirEvictsLeastRecentlyUsedGroups(t *testing.T) {
	dir := t.TempDir()
	writeCacheFile(t, dir, "old.parquet", 400, 3*time.Hour)
	writeCacheFile(t, dir, "old.metadata.json", 100, 3*time.Hour)
	writeCacheFile(t, dir, "mid.parquet", 400, 2*time.Hour)
	writeCacheFile(t, dir, "new.parquet", 400, time.Minute)
	writeCacheFile(t, dir, "kept.parquet", 400, 5*time.Hour)
	writeCacheFile(t, dir, "busy.parquet.tmp", 400, time.Hour)

	freed := pruneCacheDir(dir, 1300, map[string]bool{"kept": true})
	// 2100 bytes total against a 1300 budget: the two oldest unprotected
	// groups go (old 500, mid 400); kept and the in-flight tmp never do.
	if freed != 900 {
		t.Fatalf("expected the two oldest unprotected groups (900 bytes) freed, got %d", freed)
	}
	for _, gone := range []string{"old.parquet", "old.metadata.json", "mid.parquet"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected %s evicted", gone)
		}
	}
	for _, stays := range []string{"new.parquet", "kept.parquet", "busy.parquet.tmp"} {
		if _, err := os.Stat(filepath.Join(dir, stays)); err != nil {
			t.Fatalf("expected %s kept: %v", stays, err)
		}
	}
}

func TestPruneCacheDirUnderBudgetIsNoop(t *testing.T) {
	dir := t.TempDir()
	writeCacheFile(t, dir, "a.parquet", 100, time.Hour)
	if freed := pruneCacheDir(dir, 1<<20, nil); freed != 0 {
		t.Fatalf("expected no eviction under budget, freed %d", freed)
	}
}

func TestDefaultCacheDirPrefersLocalAppData(t *testing.T) {
	t.Setenv("PIV_CACHE_DIR", "")
	t.Setenv("LOCALAPPDATA", filepath.Join("C:", "Users", "x", "AppData", "Local"))
	want := filepath.Join("C:", "Users", "x", "AppData", "Local", "Piv", "cache")
	if got := DefaultCacheDir(); got != want {
		t.Fatalf("DefaultCacheDir = %q, want %q", got, want)
	}
	t.Setenv("PIV_CACHE_DIR", "D:/piv-cache")
	if got := DefaultCacheDir(); got != "D:/piv-cache" {
		t.Fatalf("PIV_CACHE_DIR override ignored: %q", got)
	}
}
