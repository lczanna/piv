//go:build duckdb
// +build duckdb

package sql

import "testing"

func TestDuckDBEnvFlag(t *testing.T) {
	t.Setenv("PIV_DUCKDB_EXPLAIN_ANALYZE", "1")
	if !duckdbEnvFlag("PIV_DUCKDB_EXPLAIN_ANALYZE", false) {
		t.Fatalf("expected explain flag to be true for value 1")
	}

	t.Setenv("PIV_DUCKDB_EXPLAIN_ANALYZE", "off")
	if duckdbEnvFlag("PIV_DUCKDB_EXPLAIN_ANALYZE", true) {
		t.Fatalf("expected explain flag to be false for value off")
	}

	t.Setenv("PIV_DUCKDB_EXPLAIN_ANALYZE", "invalid")
	if !duckdbEnvFlag("PIV_DUCKDB_EXPLAIN_ANALYZE", true) {
		t.Fatalf("expected fallback true for invalid value")
	}
}

func TestDuckDBThreadsFromEnv(t *testing.T) {
	t.Setenv("PIV_DUCKDB_THREADS", "")
	if got := duckDBThreadsFromEnv(false); got != 0 {
		t.Fatalf("expected disabled auto tune to leave threads unset, got %d", got)
	}
	if got := duckDBThreadsFromEnv(true); got < 1 {
		t.Fatalf("expected auto tune to choose at least one thread, got %d", got)
	}

	t.Setenv("PIV_DUCKDB_THREADS", "2")
	if got := duckDBThreadsFromEnv(true); got != 2 {
		t.Fatalf("expected explicit thread count, got %d", got)
	}

	t.Setenv("PIV_DUCKDB_THREADS", "auto")
	if got := duckDBThreadsFromEnv(false); got < 1 {
		t.Fatalf("expected explicit auto thread count, got %d", got)
	}

	t.Setenv("PIV_DUCKDB_THREADS", "invalid")
	if got := duckDBThreadsFromEnv(true); got != 0 {
		t.Fatalf("expected invalid explicit setting to leave threads unset, got %d", got)
	}
}

func TestAutoThreadsScaleDownWithMemoryLimit(t *testing.T) {
	t.Setenv("PIV_DUCKDB_THREADS", "")
	t.Setenv("PIV_DUCKDB_MEMORY_LIMIT", "256MB")
	if got := duckDBThreadsFromEnv(true); got > 4 {
		t.Fatalf("256MB should allow at most 4 automatic threads, got %d", got)
	}
	t.Setenv("PIV_DUCKDB_THREADS", "16")
	if got := duckDBThreadsFromEnv(true); got != 16 {
		t.Fatalf("an explicit thread count must win, got %d", got)
	}
	for raw, want := range map[string]int{"8GB": 8192, "1.5 GiB": 1536, "512mb": 512, "80%": 0, "": 0} {
		if got := duckDBMemoryLimitMB(raw); got != want {
			t.Fatalf("duckDBMemoryLimitMB(%q) = %d, want %d", raw, got, want)
		}
	}
}
