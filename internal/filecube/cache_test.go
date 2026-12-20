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
	writeCacheFile(t, dir, sourceHash("old")+".parquet", 400, 3*time.Hour)
	writeCacheFile(t, dir, sourceHash("old")+".metadata.json", 100, 3*time.Hour)
	writeCacheFile(t, dir, sourceHash("mid")+".parquet", 400, 2*time.Hour)
	writeCacheFile(t, dir, sourceHash("new")+".parquet", 400, time.Minute)
	writeCacheFile(t, dir, sourceHash("kept")+".parquet", 400, 5*time.Hour)
	writeCacheFile(t, dir, sourceHash("busy")+".parquet.tmp", 400, time.Hour)

	freed := pruneCacheDir(dir, 1300, map[string]bool{sourceHash("kept"): true})
	// 2100 bytes total against a 1300 budget: the two oldest unprotected
	// groups go (old 500, mid 400); kept and the in-flight tmp never do.
	if freed != 900 {
		t.Fatalf("expected the two oldest unprotected groups (900 bytes) freed, got %d", freed)
	}
	for _, gone := range []string{sourceHash("old") + ".parquet", sourceHash("old") + ".metadata.json", sourceHash("mid") + ".parquet"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected %s evicted", gone)
		}
	}
	for _, stays := range []string{sourceHash("new") + ".parquet", sourceHash("kept") + ".parquet", sourceHash("busy") + ".parquet.tmp"} {
		if _, err := os.Stat(filepath.Join(dir, stays)); err != nil {
			t.Fatalf("expected %s kept: %v", stays, err)
		}
	}
}

func TestPruneCachePreservesUnrelatedFiles(t *testing.T) {
	dir := t.TempDir()
	key := sourceHash("sales")
	keep := []string{"budget.xlsx", "log.tmp", "source.parquet", "sales.csv", key + ".xlsx", key + ".backup.parquet"}
	for _, name := range keep {
		writeCacheFile(t, dir, name, 120, 48*time.Hour)
	}
	writeCacheFile(t, dir, key+".1234567890123456.c0.sum1.rank.json", 100, time.Minute)
	if n := pruneCacheDir(dir, 20, nil); n != 100 {
		t.Fatalf("freed %d bytes", n)
	}
	for _, name := range keep {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("removed unrelated file %s", name)
		}
	}
}

func TestRemoveOldRankingsUsesLiteralDirectory(t *testing.T) {
	root := t.TempDir()
	dir, neighbor := filepath.Join(root, "data[1]"), filepath.Join(root, "data1")
	key := sourceHash("sales")
	name := key + ".1234567890123456.c1.count.rank.json"
	for _, folder := range []string{dir, neighbor} {
		if err := os.Mkdir(folder, 0700); err != nil {
			t.Fatal(err)
		}
		writeCacheFile(t, folder, name, 40, time.Hour)
	}
	removeObsoleteRankingFiles(dir, key, "2222222222222222")
	if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
		t.Fatal("obsolete ranking was retained")
	}
	if _, err := os.Stat(filepath.Join(neighbor, name)); err != nil {
		t.Fatal("cleaned a neighboring folder")
	}
}

func TestPruneCacheDirUnderBudgetIsNoop(t *testing.T) {
	dir := t.TempDir()
	writeCacheFile(t, dir, sourceHash("a")+".parquet", 100, time.Hour)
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
