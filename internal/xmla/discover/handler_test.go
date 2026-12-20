package discover

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"piv/internal/datalimit"
	"piv/internal/model"
	"piv/internal/sql"
)

type discoverBackendStub struct{}

func (d *discoverBackendStub) Execute(query string) ([]sql.Row, error) {
	q := strings.ToLower(query)
	if strings.Contains(q, "information_schema.columns") {
		if strings.Contains(q, "data_type") && strings.Contains(q, "column_name = 'amount'") {
			return []sql.Row{{"data_type": "DOUBLE"}}, nil
		}
		if strings.Contains(q, "data_type") && strings.Contains(q, "column_name = 'country'") {
			return []sql.Row{{"data_type": "VARCHAR"}}, nil
		}
	}
	return []sql.Row{}, nil
}

func (d *discoverBackendStub) ExecuteArrow(_ string) (*sql.ColumnarResult, error) { return nil, nil }
func (d *discoverBackendStub) ExecuteArrowColumns(_ string, _ []string) (*sql.ColumnarResult, error) {
	return &sql.ColumnarResult{}, nil
}
func (d *discoverBackendStub) GetDistinctValues(_ string, _ string, _ *int) ([]string, error) {
	return []string{"US", "CA"}, nil
}
func (d *discoverBackendStub) GetApproxCountDistinct(_ string, _ string) (int, error) {
	return 2, nil
}
func (d *discoverBackendStub) GetTopDistinctValues(_ string, _ string, _ int) ([]string, error) {
	return []string{"US", "CA"}, nil
}
func (d *discoverBackendStub) SearchDistinctValues(_ string, _ string, term string, _ int, mode string) ([]string, error) {
	term = strings.TrimSpace(term)
	if mode == "exact" && strings.EqualFold(term, "US") {
		return []string{"US"}, nil
	}
	if strings.HasPrefix(strings.ToLower("US"), strings.ToLower(term)) {
		return []string{"US"}, nil
	}
	return []string{}, nil
}

type discoverSearchLimitBackend struct {
	discoverBackendStub
	lastLimit int
	lastMode  string
	lastTerm  string
	calls     int
}

func (d *discoverSearchLimitBackend) SearchDistinctValues(_ string, _ string, term string, limit int, mode string) ([]string, error) {
	d.calls++
	d.lastLimit = limit
	d.lastMode = mode
	d.lastTerm = term
	return []string{"US"}, nil
}

type discoverCardinalityBackend struct {
	discoverBackendStub
	approxCount   int
	approxCalls   int
	topLimitUsed  int
	distinctCalls int
	topCalls      int
}

func (d *discoverCardinalityBackend) GetApproxCountDistinct(_ string, _ string) (int, error) {
	d.approxCalls++
	return d.approxCount, nil
}

func (d *discoverCardinalityBackend) GetDistinctValues(_ string, _ string, _ *int) ([]string, error) {
	d.distinctCalls++
	return []string{"US", "CA"}, nil
}

func (d *discoverCardinalityBackend) GetTopDistinctValues(_ string, _ string, limit int) ([]string, error) {
	d.topCalls++
	d.topLimitUsed = limit
	return []string{"US"}, nil
}

type discoverExactEmptyBackend struct {
	discoverBackendStub
	exactTerm string
	exactMode string
}

func (d *discoverExactEmptyBackend) SearchDistinctValues(_ string, _ string, term string, _ int, mode string) ([]string, error) {
	d.exactTerm = term
	d.exactMode = mode
	if mode == "exact" && term == "" {
		return []string{""}, nil
	}
	return []string{}, nil
}

func sampleCatalog() *model.CatalogConfig {
	return &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Model",
				Source: model.SourceConfig{
					DuckDB: map[string]any{"table": "fact"},
				},
				Measures: []model.MeasureConfig{
					{Name: "__Default measure", Column: "amount", Aggregation: "sum", Visible: false},
					{Name: "Revenue", Column: "amount", Aggregation: "sum", Visible: true},
				},
				Dimensions: []model.DimensionConfig{
					{
						Name: "Geography",
						Hierarchy: []model.LevelConfig{
							{Name: "Country", Column: "country"},
						},
					},
				},
			},
		},
	}
}

func sampleSingleTableCatalog() *model.CatalogConfig {
	return &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Chicago Crimes",
				Source: model.SourceConfig{
					DuckDB: map[string]any{"table": "chicago_crimes"},
				},
				Measures: []model.MeasureConfig{
					{Name: "Row Count", Column: "*", Aggregation: "count", Visible: true},
					{Name: "Community Area", Column: "Community Area", Aggregation: "sum", Visible: true},
				},
				Dimensions: []model.DimensionConfig{
					{
						Name: "Chicago Crimes",
						Hierarchy: []model.LevelConfig{
							{Name: "Block", Column: "Block", Visible: true},
							{Name: "Community Area", Column: "Community Area", Visible: true},
							{Name: "Year", Column: "Date Year", Visible: true},
						},
					},
				},
			},
		},
	}
}

func TestUnknownDiscoverReturnsEmptyRowset(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{RequestType: "UNKNOWN_ROWSET_TYPE", Restrictions: map[string]string{}, Properties: map[string]string{}})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "<DiscoverResponse ") {
		t.Fatalf("expected discover response envelope")
	}
	if strings.Contains(xml, "<row>") {
		t.Fatalf("expected no row entries for unknown rowset")
	}
}

func TestDiscoverEmptyRowsetSchemaParity(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	cases := []struct {
		name            string
		requestType     string
		expectedColumns []string
	}{
		{
			name:            "discover enumerators infers restriction-backed schema",
			requestType:     "DISCOVER_ENUMERATORS",
			expectedColumns: []string{`name="EnumName" type="xsd:string"`},
		},
		{
			name:            "discover keywords infers restriction-backed schema",
			requestType:     "DISCOVER_KEYWORDS",
			expectedColumns: []string{`name="Keyword" type="xsd:string"`},
		},
		{
			name:        "discover literals uses explicit empty-rowset schema",
			requestType: "DISCOVER_LITERALS",
			expectedColumns: []string{
				`name="LiteralName" type="xsd:string"`,
				`name="LiteralNameEnumValue" type="xsd:string"`,
			},
		},
		{
			name:        "dbschema tables infers restriction-backed schema",
			requestType: "DBSCHEMA_TABLES",
			expectedColumns: []string{
				`name="TABLE_CATALOG" type="xsd:string"`,
				`name="TABLE_OLAP_TYPE" type="xsd:string"`,
			},
		},
		{
			name:        "mdschema sets uses explicit empty-rowset schema",
			requestType: "MDSCHEMA_SETS",
			expectedColumns: []string{
				`name="SET_NAME" type="xsd:string"`,
				`name="SET_EVALUATION_CONTEXT" type="xsd:string"`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := h.Handle(Request{
				RequestType:  tc.requestType,
				Restrictions: map[string]string{},
				Properties:   map[string]string{},
			})
			if err != nil {
				t.Fatalf("Handle returned error: %v", err)
			}

			xml := string(out)
			for _, expected := range tc.expectedColumns {
				if !strings.Contains(xml, expected) {
					t.Fatalf("expected schema column %q in response for %s", expected, tc.requestType)
				}
			}
			if strings.Contains(xml, `name="Name" type="xsd:string"`) {
				t.Fatalf("did not expect generic Name fallback schema for %s", tc.requestType)
			}
		})
	}
}

func TestMembersSchemaUsesUnsignedIntTypes(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME": "Model",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, `name="LEVEL_NUMBER" type="xsd:unsignedInt"`) {
		t.Fatalf("expected unsigned schema type for LEVEL_NUMBER")
	}
	if !strings.Contains(xml, `name="PARENT_COUNT" type="xsd:unsignedInt"`) {
		t.Fatalf("expected unsigned schema type for PARENT_COUNT")
	}
}

func TestDiscoverCSDLMetadataIncludesEdmx(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType:  "DISCOVER_CSDL_METADATA",
		Restrictions: map[string]string{"CATALOG_NAME": "auto"},
		Properties:   map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "<edmx:Edmx") {
		t.Fatalf("expected edmx payload")
	}
	if !strings.Contains(xml, `Property Name="country" Type="Edm.String"`) {
		t.Fatalf("expected string edm type for country")
	}
	if !strings.Contains(xml, `PropertyValue Property="Name" String="Revenue"`) {
		t.Fatalf("expected visible measure annotation")
	}
}

func TestDataLimitDimensionIsExposedForFilters(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})

	for _, tc := range []struct {
		requestType string
		want        string
	}{
		{requestType: "MDSCHEMA_DIMENSIONS", want: "<DIMENSION_NAME>" + datalimit.DimensionName + "</DIMENSION_NAME>"},
		{requestType: "MDSCHEMA_HIERARCHIES", want: "<HIERARCHY_UNIQUE_NAME>" + datalimit.HierarchyUniqueName() + "</HIERARCHY_UNIQUE_NAME>"},
		{requestType: "MDSCHEMA_LEVELS", want: "<LEVEL_UNIQUE_NAME>" + datalimit.LevelUniqueName() + "</LEVEL_UNIQUE_NAME>"},
		{requestType: "MDSCHEMA_MEASUREGROUP_DIMENSIONS", want: "<DIMENSION_UNIQUE_NAME>" + datalimit.DimensionUniqueName() + "</DIMENSION_UNIQUE_NAME>"},
	} {
		t.Run(tc.requestType, func(t *testing.T) {
			out, err := h.Handle(Request{
				RequestType:  tc.requestType,
				Restrictions: map[string]string{"CUBE_NAME": "Model"},
				Properties:   map[string]string{},
			})
			if err != nil {
				t.Fatalf("Handle returned error: %v", err)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("expected %q in %s response:\n%s", tc.want, tc.requestType, string(out))
			}
		})
	}
}

func TestAutoModelExposesOneSourceTablePlusDataLimit(t *testing.T) {
	h := NewHandler(sampleSingleTableCatalog(), &discoverBackendStub{})

	dimensions, err := h.Handle(Request{
		RequestType:  "MDSCHEMA_DIMENSIONS",
		Restrictions: map[string]string{"CUBE_NAME": "Chicago Crimes"},
		Properties:   map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle dimensions returned error: %v", err)
	}
	dimsXML := string(dimensions)
	for _, want := range []string{
		"<DIMENSION_NAME>Measures</DIMENSION_NAME>",
		"<DIMENSION_NAME>Chicago Crimes</DIMENSION_NAME>",
		"<DIMENSION_NAME>" + datalimit.DimensionName + "</DIMENSION_NAME>",
	} {
		if !strings.Contains(dimsXML, want) {
			t.Fatalf("expected %q in dimension response:\n%s", want, dimsXML)
		}
	}
	for _, notWant := range []string{
		"<DIMENSION_NAME>Block</DIMENSION_NAME>",
		"<DIMENSION_NAME>Community Area</DIMENSION_NAME>",
		"<DIMENSION_NAME>Year</DIMENSION_NAME>",
	} {
		if strings.Contains(dimsXML, notWant) {
			t.Fatalf("did not expect per-field dimension %q in dimension response:\n%s", notWant, dimsXML)
		}
	}

	hierarchies, err := h.Handle(Request{
		RequestType: "MDSCHEMA_HIERARCHIES",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Chicago Crimes",
			"DIMENSION_UNIQUE_NAME": "[Chicago Crimes]",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle hierarchies returned error: %v", err)
	}
	hierXML := string(hierarchies)
	for _, want := range []string{
		"<DIMENSION_UNIQUE_NAME>[Chicago Crimes]</DIMENSION_UNIQUE_NAME>",
		"<HIERARCHY_UNIQUE_NAME>[Chicago Crimes].[Block]</HIERARCHY_UNIQUE_NAME>",
		"<HIERARCHY_UNIQUE_NAME>[Chicago Crimes].[Community Area]</HIERARCHY_UNIQUE_NAME>",
		"<HIERARCHY_UNIQUE_NAME>[Chicago Crimes].[Year]</HIERARCHY_UNIQUE_NAME>",
	} {
		if !strings.Contains(hierXML, want) {
			t.Fatalf("expected %q in hierarchy response:\n%s", want, hierXML)
		}
	}
}

func TestDataLimitMembersExposeTopNChoices(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": datalimit.DimensionUniqueName(),
			"HIERARCHY_UNIQUE_NAME": datalimit.HierarchyUniqueName(),
			"LEVEL_UNIQUE_NAME":     datalimit.LevelUniqueName(),
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	for _, want := range []string{
		"<MEMBER_NAME>" + datalimit.LimitMemberName(1000) + "</MEMBER_NAME>",
		"<MEMBER_UNIQUE_NAME>" + strings.ReplaceAll(datalimit.LimitMemberUniqueName(1000), "&", "&amp;") + "</MEMBER_UNIQUE_NAME>",
		"<MEMBER_NAME>" + datalimit.LimitMemberName(2000) + "</MEMBER_NAME>",
		"<MEMBER_NAME>" + datalimit.LimitMemberName(5000) + "</MEMBER_NAME>",
		"<MEMBER_NAME>" + datalimit.LimitMemberName(10000) + "</MEMBER_NAME>",
		"<MEMBER_NAME>" + datalimit.FullMemberName + "</MEMBER_NAME>",
		"<MEMBER_UNIQUE_NAME>" + strings.ReplaceAll(datalimit.FullMemberUniqueName(), "&", "&amp;") + "</MEMBER_UNIQUE_NAME>",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("expected %q in Data Limit members response:\n%s", want, xml)
		}
	}
}

func TestDataLimitPageFilterSelfLookupReturnsSelfOnly(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":          "Model",
			"MEMBER_UNIQUE_NAME": datalimit.LimitedMemberUniqueName(),
			"TREE_OP":            "8",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if backend.calls != 0 {
		t.Fatalf("expected synthetic Data Limit lookup to avoid real dimension scans, got %d scans", backend.calls)
	}
	assertDataLimitLeafSelfMember(t, xml, datalimit.DefaultVisibleRows)
	if strings.Contains(xml, "<MEMBER_NAME>US</MEMBER_NAME>") {
		t.Fatalf("did not expect real dimension members in synthetic lookup:\n%s", xml)
	}
}

func TestNormalAllMemberRequestDoesNotReturnDataLimitRows(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":          "Model",
			"MEMBER_UNIQUE_NAME": "[Geography].[Country].[All]",
			"TREE_OP":            "8",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "<MEMBER_UNIQUE_NAME>[Geography].[Country].[All]</MEMBER_UNIQUE_NAME>") {
		t.Fatalf("expected real hierarchy All member in response:\n%s", xml)
	}
	if strings.Contains(xml, "<DIMENSION_UNIQUE_NAME>"+datalimit.DimensionUniqueName()+"</DIMENSION_UNIQUE_NAME>") {
		t.Fatalf("did not expect Data Limit rows for a normal hierarchy All member:\n%s", xml)
	}
}

func TestQualifiedAllLookupSkipsOtherColumns(t *testing.T) {
	backend := &discoverCardinalityBackend{approxCount: 2}
	h := NewHandler(sampleCatalog(), backend)
	rows := h.schemaMembers(Request{Restrictions: map[string]string{
		"CUBE_NAME":          "Model",
		"MEMBER_UNIQUE_NAME": "[Geography].[City].[All]",
		"TREE_OP":            "8",
	}})
	if len(rows) != 0 || backend.distinctCalls != 0 || backend.approxCalls != 0 {
		t.Fatal("queried an unrelated column during a qualified All lookup")
	}
}

func TestRegionFilterTreeOperations(t *testing.T) {
	const hierarchy = "[Geography].[Country]"
	const all = hierarchy + ".[All]"
	const us = hierarchy + ".&[US]"
	const ca = hierarchy + ".&[CA]"
	for _, tc := range []struct {
		name, op, member, level, search string
		want                            []string
	}{
		{"expand", "1", all, "", "", []string{us, ca}},
		{"parent level", "1", all, hierarchy + ".[(All)]", "", []string{us, ca}},
		{"child level", "1", all, hierarchy + ".[Country]", "", []string{us, ca}},
		{"search children", "1", all, "", "U", []string{us}},
		{"self and children", "9", all, "", "", []string{all, us, ca}},
		{"self", "8", all, "", "", []string{all}},
		{"default lookup", "", all, "", "", []string{all}},
		{"selected", "8", us, "", "", []string{us}},
		{"leaf has no children", "1", us, "", "", nil},
		{"other hierarchy", "1", "[Geography].[City].[All]", "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := &discoverCardinalityBackend{approxCount: 2}
			h := NewHandler(sampleCatalog(), backend)
			rows := h.schemaMembers(Request{Restrictions: map[string]string{
				"CUBE_NAME":             "Model",
				"HIERARCHY_UNIQUE_NAME": hierarchy,
				"LEVEL_UNIQUE_NAME":     tc.level,
				"MEMBER_UNIQUE_NAME":    tc.member,
				"MEMBER_CAPTION":        tc.search,
				"TREE_OP":               tc.op,
			}})
			if len(rows) != len(tc.want) {
				t.Fatalf("got %d members, want %v", len(rows), tc.want)
			}
			for i, want := range tc.want {
				if rows[i]["MEMBER_UNIQUE_NAME"] != want {
					t.Fatalf("got %v, want %s", rows[i], want)
				}
				if want != all && rows[i]["PARENT_UNIQUE_NAME"] != all {
					t.Fatalf("wrong parent for %s", want)
				}
			}
			if tc.op == "8" && tc.member == all && backend.distinctCalls != 0 {
				t.Fatal("All lookup should not enumerate members when cardinality is available")
			}
		})
	}
}

func TestDataLimitAllMemberChildrenReturnTopNChoices(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	for _, levelUniqueName := range []string{
		datalimit.AllLevelUniqueName(),
		datalimit.LevelUniqueName(),
	} {
		out, err := h.Handle(Request{
			RequestType: "MDSCHEMA_MEMBERS",
			Restrictions: map[string]string{
				"CUBE_NAME":             "Model",
				"DIMENSION_UNIQUE_NAME": datalimit.DimensionUniqueName(),
				"HIERARCHY_UNIQUE_NAME": datalimit.HierarchyUniqueName(),
				"LEVEL_UNIQUE_NAME":     levelUniqueName,
				"MEMBER_UNIQUE_NAME":    datalimit.AllMemberUniqueName(),
				"TREE_OP":               "1",
			},
			Properties: map[string]string{},
		})
		if err != nil {
			t.Fatalf("Handle returned error: %v", err)
		}
		xml := string(out)
		if backend.calls != 0 {
			t.Fatalf("expected children-of-All Data Limit lookup to avoid real dimension scans, got %d scans", backend.calls)
		}
		for _, choice := range datalimit.MemberChoices() {
			if !strings.Contains(xml, "<MEMBER_NAME>"+choice.Name+"</MEMBER_NAME>") {
				t.Fatalf("expected %q in children-of-All Data Limit response for level %q:\n%s", choice.Name, levelUniqueName, xml)
			}
		}
		if strings.Contains(xml, "<MEMBER_NAME>US</MEMBER_NAME>") {
			t.Fatalf("did not expect real dimension members in synthetic lookup:\n%s", xml)
		}
		if strings.Contains(xml, "<LEVEL_UNIQUE_NAME>"+datalimit.AllLevelUniqueName()+"</LEVEL_UNIQUE_NAME>") {
			t.Fatalf("children-of-All should return only leaf choices, not the hierarchy All member:\n%s", xml)
		}
	}
}

func TestDataLimitSelectedMemberSiblingsReturnTopNChoices(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": datalimit.DimensionUniqueName(),
			"HIERARCHY_UNIQUE_NAME": datalimit.HierarchyUniqueName(),
			"LEVEL_UNIQUE_NAME":     datalimit.LevelUniqueName(),
			"MEMBER_UNIQUE_NAME":    datalimit.LimitedMemberUniqueName(),
			"TREE_OP":               "2",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if backend.calls != 0 {
		t.Fatalf("expected sibling Data Limit lookup to avoid real dimension scans, got %d scans", backend.calls)
	}
	for _, choice := range datalimit.MemberChoices() {
		if !strings.Contains(xml, "<MEMBER_NAME>"+choice.Name+"</MEMBER_NAME>") {
			t.Fatalf("expected sibling %q in Data Limit response:\n%s", choice.Name, xml)
		}
	}
	if strings.Contains(xml, "<MEMBER_NAME>US</MEMBER_NAME>") {
		t.Fatalf("did not expect real dimension members in synthetic lookup:\n%s", xml)
	}
}

func TestDataLimitSelectedMemberLookupReturnsSelfOnly(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":          "Model",
			"LEVEL_UNIQUE_NAME":  datalimit.LevelUniqueName(),
			"MEMBER_UNIQUE_NAME": datalimit.LimitMemberUniqueName(2000),
			"TREE_OP":            "8",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if backend.calls != 0 {
		t.Fatalf("expected Data Limit current-member lookup to avoid real dimension scans, got %d scans", backend.calls)
	}
	assertDataLimitLeafSelfMember(t, xml, 2000)
}

func TestDataLimitSelectedLevelQualifiedMemberLookupReturnsSelfOnly(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	member := datalimit.LevelUniqueName() + ".&[" + datalimit.LimitMemberName(2000) + "]"
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":          "Model",
			"LEVEL_UNIQUE_NAME":  datalimit.LevelUniqueName(),
			"MEMBER_UNIQUE_NAME": member,
			"TREE_OP":            "8",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if backend.calls != 0 {
		t.Fatalf("expected Data Limit current-member lookup to avoid real dimension scans, got %d scans", backend.calls)
	}
	assertDataLimitLeafSelfMember(t, xml, 2000)
}

func TestDataLimitPlainCaptionCurrentMemberLookupReturnsSelfOnly(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":          "Model",
			"MEMBER_UNIQUE_NAME": datalimit.LimitMemberName(2000),
			"TREE_OP":            "8",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if backend.calls != 0 {
		t.Fatalf("expected Data Limit current-member lookup to avoid real dimension scans, got %d scans", backend.calls)
	}
	assertDataLimitLeafSelfMember(t, xml, 2000)
}

func TestDataLimitRepeatedPageFilterSelectionsReturnSelfOnly(t *testing.T) {
	for _, member := range []string{
		datalimit.AllMemberUniqueName(),
		datalimit.LimitMemberUniqueName(2000),
		datalimit.LimitMemberUniqueName(1000),
		datalimit.LimitMemberUniqueName(2000),
		datalimit.FullMemberUniqueName(),
	} {
		t.Run(member, func(t *testing.T) {
			backend := &discoverSearchLimitBackend{}
			h := NewHandler(sampleCatalog(), backend)
			out, err := h.Handle(Request{
				RequestType: "MDSCHEMA_MEMBERS",
				Restrictions: map[string]string{
					"CUBE_NAME":          "Model",
					"MEMBER_UNIQUE_NAME": member,
					"TREE_OP":            "8",
				},
				Properties: map[string]string{},
			})
			if err != nil {
				t.Fatalf("Handle returned error: %v", err)
			}
			xml := string(out)
			if backend.calls != 0 {
				t.Fatalf("expected Data Limit page-filter lookup to avoid real dimension scans, got %d scans", backend.calls)
			}
			assertDataLimitSelfMemberForSelection(t, xml, member)
		})
	}
}

func TestDataLimitSelectedMemberParentReturnsAllMember(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":          "Model",
			"MEMBER_UNIQUE_NAME": datalimit.LimitMemberUniqueName(2000),
			"TREE_OP":            "4",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if backend.calls != 0 {
		t.Fatalf("expected Data Limit parent lookup to avoid real dimension scans, got %d scans", backend.calls)
	}
	if !strings.Contains(xml, "<MEMBER_UNIQUE_NAME>"+datalimit.AllMemberUniqueName()+"</MEMBER_UNIQUE_NAME>") {
		t.Fatalf("expected Data Limit selected-member parent lookup to return All member:\n%s", xml)
	}
	if strings.Contains(xml, "<MEMBER_NAME>"+datalimit.LimitMemberName(2000)+"</MEMBER_NAME>") {
		t.Fatalf("did not expect leaf members in parent-only lookup response:\n%s", xml)
	}
}

func TestDataLimitAllMemberLookupReturnsSelfOnly(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":          "Model",
			"MEMBER_UNIQUE_NAME": datalimit.AllMemberUniqueName(),
			"TREE_OP":            "8",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if backend.calls != 0 {
		t.Fatalf("expected Data Limit All lookup to avoid real dimension scans, got %d scans", backend.calls)
	}
	if !strings.Contains(xml, "<MEMBER_UNIQUE_NAME>"+datalimit.AllMemberUniqueName()+"</MEMBER_UNIQUE_NAME>") {
		t.Fatalf("expected hierarchy All member in current-member lookup:\n%s", xml)
	}
	assertDataLimitAllSelfMember(t, xml)
}

func assertDataLimitMemberNames(t *testing.T, xml string, wantNames ...string) {
	t.Helper()
	if got := strings.Count(xml, "<MEMBER_NAME>"); got != len(wantNames) {
		t.Fatalf("expected exactly %d member rows, got %d:\n%s", len(wantNames), got, xml)
	}
	for _, name := range wantNames {
		if !strings.Contains(xml, "<MEMBER_NAME>"+name+"</MEMBER_NAME>") {
			t.Fatalf("expected member %q in response:\n%s", name, xml)
		}
	}
}

func assertDataLimitSelfMemberForSelection(t *testing.T, xml string, selected string) {
	t.Helper()
	if limit, ok := datalimit.MemberLimit(selected); ok {
		assertDataLimitLeafSelfMember(t, xml, limit)
		return
	}
	assertDataLimitAllSelfMember(t, xml)
}

func assertDataLimitAllSelfMember(t *testing.T, xml string) {
	t.Helper()
	assertDataLimitMemberNames(t, xml, datalimit.AllMemberName)
	for _, unexpected := range datalimit.MemberChoices() {
		if strings.Contains(xml, "<MEMBER_NAME>"+unexpected.Name+"</MEMBER_NAME>") {
			t.Fatalf("current-member All lookup must not return Data Limit leaf %q:\n%s", unexpected.Name, xml)
		}
	}
	for _, want := range []string{
		"<LEVEL_UNIQUE_NAME>" + datalimit.AllLevelUniqueName() + "</LEVEL_UNIQUE_NAME>",
		"<LEVEL_NUMBER>0</LEVEL_NUMBER>",
		"<MEMBER_NAME>" + datalimit.AllMemberName + "</MEMBER_NAME>",
		"<MEMBER_UNIQUE_NAME>" + datalimit.AllMemberUniqueName() + "</MEMBER_UNIQUE_NAME>",
		"<MEMBER_CAPTION>" + datalimit.AllMemberCaption() + "</MEMBER_CAPTION>",
		"<CHILDREN_CARDINALITY>5</CHILDREN_CARDINALITY>",
		"<PARENT_COUNT>0</PARENT_COUNT>",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("expected All self member field %q in response:\n%s", want, xml)
		}
	}
	if strings.Contains(xml, "<PARENT_UNIQUE_NAME>") {
		t.Fatalf("Data Limit All self lookup must not include a parent:\n%s", xml)
	}
}

func assertDataLimitLeafSelfMember(t *testing.T, xml string, limit int) {
	t.Helper()

	selectedName := datalimit.LimitMemberName(limit)
	assertDataLimitMemberNames(t, xml, selectedName)
	for _, unexpected := range append([]datalimit.MemberChoice{{Name: datalimit.AllMemberName}}, datalimit.MemberChoices()...) {
		if unexpected.Name == selectedName {
			continue
		}
		if strings.Contains(xml, "<MEMBER_NAME>"+unexpected.Name+"</MEMBER_NAME>") {
			t.Fatalf("current-member leaf lookup must not return sibling/parent %q:\n%s", unexpected.Name, xml)
		}
	}
	for _, want := range []string{
		"<LEVEL_UNIQUE_NAME>" + datalimit.LevelUniqueName() + "</LEVEL_UNIQUE_NAME>",
		"<LEVEL_NUMBER>1</LEVEL_NUMBER>",
		"<MEMBER_NAME>" + selectedName + "</MEMBER_NAME>",
		"<MEMBER_UNIQUE_NAME>" + strings.ReplaceAll(datalimit.LimitMemberUniqueName(limit), "&", "&amp;") + "</MEMBER_UNIQUE_NAME>",
		"<MEMBER_CAPTION>" + selectedName + "</MEMBER_CAPTION>",
		"<CHILDREN_CARDINALITY>0</CHILDREN_CARDINALITY>",
		"<PARENT_UNIQUE_NAME>" + datalimit.AllMemberUniqueName() + "</PARENT_UNIQUE_NAME>",
		"<PARENT_COUNT>1</PARENT_COUNT>",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("expected leaf self member field %q in response:\n%s", want, xml)
		}
	}
}

func assertDataLimitMemberOrder(t *testing.T, xml string, wantNames ...string) {
	t.Helper()
	lastIdx := -1
	for _, name := range wantNames {
		idx := strings.Index(xml, "<MEMBER_NAME>"+name+"</MEMBER_NAME>")
		if idx < 0 {
			t.Fatalf("expected member %q in Data Limit member order:\n%s", name, xml)
		}
		if idx <= lastIdx {
			t.Fatalf("expected Data Limit members in order %v:\n%s", wantNames, xml)
		}
		lastIdx = idx
	}
}

func TestDataLimitMemberPropertiesSupportExcelPageFilterRequest(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_PROPERTIES",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"HIERARCHY_UNIQUE_NAME": datalimit.HierarchyUniqueName(),
			"LEVEL_UNIQUE_NAME":     datalimit.LevelUniqueName(),
			"PROPERTY_TYPE":         "1",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if backend.calls != 0 {
		t.Fatalf("expected Data Limit property lookup to avoid real dimension scans, got %d scans", backend.calls)
	}
	for _, want := range []string{"KEY0", "NAME", "MEMBER_VALUE"} {
		if !strings.Contains(xml, "<PROPERTY_NAME>"+want+"</PROPERTY_NAME>") {
			t.Fatalf("expected property %q in Data Limit response:\n%s", want, xml)
		}
	}
	if !strings.Contains(xml, "<PROPERTY_TYPE>1</PROPERTY_TYPE>") {
		t.Fatalf("expected member PROPERTY_TYPE=1 rows:\n%s", xml)
	}
}

func TestBroadDataLimitMemberRequestDoesNotScanRealDimensions(t *testing.T) {
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME": "Model",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if backend.calls != 0 {
		t.Fatalf("expected broad Data Limit lookup to avoid real dimension scans, got %d scans", backend.calls)
	}
	if !strings.Contains(xml, "<MEMBER_NAME>"+datalimit.LimitedMemberName+"</MEMBER_NAME>") ||
		!strings.Contains(xml, "<MEMBER_NAME>"+datalimit.FullMemberName+"</MEMBER_NAME>") {
		t.Fatalf("expected Data Limit choices in broad response:\n%s", xml)
	}
	if strings.Count(xml, "<MEMBER_NAME>"+datalimit.AllMemberName+"</MEMBER_NAME>") != 1 {
		t.Fatalf("expected exactly one hierarchy All member and no duplicate leaf All choice:\n%s", xml)
	}
	if strings.Contains(xml, "<MEMBER_NAME>US</MEMBER_NAME>") {
		t.Fatalf("did not expect real dimension members in broad synthetic lookup:\n%s", xml)
	}
}

func TestSchemaHierarchiesUsesExcelFilterFriendlyAttributeMetadata(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_HIERARCHIES",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Geography].[Country]",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	for _, want := range []string{
		"<HIERARCHY_UNIQUE_NAME>[Geography].[Country]</HIERARCHY_UNIQUE_NAME>",
		"<STRUCTURE>2</STRUCTURE>",
		"<HIERARCHY_ORIGIN>2</HIERARCHY_ORIGIN>",
		"<INSTANCE_SELECTION>2</INSTANCE_SELECTION>",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("expected %q in hierarchy metadata:\n%s", want, xml)
		}
	}
}

func TestSchemaHierarchiesMatchesMultiValueRestrictions(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_HIERARCHIES",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Other]\n[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Other].[Value]\n[Geography].[Country]",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "<HIERARCHY_UNIQUE_NAME>[Geography].[Country]</HIERARCHY_UNIQUE_NAME>") {
		t.Fatalf("expected multi-value restrictions to match Country hierarchy:\n%s", xml)
	}
}

func TestSchemaMembersExactEmptyMemberFilter(t *testing.T) {
	backend := &discoverExactEmptyBackend{}
	h := NewHandler(sampleCatalog(), backend)
	out, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Geography].[Country]",
			"LEVEL_UNIQUE_NAME":     "[Geography].[Country].[Country]",
			"MEMBER_UNIQUE_NAME":    "[Geography].[Country].&[]",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if backend.exactMode != "exact" || backend.exactTerm != "" {
		t.Fatalf("expected exact empty lookup, mode=%q term=%q", backend.exactMode, backend.exactTerm)
	}
	xml := string(out)
	if !strings.Contains(xml, "<MEMBER_UNIQUE_NAME>[Geography].[Country].&amp;[]</MEMBER_UNIQUE_NAME>") {
		t.Fatalf("expected empty-string member in exact response:\n%s", xml)
	}
}

func TestMDSchemaCubesRespectsStableTimestampEnv(t *testing.T) {
	t.Setenv("PIV_LAST_SCHEMA_UPDATE", "2030-12-31T12:34:56")
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType:  "MDSCHEMA_CUBES",
		Restrictions: map[string]string{"CUBE_NAME": "Model"},
		Properties:   map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "2030-12-31T12:34:56") {
		t.Fatalf("expected env-provided schema timestamp, got: %s", xml)
	}
}

func TestNormalizeTypedValueDoubleKeepsDecimalSuffix(t *testing.T) {
	if got := normalizeTypedValue("xsd:double", "1"); got != "1.0" {
		t.Fatalf("expected 1.0, got %q", got)
	}
	if got := normalizeTypedValue("xsd:double", "2.5"); got != "2.5" {
		t.Fatalf("expected 2.5, got %q", got)
	}
}

func TestSchemaMembersUsesConfiguredSearchLimit(t *testing.T) {
	t.Setenv("PIV_MEMBER_SEARCH_LIMIT", "37")
	backend := &discoverSearchLimitBackend{}
	h := NewHandler(sampleCatalog(), backend)
	_, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Geography].[Country]",
			"LEVEL_UNIQUE_NAME":     "[Geography].[Country].[Country]",
			"MEMBER_NAME":           "U",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if backend.lastMode != "prefix" {
		t.Fatalf("expected prefix search mode, got %q", backend.lastMode)
	}
	if backend.lastTerm != "U" {
		t.Fatalf("expected search term U, got %q", backend.lastTerm)
	}
	if backend.lastLimit != 37 {
		t.Fatalf("expected search limit 37, got %d", backend.lastLimit)
	}
}

func TestSchemaMembersUsesDistinctValuesForLowCardinality(t *testing.T) {
	t.Setenv("PIV_MEMBER_LOW_CARDINALITY_MAX", "10")
	t.Setenv("PIV_MEMBER_HIGH_CARDINALITY_MAX", "20")
	backend := &discoverCardinalityBackend{approxCount: 5}
	h := NewHandler(sampleCatalog(), backend)
	_, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Geography].[Country]",
			"LEVEL_UNIQUE_NAME":     "[Geography].[Country].[Country]",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if backend.distinctCalls == 0 {
		t.Fatalf("expected low-cardinality path to call GetDistinctValues")
	}
	if backend.topCalls != 0 {
		t.Fatalf("did not expect low-cardinality path to call GetTopDistinctValues")
	}
}

func TestSchemaMembersUsesTopDistinctValuesForMidCardinality(t *testing.T) {
	t.Setenv("PIV_MEMBER_LOW_CARDINALITY_MAX", "2")
	t.Setenv("PIV_MEMBER_HIGH_CARDINALITY_MAX", "10")
	t.Setenv("PIV_MEMBER_MID_CARDINALITY_TOP_LIMIT", "7")
	backend := &discoverCardinalityBackend{approxCount: 5}
	h := NewHandler(sampleCatalog(), backend)
	_, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Geography].[Country]",
			"LEVEL_UNIQUE_NAME":     "[Geography].[Country].[Country]",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if backend.topCalls == 0 {
		t.Fatalf("expected mid-cardinality path to call GetTopDistinctValues")
	}
	if backend.topLimitUsed != 7 {
		t.Fatalf("expected top-distinct limit 7, got %d", backend.topLimitUsed)
	}
}

func TestSchemaMembersSkipsPreloadForHighCardinality(t *testing.T) {
	t.Setenv("PIV_MEMBER_LOW_CARDINALITY_MAX", "2")
	t.Setenv("PIV_MEMBER_HIGH_CARDINALITY_MAX", "4")
	backend := &discoverCardinalityBackend{approxCount: 10}
	h := NewHandler(sampleCatalog(), backend)
	_, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Geography].[Country]",
			"LEVEL_UNIQUE_NAME":     "[Geography].[Country].[Country]",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if backend.distinctCalls != 0 {
		t.Fatalf("did not expect high-cardinality path to call GetDistinctValues")
	}
	if backend.topCalls != 0 {
		t.Fatalf("did not expect high-cardinality path to call GetTopDistinctValues")
	}
}

func TestSchemaMembersCachesLowCardinalityDistinctValues(t *testing.T) {
	t.Setenv("PIV_MEMBER_LOW_CARDINALITY_MAX", "10")
	t.Setenv("PIV_MEMBER_HIGH_CARDINALITY_MAX", "20")
	backend := &discoverCardinalityBackend{approxCount: 5}
	h := NewHandler(sampleCatalog(), backend)
	req := Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Geography].[Country]",
			"LEVEL_UNIQUE_NAME":     "[Geography].[Country].[Country]",
		},
		Properties: map[string]string{},
	}
	if _, err := h.Handle(req); err != nil {
		t.Fatalf("first Handle returned error: %v", err)
	}
	if _, err := h.Handle(req); err != nil {
		t.Fatalf("second Handle returned error: %v", err)
	}
	if backend.approxCalls != 1 {
		t.Fatalf("expected one approx-cardinality backend call, got %d", backend.approxCalls)
	}
	if backend.distinctCalls != 1 {
		t.Fatalf("expected one distinct-values backend call, got %d", backend.distinctCalls)
	}
}

func TestPreloadDistinctValuesWarmsLowCardinalityLevels(t *testing.T) {
	t.Setenv("PIV_MEMBER_LOW_CARDINALITY_MAX", "10")
	t.Setenv("PIV_MEMBER_HIGH_CARDINALITY_MAX", "20")
	backend := &discoverCardinalityBackend{approxCount: 5}
	h := NewHandler(sampleCatalog(), backend)

	warmed := h.PreloadDistinctValues()
	if warmed != 1 {
		t.Fatalf("expected one warmed level cache, got %d", warmed)
	}
	if backend.approxCalls != 1 {
		t.Fatalf("expected one approx-cardinality call during preload, got %d", backend.approxCalls)
	}
	if backend.distinctCalls != 1 {
		t.Fatalf("expected one distinct-values call during preload, got %d", backend.distinctCalls)
	}

	_, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Geography].[Country]",
			"LEVEL_UNIQUE_NAME":     "[Geography].[Country].[Country]",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if backend.distinctCalls != 1 {
		t.Fatalf("expected preloaded distinct cache reuse, got %d backend calls", backend.distinctCalls)
	}
}

func TestPreloadDistinctValuesWarmsMidCardinalityTopMembers(t *testing.T) {
	t.Setenv("PIV_MEMBER_LOW_CARDINALITY_MAX", "2")
	t.Setenv("PIV_MEMBER_HIGH_CARDINALITY_MAX", "10")
	t.Setenv("PIV_MEMBER_MID_CARDINALITY_TOP_LIMIT", "7")
	backend := &discoverCardinalityBackend{approxCount: 5}
	h := NewHandler(sampleCatalog(), backend)

	warmed := h.PreloadDistinctValues()
	if warmed != 1 {
		t.Fatalf("expected one warmed top-member cache, got %d", warmed)
	}
	if backend.topCalls != 1 {
		t.Fatalf("expected one top-distinct preload call, got %d", backend.topCalls)
	}
	if backend.topLimitUsed != 7 {
		t.Fatalf("expected top-distinct limit 7, got %d", backend.topLimitUsed)
	}

	_, err := h.Handle(Request{
		RequestType: "MDSCHEMA_MEMBERS",
		Restrictions: map[string]string{
			"CUBE_NAME":             "Model",
			"DIMENSION_UNIQUE_NAME": "[Geography]",
			"HIERARCHY_UNIQUE_NAME": "[Geography].[Country]",
			"LEVEL_UNIQUE_NAME":     "[Geography].[Country].[Country]",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if backend.topCalls != 1 {
		t.Fatalf("expected preloaded top-member cache reuse, got %d backend calls", backend.topCalls)
	}
}

func TestDiscoverPropertiesParitiesPowerBIShape(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType:  "DISCOVER_PROPERTIES",
		Restrictions: map[string]string{},
		Properties:   map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "<PropertyName>ProviderName</PropertyName>") {
		t.Fatalf("expected ProviderName discover property in payload")
	}
	if !strings.Contains(xml, "<PropertyName>Catalog</PropertyName>") {
		t.Fatalf("expected Catalog discover property in payload")
	}
	if !strings.Contains(xml, "<Value>auto</Value>") {
		t.Fatalf("expected catalog-backed value in discover properties payload")
	}
}

func TestDiscoverPropertiesRestrictionFiltersByPropertyName(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType: "DISCOVER_PROPERTIES",
		Restrictions: map[string]string{
			"PropertyName": "ProviderName",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "<PropertyName>ProviderName</PropertyName>") {
		t.Fatalf("expected ProviderName in filtered discover properties payload")
	}
	if strings.Contains(xml, "<PropertyName>Catalog</PropertyName>") {
		t.Fatalf("did not expect Catalog when filtering by ProviderName")
	}
}

func TestDiscoverPropertiesMultiValueRestriction(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType: "DISCOVER_PROPERTIES",
		Restrictions: map[string]string{
			"PropertyName": "DbpropMsmdSubQueries\nDbpropMsmdOptimizeResponse",
		},
		Properties: map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "<PropertyName>DbpropMsmdSubQueries</PropertyName>") {
		t.Fatalf("expected DbpropMsmdSubQueries in multi-value discover properties payload")
	}
	if !strings.Contains(xml, "<PropertyName>DbpropMsmdOptimizeResponse</PropertyName>") {
		t.Fatalf("expected DbpropMsmdOptimizeResponse in multi-value discover properties payload")
	}
	if strings.Contains(xml, "<PropertyName>Catalog</PropertyName>") {
		t.Fatalf("did not expect Catalog when filtering by multi-value restriction")
	}
}

func TestDiscoverSchemaRowsetsIncludesNestedRestrictionElements(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType:  "DISCOVER_SCHEMA_ROWSETS",
		Restrictions: map[string]string{},
		Properties:   map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "<SchemaName>MDSCHEMA_CUBES</SchemaName>") {
		t.Fatalf("expected MDSCHEMA_CUBES schema rowset entry")
	}
	if !strings.Contains(xml, "<Restrictions><Name>CATALOG_NAME</Name><Type>xsd:string</Type></Restrictions>") {
		t.Fatalf("expected nested Restrictions entries in schema-rowsets response")
	}
}

func TestDiscoverSchemaRowsetsResponseIsNamespaceWellFormed(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType:  "DISCOVER_SCHEMA_ROWSETS",
		Restrictions: map[string]string{},
		Properties:   map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	decoder := xml.NewDecoder(bytes.NewReader(out))
	for {
		if _, err := decoder.Token(); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("DISCOVER_SCHEMA_ROWSETS response is not namespace-well-formed: %v\n%s", err, string(out))
		}
	}
	if !strings.Contains(string(out), `xmlns:xsd="http://www.w3.org/2001/XMLSchema"`) {
		t.Fatalf("expected xsd namespace declaration in schema-rowsets response")
	}
}

func TestDiscoverMissingRequestTypeReturnsEmptyDiscoverRowset(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	out, err := h.Handle(Request{
		RequestType:  "",
		Restrictions: map[string]string{},
		Properties:   map[string]string{},
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	xml := string(out)
	if !strings.Contains(xml, "<DiscoverResponse ") {
		t.Fatalf("expected discover envelope for missing request type")
	}
	if !strings.Contains(xml, `<xsd:complexType name="row"><xsd:sequence></xsd:sequence></xsd:complexType>`) {
		t.Fatalf("expected empty row schema for missing request type")
	}
	if strings.Contains(xml, "<SOAP-ENV:Fault>") {
		t.Fatalf("did not expect SOAP fault for missing request type")
	}
}

func TestDiscoverRequestTypeCaseAndWhitespaceMatchPythonSemantics(t *testing.T) {
	h := NewHandler(sampleCatalog(), &discoverBackendStub{})
	cases := []struct {
		name        string
		requestType string
	}{
		{
			name:        "lowercase discover properties treated as unknown",
			requestType: "discover_properties",
		},
		{
			name:        "padded discover schema rowsets treated as unknown",
			requestType: "  DISCOVER_SCHEMA_ROWSETS  ",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := h.Handle(Request{
				RequestType:  tc.requestType,
				Restrictions: map[string]string{},
				Properties:   map[string]string{},
			})
			if err != nil {
				t.Fatalf("Handle returned error: %v", err)
			}
			xml := string(out)
			if !strings.Contains(xml, `name="Name" type="xsd:string"`) {
				t.Fatalf("expected unknown-request Name schema fallback for requestType=%q", tc.requestType)
			}
			if strings.Contains(xml, "<PropertyName>") || strings.Contains(xml, "<SchemaName>") {
				t.Fatalf("did not expect typed discover rowset body for requestType=%q", tc.requestType)
			}
		})
	}
}
