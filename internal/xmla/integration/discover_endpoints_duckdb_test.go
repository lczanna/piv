//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"testing"

	"piv/internal/xmla/soap"
)

func TestDiscoverEndpoints_DataSources(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "DISCOVER_DATASOURCES")
	rows := resp.descendants(soap.RowsetNS, "row")
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if got := rows[0].childText(soap.RowsetNS, "DataSourceName"); got != "piv-server" {
		t.Fatalf("unexpected DataSourceName: %q", got)
	}
}

func TestDiscoverEndpoints_DBSCHEMACatalogs(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "DBSCHEMA_CATALOGS")
	rows := resp.descendants(soap.RowsetNS, "row")
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if got := rows[0].childText(soap.RowsetNS, "CATALOG_NAME"); got != "auto" {
		t.Fatalf("unexpected CATALOG_NAME: %q", got)
	}
}

func TestDiscoverEndpoints_MDSchemaCubes(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_CUBES")
	rows := resp.descendants(soap.RowsetNS, "row")
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if got := rows[0].childText(soap.RowsetNS, "CUBE_NAME"); got != "Sample Sales" {
		t.Fatalf("unexpected CUBE_NAME: %q", got)
	}
}

func TestDiscoverEndpoints_DimensionsIncludesMeasures(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_DIMENSIONS")
	rows := resp.descendants(soap.RowsetNS, "row")
	dimNames := map[string]bool{}
	for _, row := range rows {
		dimNames[row.childText(soap.RowsetNS, "DIMENSION_NAME")] = true
	}
	for _, name := range []string{"Measures", "Geography", "Product", "Order Date"} {
		if !dimNames[name] {
			t.Fatalf("missing DIMENSION_NAME %q", name)
		}
	}
}

func TestDiscoverEndpoints_Measures(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_MEASURES")
	rows := resp.descendants(soap.RowsetNS, "row")
	measures := map[string]bool{}
	for _, row := range rows {
		measures[row.childText(soap.RowsetNS, "MEASURE_NAME")] = true
	}
	for _, name := range []string{"Revenue", "Cost", "Quantity"} {
		if !measures[name] {
			t.Fatalf("missing measure %q", name)
		}
	}
}

func TestDiscoverEndpoints_MeasureGroupsWithoutFilter(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)

	respGroups := mustDispatchDiscover(t, d, "MDSCHEMA_MEASUREGROUPS")
	groupRows := respGroups.descendants(soap.RowsetNS, "row")
	if len(groupRows) == 0 {
		t.Fatal("expected measure group rows")
	}
	groupNames := map[string]bool{}
	for _, row := range groupRows {
		groupNames[row.childText(soap.RowsetNS, "MEASUREGROUP_NAME")] = true
	}
	if !groupNames["Geography"] {
		t.Fatalf("expected Geography measure group, got %#v", groupNames)
	}

	respDims := mustDispatchDiscover(t, d, "MDSCHEMA_MEASUREGROUP_DIMENSIONS")
	dimRows := respDims.descendants(soap.RowsetNS, "row")
	if len(dimRows) == 0 {
		t.Fatal("expected measure group dimension rows")
	}
	dimUNames := map[string]bool{}
	for _, row := range dimRows {
		dimUNames[row.childText(soap.RowsetNS, "DIMENSION_UNIQUE_NAME")] = true
	}
	for _, name := range []string{"[Measures]", "[Geography]", "[Product]", "[Order Date]"} {
		if !dimUNames[name] {
			t.Fatalf("missing DIMENSION_UNIQUE_NAME %q", name)
		}
	}
}

func TestDiscoverEndpoints_PropertiesMemberValueRowsExist(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscoverWithRestrictions(t, d, "MDSCHEMA_PROPERTIES", map[string]string{
		"CUBE_NAME":           "Sample Sales",
		"PROPERTY_NAME":       "MEMBER_VALUE",
		"PROPERTY_TYPE":       "5",
		"PROPERTY_VISIBILITY": "3",
	})
	rows := resp.descendants(soap.RowsetNS, "row")
	if len(rows) == 0 {
		t.Fatal("expected property rows")
	}

	propertyNames := map[string]bool{}
	hierarchyNames := map[string]bool{}
	for _, row := range rows {
		propertyNames[row.childText(soap.RowsetNS, "PROPERTY_NAME")] = true
		hierarchyNames[row.childText(soap.RowsetNS, "HIERARCHY_UNIQUE_NAME")] = true
	}
	if len(propertyNames) != 1 || !propertyNames["MEMBER_VALUE"] {
		t.Fatalf("unexpected property names: %#v", propertyNames)
	}
	if !hierarchyNames["[Product].[Product Subcategory]"] {
		t.Fatalf("missing hierarchy row for Product Subcategory: %#v", hierarchyNames)
	}

	rowSchema := rowSchemaTypes(resp)
	if rowSchema["PROPERTY_TYPE"] != "xsd:short" {
		t.Fatalf("unexpected PROPERTY_TYPE schema: %q", rowSchema["PROPERTY_TYPE"])
	}
	if rowSchema["DATA_TYPE"] != "xsd:unsignedShort" {
		t.Fatalf("unexpected DATA_TYPE schema: %q", rowSchema["DATA_TYPE"])
	}
	if rowSchema["PROPERTY_ORIGIN"] != "xsd:unsignedShort" {
		t.Fatalf("unexpected PROPERTY_ORIGIN schema: %q", rowSchema["PROPERTY_ORIGIN"])
	}
	if rowSchema["PROPERTY_IS_VISIBLE"] != "xsd:boolean" {
		t.Fatalf("unexpected PROPERTY_IS_VISIBLE schema: %q", rowSchema["PROPERTY_IS_VISIBLE"])
	}
}

func TestDiscoverEndpoints_MembersNumericSchemaUsesUnsignedInt(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscoverWithRestrictions(t, d, "MDSCHEMA_MEMBERS", map[string]string{
		"CUBE_NAME":          "Sample Sales",
		"MEMBER_UNIQUE_NAME": "[Geography].[Country].[All]",
		"TREE_OP":            "8",
	})
	rows := resp.descendants(soap.RowsetNS, "row")
	if len(rows) == 0 {
		t.Fatal("expected members rows")
	}

	rowSchema := rowSchemaTypes(resp)
	for _, key := range []string{"LEVEL_NUMBER", "MEMBER_ORDINAL", "CHILDREN_CARDINALITY", "PARENT_LEVEL", "PARENT_COUNT"} {
		if rowSchema[key] != "xsd:unsignedInt" {
			t.Fatalf("expected %s schema=xsd:unsignedInt, got %q", key, rowSchema[key])
		}
	}
}

func TestDiscoverEndpoints_Hierarchies(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_HIERARCHIES")
	rows := resp.descendants(soap.RowsetNS, "row")
	hierNames := map[string]bool{}
	for _, row := range rows {
		hierNames[row.childText(soap.RowsetNS, "HIERARCHY_NAME")] = true
	}
	for _, name := range []string{"Country", "Region", "Product Category"} {
		if !hierNames[name] {
			t.Fatalf("missing hierarchy %q", name)
		}
	}
}

func TestDiscoverEndpoints_LevelsHasAllLevel(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_LEVELS")
	rows := resp.descendants(soap.RowsetNS, "row")
	levelNames := map[string]bool{}
	for _, row := range rows {
		levelNames[row.childText(soap.RowsetNS, "LEVEL_NAME")] = true
	}
	for _, name := range []string{"(All)", "Country", "Region", "City", "Year", "Quarter", "Month"} {
		if !levelNames[name] {
			t.Fatalf("missing level %q", name)
		}
	}
}

func TestDiscoverEndpoints_LevelsNumbering(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_LEVELS")
	rows := resp.descendants(soap.RowsetNS, "row")
	levelNums := []string{}
	for _, row := range rows {
		if row.childText(soap.RowsetNS, "HIERARCHY_UNIQUE_NAME") == "[Geography].[Country]" {
			raw := row.childText(soap.RowsetNS, "LEVEL_NUMBER")
			switch raw {
			case "0", "0.0":
				levelNums = append(levelNums, "0")
			case "1", "1.0":
				levelNums = append(levelNums, "1")
			default:
				levelNums = append(levelNums, raw)
			}
		}
	}
	if len(levelNums) != 2 || !(contains(levelNums, "0") && contains(levelNums, "1")) {
		t.Fatalf("unexpected level numbers for [Geography].[Country]: %#v", levelNums)
	}
}

func TestDiscoverEndpoints_UnknownDiscoverReturnsEmpty(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "UNKNOWN_ROWSET_TYPE")
	rows := resp.descendants(soap.RowsetNS, "row")
	if len(rows) != 0 {
		t.Fatalf("expected 0 rows, got %d", len(rows))
	}
}

func TestDiscoverEndpoints_ResponseIsValidSOAP(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchDiscover(t, d, "DISCOVER_DATASOURCES")
	if resp.XMLName.Space != soap.SOAPNS || resp.XMLName.Local != "Envelope" {
		t.Fatalf("unexpected root: {%s}%s", resp.XMLName.Space, resp.XMLName.Local)
	}
	if body := resp.child(soap.SOAPNS, "Body"); body == nil {
		t.Fatal("missing SOAP Body")
	}
}

func rowSchemaTypes(resp *xmlNode) map[string]string {
	out := map[string]string{}
	rowType := resp.firstDescendantWithAttr(xsdNS, "complexType", "name", "row")
	if rowType == nil {
		return out
	}
	sequence := rowType.child(xsdNS, "sequence")
	if sequence == nil {
		return out
	}
	for _, el := range sequence.children(xsdNS, "element") {
		name := el.attr("name")
		typ := el.attr("type")
		if name != "" {
			out[name] = typ
		}
	}
	return out
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
