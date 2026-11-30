//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"testing"

	"piv/internal/xmla/soap"
)

func TestFlatDimensionMetadata_GroupedByDimensionName(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_DIMENSIONS")
	rows := resp.descendants(soap.RowsetNS, "row")
	dimNames := map[string]bool{}
	for _, row := range rows {
		dimNames[row.childText(soap.RowsetNS, "DIMENSION_NAME")] = true
	}
	for _, name := range []string{"Geography", "Product", "Order Date"} {
		if !dimNames[name] {
			t.Fatalf("missing DIMENSION_NAME %q", name)
		}
	}
}

func TestFlatDimensionMetadata_HierarchyUniqueNames(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_HIERARCHIES")
	rows := resp.descendants(soap.RowsetNS, "row")
	hierUNames := map[string]bool{}
	for _, row := range rows {
		hierUNames[row.childText(soap.RowsetNS, "HIERARCHY_UNIQUE_NAME")] = true
	}
	for _, name := range []string{"[Geography].[City]", "[Geography].[Country]", "[Order Date].[Month]"} {
		if !hierUNames[name] {
			t.Fatalf("missing HIERARCHY_UNIQUE_NAME %q", name)
		}
	}
}

func TestFlatDimensionMetadata_MeasuresMembersListedOnlyWithExplicitRestriction(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_MEMBERS")
	rows := resp.descendants(soap.RowsetNS, "row")
	memberNames := map[string]bool{}
	for _, row := range rows {
		memberNames[row.childText(soap.RowsetNS, "MEMBER_NAME")] = true
	}
	if memberNames["Revenue"] || memberNames["Quantity"] {
		t.Fatalf("did not expect explicit measure members in unrestricted MDSCHEMA_MEMBERS: %#v", memberNames)
	}

	explicit := mustDispatchDiscoverWithRestrictions(t, d, "MDSCHEMA_MEMBERS", map[string]string{
		"DIMENSION_UNIQUE_NAME": "[Measures]",
		"HIERARCHY_UNIQUE_NAME": "[Measures]",
	})
	explicitRows := explicit.descendants(soap.RowsetNS, "row")
	explicitMemberNames := map[string]bool{}
	for _, row := range explicitRows {
		explicitMemberNames[row.childText(soap.RowsetNS, "MEMBER_NAME")] = true
	}
	if !explicitMemberNames["Revenue"] || !explicitMemberNames["Quantity"] {
		t.Fatalf("expected explicit measures in restricted discover, got %#v", explicitMemberNames)
	}
}
