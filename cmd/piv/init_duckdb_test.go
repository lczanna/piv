//go:build duckdb
// +build duckdb

package main

import (
	"os"
	"path/filepath"
	"testing"

	"piv/internal/model"
)

func TestRunInitImplWritesExpectedModelShape(t *testing.T) {
	sampleCSV := findSampleCSV(t)
	outPath := filepath.Join(t.TempDir(), "cubes.yaml")

	err := runInitImpl(initOptions{
		FilePath: sampleCSV,
		Output:   outPath,
		Catalog:  "auto",
	})
	if err != nil {
		t.Fatalf("runInitImpl failed: %v", err)
	}

	cfg, err := model.LoadCubeConfig(outPath)
	if err != nil {
		t.Fatalf("LoadCubeConfig failed: %v", err)
	}

	if cfg.Catalog != "auto" {
		t.Fatalf("unexpected catalog: %q", cfg.Catalog)
	}
	if len(cfg.Cubes) != 1 {
		t.Fatalf("expected single cube, got %d", len(cfg.Cubes))
	}

	cube := cfg.Cubes[0]
	if cube.Name == "" {
		t.Fatalf("expected non-empty cube name")
	}
	if len(cube.Measures) == 0 {
		t.Fatalf("expected inferred measures")
	}
	if cube.Measures[0].Name != "Row Count" {
		t.Fatalf("expected first measure Row Count, got %q", cube.Measures[0].Name)
	}
	if len(cube.Dimensions) == 0 || len(cube.Dimensions[0].Hierarchy) == 0 {
		t.Fatalf("expected inferred dimensions with hierarchy")
	}
	if cube.Source.DuckDB == nil {
		t.Fatalf("expected duckdb source config")
	}
	tableRaw, ok := cube.Source.DuckDB["table"]
	if !ok {
		t.Fatalf("expected source.duckdb.table")
	}
	tableName, _ := tableRaw.(string)
	if tableName == "" {
		t.Fatalf("expected non-empty source table")
	}
}

func findSampleCSV(t *testing.T) string {
	t.Helper()
	candidates := []string{
		filepath.Join("..", "..", "testdata", "sample_sales.csv"),
		filepath.Join("testdata", "sample_sales.csv"),
		filepath.Join(".", "testdata", "sample_sales.csv"),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			path, absErr := filepath.Abs(candidate)
			if absErr == nil {
				return path
			}
			return candidate
		}
	}
	t.Fatalf("sample_sales.csv not found in expected locations")
	return ""
}
