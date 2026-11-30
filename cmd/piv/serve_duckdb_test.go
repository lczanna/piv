//go:build duckdb
// +build duckdb

package main

import (
	"testing"

	"piv/internal/model"
)

func TestAttachServeMetadataPath(t *testing.T) {
	cfg := &model.CatalogConfig{
		Cubes: []model.CubeConfig{
			{Name: "Sample"},
		},
	}
	attachServeMetadataPath(cfg, `C:\Temp\piv\sample.metadata.json`)
	if cfg.Cubes[0].Source.DuckDB == nil {
		t.Fatalf("expected duckdb source metadata map")
	}
	if got := cfg.Cubes[0].Source.DuckDB["metadata_path"]; got != `C:\Temp\piv\sample.metadata.json` {
		t.Fatalf("metadata_path got %#v", got)
	}
}
