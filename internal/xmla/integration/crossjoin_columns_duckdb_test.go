//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"testing"

	"piv/internal/xmla/soap"
)

func TestCrossJoinDimWithMeasuresOnColumns_MonthMeasures(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY CrossJoin(" +
		"Hierarchize({DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)}), " +
		"{[Measures].[Revenue],[Measures].[Quantity]}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY {[Geography].[City].Members} " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	info := axisInfo(resp, "Axis0")
	if info == nil {
		t.Fatal("missing AxisInfo Axis0")
	}
	hiers := info.children(soap.MDDataSetNS, "HierarchyInfo")
	if len(hiers) != 2 {
		t.Fatalf("expected 2 hierarchy infos, got %d", len(hiers))
	}
	if hiers[0].attr("name") != "[Order Date].[Month]" || hiers[1].attr("name") != "[Measures]" {
		t.Fatalf("unexpected Axis0 hierarchy order: %q, %q", hiers[0].attr("name"), hiers[1].attr("name"))
	}

	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	tuples := axis0.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) == 0 {
		t.Fatal("expected Axis0 tuples")
	}
	for _, tuple := range tuples {
		members := tuple.children(soap.MDDataSetNS, "Member")
		if len(members) != 2 {
			t.Fatalf("expected 2 members per tuple, got %d", len(members))
		}
		if members[0].attr("Hierarchy") != "[Order Date].[Month]" || members[1].attr("Hierarchy") != "[Measures]" {
			t.Fatalf("unexpected tuple hierarchy order: %q, %q", members[0].attr("Hierarchy"), members[1].attr("Hierarchy"))
		}
	}
}

func TestCrossJoinDimWithMeasuresOnColumns_MeasuresCity(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY CrossJoin(" +
		"{[Measures].[Revenue],[Measures].[Quantity]}, " +
		"Hierarchize({DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)})) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY {[Order Date].[Month].Members} " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	info := axisInfo(resp, "Axis0")
	if info == nil {
		t.Fatal("missing AxisInfo Axis0")
	}
	hiers := info.children(soap.MDDataSetNS, "HierarchyInfo")
	if len(hiers) != 2 {
		t.Fatalf("expected 2 hierarchy infos, got %d", len(hiers))
	}
	if hiers[0].attr("name") != "[Measures]" || hiers[1].attr("name") != "[Geography].[City]" {
		t.Fatalf("unexpected Axis0 hierarchy order: %q, %q", hiers[0].attr("name"), hiers[1].attr("name"))
	}

	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	tuples := axis0.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) == 0 {
		t.Fatal("expected Axis0 tuples")
	}
	for _, tuple := range tuples {
		members := tuple.children(soap.MDDataSetNS, "Member")
		if len(members) != 2 {
			t.Fatalf("expected 2 members per tuple, got %d", len(members))
		}
		if members[0].attr("Hierarchy") != "[Measures]" || members[1].attr("Hierarchy") != "[Geography].[City]" {
			t.Fatalf("unexpected tuple hierarchy order: %q, %q", members[0].attr("Hierarchy"), members[1].attr("Hierarchy"))
		}
	}
}

func TestCrossJoinDimWithMeasuresOnColumns_Axis1Deduplicated(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY CrossJoin(" +
		"Hierarchize({DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)}), " +
		"{[Measures].[Revenue]}) ON COLUMNS, " +
		"NON EMPTY {[Geography].[City].Members} ON ROWS " +
		"FROM [Sample Sales]"
	resp := mustDispatchExecute(t, d, mdx, "")
	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	seen := map[string]bool{}
	for _, tuple := range axis1.descendants(soap.MDDataSetNS, "Tuple") {
		caption := tuple.firstDescendant(soap.MDDataSetNS, "Caption").innerText()
		if seen[caption] {
			t.Fatalf("duplicate Axis1 caption %q", caption)
		}
		seen[caption] = true
	}
}

func TestCrossJoinDimWithMeasuresOnColumns_MixedRowsColumnsLayout(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY CrossJoin(" +
		"{[Measures].[Quantity],[Measures].[Revenue]}, " +
		"Hierarchize({DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)})) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(" +
		"CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, " +
		"{([Geography].[Country].[All],[Order Date].[Month].[All])}), " +
		"[Geography].[Region].[Region].AllMembers, [Geography].[Country]), " +
		"[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	a0Info := axisInfo(resp, "Axis0")
	a1Info := axisInfo(resp, "Axis1")
	if a0Info == nil || a1Info == nil {
		t.Fatalf("missing axis info: Axis0=%v Axis1=%v", a0Info != nil, a1Info != nil)
	}
	a0Hiers := []string{}
	for _, h := range a0Info.children(soap.MDDataSetNS, "HierarchyInfo") {
		a0Hiers = append(a0Hiers, h.attr("name"))
	}
	a1Hiers := []string{}
	for _, h := range a1Info.children(soap.MDDataSetNS, "HierarchyInfo") {
		a1Hiers = append(a1Hiers, h.attr("name"))
	}
	if len(a0Hiers) != 2 || a0Hiers[0] != "[Measures]" || a0Hiers[1] != "[Geography].[City]" {
		t.Fatalf("unexpected Axis0 hierarchies: %#v", a0Hiers)
	}
	if len(a1Hiers) != 3 || a1Hiers[0] != "[Geography].[Region]" || a1Hiers[1] != "[Geography].[Country]" || a1Hiers[2] != "[Order Date].[Month]" {
		t.Fatalf("unexpected Axis1 hierarchies: %#v", a1Hiers)
	}

	a0 := axis(resp, "Axis0")
	a1 := axis(resp, "Axis1")
	if a0 == nil || a1 == nil {
		t.Fatalf("missing axes: Axis0=%v Axis1=%v", a0 != nil, a1 != nil)
	}
	if len(a0.descendants(soap.MDDataSetNS, "Tuple")) == 0 || len(a1.descendants(soap.MDDataSetNS, "Tuple")) == 0 {
		t.Fatal("expected tuples on both axes")
	}

	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) == 0 {
		t.Fatal("expected cell data")
	}
	anyValue := false
	for _, cell := range cells {
		if cell.child(soap.MDDataSetNS, "Value") != nil {
			anyValue = true
			break
		}
	}
	if !anyValue {
		t.Fatal("expected at least one cell Value element")
	}
}

func TestCrossJoinMeasuresInMiddle_CityMeasuresMonth(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY CrossJoin(CrossJoin(" +
		"Hierarchize({DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)}), " +
		"{[Measures].[Revenue],[Measures].[Quantity]}), " +
		"Hierarchize({DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)})) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY {[Geography].[Country].Members} " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	a0Info := axisInfo(resp, "Axis0")
	if a0Info == nil {
		t.Fatal("missing AxisInfo Axis0")
	}
	hiers := []string{}
	for _, h := range a0Info.children(soap.MDDataSetNS, "HierarchyInfo") {
		hiers = append(hiers, h.attr("name"))
	}
	if len(hiers) != 3 || hiers[0] != "[Geography].[City]" || hiers[1] != "[Measures]" || hiers[2] != "[Order Date].[Month]" {
		t.Fatalf("unexpected Axis0 hierarchy order: %#v", hiers)
	}

	a0 := axis(resp, "Axis0")
	if a0 == nil {
		t.Fatal("missing Axis0")
	}
	for _, tuple := range a0.descendants(soap.MDDataSetNS, "Tuple") {
		members := tuple.children(soap.MDDataSetNS, "Member")
		if len(members) != 3 {
			t.Fatalf("expected 3 tuple members, got %d", len(members))
		}
		if members[0].attr("Hierarchy") != "[Geography].[City]" ||
			members[1].attr("Hierarchy") != "[Measures]" ||
			members[2].attr("Hierarchy") != "[Order Date].[Month]" {
			t.Fatalf("unexpected member hierarchy order: %q, %q, %q",
				members[0].attr("Hierarchy"), members[1].attr("Hierarchy"), members[2].attr("Hierarchy"))
		}
	}

	a1 := axis(resp, "Axis1")
	if a1 == nil {
		t.Fatal("missing Axis1")
	}
	if got := len(a1.descendants(soap.MDDataSetNS, "Tuple")); got != 2 {
		t.Fatalf("expected 2 Axis1 tuples, got %d", got)
	}
	if got := len(resp.descendants(soap.MDDataSetNS, "Cell")); got == 0 {
		t.Fatal("expected cell data")
	}
}
