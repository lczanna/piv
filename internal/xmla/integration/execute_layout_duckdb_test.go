//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"strconv"
	"strings"
	"testing"

	"piv/internal/xmla/soap"
)

func TestLNameFormat_DimensionMemberHasThreeParts(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Revenue]} ON COLUMNS, " +
		"NON EMPTY {[Geography].[City].Members} ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")
	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	for _, member := range axis1.descendants(soap.MDDataSetNS, "Member") {
		lname := member.childText(soap.MDDataSetNS, "LName")
		if lname == "" {
			t.Fatal("missing LName")
		}
		if parts := strings.Split(lname, "].["); len(parts) != 3 {
			t.Fatalf("expected three-part LName, got %q", lname)
		}
	}
}

func TestLNameFormat_SlicerAllMemberLName(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Revenue]} ON COLUMNS, " +
		"{[Geography].[City].Members} ON ROWS FROM [Sample Sales]"
	resp := mustDispatchExecute(t, d, mdx, "")
	slicer := axis(resp, "SlicerAxis")
	if slicer == nil {
		t.Fatal("missing SlicerAxis")
	}
	for _, member := range slicer.descendants(soap.MDDataSetNS, "Member") {
		if member.attr("Hierarchy") == "[Measures]" {
			continue
		}
		lname := member.childText(soap.MDDataSetNS, "LName")
		if strings.Count(lname, "[") != 3 {
			t.Fatalf("expected 3 '[' in slicer LName, got %q", lname)
		}
	}
}

func TestMeasuresOnSlicer_WhenOnlyDimensionOnColumns(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize(" +
		"{DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)}" +
		") DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME " +
		"ON COLUMNS FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")
	slicerInfo := axisInfo(resp, "SlicerAxis")
	if slicerInfo == nil {
		t.Fatal("missing SlicerAxis AxisInfo")
	}
	hiers := map[string]bool{}
	for _, h := range slicerInfo.children(soap.MDDataSetNS, "HierarchyInfo") {
		hiers[h.attr("name")] = true
	}
	if !hiers["[Measures]"] {
		t.Fatalf("expected [Measures] on SlicerAxis, got %#v", hiers)
	}
}

func TestMeasuresOnSlicer_NotOnSlicerWhenOnColumns(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Revenue]} ON COLUMNS, " +
		"{[Geography].[City].Members} ON ROWS FROM [Sample Sales]"
	resp := mustDispatchExecute(t, d, mdx, "")
	slicerInfo := axisInfo(resp, "SlicerAxis")
	if slicerInfo == nil {
		t.Fatal("missing SlicerAxis AxisInfo")
	}
	for _, h := range slicerInfo.children(soap.MDDataSetNS, "HierarchyInfo") {
		if h.attr("name") == "[Measures]" {
			t.Fatalf("did not expect [Measures] in SlicerAxis when measure is on columns: %#v", h.Attrs)
		}
	}
}

func TestMultipleMeasures_TwoMeasuresOnAxis0(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Quantity],[Measures].[Revenue]} " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY {[Geography].[City].Members} " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")
	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	tuples := axis0.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) != 2 {
		t.Fatalf("expected 2 tuples, got %d", len(tuples))
	}
	captions := map[string]bool{}
	for _, tuple := range tuples {
		captions[tuple.firstDescendant(soap.MDDataSetNS, "Caption").innerText()] = true
	}
	if !captions["Quantity"] || !captions["Revenue"] {
		t.Fatalf("unexpected captions: %#v", captions)
	}
}

func TestMultipleMeasures_TwoMeasuresCellOrdinals(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d,
		"SELECT {[Measures].[Quantity],[Measures].[Revenue]} ON COLUMNS, "+
			"NON EMPTY {[Geography].[City].Members} ON ROWS FROM [Sample Sales]",
		"",
	)
	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) != 14 {
		t.Fatalf("expected 14 cells, got %d", len(cells))
	}
	for i, cell := range cells {
		ord, err := strconv.Atoi(cell.attr("CellOrdinal"))
		if err != nil {
			t.Fatalf("invalid CellOrdinal: %v", err)
		}
		if ord != i {
			t.Fatalf("expected ordinal %d, got %d", i, ord)
		}
	}
}

func TestMultipleMeasures_FourMeasuresAllPresent(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Quantity],[Measures].[Revenue],[Measures].[Discount Pct],[Measures].[Cost]} ON COLUMNS, " +
		"NON EMPTY {[Geography].[City].Members} ON ROWS FROM [Sample Sales]"
	resp := mustDispatchExecute(t, d, mdx, "")
	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	tuples := axis0.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) != 4 {
		t.Fatalf("expected 4 tuples, got %d", len(tuples))
	}
	captions := map[string]bool{}
	for _, tuple := range tuples {
		captions[tuple.firstDescendant(soap.MDDataSetNS, "Caption").innerText()] = true
	}
	for _, want := range []string{"Quantity", "Revenue", "Discount Pct", "Cost"} {
		if !captions[want] {
			t.Fatalf("missing measure caption %q in %#v", want, captions)
		}
	}
}
