//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"strconv"
	"testing"

	"piv/internal/xmla/soap"
)

func axisTupleUNames(resp *xmlNode, axisName string) [][]string {
	axisNode := axis(resp, axisName)
	if axisNode == nil {
		return nil
	}
	out := [][]string{}
	for _, tuple := range axisNode.descendants(soap.MDDataSetNS, "Tuple") {
		row := []string{}
		for _, member := range tuple.children(soap.MDDataSetNS, "Member") {
			row = append(row, member.childText(soap.MDDataSetNS, "UName"))
		}
		out = append(out, row)
	}
	return out
}

func TestTupleParsing_ThreeGeographyDimsOnRows(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Revenue],[Measures].[Quantity]} " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(" +
		"CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, " +
		"{([Geography].[Country].[All],[Geography].[Region].[All])}), " +
		"[Geography].[City].[City].AllMembers, [Geography].[Country]), " +
		"[Geography].[Country].[Country].AllMembers, [Geography].[Region])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	info := axisInfo(resp, "Axis1")
	if info == nil {
		t.Fatal("missing AxisInfo Axis1")
	}
	hiers := map[string]bool{}
	for _, h := range info.children(soap.MDDataSetNS, "HierarchyInfo") {
		hiers[h.attr("name")] = true
	}
	for _, name := range []string{"[Geography].[City]", "[Geography].[Country]", "[Geography].[Region]"} {
		if !hiers[name] {
			t.Fatalf("missing hierarchy %q in Axis1", name)
		}
	}

	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	for _, tuple := range axis1.descendants(soap.MDDataSetNS, "Tuple") {
		if got := len(tuple.children(soap.MDDataSetNS, "Member")); got != 3 {
			t.Fatalf("expected 3 tuple members, got %d", got)
		}
	}
}

func TestTupleParsing_AllMembersParsedLikeMembers(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Revenue]} ON COLUMNS, " +
		"NON EMPTY {[Geography].[City].[City].AllMembers} ON ROWS " +
		"FROM [Sample Sales]"
	resp := mustDispatchExecute(t, d, mdx, "")
	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	if got := len(axis1.descendants(soap.MDDataSetNS, "Tuple")); got != 7 {
		t.Fatalf("expected 7 city tuples, got %d", got)
	}
}

func TestTupleParsing_DrilldownMemberCrossJoinOnColumnsHasAllPlusData(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, " +
		"{([Geography].[Country].[All])}), " +
		"[Geography].[City].[City].AllMembers, [Geography].[Country])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	tuples := axis0.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) != 8 {
		t.Fatalf("expected 8 tuples, got %d", len(tuples))
	}
	first := tuples[0].children(soap.MDDataSetNS, "Member")
	if len(first) != 2 {
		t.Fatalf("expected 2 members in first tuple, got %d", len(first))
	}
	if first[0].childText(soap.MDDataSetNS, "Caption") != "All" || first[1].childText(soap.MDDataSetNS, "Caption") != "All" {
		t.Fatalf("expected all/all first tuple, got %q/%q", first[0].childText(soap.MDDataSetNS, "Caption"), first[1].childText(soap.MDDataSetNS, "Caption"))
	}
	if first[0].childText(soap.MDDataSetNS, "LNum") != "0" || first[1].childText(soap.MDDataSetNS, "LNum") != "0" {
		t.Fatalf("expected first tuple LNum=0/0, got %q/%q", first[0].childText(soap.MDDataSetNS, "LNum"), first[1].childText(soap.MDDataSetNS, "LNum"))
	}
	second := tuples[1].children(soap.MDDataSetNS, "Member")
	if second[0].childText(soap.MDDataSetNS, "LNum") != "1" || second[1].childText(soap.MDDataSetNS, "LNum") != "1" {
		t.Fatalf("expected second tuple LNum=1/1, got %q/%q", second[0].childText(soap.MDDataSetNS, "LNum"), second[1].childText(soap.MDDataSetNS, "LNum"))
	}
	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) != 8 {
		t.Fatalf("expected 8 cells, got %d", len(cells))
	}
	for i, cell := range cells {
		ord, err := strconv.Atoi(cell.attr("CellOrdinal"))
		if err != nil || ord != i {
			t.Fatalf("unexpected CellOrdinal at %d: raw=%q err=%v", i, cell.attr("CellOrdinal"), err)
		}
	}
}

func TestTupleParsing_SingleDimDrilldownLevelColumnsIncludesAllTuple(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize({DrilldownLevel(" +
		"{[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sample Sales] WHERE ([Measures].[Revenue]) CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	tuples := axis0.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) != 8 {
		t.Fatalf("expected 8 tuples, got %d", len(tuples))
	}
	first := tuples[0].child(soap.MDDataSetNS, "Member")
	if first == nil {
		t.Fatal("missing first member")
	}
	if first.childText(soap.MDDataSetNS, "Caption") != "All" || first.childText(soap.MDDataSetNS, "LNum") != "0" {
		t.Fatalf("unexpected first tuple member: caption=%q lnum=%q", first.childText(soap.MDDataSetNS, "Caption"), first.childText(soap.MDDataSetNS, "LNum"))
	}
	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) != 8 {
		t.Fatalf("expected 8 cells, got %d", len(cells))
	}
}

func TestTupleParsing_NestedDrilldownColumnsExclusionWithoutMeasures(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	baseMDX := "" +
		"SELECT NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(" +
		"CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, " +
		"{([Geography].[Country].[All],[Geography].[City].[All])}), " +
		"[Geography].[Region].[Region].AllMembers, [Geography].[Country]), " +
		"[Geography].[Country].[Country].AllMembers, [Geography].[City])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	exclMDX := "" +
		"SELECT NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(" +
		"CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, " +
		"{([Geography].[Country].[All],[Geography].[City].[All])}), " +
		"[Geography].[Region].[Region].AllMembers, [Geography].[Country]), " +
		"{-{[Geography].[Country].&[US]}}, [Geography].[City])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	base := axisTupleUNames(mustDispatchExecute(t, d, baseMDX, "Native"), "Axis0")
	excl := axisTupleUNames(mustDispatchExecute(t, d, exclMDX, "Native"), "Axis0")

	if len(excl) >= len(base) {
		t.Fatalf("expected exclusion to reduce tuples: base=%d excl=%d", len(base), len(excl))
	}
	foundUSAll := false
	foundUSLeaf := false
	for _, tuple := range excl {
		if len(tuple) < 3 {
			continue
		}
		if tuple[1] == "[Geography].[Country].&[US]" && tuple[2] == "[Geography].[City].[All]" {
			foundUSAll = true
		}
		if tuple[1] == "[Geography].[Country].&[US]" && tuple[2] != "[Geography].[City].[All]" {
			foundUSLeaf = true
		}
	}
	if !foundUSAll || foundUSLeaf {
		t.Fatalf("unexpected US collapse behavior: foundUSAll=%v foundUSLeaf=%v tuples=%#v", foundUSAll, foundUSLeaf, excl)
	}
}

func TestTupleParsing_NestedDrilldownColumnsExclusionWithMeasures(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	baseMDX := "" +
		"SELECT NON EMPTY CrossJoin(Hierarchize(DrilldownMember(DrilldownMember(" +
		"CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, " +
		"{([Geography].[Country].[All],[Geography].[City].[All])}), " +
		"[Geography].[Region].[Region].AllMembers, [Geography].[Country]), " +
		"[Geography].[Country].[Country].AllMembers, [Geography].[City])), " +
		"{[Measures].[Revenue],[Measures].[Discount Pct]}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	exclMDX := "" +
		"SELECT NON EMPTY CrossJoin(Hierarchize(DrilldownMember(DrilldownMember(" +
		"CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, " +
		"{([Geography].[Country].[All],[Geography].[City].[All])}), " +
		"[Geography].[Region].[Region].AllMembers, [Geography].[Country]), " +
		"{-{[Geography].[Country].&[US]}}, [Geography].[City])), " +
		"{[Measures].[Revenue],[Measures].[Discount Pct]}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	base := axisTupleUNames(mustDispatchExecute(t, d, baseMDX, "Native"), "Axis0")
	excl := axisTupleUNames(mustDispatchExecute(t, d, exclMDX, "Native"), "Axis0")

	if len(excl) >= len(base) {
		t.Fatalf("expected exclusion to reduce tuples: base=%d excl=%d", len(base), len(excl))
	}
	foundUSAll := false
	foundUSLeaf := false
	for _, tuple := range excl {
		if len(tuple) < 4 {
			continue
		}
		if tuple[1] == "[Geography].[Country].&[US]" && tuple[2] == "[Geography].[City].[All]" {
			foundUSAll = true
		}
		if tuple[1] == "[Geography].[Country].&[US]" && tuple[2] != "[Geography].[City].[All]" {
			foundUSLeaf = true
		}
	}
	if !foundUSAll || foundUSLeaf {
		t.Fatalf("unexpected US collapse behavior: foundUSAll=%v foundUSLeaf=%v tuples=%#v", foundUSAll, foundUSLeaf, excl)
	}
}

func TestTupleParsing_RowCollapseExcludedCityKeepsCountryLeafTuple(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize(DrilldownMember(" +
		"CrossJoin({[Order Date].[Quarter].[All],[Order Date].[Quarter].[Quarter].AllMembers}, " +
		"{([Order Date].[Month].[All])}), " +
		"{-{[Order Date].[Quarter].&[Q2]}}, [Order Date].[Month])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS , " +
		"NON EMPTY CrossJoin(CrossJoin(Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, " +
		"{([Geography].[Country].[All])}), " +
		"{-{[Geography].[City].&[Boston]}}, [Geography].[Country])), " +
		"{[Measures].[Cost],[Measures].[Discount Pct],[Measures].[Quantity]}), " +
		"Hierarchize({DrilldownLevel({[Geography].[Region].[All]},,,INCLUDE_CALC_MEMBERS)})) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")
	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	found := false
	for _, tuple := range axis1.descendants(soap.MDDataSetNS, "Tuple") {
		members := tuple.children(soap.MDDataSetNS, "Member")
		if len(members) != 4 {
			continue
		}
		caps := []string{
			members[0].childText(soap.MDDataSetNS, "Caption"),
			members[1].childText(soap.MDDataSetNS, "Caption"),
			members[2].childText(soap.MDDataSetNS, "Caption"),
			members[3].childText(soap.MDDataSetNS, "Caption"),
		}
		if caps[0] == "Boston" && caps[1] == "US" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected at least one Boston tuple with concrete Country=US")
	}
}

func TestTupleParsing_DrilldownMemberCrossJoinOnRowsHasAllPlusData(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY {[Measures].[Revenue]} ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, " +
		"{([Geography].[Country].[All])}), " +
		"[Geography].[City].[City].AllMembers, [Geography].[City].[City].AllMembers)) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	tuples := axis1.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) != 15 {
		t.Fatalf("expected 15 tuples, got %d", len(tuples))
	}
	first := tuples[0].children(soap.MDDataSetNS, "Member")
	if len(first) != 2 {
		t.Fatalf("expected first tuple 2 members, got %d", len(first))
	}
	if first[0].childText(soap.MDDataSetNS, "Caption") != "All" || first[1].childText(soap.MDDataSetNS, "Caption") != "All" {
		t.Fatalf("unexpected first tuple captions: %q/%q", first[0].childText(soap.MDDataSetNS, "Caption"), first[1].childText(soap.MDDataSetNS, "Caption"))
	}

	mixed := false
	for _, tuple := range tuples {
		members := tuple.children(soap.MDDataSetNS, "Member")
		if len(members) != 2 {
			continue
		}
		if members[0].childText(soap.MDDataSetNS, "LNum") == "1" && members[1].childText(soap.MDDataSetNS, "LNum") == "0" {
			mixed = true
			break
		}
	}
	if !mixed {
		t.Fatal("expected at least one subtotal-prefix tuple with LNum [1,0]")
	}

	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) != 15 {
		t.Fatalf("expected 15 cells, got %d", len(cells))
	}
}

func TestTupleParsing_NestedDrilldownRowsEmitPrefixSubtotalsWithCells(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Cost],[Measures].[Discount Pct],[Measures].[Quantity]} " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(DrilldownMember(" +
		"CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, " +
		"{([Geography].[Region].[All],[Geography].[Country].[All],[Order Date].[Month].[All])}), " +
		"[Geography].[City].[City].AllMembers, [Geography].[Region]), " +
		"[Geography].[Region].[Region].AllMembers, [Geography].[Country]), " +
		"[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	tuples := axis1.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) == 0 {
		t.Fatal("expected tuples on Axis1")
	}

	subtotalIdx := -1
	for i, tuple := range tuples {
		members := tuple.children(soap.MDDataSetNS, "Member")
		hasOne := false
		hasZero := false
		for _, m := range members {
			switch m.childText(soap.MDDataSetNS, "LNum") {
			case "1":
				hasOne = true
			case "0":
				hasZero = true
			}
		}
		if hasOne && hasZero {
			subtotalIdx = i
			break
		}
	}
	if subtotalIdx < 0 {
		t.Fatal("expected subtotal-prefix tuple with mixed LNum values")
	}

	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	measureCount := len(axis0.descendants(soap.MDDataSetNS, "Tuple"))
	if measureCount != 3 {
		t.Fatalf("expected 3 measure tuples, got %d", measureCount)
	}

	ordinals := map[int]bool{}
	for _, cell := range resp.descendants(soap.MDDataSetNS, "Cell") {
		ord, err := strconv.Atoi(cell.attr("CellOrdinal"))
		if err == nil {
			ordinals[ord] = true
		}
	}
	for i := 0; i < measureCount; i++ {
		want := subtotalIdx*measureCount + i
		if !ordinals[want] {
			t.Fatalf("missing cell ordinal %d for subtotal tuple idx=%d", want, subtotalIdx)
		}
	}
}
