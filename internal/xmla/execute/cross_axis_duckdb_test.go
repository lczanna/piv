//go:build duckdb
// +build duckdb

package execute

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"piv/internal/datalimit"
	"piv/internal/infer"
	"piv/internal/model"
	sqlbackend "piv/internal/sql"
)

// newCrimesFixture builds the production-inferred model over a real DuckDB
// table shaped like the Chicago crimes layout that Excel drives: three string
// hierarchies, one boolean hierarchy, and numeric columns that double as SUM
// measures.
func newCrimesFixture(t *testing.T) (*Handler, sqlbackend.Backend) {
	t.Helper()
	backend, err := sqlbackend.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatalf("NewBackend error: %v", err)
	}
	t.Cleanup(func() {
		if closer, ok := backend.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
	})
	if _, err := backend.Execute(`
		CREATE TABLE crimes AS
		SELECT
			'Desc ' || lpad(((i % 8) + 1)::VARCHAR, 2, '0') AS "Description",
			'District ' || ((i % 4) + 1) AS "District",
			'Loc ' || ((i % 5) + 1) AS "Location Description",
			(i % 2) = 0 AS "Domestic",
			1 + (i % 50) AS "Ward"
		FROM range(400) t(i)`); err != nil {
		t.Fatalf("create crimes table: %v", err)
	}
	cfg, err := infer.NewModelBuilder(backend, "duckdb", ":memory:").Build("crimes", "auto")
	if err != nil {
		t.Fatalf("infer model: %v", err)
	}
	return NewHandler(cfg, backend), backend
}

// newCrimesAggFixture mirrors the inferred model shape but declares one
// measure per aggregation kind, since inference only emits COUNT and SUM.
// Fixture math (ward = 1+(i%50) over 400 rows): COUNT 400, SUM 10200,
// AVG 25.5, MIN 1, MAX 50, DISTINCTCOUNT 50.
func newCrimesAggFixture(t *testing.T) *Handler {
	t.Helper()
	backend, err := sqlbackend.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatalf("NewBackend error: %v", err)
	}
	t.Cleanup(func() {
		if closer, ok := backend.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
	})
	if _, err := backend.Execute(`
		CREATE TABLE crimes AS
		SELECT
			'Desc ' || lpad(((i % 8) + 1)::VARCHAR, 2, '0') AS "Description",
			'District ' || ((i % 4) + 1) AS "District",
			(i % 2) = 0 AS "Domestic",
			1 + (i % 50) AS "Ward"
		FROM range(400) t(i)`); err != nil {
		t.Fatalf("create crimes table: %v", err)
	}
	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{{
			Name: "Crimes",
			Source: model.SourceConfig{DuckDB: map[string]any{
				"path":  ":memory:",
				"table": "crimes",
			}},
			Measures: []model.MeasureConfig{
				{Name: "Row Count", Column: "*", Aggregation: "count", Visible: true},
				{Name: "Avg Ward", Column: "Ward", Aggregation: "avg", Visible: true},
				{Name: "Min Ward", Column: "Ward", Aggregation: "min", Visible: true},
				{Name: "Max Ward", Column: "Ward", Aggregation: "max", Visible: true},
				{Name: "Ward Values", Column: "Ward", Aggregation: "distinctcount", Visible: true},
			},
			Dimensions: []model.DimensionConfig{{
				Name: "Crimes",
				Type: "regular",
				Hierarchy: []model.LevelConfig{
					{Name: "Description", Column: "Description", Visible: true},
					{Name: "District", Column: "District", Visible: true},
					{Name: "Domestic", Column: "Domestic", Visible: true},
				},
			}},
		}},
	}
	return NewHandler(cfg, backend)
}

// TestNonAdditiveMeasureMatrix exercises AVG, MIN, MAX, and DISTINCTCOUNT
// under the Data Limit cap across row depths and an optional column axis,
// asserting axis structure and exact grand totals end to end.
func TestNonAdditiveMeasureMatrix(t *testing.T) {
	measures := map[string]string{
		"Avg Ward":    "25.5",
		"Min Ward":    "1",
		"Max Ward":    "50",
		"Ward Values": "50",
	}
	rowFieldSets := [][]string{
		{"Description"},
		{"Description", "District"},
	}
	colFields := []string{"", "Domestic"}
	limits := []string{"5", "100000"}

	for _, limit := range limits {
		for _, rowFields := range rowFieldSets {
			for _, colField := range colFields {
				for measure, wantTotal := range measures {
					name := fmt.Sprintf("limit=%s rows=%s cols=%s measure=%s",
						limit, strings.Join(rowFields, ">"), orDash(colField), measure)
					t.Run(name, func(t *testing.T) {
						t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", limit)
						h := newCrimesAggFixture(t)
						statement := buildExcelLayoutStatement("Crimes", rowFields, colField, measure, "")
						xml := renderNativeText(t, h, statement)

						axis0 := axisXMLByName(t, xml, "Axis0")
						axis1 := axisXMLByName(t, xml, "Axis1")
						wantCols := []string{}
						if colField != "" {
							wantCols = []string{"[Crimes].[" + colField + "]"}
						}
						colTuples := assertAxisShape(t, axis0, "Axis0", wantCols)
						wantRows := make([]string, 0, len(rowFields))
						for _, field := range rowFields {
							wantRows = append(wantRows, "[Crimes].["+field+"]")
						}
						rowTuples := assertAxisShape(t, axis1, "Axis1", wantRows)
						if rowTuples == 0 || colTuples == 0 {
							t.Fatalf("expected tuples on both axes, got axis0=%d axis1=%d", colTuples, rowTuples)
						}
						if limit == "5" {
							if !strings.Contains(axis1, "Others (") {
								t.Fatalf("expected an Others row under the active cap:\n%s", axis1)
							}
							if strings.Contains(axis1, "Others (about") {
								t.Fatalf("SQL-derived hidden counts must not be approximate:\n%s", axis1)
							}
						}
						values := regexp.MustCompile(`<Value[^>]*>([^<]+)</Value>`).FindAllStringSubmatch(xml, -1)
						flat := make([]string, 0, len(values))
						for _, v := range values {
							flat = append(flat, v[1])
						}
						if !strings.Contains(xml, ">"+wantTotal+"<") {
							t.Fatalf("expected grand total %s for %s; cell values=%v", wantTotal, measure, flat)
						}
						// Every cell of every measure kind is bounded by the
						// Ward domain [1,50]: averages, minimums, maximums,
						// and distinct counts alike. Out-of-range cells mean a
						// builder aggregated the wrong quantity.
						for _, raw := range flat {
							n, err := strconv.ParseFloat(raw, 64)
							if err != nil {
								t.Fatalf("non-numeric cell %q for %s", raw, measure)
							}
							if n < 1 || n > 50 {
								t.Fatalf("cell value %v out of Ward domain [1,50] for %s; cells=%v", n, measure, flat)
							}
						}
					})
				}
			}
		}
	}
}

func TestCappedColumnGrandTotalAndOthersMatchFacts(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "5")
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_COLUMNS", "5")
	for measure, op := range map[string]string{"Avg Ward": "AVG", "Min Ward": "MIN", "Max Ward": "MAX", "Ward Values": "COUNT(DISTINCT"} {
		t.Run(measure, func(t *testing.T) {
			h := newCrimesAggFixture(t)
			body := renderNativeText(t, h, buildExcelLayoutStatement("Crimes", []string{"Domestic"}, "Description", measure, ""))
			axis := axisXMLByName(t, body, "Axis0")
			captions := regexp.MustCompile(`<Caption>(Desc [0-9]+)</Caption>`).FindAllStringSubmatch(axis, -1)
			if len(captions) != 5 || !strings.Contains(axis, "Others (") {
				t.Fatalf("unexpected capped column axis %s", axis)
			}
			visible := make([]string, 0, len(captions))
			for _, c := range captions {
				visible = append(visible, "'"+c[1]+"'")
			}
			expr := op + "(Ward)"
			if op == "COUNT(DISTINCT" {
				expr = "COUNT(DISTINCT Ward)"
			}
			for ord, where := range map[int]string{0: "", len(visible) + 1: " WHERE Description NOT IN (" + strings.Join(visible, ",") + ")"} {
				facts, err := h.Backend.Execute("SELECT " + expr + " AS v FROM crimes" + where)
				if err != nil {
					t.Fatal(err)
				}
				m := regexp.MustCompile(fmt.Sprintf(`<Cell CellOrdinal="%d"><Value[^>]*>([^<]+)</Value>`, ord)).FindStringSubmatch(body)
				if len(m) != 2 {
					t.Fatalf("missing ordinal %d", ord)
				}
				got, err := strconv.ParseFloat(m[1], 64)
				want, parseErr := strconv.ParseFloat(fmt.Sprint(facts[0]["v"]), 64)
				if err != nil || parseErr != nil || got != want {
					t.Fatalf("ordinal %d got %v want %v", ord, m, facts)
				}
			}
		})
	}
}

func excelDrilldownSet(cube string, hierarchy string) string {
	return fmt.Sprintf(
		"Hierarchize({DrilldownLevel({[%s].[%s].[All]},,,INCLUDE_CALC_MEMBERS)}) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME,[%s].[%s]KEY0,[%s].[%s]NAME,[%s].[%s]MEMBER_VALUE",
		cube, hierarchy, cube, hierarchy, cube, hierarchy, cube, hierarchy,
	)
}

func excelDrilldownSetNoProps(cube string, hierarchy string) string {
	return fmt.Sprintf("Hierarchize({DrilldownLevel({[%s].[%s].[All]},,,INCLUDE_CALC_MEMBERS)})", cube, hierarchy)
}

var memberOpenRE = regexp.MustCompile(`<Member Hierarchy="([^"]+)">`)

func axisMemberHierarchies(t *testing.T, axisXML string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, match := range memberOpenRE.FindAllStringSubmatch(axisXML, -1) {
		out[match[1]]++
	}
	return out
}

func renderNativeText(t *testing.T, h *Handler, statement string) string {
	t.Helper()
	stream, err := h.PrepareNativeExecuteStream(Request{Statement: statement, Format: "Native"}, "", false)
	if err != nil {
		t.Fatalf("PrepareNativeExecuteStream error: %v", err)
	}
	var buf bytes.Buffer
	if err := stream.WriteTextBodyTo(&buf); err != nil {
		t.Fatalf("WriteTextBodyTo error: %v", err)
	}
	return buf.String()
}

// TestCappedThreeLevelRowsWithColumnAxisAndSumMeasure reproduces the Excel
// layout rows=Description>District>Location Description, columns=Domestic,
// values=SUM(Ward) under an active Data Limit cap.
func TestCappedThreeLevelRowsWithColumnAxisAndSumMeasure(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "5")
	h, _ := newCrimesFixture(t)

	statement := "SELECT NON EMPTY " + excelDrilldownSet("Crimes", "Domestic") + " ON COLUMNS , " +
		"NON EMPTY CrossJoin(CrossJoin(" +
		excelDrilldownSetNoProps("Crimes", "Description") + "," +
		excelDrilldownSetNoProps("Crimes", "District") + ")," +
		excelDrilldownSetNoProps("Crimes", "Location Description") + ") " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Crimes] WHERE ([Measures].[Ward]) CELL PROPERTIES VALUE"

	xml := renderNativeText(t, h, statement)
	axis0 := axisXMLByName(t, xml, "Axis0")
	axis1 := axisXMLByName(t, xml, "Axis1")

	colHierarchies := axisMemberHierarchies(t, axis0)
	for hierarchy := range colHierarchies {
		if hierarchy != "[Crimes].[Domestic]" && hierarchy != "[Measures]" {
			t.Fatalf("column axis must contain only Domestic members, got %v\naxis0=%s", colHierarchies, axis0)
		}
	}
	if colHierarchies["[Crimes].[Domestic]"] == 0 || colHierarchies["[Crimes].[Domestic]"] > 4 {
		t.Fatalf("expected All/false/true Domestic column members, got %v\naxis0=%s", colHierarchies, axis0)
	}
	if !strings.Contains(axis0, "<Caption>true</Caption>") || !strings.Contains(axis0, "<Caption>false</Caption>") {
		t.Fatalf("expected both Domestic leaf captions on columns:\n%s", axis0)
	}

	rowTuples := strings.Count(axis1, "<Tuple>")
	if rowTuples == 0 {
		t.Fatalf("expected visible row tuples for the capped three-level layout, got none:\n%s", xml)
	}
	rowHierarchies := axisMemberHierarchies(t, axis1)
	for _, hierarchy := range []string{"[Crimes].[Description]", "[Crimes].[District]", "[Crimes].[Location Description]"} {
		if rowHierarchies[hierarchy] != rowTuples {
			t.Fatalf("every row tuple needs one %s member, got %v for %d tuples\naxis1=%s", hierarchy, rowHierarchies, rowTuples, axis1)
		}
	}

	cells := strings.Count(xml, "<Cell CellOrdinal=")
	if cells == 0 {
		t.Fatalf("expected cell data for the capped cross-axis layout:\n%s", xml)
	}
}

// buildExcelLayoutStatement mirrors the MDX shapes Excel desktop sends for a
// fresh PivotTable layout: nested rows as a CrossJoin of per-hierarchy
// Hierarchize(DrilldownLevel(...)) sets, the measure on the column axis when
// no field is on columns, and the measure in the WHERE slicer otherwise.
func buildExcelLayoutStatement(cube string, rowFields []string, colField string, measure string, slicer string) string {
	rowSet := excelDrilldownSetNoProps(cube, rowFields[0])
	for _, field := range rowFields[1:] {
		rowSet = "CrossJoin(" + rowSet + "," + excelDrilldownSetNoProps(cube, field) + ")"
	}
	where := ""
	columns := "{[Measures].[" + measure + "]}"
	if colField != "" {
		columns = excelDrilldownSetNoProps(cube, colField)
		where = " WHERE ([Measures].[" + measure + "])"
		if slicer != "" {
			where = " WHERE (" + slicer + ",[Measures].[" + measure + "])"
		}
	} else if slicer != "" {
		where = " WHERE (" + slicer + ")"
	}
	return "SELECT NON EMPTY " + columns + " DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS , " +
		"NON EMPTY " + rowSet + " DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [" + cube + "]" + where + " CELL PROPERTIES VALUE"
}

var tupleRE = regexp.MustCompile(`(?s)<Tuple>.*?</Tuple>`)

// assertAxisShape checks the structural invariants every response must hold:
// each tuple carries exactly the expected hierarchies in order, tuples are
// unique, and member hierarchies never leak across axes.
func assertAxisShape(t *testing.T, axisXML string, axisName string, wantHierarchies []string) int {
	t.Helper()
	tuples := tupleRE.FindAllString(axisXML, -1)
	seen := map[string]struct{}{}
	for _, tuple := range tuples {
		members := memberOpenRE.FindAllStringSubmatch(tuple, -1)
		var nonMeasure []string
		for _, member := range members {
			if member[1] == "[Measures]" {
				continue
			}
			nonMeasure = append(nonMeasure, member[1])
		}
		if len(nonMeasure) != len(wantHierarchies) {
			t.Fatalf("%s tuple has hierarchies %v, want %v\ntuple=%s", axisName, nonMeasure, wantHierarchies, tuple)
		}
		for idx, hierarchy := range wantHierarchies {
			if nonMeasure[idx] != hierarchy {
				t.Fatalf("%s tuple member %d is %s, want %s\ntuple=%s", axisName, idx, nonMeasure[idx], hierarchy, tuple)
			}
		}
		key := strings.Join(regexp.MustCompile(`<UName>([^<]+)</UName>`).FindAllString(tuple, -1), "|")
		if _, dup := seen[key]; dup {
			t.Fatalf("%s contains duplicate tuple %s", axisName, key)
		}
		seen[key] = struct{}{}
	}
	return len(tuples)
}

// TestLayoutCombinationMatrix drives the engine through the layout shapes a
// user can build in Excel: 1-3 nested row fields, optional bool/string column
// fields, COUNT and SUM measures, capped and uncapped Data Limit states, and
// explicit Data Limit selections. Fixture totals: 400 rows, SUM(Ward)=10200.
func TestLayoutCombinationMatrix(t *testing.T) {
	rowFieldSets := [][]string{
		{"Description"},
		{"Description", "District"},
		{"Description", "District", "Location Description"},
	}
	colFields := []string{"", "Domestic", "District"}
	measures := []string{"Row Count", "Ward"}
	limits := []string{"5", "100000"}
	slicers := map[string]string{
		"default":  "",
		"explicit": "[Data Limit].[Data Limit].&[Top 7]",
		"full":     "[Data Limit].[Data Limit].&[Full data]",
	}

	for _, limit := range limits {
		for _, rowFields := range rowFieldSets {
			for _, colField := range colFields {
				if colField != "" && contains(rowFields, colField) {
					continue
				}
				for _, measure := range measures {
					for slicerName, slicer := range slicers {
						if slicerName != "default" && (limit != "5" || len(rowFields) != 1 || colField == "District") {
							// Explicit selections only need coverage once per shape family.
							continue
						}
						name := fmt.Sprintf("limit=%s rows=%s cols=%s measure=%s slicer=%s",
							limit, strings.Join(rowFields, ">"), orDash(colField), measure, slicerName)
						t.Run(name, func(t *testing.T) {
							t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", limit)
							h, _ := newCrimesFixture(t)
							statement := buildExcelLayoutStatement("Crimes", rowFields, colField, measure, slicer)
							xml := renderNativeText(t, h, statement)

							axis0 := axisXMLByName(t, xml, "Axis0")
							axis1 := axisXMLByName(t, xml, "Axis1")

							wantCols := []string{}
							if colField != "" {
								wantCols = []string{"[Crimes].[" + colField + "]"}
							}
							colTuples := assertAxisShape(t, axis0, "Axis0", wantCols)
							wantRows := make([]string, 0, len(rowFields))
							for _, field := range rowFields {
								wantRows = append(wantRows, "[Crimes].["+field+"]")
							}
							rowTuples := assertAxisShape(t, axis1, "Axis1", wantRows)
							if rowTuples == 0 || colTuples == 0 {
								t.Fatalf("expected tuples on both axes, got axis0=%d axis1=%d\n%s", colTuples, rowTuples, xml)
							}

							capActive := limit == "5" && slicerName != "full"
							if capActive {
								if !strings.Contains(axis1, "Others (") {
									t.Fatalf("expected an Others row under the active cap:\n%s", axis1)
								}
								if strings.Contains(axis0, "Others (") && colField != "" {
									t.Fatalf("column axis must not be capped for low-cardinality columns:\n%s", axis0)
								}
							} else if strings.Contains(xml, "Others (") {
								t.Fatalf("did not expect Others rows without an active cap:\n%s", xml)
							}

							cells := strings.Count(xml, "<Cell CellOrdinal=")
							if cells == 0 || cells > colTuples*rowTuples {
								t.Fatalf("cell count %d out of range for %dx%d axes", cells, colTuples, rowTuples)
							}

							wantTotal := "400"
							if measure == "Ward" {
								wantTotal = "10200"
							}
							if !strings.Contains(xml, ">"+wantTotal+"<") {
								values := regexp.MustCompile(`<Value[^>]*>([^<]+)</Value>`).FindAllStringSubmatch(xml, -1)
								flat := make([]string, 0, len(values))
								for _, v := range values {
									flat = append(flat, v[1])
								}
								firstTuples := tupleRE.FindAllString(axis1, 3)
								t.Fatalf("expected grand total %s for measure %s; cell values=%v\nfirst axis1 tuples=%s", wantTotal, measure, flat, strings.Join(firstTuples, "\n"))
							}
						})
					}
				}
			}
		}
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

// TestUncappedThreeLevelRowsWithColumnAxisAndSumMeasure covers the same shape
// without the Data Limit cap engaged (small result set).
func TestUncappedThreeLevelRowsWithColumnAxisAndSumMeasure(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "100000")
	h, _ := newCrimesFixture(t)

	statement := "SELECT NON EMPTY " + excelDrilldownSet("Crimes", "Domestic") + " ON COLUMNS , " +
		"NON EMPTY CrossJoin(CrossJoin(" +
		excelDrilldownSetNoProps("Crimes", "Description") + "," +
		excelDrilldownSetNoProps("Crimes", "District") + ")," +
		excelDrilldownSetNoProps("Crimes", "Location Description") + ") " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Crimes] WHERE ([Measures].[Ward]) CELL PROPERTIES VALUE"

	xml := renderNativeText(t, h, statement)
	axis0 := axisXMLByName(t, xml, "Axis0")
	axis1 := axisXMLByName(t, xml, "Axis1")

	colHierarchies := axisMemberHierarchies(t, axis0)
	for hierarchy := range colHierarchies {
		if hierarchy != "[Crimes].[Domestic]" && hierarchy != "[Measures]" {
			t.Fatalf("column axis must contain only Domestic members, got %v", colHierarchies)
		}
	}
	if rowTuples := strings.Count(axis1, "<Tuple>"); rowTuples == 0 {
		t.Fatalf("expected row tuples, got none:\n%s", xml)
	}
}

// TestColumnWindowCapsOnlyTheColumnAxis covers the opt-in
// PIV_DATA_LIMIT_VISIBLE_COLUMNS preview: with a real row axis present the
// column axis gets the smaller window, rows keep the normal cap, totals are
// unchanged, and an explicit Data Limit selection takes precedence.
func TestColumnWindowCapsOnlyTheColumnAxis(t *testing.T) {
	cases := []struct {
		name       string
		columnCap  string
		slicer     string
		maxColumns int
		minColumns int
	}{
		{name: "default layout without the option", columnCap: "", maxColumns: 51, minColumns: 51},
		{name: "cold cross-axis caps the overflowing columns", columnCap: "10", maxColumns: 12, minColumns: 12},
		{name: "explicit Full data wins", columnCap: "10", slicer: datalimit.FullMemberUniqueName(), maxColumns: 51, minColumns: 51},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "100")
			t.Setenv("PIV_DATA_LIMIT_VISIBLE_COLUMNS", tc.columnCap)
			h, _ := newCrimesFixture(t)
			statement := buildExcelLayoutStatement("Crimes", []string{"District"}, "Ward", "Row Count", tc.slicer)
			xml := renderNativeText(t, h, statement)
			cols := assertAxisShape(t, axisXMLByName(t, xml, "Axis0"), "Axis0", []string{"[Crimes].[Ward]"})
			rows := assertAxisShape(t, axisXMLByName(t, xml, "Axis1"), "Axis1", []string{"[Crimes].[District]"})
			if cols < tc.minColumns || cols > tc.maxColumns {
				t.Fatalf("column tuples %d, want %d..%d", cols, tc.minColumns, tc.maxColumns)
			}
			if rows != 5 {
				t.Fatalf("row axis must keep all 4 districts plus total, got %d tuples", rows)
			}
			if !strings.Contains(xml, ">400<") {
				t.Fatalf("grand total 400 missing")
			}
			if tc.maxColumns < 51 && !strings.Contains(axisXMLByName(t, xml, "Axis0"), "Others (") {
				t.Fatalf("expected an Others column under the column window")
			}
		})
	}
}

// Excel sends single-axis pivots ON COLUMNS whether the field is shown as
// rows or columns, so a single-axis query must keep the row limit: the column
// window must never shrink an ordinary row-only pivot (caught by a waited
// Excel refresh: 252 instead of 1,002 rows before the fix).
func TestColumnWindowLeavesSingleAxisLayoutsAlone(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "100")
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_COLUMNS", "10")
	h, _ := newCrimesFixture(t)
	statement := "SELECT NON EMPTY " + excelDrilldownSetNoProps("Crimes", "Ward") + " DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS FROM [Crimes] WHERE ([Measures].[Row Count]) CELL PROPERTIES VALUE"
	xml := renderNativeText(t, h, statement)
	axis0 := axisXMLByName(t, xml, "Axis0")
	if cols := assertAxisShape(t, axis0, "Axis0", []string{"[Crimes].[Ward]"}); cols != 51 {
		t.Fatalf("single-axis layout must keep all 50 wards plus All under a 100 row limit, got %d", cols)
	}
	if !strings.Contains(xml, ">400<") {
		t.Fatalf("grand total 400 missing")
	}
}
