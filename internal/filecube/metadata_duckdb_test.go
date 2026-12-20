//go:build duckdb
// +build duckdb

package filecube

import (
	"testing"

	"piv/internal/sql"
)

func TestMetadataTopValuesWindowedScanAgainstDuckDB(t *testing.T) {
	backend, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatalf("NewBackend error: %v", err)
	}
	if closer, ok := backend.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	if _, err := backend.Execute("CREATE TABLE sales (city VARCHAR, qty INTEGER)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := backend.Execute(
		"INSERT INTO sales VALUES ('Reno', 1), ('Reno', 2), ('Austin', 3), ('Austin', 4), ('Boise', 5), (NULL, 6)",
	); err != nil {
		t.Fatalf("insert rows: %v", err)
	}

	top, exact, err := metadataTopValues(backend, "sales", "city", 2, true, []string{"qty"})
	if err != nil {
		t.Fatalf("windowed metadataTopValues error: %v", err)
	}
	if exact == nil || *exact != 3 {
		t.Fatalf("expected exact non-null cardinality 3, got %#v", exact)
	}
	if len(top) != 2 || top[0].Count != 2 || top[1].Count != 2 {
		t.Fatalf("unexpected top values: %#v", top)
	}
	sums := map[string]float64{"Austin": 7, "Reno": 3}
	for _, item := range top {
		if got := item.Sums["qty"]; got != sums[item.Value] {
			t.Fatalf("expected qty sum %v for %s, got %v", sums[item.Value], item.Value, got)
		}
	}

	cardinality, rollupTop := metadataRollupLevel(backend, "sales", []string{"city"})
	if cardinality != 4 {
		t.Fatalf("expected rollup cardinality 4 (includes NULL group), got %d", cardinality)
	}
	if len(rollupTop) == 0 {
		t.Fatalf("expected rollup top values, got none")
	}
}

func TestMetadataTopValuesBySumAgainstDuckDB(t *testing.T) {
	backend, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatalf("NewBackend error: %v", err)
	}
	if _, err := backend.Execute(`CREATE TABLE sales AS SELECT * FROM (VALUES
		('Austin', 1, 10.0), ('Austin', 1, 5.0), ('Reno', 2, 100.0), ('Ely', 3, NULL), ('Bend', 4, 40.0)
	) t(city, order_id, revenue)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	counts, exact, ranked, err := metadataRankings(backend, "sales", "city", 2, 3, []string{"revenue"})
	if err != nil {
		t.Fatalf("metadataRankings error: %v", err)
	}
	if len(counts) != 2 || counts[0].Value != "Austin" || counts[0].Count != 2 || exact == nil || *exact != 4 {
		t.Fatalf("count rank or cardinality mismatch: %v %v", counts, exact)
	}
	got := ranked["revenue"]
	want := []string{"Reno", "Bend", "Austin"}
	if len(got) != len(want) {
		t.Fatalf("expected %d ranked members, got %#v", len(want), got)
	}
	for idx, name := range want {
		if got[idx].Value != name {
			t.Fatalf("rank %d: want %s got %#v", idx, name, got)
		}
	}
	if got[2].Count != 2 || got[2].Sums["revenue"] != 15 {
		t.Fatalf("Austin entry should carry count 2 and sum 15, got %#v", got[2])
	}
}

func TestMetadataSumColumnsSkipsKeyLikeColumns(t *testing.T) {
	cols := []metadataColumnInfo{
		{Name: "order_id", DataType: "BIGINT"},
		{Name: "Year", DataType: "INTEGER"},
		{Name: "revenue", DataType: "DOUBLE"},
		{Name: "city", DataType: "VARCHAR"},
	}
	got := metadataSumColumns(cols, "city")
	if len(got) != 1 || got[0] != "revenue" {
		t.Fatalf("expected only revenue, got %v", got)
	}
}
