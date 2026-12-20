//go:build duckdb
// +build duckdb

package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestCSVAutoSortConfigFromEnv(t *testing.T) {
	t.Setenv("PIV_AUTO_SORT_COLUMNS", " Arrest, Beat, Arrest ,, ")
	t.Setenv("PIV_AUTO_SORT_PREFIX_BYTES", "12")

	cfg := csvAutoSortConfigFromEnv()

	if !reflect.DeepEqual(cfg.columns, []string{"Arrest", "Beat"}) {
		t.Fatalf("unexpected columns: %#v", cfg.columns)
	}
	if cfg.prefixBytes != 12 {
		t.Fatalf("unexpected prefix bytes: %d", cfg.prefixBytes)
	}
}

func TestBuildCSVAutoSortClauseDisabled(t *testing.T) {
	if got := buildCSVAutoSortClause(csvAutoSortConfig{}); got != "" {
		t.Fatalf("expected empty clause, got %q", got)
	}
}

func TestBuildCSVCreateTableSQLIncludesSortClauseAndFallbackArgs(t *testing.T) {
	cfg := csvAutoSortConfig{columns: []string{"Arrest", "Beat"}, prefixBytes: 8}

	got := buildCSVCreateTableSQL(`"chicago_crimes"`, `C:/tmp/chicago crimes.csv`, cfg, ", nullstr='NULL', sample_size=-1")

	if !strings.Contains(got, "read_csv_auto('C:/tmp/chicago crimes.csv', nullstr='NULL', sample_size=-1)") {
		t.Fatalf("expected CSV args in SQL, got %q", got)
	}
	wantOrder := `ORDER BY substr(CAST("Arrest" AS VARCHAR), 1, 8) NULLS LAST, substr(CAST("Beat" AS VARCHAR), 1, 8) NULLS LAST`
	if !strings.Contains(got, wantOrder) {
		t.Fatalf("expected ORDER BY clause %q in %q", wantOrder, got)
	}
}

func TestParquetCachePathVariesWithSortConfig(t *testing.T) {
	filePath := `C:\data\chicago crimes.csv`
	unsorted := parquetCachePath(filePath, csvAutoSortConfig{}, "g1")
	sortedA := parquetCachePath(filePath, csvAutoSortConfig{columns: []string{"Arrest", "Beat"}, prefixBytes: 8}, "g1")
	sortedB := parquetCachePath(filePath, csvAutoSortConfig{columns: []string{"Beat", "Arrest"}, prefixBytes: 8}, "g1")

	if unsorted != `C:\data\chicago crimes.piv.g1.parquet` {
		t.Fatalf("unexpected unsorted cache path: %q", unsorted)
	}
	if other := parquetCachePath(filePath, csvAutoSortConfig{}, "g2"); other == unsorted {
		t.Fatalf("a new source generation must get a new cache path")
	}
	if sortedA == unsorted {
		t.Fatalf("expected sorted cache path to differ from unsorted path")
	}
	if sortedA == sortedB {
		t.Fatalf("expected sort signature to affect cache path")
	}
}
