//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"testing"

	"piv/internal/xmla/soap"
)

func TestHierarchyInfo_NameMatchesMemberHierarchy(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Revenue]} DIMENSION PROPERTIES " +
		"PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY {[Geography].[City].Members} DIMENSION PROPERTIES " +
		"PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	for _, axisNode := range resp.descendants(soap.MDDataSetNS, "Axis") {
		axisName := axisNode.attr("name")
		axisInfoNode := axisInfo(resp, axisName)
		if axisInfoNode == nil {
			continue
		}
		declared := map[string]bool{}
		for _, h := range axisInfoNode.children(soap.MDDataSetNS, "HierarchyInfo") {
			declared[h.attr("name")] = true
		}
		for _, member := range axisNode.descendants(soap.MDDataSetNS, "Member") {
			hierarchy := member.attr("Hierarchy")
			if !declared[hierarchy] {
				t.Fatalf("axis=%s member hierarchy=%q not declared in AxisInfo=%#v", axisName, hierarchy, declared)
			}
		}
	}
}

func TestHierarchyInfo_MeasuresNoDimensionProperties(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Revenue],[Measures].[Quantity]} DIMENSION PROPERTIES " +
		"PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY {[Geography].[City].Members} DIMENSION PROPERTIES " +
		"PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	axis0Info := axisInfo(resp, "Axis0")
	if axis0Info == nil {
		t.Fatal("missing AxisInfo Axis0")
	}

	var measuresHI *xmlNode
	for _, hi := range axis0Info.children(soap.MDDataSetNS, "HierarchyInfo") {
		if hi.attr("name") == "[Measures]" {
			measuresHI = hi
			break
		}
	}
	if measuresHI == nil {
		t.Fatal("missing [Measures] HierarchyInfo")
	}
	if pun := measuresHI.child(soap.MDDataSetNS, "PARENT_UNIQUE_NAME"); pun != nil {
		t.Fatalf("[Measures] should not have PARENT_UNIQUE_NAME, got=%q", pun.innerText())
	}
}
