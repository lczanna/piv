//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"testing"

	"piv/internal/xmla/soap"
)

func TestPerDimensionGrouping_DimensionUNameIsPerDimension(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_DIMENSIONS")
	rows := resp.descendants(soap.RowsetNS, "row")

	dimUNames := map[string]bool{}
	for _, row := range rows {
		dimUNames[row.childText(soap.RowsetNS, "DIMENSION_UNIQUE_NAME")] = true
	}
	for _, name := range []string{"[Geography]", "[Product]", "[Order Date]"} {
		if !dimUNames[name] {
			t.Fatalf("missing dimension unique name %q", name)
		}
	}
	if dimUNames["[Geography].[City]"] || dimUNames["[Geography].[Country]"] {
		t.Fatalf("unexpected hierarchy unique names in MDSCHEMA_DIMENSIONS: %#v", dimUNames)
	}
}

func TestPerDimensionGrouping_DimensionNameMatchesCaption(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_DIMENSIONS")
	rows := resp.descendants(soap.RowsetNS, "row")
	geoRows := []*xmlNode{}
	for _, row := range rows {
		if row.childText(soap.RowsetNS, "DIMENSION_UNIQUE_NAME") == "[Geography]" {
			geoRows = append(geoRows, row)
		}
	}
	if len(geoRows) != 1 {
		t.Fatalf("expected one Geography row, got %d", len(geoRows))
	}
	if got := geoRows[0].childText(soap.RowsetNS, "DIMENSION_NAME"); got != "Geography" {
		t.Fatalf("unexpected DIMENSION_NAME: %q", got)
	}
	if got := geoRows[0].childText(soap.RowsetNS, "DIMENSION_CAPTION"); got != "Geography" {
		t.Fatalf("unexpected DIMENSION_CAPTION: %q", got)
	}
}

func TestNoDefaultMeasure_NotExposedInMDSchemaMeasures(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_MEASURES")
	rows := resp.descendants(soap.RowsetNS, "row")
	for _, row := range rows {
		if row.childText(soap.RowsetNS, "MEASURE_NAME") == "__Default measure" {
			t.Fatal("did not expect __Default measure in MDSCHEMA_MEASURES")
		}
	}
}
