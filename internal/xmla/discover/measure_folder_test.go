package discover

import (
	"testing"

	"piv/internal/model"
)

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
