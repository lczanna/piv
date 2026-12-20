package discover

import (
	"testing"

	"piv/internal/model"
)

func TestFieldListCaptionsPreserveNumericAxisAndMeasureNames(t *testing.T) {
	cfg := sampleCatalog()
	cube := &cfg.Cubes[0]
	cube.Measures = []model.MeasureConfig{{
		Name: "Amount", Column: "Amount", Aggregation: "sum", Visible: true, FieldCaption: "Sum of Amount",
	}}
	cube.Dimensions[0].Hierarchy = []model.LevelConfig{{Name: "Amount", Column: "Amount", Visible: true}}
	h := NewHandler(cfg, &discoverBackendStub{})
	fields := h.schemaHierarchies(Request{Restrictions: map[string]string{"HIERARCHY_UNIQUE_NAME": "[Geography].[Amount]"}})
	if len(fields) != 1 || fields[0]["HIERARCHY_CAPTION"] != "Amount" || fields[0]["HIERARCHY_IS_VISIBLE"] != "true" {
		t.Fatalf("numeric source field: %v", fields)
	}
	measures := h.schemaMeasures(Request{Restrictions: map[string]string{"MEASURE_UNIQUE_NAME": "[Measures].[Amount]"}})
	if len(measures) != 1 || measures[0]["MEASURE_NAME"] != "Amount" || measures[0]["MEASURE_UNIQUE_NAME"] != "[Measures].[Amount]" ||
		measures[0]["MEASURE_CAPTION"] != "Sum of Amount" || measures[0]["MEASURE_UNQUALIFIED_CAPTION"] != "Sum of Amount" {
		t.Fatalf("measure: %v", measures)
	}
	members := h.schemaMembers(Request{Restrictions: map[string]string{"HIERARCHY_UNIQUE_NAME": "[Measures]", "MEMBER_UNIQUE_NAME": "[Measures].[Amount]"}})
	if len(members) != 1 || members[0]["MEMBER_UNIQUE_NAME"] != "[Measures].[Amount]" || members[0]["MEMBER_CAPTION"] != "Sum of Amount" {
		t.Fatalf("measure member: %v", members)
	}
}

func TestSchemaMeasuresEmitsDisplayFolder(t *testing.T) {
	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{{
			Name: "Sales",
			Measures: []model.MeasureConfig{
				{Name: "amount", Column: "amount", Aggregation: "sum", Visible: true},
				{Name: "Average of amount", Column: "amount", Aggregation: "avg", Visible: true, DisplayFolder: "Average"},
			},
		}},
	}
	h := NewHandler(cfg, &discoverBackendStub{})
	rows := h.schemaMeasures(Request{RequestType: "MDSCHEMA_MEASURES", Restrictions: map[string]string{}})
	folders := map[string]string{}
	aggregators := map[string]string{}
	for _, row := range rows {
		folders[row["MEASURE_NAME"]] = row["MEASURE_DISPLAY_FOLDER"]
		aggregators[row["MEASURE_NAME"]] = row["MEASURE_AGGREGATOR"]
	}
	if folders["Average of amount"] != "Average" || aggregators["Average of amount"] != "5" {
		t.Fatalf("expected Average folder and AVG aggregator, got folders=%v aggregators=%v", folders, aggregators)
	}
	if folders["amount"] != "" {
		t.Fatalf("SUM measure should stay at the top level, got folder %q", folders["amount"])
	}
}
