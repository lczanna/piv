//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"testing"

	"piv/internal/model"
	"piv/internal/xmla"
	"piv/internal/xmla/soap"
)

func mustNewMixedCapacityDispatcher(t *testing.T) *xmla.Dispatcher {
	t.Helper()
	backend := mustNewBackend(t)
	mustExecSQL(t, backend, `CREATE TABLE mixed_capacity("Capacity" VARCHAR)`)
	mustExecSQL(t, backend, "INSERT INTO mixed_capacity VALUES ('1'), ('10'), ('2'), ('A'), ('2'), ('10'), ('1')")

	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Mixed Capacity",
				Source: model.SourceConfig{
					DuckDB: map[string]any{"path": ":memory:", "table": "mixed_capacity"},
				},
				Measures: []model.MeasureConfig{
					{Name: "Row Count", Column: "*", Aggregation: "count", FormatString: "#,##0", Visible: true},
				},
				Dimensions: []model.DimensionConfig{
					{
						Name:      "Mixed Capacity",
						Type:      "regular",
						Hierarchy: []model.LevelConfig{{Name: "Capacity", Column: "Capacity", Visible: true}},
					},
				},
			},
		},
	}
	return xmla.NewDispatcher(cfg, backend)
}

func axisLeafCaptions(resp *xmlNode, axisName string) []string {
	axisNode := axis(resp, axisName)
	if axisNode == nil {
		return nil
	}
	out := []string{}
	for _, tuple := range axisNode.descendants(soap.MDDataSetNS, "Tuple") {
		member := tuple.child(soap.MDDataSetNS, "Member")
		if member == nil {
			continue
		}
		if member.childText(soap.MDDataSetNS, "LNum") == "0" {
			continue
		}
		caption := member.childText(soap.MDDataSetNS, "Caption")
		if caption == "" {
			continue
		}
		out = append(out, caption)
	}
	return out
}

func TestOrderingStability_DuplicateValuesKeepsMemberOrderStable(t *testing.T) {
	d := mustNewMixedCapacityDispatcher(t)
	singleValueMDX := "" +
		"SELECT NON EMPTY Hierarchize(" +
		"{DrilldownLevel({[Mixed Capacity].[Capacity].[All]},,,INCLUDE_CALC_MEMBERS)}" +
		") DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME " +
		"ON COLUMNS FROM [Mixed Capacity] CELL PROPERTIES VALUE"
	duplicateValuesMDX := "" +
		"SELECT {[Measures].[Row Count],[Measures].[Row Count]} " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY Hierarchize(" +
		"{DrilldownLevel({[Mixed Capacity].[Capacity].[All]},,,INCLUDE_CALC_MEMBERS)}" +
		") DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Mixed Capacity] CELL PROPERTIES VALUE"

	singleResp := mustDispatchExecute(t, d, singleValueMDX, "Native")
	duplicateResp := mustDispatchExecute(t, d, duplicateValuesMDX, "Native")

	singleOrder := axisLeafCaptions(singleResp, "Axis0")
	duplicateOrder := axisLeafCaptions(duplicateResp, "Axis1")

	if len(singleOrder) != 4 || singleOrder[0] != "1" || singleOrder[1] != "2" || singleOrder[2] != "10" || singleOrder[3] != "A" {
		t.Fatalf("unexpected single axis leaf order: %#v", singleOrder)
	}
	if len(duplicateOrder) != len(singleOrder) {
		t.Fatalf("unexpected duplicate order length: got=%d want=%d", len(duplicateOrder), len(singleOrder))
	}
	for i := range singleOrder {
		if duplicateOrder[i] != singleOrder[i] {
			t.Fatalf("order mismatch at %d: got=%q want=%q", i, duplicateOrder[i], singleOrder[i])
		}
	}
}
