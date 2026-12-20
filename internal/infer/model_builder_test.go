package infer

import (
	"testing"

	"piv/internal/model"
	"piv/internal/sql"
)

type fakeBackend struct {
	rows []sql.Row
	err  error
}

func (b *fakeBackend) Execute(_ string) ([]sql.Row, error)                { return b.rows, b.err }
func (b *fakeBackend) ExecuteArrow(_ string) (*sql.ColumnarResult, error) { return nil, nil }
func (b *fakeBackend) ExecuteArrowColumns(_ string, _ []string) (*sql.ColumnarResult, error) {
	return &sql.ColumnarResult{}, nil
}
func (b *fakeBackend) GetDistinctValues(_ string, _ string, _ *int) ([]string, error) {
	return nil, nil
}
func (b *fakeBackend) GetApproxCountDistinct(_ string, _ string) (int, error) {
	return 0, nil
}
func (b *fakeBackend) GetTopDistinctValues(_ string, _ string, _ int) ([]string, error) {
	return nil, nil
}
func (b *fakeBackend) SearchDistinctValues(_ string, _ string, _ string, _ int, _ string) ([]string, error) {
	return nil, nil
}

func TestBuildFlatCreatesDimensionAndRowCountMeasure(t *testing.T) {
	backend := &fakeBackend{
		rows: []sql.Row{
			{"column_name": "region", "data_type": "VARCHAR"},
			{"column_name": "sales", "data_type": "DOUBLE"},
			{"column_name": "qty", "data_type": "INTEGER"},
		},
	}
	builder := NewModelBuilder(backend, "duckdb", ":memory:")

	cfg, err := builder.BuildFlat("sales_table", "auto")
	if err != nil {
		t.Fatalf("BuildFlat returned error: %v", err)
	}
	if cfg == nil {
		t.Fatalf("expected config")
	}
	if len(cfg.Cubes) != 1 {
		t.Fatalf("expected one cube, got %d", len(cfg.Cubes))
	}
	cube := cfg.Cubes[0]
	if cube.Name != "Sales Table" {
		t.Fatalf("unexpected cube name: %s", cube.Name)
	}
	if len(cube.Dimensions) != 1 || len(cube.Dimensions[0].Hierarchy) != 3 {
		t.Fatalf("expected one flat dimension with 3 levels")
	}
	if len(cube.Measures) != 1 {
		t.Fatalf("expected a single row count measure, got %d", len(cube.Measures))
	}
	if cube.Measures[0].Name != "Row Count" || cube.Measures[0].Aggregation != "count" {
		t.Fatalf("unexpected measure definition: %#v", cube.Measures[0])
	}
	if cube.Measures[0].FormatString != "#,##0" {
		t.Fatalf("unexpected row count format string: %q", cube.Measures[0].FormatString)
	}
	if cube.Source.DuckDB["table"] != "sales_table" {
		t.Fatalf("unexpected source table: %v", cube.Source.DuckDB["table"])
	}
}

func TestBuildAutoCreatesMeasuresDimensionsAndDetectedHierarchies(t *testing.T) {
	backend := &fakeBackend{
		rows: []sql.Row{
			{"column_name": "country", "data_type": "VARCHAR"},
			{"column_name": "region", "data_type": "VARCHAR"},
			{"column_name": "city", "data_type": "VARCHAR"},
			{"column_name": "product_category", "data_type": "VARCHAR"},
			{"column_name": "product_subcategory", "data_type": "VARCHAR"},
			{"column_name": "product_name", "data_type": "VARCHAR"},
			{"column_name": "order_date", "data_type": "DATE"},
			{"column_name": "order_date Year", "data_type": "INTEGER"},
			{"column_name": "order_date Quarter", "data_type": "INTEGER"},
			{"column_name": "order_date Month", "data_type": "VARCHAR"},
			{"column_name": "sales_amount", "data_type": "DOUBLE"},
			{"column_name": "discount_pct", "data_type": "DOUBLE"},
			{"column_name": "status", "data_type": "VARCHAR"},
		},
	}
	builder := NewModelBuilder(backend, "duckdb", ":memory:")

	cfg, err := builder.Build("sales_table", "piv")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	cube := cfg.Cubes[0]
	// Row Count plus SUM/Average/Min/Max for each of the two numeric columns.
	if got := len(cube.Measures); got != 9 {
		t.Fatalf("expected row count plus four measures per numeric column, got %d: %#v", got, cube.Measures)
	}
	byName := map[string]model.MeasureConfig{}
	for _, measure := range cube.Measures {
		byName[measure.Name] = measure
	}
	if m := byName["sales_amount"]; m.Aggregation != "sum" || m.FormatString != "#,##0.00" || m.DisplayFolder != "" {
		t.Fatalf("unexpected sales measure: %#v", m)
	}
	if m := byName["discount_pct"]; m.Aggregation != "sum" || m.FormatString != "0.00%" {
		t.Fatalf("unexpected pct measure: %#v", m)
	}
	for name, want := range map[string]struct{ agg, folder string }{
		"Average of sales_amount": {"avg", "Average"},
		"Min of sales_amount":     {"min", "Minimum"},
		"Max of discount_pct":     {"max", "Maximum"},
	} {
		m, ok := byName[name]
		if !ok || m.Aggregation != want.agg || m.DisplayFolder != want.folder || !m.Visible {
			t.Fatalf("expected %s measure %q in folder %q, got %#v", want.agg, name, want.folder, m)
		}
	}
	if len(cube.Dimensions) != 1 {
		t.Fatalf("expected a single source dimension, got %#v", cube.Dimensions)
	}
	if cube.Dimensions[0].Name != "Sales Table" || cube.Dimensions[0].Type != "regular" {
		t.Fatalf("unexpected source dimension: %#v", cube.Dimensions[0])
	}
	levels := levelMap(cube.Dimensions[0].Hierarchy)
	for _, want := range []string{
		"country",
		"region",
		"city",
		"product_category",
		"product_subcategory",
		"product_name",
		"Year",
		"Quarter",
		"Month",
		"order_date",
		"sales_amount",
		"discount_pct",
		"status",
	} {
		if _, ok := levels[want]; !ok {
			t.Fatalf("expected level %q in source dimension: %#v", want, cube.Dimensions[0].Hierarchy)
		}
	}
	if levels["sales_amount"].Column != "sales_amount" || levels["discount_pct"].Column != "discount_pct" {
		t.Fatalf("expected numeric measures to also be source levels: %#v", cube.Dimensions[0].Hierarchy)
	}
}

func TestNumericFieldListDistinguishesSumFromSource(t *testing.T) {
	backend := &fakeBackend{rows: []sql.Row{
		{"column_name": "Agent_Salon_Code2", "data_type": "BIGINT"},
		{"column_name": "Amount", "data_type": "DECIMAL(12,2)"},
		{"column_name": "Sum of Amount", "data_type": "VARCHAR"},
	}}
	cfg, err := NewModelBuilder(backend, "duckdb", ":memory:").BuildAuto("sales", "auto")
	if err != nil {
		t.Fatal(err)
	}
	cube := &cfg.Cubes[0]
	levels := levelMap(cube.Dimensions[0].Hierarchy)
	for name, caption := range map[string]string{
		"Agent_Salon_Code2": "Sum of Agent_Salon_Code2",
		"Amount":            "Sum of Amount 2",
	} {
		m := cube.FindMeasure(name)
		if m == nil || m.Name != name || m.DisplayCaption() != caption || m.Column != name || m.Aggregation != "sum" {
			t.Fatalf("changed measure reference or wrong label: %#v", m)
		}
		if l := levels[name]; l.Column != name || !l.Visible {
			t.Fatalf("missing numeric axis field %q", name)
		}
	}
	if cube.FindMeasure("Average of Amount").DisplayCaption() != "Average of Amount" {
		t.Fatal("renamed an existing aggregation")
	}
}

func TestBuildAutoTreatsNumericIdentifiersAsDimensions(t *testing.T) {
	backend := &fakeBackend{
		rows: []sql.Row{
			{"column_name": "ID", "data_type": "BIGINT"},
			{"column_name": "order_id", "data_type": "INTEGER"},
			{"column_name": "invoice_number", "data_type": "INTEGER"},
			{"column_name": "sales_amount", "data_type": "DOUBLE"},
		},
	}
	builder := NewModelBuilder(backend, "duckdb", ":memory:")

	cfg, err := builder.Build("sales_table", "piv")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	cube := cfg.Cubes[0]
	measureByName := map[string]model.MeasureConfig{}
	for _, measure := range cube.Measures {
		measureByName[measure.Name] = measure
	}
	// Identifier columns are keys: no SUM/AVG, a distinct count instead.
	for _, id := range []string{"ID", "order_id", "invoice_number"} {
		if _, ok := measureByName[id]; ok {
			t.Fatalf("identifier %q must not be a SUM measure: %#v", id, cube.Measures)
		}
		m, ok := measureByName["Distinct "+id]
		if !ok || m.Aggregation != "distinctcount" || m.Column != id || m.DisplayFolder != "Distinct Count" {
			t.Fatalf("expected distinct-count measure for %q, got %#v", id, m)
		}
	}
	if m, ok := measureByName["sales_amount"]; !ok || m.Aggregation != "sum" {
		t.Fatalf("expected sales_amount SUM measure in %#v", cube.Measures)
	}
	if len(cube.Dimensions) != 1 {
		t.Fatalf("expected a single source dimension, got %#v", cube.Dimensions)
	}
	levels := levelMap(cube.Dimensions[0].Hierarchy)
	for _, want := range []string{"ID", "order_id", "invoice_number", "sales_amount"} {
		if _, ok := levels[want]; !ok {
			t.Fatalf("expected numeric field %q to be available as a source level in %#v", want, cube.Dimensions[0].Hierarchy)
		}
	}
}

func levelMap(levels []model.LevelConfig) map[string]model.LevelConfig {
	out := map[string]model.LevelConfig{}
	for _, level := range levels {
		out[level.Name] = level
	}
	return out
}
