//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"testing"

	"piv/internal/model"
	"piv/internal/xmla"
	"piv/internal/xmla/soap"
)

func TestDiscoveryVisibility_HiddenMeasureNotListedInMeasuresOrMembers(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	hiddenName := "Hidden Revenue"
	cube := &d.Config.Cubes[0]
	cube.Measures = append(cube.Measures, model.MeasureConfig{
		Name:        hiddenName,
		Column:      cube.Measures[0].Column,
		Aggregation: "sum",
		Visible:     false,
	})

	respMeasures := mustDispatchDiscover(t, d, "MDSCHEMA_MEASURES")
	for _, row := range respMeasures.descendants(soap.RowsetNS, "row") {
		if row.childText(soap.RowsetNS, "MEASURE_NAME") == hiddenName {
			t.Fatalf("hidden measure %q should not appear in MDSCHEMA_MEASURES", hiddenName)
		}
	}

	respMembers := mustDispatchDiscover(t, d, "MDSCHEMA_MEMBERS")
	for _, row := range respMembers.descendants(soap.RowsetNS, "row") {
		if row.childText(soap.RowsetNS, "MEMBER_NAME") == hiddenName {
			t.Fatalf("hidden measure %q should not appear in MDSCHEMA_MEMBERS", hiddenName)
		}
	}
}

func TestDiscoveryVisibility_LevelDBTypeInfersNumericDateText(t *testing.T) {
	backend := mustNewBackend(t)
	mustExecSQL(t, backend, "CREATE TABLE typed_fact(country VARCHAR, month_num BIGINT, amount DOUBLE, tx_date DATE)")
	mustExecSQL(t, backend, "INSERT INTO typed_fact VALUES ('US', 1, 10.5, DATE '2024-01-01'), ('CA', 2, 20.75, DATE '2024-02-01')")

	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Model",
				Source: model.SourceConfig{
					DuckDB: map[string]any{"path": ":memory:", "table": "typed_fact"},
				},
				Measures: []model.MeasureConfig{
					{Name: "__Default measure", Column: "amount", Aggregation: "sum", Visible: false},
				},
				Dimensions: []model.DimensionConfig{
					{
						Name: "typed",
						Hierarchy: []model.LevelConfig{
							{Name: "Country", Column: "country"},
							{Name: "MonthNum", Column: "month_num"},
							{Name: "Amount", Column: "amount"},
							{Name: "TxDate", Column: "tx_date"},
						},
					},
				},
			},
		},
	}
	d := xmla.NewDispatcher(cfg, backend)
	resp := mustDispatchDiscover(t, d, "MDSCHEMA_LEVELS")
	rows := resp.descendants(soap.RowsetNS, "row")

	dbType := func(hier string, levelName string) string {
		for _, row := range rows {
			if row.childText(soap.RowsetNS, "HIERARCHY_UNIQUE_NAME") == hier &&
				row.childText(soap.RowsetNS, "LEVEL_NAME") == levelName {
				return row.childText(soap.RowsetNS, "LEVEL_DBTYPE")
			}
		}
		t.Fatalf("missing level row for %s::%s", hier, levelName)
		return ""
	}

	if got := dbType("[typed].[Country]", "Country"); got != "130" {
		t.Fatalf("unexpected Country LEVEL_DBTYPE: %q", got)
	}
	if got := dbType("[typed].[MonthNum]", "MonthNum"); got != "20" {
		t.Fatalf("unexpected MonthNum LEVEL_DBTYPE: %q", got)
	}
	if got := dbType("[typed].[Amount]", "Amount"); got != "5" {
		t.Fatalf("unexpected Amount LEVEL_DBTYPE: %q", got)
	}
	if got := dbType("[typed].[TxDate]", "TxDate"); got != "7" {
		t.Fatalf("unexpected TxDate LEVEL_DBTYPE: %q", got)
	}
}

func TestDiscoveryVisibility_HiddenLevelNotListedInHierarchiesOrMembers(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	cube := &d.Config.Cubes[0]
	hiddenLevel := &cube.Dimensions[0].Hierarchy[0]
	hiddenLevel.Visible = false
	hiddenHierarchy := "[" + cube.Dimensions[0].Name + "].[" + hiddenLevel.Name + "]"

	respH := mustDispatchDiscover(t, d, "MDSCHEMA_HIERARCHIES")
	for _, row := range respH.descendants(soap.RowsetNS, "row") {
		if row.childText(soap.RowsetNS, "HIERARCHY_UNIQUE_NAME") == hiddenHierarchy {
			t.Fatalf("hidden hierarchy %q should not be in MDSCHEMA_HIERARCHIES", hiddenHierarchy)
		}
	}

	respM := mustDispatchDiscover(t, d, "MDSCHEMA_MEMBERS")
	for _, row := range respM.descendants(soap.RowsetNS, "row") {
		if row.childText(soap.RowsetNS, "HIERARCHY_UNIQUE_NAME") == hiddenHierarchy {
			t.Fatalf("hidden hierarchy %q should not be in MDSCHEMA_MEMBERS", hiddenHierarchy)
		}
	}
}

func TestDiscoveryVisibility_HiddenOnlyMeasuresSuppressDefaultMeasureGroups(t *testing.T) {
	backend := mustNewBackend(t)
	mustExecSQL(t, backend, "CREATE TABLE tiny_fact(country VARCHAR, amount DOUBLE)")
	mustExecSQL(t, backend, "INSERT INTO tiny_fact VALUES ('US', 10.0), ('CA', 20.0)")

	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Model",
				Source: model.SourceConfig{
					DuckDB: map[string]any{"path": ":memory:", "table": "tiny_fact"},
				},
				Measures: []model.MeasureConfig{
					{Name: "__Default measure", Column: "amount", Aggregation: "sum", Visible: false},
				},
				Dimensions: []model.DimensionConfig{
					{
						Name:      "tiny",
						Hierarchy: []model.LevelConfig{{Name: "Country", Column: "country"}},
					},
				},
			},
		},
	}
	d := xmla.NewDispatcher(cfg, backend)

	respGroups := mustDispatchDiscover(t, d, "MDSCHEMA_MEASUREGROUPS")
	if got := len(respGroups.descendants(soap.RowsetNS, "row")); got != 0 {
		t.Fatalf("expected no measure groups rows, got %d", got)
	}

	respDims := mustDispatchDiscover(t, d, "MDSCHEMA_DIMENSIONS")
	for _, row := range respDims.descendants(soap.RowsetNS, "row") {
		if row.childText(soap.RowsetNS, "DIMENSION_NAME") == "Measures" {
			t.Fatal("did not expect Measures dimension when only hidden measures exist")
		}
	}
}

func TestDiscoveryVisibility_CSDLUsesSQLTypesAndSkipsHiddenMeasures(t *testing.T) {
	backend := mustNewBackend(t)
	mustExecSQL(t, backend, "CREATE TABLE typed_fact(country VARCHAR, month_num BIGINT, amount DOUBLE, tx_date DATE)")
	mustExecSQL(t, backend, "INSERT INTO typed_fact VALUES ('US', 1, 10.5, DATE '2024-01-01'), ('CA', 2, 20.75, DATE '2024-02-01')")

	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Model",
				Source: model.SourceConfig{
					DuckDB: map[string]any{"path": ":memory:", "table": "typed_fact"},
				},
				Measures: []model.MeasureConfig{
					{Name: "__Default measure", Column: "amount", Aggregation: "sum", Visible: false},
				},
				Dimensions: []model.DimensionConfig{
					{
						Name: "typed",
						Hierarchy: []model.LevelConfig{
							{Name: "Country", Column: "country"},
							{Name: "MonthNum", Column: "month_num"},
							{Name: "Amount", Column: "amount"},
							{Name: "TxDate", Column: "tx_date"},
						},
					},
				},
			},
		},
	}
	d := xmla.NewDispatcher(cfg, backend)

	resp := mustDispatchDiscover(t, d, "DISCOVER_CSDL_METADATA")
	props := map[string]string{}
	for _, entity := range resp.descendantsLocal("EntityType") {
		if entity.attr("Name") != "typed" {
			continue
		}
		for _, prop := range entity.childrenLocal("Property") {
			props[prop.attr("Name")] = prop.attr("Type")
		}
	}
	if props["country"] != "Edm.String" {
		t.Fatalf("unexpected CSDL type for country: %q", props["country"])
	}
	if props["month_num"] != "Edm.Int64" {
		t.Fatalf("unexpected CSDL type for month_num: %q", props["month_num"])
	}
	if props["amount"] != "Edm.Double" {
		t.Fatalf("unexpected CSDL type for amount: %q", props["amount"])
	}
	if props["tx_date"] != "Edm.Date" {
		t.Fatalf("unexpected CSDL type for tx_date: %q", props["tx_date"])
	}

	for _, pv := range resp.descendantsLocal("PropertyValue") {
		if pv.attr("Property") == "Name" && pv.attr("String") == "__Default measure" {
			t.Fatal("hidden default measure should not appear in CSDL measure annotations")
		}
	}
}
