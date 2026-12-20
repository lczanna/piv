package server

import (
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestEndpointReplayFixturePack posts every recorded request in
// testdata/replay_fixtures to a running `piv serve testdata/sample_sales.csv`
// and checks each answer for the tokens Excel relies on. CI starts the server
// and sets PIV_SERVER_URL; without it the test is skipped.
func TestEndpointReplayFixturePack(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("PIV_SERVER_URL"))
	if url == "" {
		t.Skip("PIV_SERVER_URL not set")
	}

	fixtures, err := filepath.Glob(filepath.Join("..", "..", "testdata", "replay_fixtures", "*.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(fixtures) == 0 {
		t.Fatal("no replay fixtures found")
	}
	sort.Strings(fixtures)

	expectedTokens := map[string][]string{
		"req_001_dbschema_catalogs.xml":                   {"DiscoverResponse", "CATALOG_NAME"},
		"req_002_mdschema_cubes.xml":                      {"DiscoverResponse", "CUBE_NAME"},
		"req_003_execute_tabular.xml":                     {"ExecuteResponse", "_Measures___Row_Count_"},
		"req_004_mdschema_dimensions.xml":                 {"DiscoverResponse", "DIMENSION_UNIQUE_NAME"},
		"req_005_mdschema_hierarchies.xml":                {"DiscoverResponse", "HIERARCHY_UNIQUE_NAME"},
		"req_006_mdschema_levels.xml":                     {"DiscoverResponse", "LEVEL_UNIQUE_NAME"},
		"req_007_mdschema_measures.xml":                   {"DiscoverResponse", "MEASURE_UNIQUE_NAME"},
		"req_008_execute_unknown_cube.xml":                {"Fault", "Unknown cube: Missing Cube"},
		"req_009_execute_native.xml":                      {"ExecuteResponse", "SlicerAxis"},
		"req_010_begin_session_discover.xml":              {"DiscoverResponse", `SessionId="`},
		"req_011_reuse_session_discover.xml":              {"DiscoverResponse", `SessionId="ABC-123"`},
		"req_012_execute_rows_all.xml":                    {"ExecuteResponse", "[Sample Sales].[product_category].[All]"},
		"req_013_rows_only_members.xml":                   {"ExecuteResponse", "[Measures].[__PivotExists]"},
		"req_014_execute_probe_cchildren.xml":             {"ExecuteResponse", "[Measures].[__PivotExists]"},
		"req_015_execute_probe_drill_crossjoin_a.xml":     {"ExecuteResponse", `Axis name="Axis1"`},
		"req_016_execute_probe_drill_crossjoin_b.xml":     {"ExecuteResponse", "CellData"},
		"req_017_execute_probe_drill_columns.xml":         {"ExecuteResponse", "CellData"},
		"req_018_execute_probe_drill_crossjoin_c.xml":     {"ExecuteResponse", `Axis name="Axis1"`},
		"req_019_discover_properties.xml":                 {"DiscoverResponse", "PropertyName", "Catalog"},
		"req_020_discover_schema_rowsets.xml":             {"DiscoverResponse", "SchemaName", "MDSCHEMA_CUBES"},
		"req_021_execute_dmv_discover_properties.xml":     {"ExecuteResponse", "PropertyName", "Catalog"},
		"req_022_fault_unknown_action.xml":                {"Fault", "Unknown XMLA request"},
		"req_023_fault_invalid_xml.xml":                   {"Fault", "invalid XMLA request"},
		"req_024_discover_datasources.xml":                {"DiscoverResponse", "DataSourceName", "piv-server"},
		"req_025_discover_csdl_metadata.xml":              {"DiscoverResponse", "edmx:Edmx", "EntityType"},
		"req_026_mdschema_members.xml":                    {"DiscoverResponse", "MEMBER_UNIQUE_NAME", "MEMBER_NAME"},
		"req_027_mdschema_properties.xml":                 {"DiscoverResponse", "PROPERTY_NAME", "MEMBER_VALUE"},
		"req_028_mdschema_measuregroups.xml":              {"DiscoverResponse", "MEASUREGROUP_NAME"},
		"req_029_mdschema_measuregroup_dimensions.xml":    {"DiscoverResponse", "MEASUREGROUP_NAME", "DIMENSION_GRANULARITY"},
		"req_030_begin_get_session_token_discover.xml":    {"DiscoverResponse", `SessionId="`, "CATALOG_NAME"},
		"req_031_fault_missing_body.xml":                  {"Fault", "Unknown XMLA request"},
		"req_032_fault_discover_missing_request_type.xml": {"DiscoverResponse", `name="row"`},
		"req_033_execute_missing_command.xml":             {"ExecuteResponse", "SlicerAxis", "FORMAT_STRING"},
		"req_034_execute_empty_statement.xml":             {"ExecuteResponse", "SlicerAxis", "FORMAT_STRING"},
		"req_035_execute_no_properties.xml":               {"ExecuteResponse", "SlicerAxis", "FORMAT_STRING"},
		"req_036_discover_unknown_request_type.xml":       {"DiscoverResponse", `name="row"`},
		"req_037_soap_body_text.xml":                      {"Fault", "Unknown XMLA request"},
		"req_038_execute_crossjoin_measures_middle.xml":   {"ExecuteResponse", "SlicerAxis", "__PivotExists"},
		"req_039_execute_mixed_rows_columns_layout.xml":   {"ExecuteResponse", "SlicerAxis", "__PivotExists"},
		"req_040_execute_tuple_multi_dim_rows.xml":        {"ExecuteResponse", "SlicerAxis", "__PivotExists"},
		"req_041_discover_enumerators.xml":                {"DiscoverResponse", "EnumName"},
		"req_042_discover_keywords.xml":                   {"DiscoverResponse", "Keyword"},
		"req_043_discover_literals.xml":                   {"DiscoverResponse", "LiteralName", "LiteralNameEnumValue"},
		"req_044_dbschema_tables.xml":                     {"DiscoverResponse", "TABLE_CATALOG", "TABLE_OLAP_TYPE"},
		"req_045_mdschema_sets.xml":                       {"DiscoverResponse", "SET_NAME", "SET_EVALUATION_CONTEXT"},
		"req_046_mdschema_kpis.xml":                       {"DiscoverResponse", "KPI_NAME", "KPI_CURRENT_TIME_MEMBER"},
		"req_047_mdschema_actions.xml":                    {"DiscoverResponse", "ACTION_NAME", "ACTION_TYPE"},
		"req_048_mdschema_functions.xml":                  {"DiscoverResponse", "FUNCTION_NAME", "ORIGIN"},
		"req_049_mdschema_input_datasources.xml":          {"DiscoverResponse", "DATASOURCE_NAME", "DATASOURCE_TYPE"},
		"req_050_dbschema_columns.xml":                    {"DiscoverResponse", "TABLE_NAME", "COLUMN_OLAP_TYPE"},
		"req_051_dbschema_provider_types.xml":             {"DiscoverResponse", "DATA_TYPE", "BEST_MATCH"},
		"req_052_discover_instances.xml":                  {"DiscoverResponse", "INSTANCE_NAME"},
		"req_053_discover_xml_metadata.xml":               {"DiscoverResponse", "DatabaseID", "ModifiedAfter"},
		"req_054_discover_lowercase_type.xml":             {"DiscoverResponse", `name="Name"`},
		"req_055_execute_dmv_bracket_where.xml":           {"ExecuteResponse", "PropertyName", "ProviderName"},
		"req_056_execute_dmv_lowercase_select.xml":        {"ExecuteResponse", "PropertyName", "Catalog"},
		"req_057_begin_session_with_existing_session.xml": {"DiscoverResponse", `SessionId="`, "CATALOG_NAME"},
		"req_058_session_header_without_id.xml":           {"DiscoverResponse", "CATALOG_NAME"},
		"req_059_unknown_xmla_action.xml":                 {"Fault", "Unknown XMLA request"},
		"req_060_execute_empty_command_node.xml":          {"ExecuteResponse", "SlicerAxis", "FORMAT_STRING"},
		"req_061_discover_trimmed_request_type.xml":       {"DiscoverResponse", `name="Name"`},
		"req_062_execute_begin_session.xml":               {"ExecuteResponse", `SessionId="`, "SlicerAxis", "FORMAT_STRING"},
		"req_063_discover_properties_catalog.xml":         {"DiscoverResponse", `SessionId="`, "PropertyName", "Catalog"},
		"req_064_discover_properties_multi.xml":           {"DiscoverResponse", `SessionId="`, "ProviderName", "ProviderVersion", "StateSupport"},
		"req_065_discover_schema_rowsets_session.xml":     {"DiscoverResponse", `SessionId="`, "SchemaName", "MDSCHEMA_CUBES"},
		"req_066_mdschema_cubes_session.xml":              {"DiscoverResponse", `SessionId="`, "CUBE_NAME", "Sample Sales"},
	}
	noMeasureSlicer := map[string]bool{
		"req_038_execute_crossjoin_measures_middle.xml": true,
		"req_039_execute_mixed_rows_columns_layout.xml": true,
		"req_040_execute_tuple_multi_dim_rows.xml":      true,
	}

	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableCompression: true}}
	for _, path := range fixtures {
		name := filepath.Base(path)
		tokens, ok := expectedTokens[name]
		if !ok {
			t.Errorf("missing assertions for fixture: %s", name)
			continue
		}
		payload, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Post(url, "text/xml", bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		body := string(raw)
		for _, token := range tokens {
			if !strings.Contains(body, token) {
				t.Errorf("%s: missing token %q", name, token)
			}
		}
		if noMeasureSlicer[name] {
			hierarchies := slicerAxisHierarchies(raw)
			if len(hierarchies) == 0 {
				t.Errorf("%s: expected slicer axis members", name)
			}
			for _, h := range hierarchies {
				if h == "[Measures]" {
					t.Errorf("%s: unexpected [Measures] member in SlicerAxis %v", name, hierarchies)
				}
			}
		}
	}
}

// slicerAxisHierarchies returns the Hierarchy attribute of every Member on the
// MDDataSet axis named SlicerAxis.
func slicerAxisHierarchies(body []byte) []string {
	const mddataset = "urn:schemas-microsoft-com:xml-analysis:mddataset"
	dec := xml.NewDecoder(bytes.NewReader(body))
	var out []string
	depth, slicerDepth := 0, -1
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		switch el := tok.(type) {
		case xml.StartElement:
			depth++
			if el.Name.Space != mddataset {
				continue
			}
			if el.Name.Local == "Axis" && slicerDepth < 0 {
				for _, a := range el.Attr {
					if a.Name.Local == "name" && a.Value == "SlicerAxis" {
						slicerDepth = depth
					}
				}
			}
			if el.Name.Local == "Member" && slicerDepth >= 0 {
				for _, a := range el.Attr {
					if a.Name.Local == "Hierarchy" {
						out = append(out, a.Value)
					}
				}
			}
		case xml.EndElement:
			if depth == slicerDepth {
				slicerDepth = -1
			}
			depth--
		}
	}
}
