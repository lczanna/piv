//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"testing"

	"piv/internal/xmla/soap"
)

const drilldownDimensionPropsMDX = "" +
	"SELECT NON EMPTY Hierarchize(" +
	"{DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)}" +
	") DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME " +
	"ON COLUMNS FROM [Sample Sales] CELL PROPERTIES VALUE"

func TestDrilldownDimensionProperties_ReturnsValidMDDataSet(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, drilldownDimensionPropsMDX, "Native")
	root := resp.firstDescendant(soap.MDDataSetNS, "root")
	if root == nil {
		t.Fatal("missing mddataset root")
	}
	if axes := root.child(soap.MDDataSetNS, "Axes"); axes == nil {
		t.Fatal("missing Axes section")
	}
}

func TestDrilldownDimensionProperties_Axis0HasCityMembers(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, drilldownDimensionPropsMDX, "Native")
	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	tuples := axis0.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) != 7 {
		t.Fatalf("expected 7 city tuples, got %d", len(tuples))
	}
}

func TestDrilldownDimensionProperties_Axis0MembersHaveHierarchyUniqueName(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, drilldownDimensionPropsMDX, "Native")
	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	members := axis0.descendants(soap.MDDataSetNS, "Member")
	if len(members) == 0 {
		t.Fatal("expected members")
	}
	for _, member := range members {
		hun := member.childText(soap.MDDataSetNS, "HIERARCHY_UNIQUE_NAME")
		if hun == "" {
			t.Fatalf("missing HIERARCHY_UNIQUE_NAME for caption=%q", member.childText(soap.MDDataSetNS, "Caption"))
		}
	}
}

func TestDrilldownDimensionProperties_SlicerAxisHasNoDimensionProperties(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, drilldownDimensionPropsMDX, "Native")
	slicer := axis(resp, "SlicerAxis")
	if slicer == nil {
		t.Fatal("missing SlicerAxis")
	}
	for _, member := range slicer.descendants(soap.MDDataSetNS, "Member") {
		if member.child(soap.MDDataSetNS, "PARENT_UNIQUE_NAME") != nil {
			t.Fatalf("SlicerAxis member should not contain PARENT_UNIQUE_NAME: %q", member.innerText())
		}
		if member.child(soap.MDDataSetNS, "HIERARCHY_UNIQUE_NAME") != nil {
			t.Fatalf("SlicerAxis member should not contain HIERARCHY_UNIQUE_NAME: %q", member.innerText())
		}
	}
}

func TestDrilldownDimensionProperties_AxesInfoPropertiesOnlyOnAxis0(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, drilldownDimensionPropsMDX, "Native")
	axis0Info := axisInfo(resp, "Axis0")
	if axis0Info == nil {
		t.Fatal("missing Axis0 AxisInfo")
	}
	if len(axis0Info.descendants(soap.MDDataSetNS, "PARENT_UNIQUE_NAME")) == 0 {
		t.Fatal("expected PARENT_UNIQUE_NAME in Axis0 AxisInfo")
	}

	slicerInfo := axisInfo(resp, "SlicerAxis")
	if slicerInfo != nil && len(slicerInfo.descendants(soap.MDDataSetNS, "PARENT_UNIQUE_NAME")) != 0 {
		t.Fatal("SlicerAxis AxisInfo must not declare PARENT_UNIQUE_NAME")
	}
}

func TestDrilldownDimensionProperties_CellPropertiesValueOnly(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, drilldownDimensionPropsMDX, "Native")
	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) == 0 {
		t.Fatal("expected cells")
	}
	for _, cell := range cells {
		if cell.child(soap.MDDataSetNS, "Value") == nil {
			t.Fatal("expected Value child in Cell")
		}
		if cell.child(soap.MDDataSetNS, "FmtValue") != nil {
			t.Fatal("did not expect FmtValue when CELL PROPERTIES VALUE only")
		}
		if cell.child(soap.MDDataSetNS, "FormatString") != nil {
			t.Fatal("did not expect FormatString when CELL PROPERTIES VALUE only")
		}
	}
}

func TestDrilldownDimensionProperties_HierarchyInfoPropsHaveType(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, drilldownDimensionPropsMDX, "Native")
	axis0Info := axisInfo(resp, "Axis0")
	if axis0Info == nil {
		t.Fatal("missing Axis0 AxisInfo")
	}
	for _, el := range axis0Info.descendants(soap.MDDataSetNS, "PARENT_UNIQUE_NAME") {
		if el.attr("type") != "xsd:string" {
			t.Fatalf("expected type=xsd:string on HierarchyInfo PARENT_UNIQUE_NAME, got %q", el.attr("type"))
		}
	}
}
