package model

import "testing"

func TestCubeFindMeasureSupportsUnderscoreAlias(t *testing.T) {
	cube := &CubeConfig{
		Name: "Sales",
		Source: SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "sales"},
		},
		Measures: []MeasureConfig{
			{Name: "Row Count", Column: "*", Aggregation: "count"},
		},
	}

	if got := cube.FindMeasure("Row Count"); got == nil || got.Name != "Row Count" {
		t.Fatalf("expected exact measure lookup, got %#v", got)
	}
	if got := cube.FindMeasure("Row_Count"); got == nil || got.Name != "Row Count" {
		t.Fatalf("expected underscore alias lookup, got %#v", got)
	}
}

func TestCubeFindLevel(t *testing.T) {
	cube := &CubeConfig{
		Name: "Sales",
		Source: SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "sales"},
		},
		Dimensions: []DimensionConfig{
			{
				Name: "Geography",
				Hierarchy: []LevelConfig{
					{Name: "Country", Column: "country"},
				},
			},
		},
	}

	dim, level := cube.FindLevel("Geography", "Country")
	if dim == nil || level == nil {
		t.Fatal("expected dimension and level match")
	}
	if dim.Name != "Geography" || level.Column != "country" {
		t.Fatalf("unexpected find level result: dim=%#v level=%#v", dim, level)
	}
}

func TestCatalogFindCube(t *testing.T) {
	cfg := &CatalogConfig{
		Catalog: "auto",
		Cubes: []CubeConfig{
			{Name: "Model"},
			{Name: "Sales"},
		},
	}

	if got := cfg.FindCube("Sales"); got == nil || got.Name != "Sales" {
		t.Fatalf("expected Sales cube, got %#v", got)
	}
	if got := cfg.FindCube("Unknown"); got != nil {
		t.Fatalf("expected nil for unknown cube, got %#v", got)
	}
}
