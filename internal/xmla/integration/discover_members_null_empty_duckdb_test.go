//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"strings"
	"testing"

	"piv/internal/model"
	"piv/internal/xmla"
	"piv/internal/xmla/soap"
)

func TestDiscoverMembers_NullAndEmptyDistinctValuesAreExposed(t *testing.T) {
	backend := mustNewBackend(t)
	mustExecSQL(t, backend, `CREATE TABLE null_empty_members(category VARCHAR, amount DOUBLE)`)
	mustExecSQL(t, backend, `INSERT INTO null_empty_members VALUES (NULL, 1.0), ('', 2.0), ('A', 3.0)`)

	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Null Empty",
				Source: model.SourceConfig{
					DuckDB: map[string]any{
						"path":  ":memory:",
						"table": "null_empty_members",
					},
				},
				Measures: []model.MeasureConfig{
					{Name: "Row Count", Column: "amount", Aggregation: "count", Visible: true},
				},
				Dimensions: []model.DimensionConfig{
					{
						Name: "Null Empty",
						Type: "regular",
						Hierarchy: []model.LevelConfig{
							{Name: "Category", Column: "category", Visible: true},
						},
					},
				},
			},
		},
	}

	d := xmla.NewDispatcher(cfg, backend)
	resp := mustDispatchDiscoverWithRestrictions(t, d, "MDSCHEMA_MEMBERS", map[string]string{
		"CUBE_NAME":             "Null Empty",
		"DIMENSION_UNIQUE_NAME": "[Null Empty]",
		"HIERARCHY_UNIQUE_NAME": "[Null Empty].[Category]",
		"LEVEL_UNIQUE_NAME":     "[Null Empty].[Category].[Category]",
	})

	rows := resp.descendants(soap.RowsetNS, "row")
	if len(rows) == 0 {
		t.Fatalf("expected member rows")
	}

	hasNullSentinel := false
	hasEmptyMember := false
	for _, row := range rows {
		name := row.childText(soap.RowsetNS, "MEMBER_NAME")
		uname := row.childText(soap.RowsetNS, "MEMBER_UNIQUE_NAME")
		if name == "None" && strings.Contains(uname, ".&[None]") {
			hasNullSentinel = true
		}
		if name == "" && strings.Contains(uname, ".&[]") {
			hasEmptyMember = true
		}
	}

	if !hasNullSentinel {
		t.Fatalf("expected NULL sentinel member (None) in MDSCHEMA_MEMBERS response")
	}
	if !hasEmptyMember {
		t.Fatalf("expected empty-string member key (&[]) in MDSCHEMA_MEMBERS response")
	}
}
