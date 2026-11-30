package filecube

import (
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"piv/internal/envutil"
)

// defaultCacheMaxBytes bounds the on-disk cache (Parquet copies of CSVs plus
// their metadata). Least-recently-used sources are evicted past this size.
const defaultCacheMaxBytes int64 = 10 << 30

// DefaultCacheDir is where Piv keeps Parquet copies of CSV sources and their
// metadata. It lives under %LOCALAPPDATA%\Piv\cache rather than %TEMP%
// because Storage Sense and Disk Cleanup routinely empty %TEMP%, which
// silently brings back the slow first open. PIV_CACHE_DIR overrides it.
func DefaultCacheDir() string {
	if dir := strings.TrimSpace(os.Getenv("PIV_CACHE_DIR")); dir != "" {
		return dir
	}
	if base := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); base != "" {
		return filepath.Join(base, "Piv", "cache")
	}
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		return filepath.Join(base, "Piv", "cache")
	}
	return filepath.Join(os.TempDir(), "piv", "cache")
}

// CacheMaxBytes returns the configured cache budget (PIV_CACHE_MAX_GB, whole
// GiB; 0 disables eviction).
func CacheMaxBytes() int64 {
	gb := envutil.Int("PIV_CACHE_MAX_GB", int(defaultCacheMaxBytes>>30))
	if gb <= 0 {
		return 0
	}
	return int64(gb) << 30
}

// pruneCache trims the dispatcher's cache directory to the configured
// budget, keeping every source that is currently loaded.
func (d *Dispatcher) pruneCache() {
	keep := map[string]bool{}
	d.mu.Lock()
	for _, loaded := range d.entries {
		keep[sourceHash(loaded.path)] = true
	}
	d.mu.Unlock()
	pruneCacheDir(d.cacheDir, CacheMaxBytes(), keep)
}

type cacheGroup struct {
	key      string
	files    []string
	size     int64
	lastUsed time.Time
}

// pruneCacheDir deletes whole per-source cache groups (every file sharing a
// source hash prefix: .parquet, .metadata.json, .levelcounts.json, ...),
// least recently used first, until the directory fits in maxBytes. Groups
// named in keep (sources currently loaded) are never removed. It returns the
// number of bytes freed.
func pruneCacheDir(dir string, maxBytes int64, keep map[string]bool) int64 {
	if maxBytes <= 0 || strings.TrimSpace(dir) == "" {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	groups := map[string]*cacheGroup{}
	inFlight := map[string]bool{}
	var total int64
	for _, item := range entries {
		if item.IsDir() {
			continue
		}
		info, err := item.Info()
		if err != nil {
			continue
		}
		name := item.Name()
		key := name
		if idx := strings.IndexByte(name, '.'); idx > 0 {
			key = name[:idx]
		}
		if strings.HasSuffix(name, ".tmp") {
			// A temp file is a conversion in flight; leave its source alone
			// unless it is clearly abandoned by a crashed process.
			if time.Since(info.ModTime()) > 24*time.Hour {
				_ = os.Remove(filepath.Join(dir, name))
				continue
			}
			inFlight[key] = true
		}
		group := groups[key]
		if group == nil {
			group = &cacheGroup{key: key}
			groups[key] = group
		}
		group.files = append(group.files, filepath.Join(dir, name))
		group.size += info.Size()
		total += info.Size()
		if info.ModTime().After(group.lastUsed) {
			group.lastUsed = info.ModTime()
		}
	}
	if total <= maxBytes {
		return 0
	}
	ordered := make([]*cacheGroup, 0, len(groups))
	for _, group := range groups {
		if !keep[group.key] && !inFlight[group.key] {
			ordered = append(ordered, group)
		}
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].lastUsed.Before(ordered[j].lastUsed) })
	var freed int64
	for _, group := range ordered {
		if total <= maxBytes {
			break
		}
		for _, file := range group.files {
			_ = os.Remove(file)
		}
		total -= group.size
		freed += group.size
	}
	if freed > 0 {
		log.Printf("Piv cache pruned %d MB from %s", freed>>20, dir)
	}
	return freed
}

// touchCacheFile marks a cache entry as recently used for LRU eviction. The
// Parquet freshness check only requires its mtime to be newer than the
// source's, which bumping to now preserves.
func touchCacheFile(path string) {
	now := time.Now()
	_ = os.Chtimes(path, now, now)
}
