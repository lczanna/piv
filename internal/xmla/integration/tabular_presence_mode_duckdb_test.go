//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"strconv"
	"strings"
	"testing"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/xmla"
	"piv/internal/xmla/execute"
)

func requireFields(t *testing.T, got []string, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("field length mismatch got=%d want=%d\n got=%#v\nwant=%#v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("field[%d] mismatch got=%q want=%q", i, got[i], want[i])
		}
	}
}

func mustNewSparsePresenceDispatcher(t *testing.T) *xmla.Dispatcher {
	t.Helper()
	backend := mustNewBackend(t)
	mustExecSQL(t, backend, "CREATE TABLE sparse_presence(country VARCHAR, category VARCHAR, amount INTEGER)")
	mustExecSQL(t, backend, "INSERT INTO sparse_presence VALUES ('A','X',1),('B','Y',1)")

	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Sparse Presence",
				Source: model.SourceConfig{
					DuckDB: map[string]any{"path": ":memory:", "table": "sparse_presence"},
				},
				Measures: []model.MeasureConfig{
					{Name: "Amount", Column: "amount", Aggregation: "sum", Visible: true},
				},
				Dimensions: []model.DimensionConfig{
					{Name: "Country", Hierarchy: []model.LevelConfig{{Name: "Country", Column: "country", Visible: true}}},
					{Name: "Category", Hierarchy: []model.LevelConfig{{Name: "Category", Column: "category", Visible: true}}},
				},
			},
		},
	}
	return xmla.NewDispatcher(cfg, backend)
}

func mustNewSparsePresence3Dispatcher(t *testing.T) *xmla.Dispatcher {
	t.Helper()
	backend := mustNewBackend(t)
	mustExecSQL(t, backend, "CREATE TABLE sparse_presence3(country VARCHAR, category VARCHAR, segment VARCHAR, amount INTEGER)")
	mustExecSQL(t, backend, "INSERT INTO sparse_presence3 VALUES ('A','X','U',1),('A','Y','V',1),('B','X','U',1),('B','Y','V',1)")

	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Sparse Presence3",
				Source: model.SourceConfig{
					DuckDB: map[string]any{"path": ":memory:", "table": "sparse_presence3"},
				},
				Measures: []model.MeasureConfig{
					{Name: "Amount", Column: "amount", Aggregation: "sum", Visible: true},
				},
				Dimensions: []model.DimensionConfig{
					{Name: "Country", Hierarchy: []model.LevelConfig{{Name: "Country", Column: "country", Visible: true}}},
					{Name: "Category", Hierarchy: []model.LevelConfig{{Name: "Category", Column: "category", Visible: true}}},
					{Name: "Segment", Hierarchy: []model.LevelConfig{{Name: "Segment", Column: "segment", Visible: true}}},
				},
			},
		},
	}
	return xmla.NewDispatcher(cfg, backend)
}

func TestTabularPresence_MemberLiteralFormatsNumericKeysSSASStyle(t *testing.T) {
	if got := execute.MemberLiteral("918.0"); got != "9.18E2" {
		t.Fatalf("unexpected literal: %q", got)
	}
	if got := execute.MemberLiteral("900.0"); got != "9.E2" {
		t.Fatalf("unexpected literal: %q", got)
	}
	if got := execute.MemberLiteral("300000.0"); got != "3.E5" {
		t.Fatalf("unexpected literal: %q", got)
	}
	if got := execute.MemberLiteral("1101.0"); got != "1.101E3" {
		t.Fatalf("unexpected literal: %q", got)
	}
	if got := execute.MemberLiteral("2013-09-01 00:00:00"); got != "2013-09-01T00:00:00" {
		t.Fatalf("unexpected literal: %q", got)
	}
	if got := execute.MemberLiteral("1e1000000"); got != "1e1000000" {
		t.Fatalf("unexpected literal: %q", got)
	}
}

func TestTabularPresence_ColumnsOnlyMultiDimDrilldownMemberShape(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize(DrilldownMember(CrossJoin(" +
		"{[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Product].[Product Category].[All])}), " +
		"[Geography].[Country].[Country].AllMembers, [Product].[Product Category])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	resp := mustDispatchExecute(t, d, mdx, "Tabular")
	tab := tabularFieldsAndRows(resp)
	wantFields := []string{
		"[Geography].[Country].[All].[Product].[Product Category].[All]",
		"[Geography].[Country].&[JP].[Product].[Product Category].[All]",
		"[Geography].[Country].&[JP].[Product].[Product Category].&[Clothing]",
		"[Geography].[Country].&[JP].[Product].[Product Category].&[Electronics]",
		"[Geography].[Country].&[JP].[Product].[Product Category].&[Home]",
		"[Geography].[Country].&[US].[Product].[Product Category].[All]",
		"[Geography].[Country].&[US].[Product].[Product Category].&[Clothing]",
		"[Geography].[Country].&[US].[Product].[Product Category].&[Electronics]",
		"[Geography].[Country].&[US].[Product].[Product Category].&[Home]",
	}
	requireFields(t, tab.Fields, wantFields)
	if len(tab.Rows) != 1 {
		t.Fatalf("expected one tabular row, got %d", len(tab.Rows))
	}
	for _, v := range tab.Rows[0] {
		if v == nil || *v != "1" {
			t.Fatalf("expected all ones, got row=%#v", asStrings(tab.Rows[0]))
		}
	}
}

func TestTabularPresence_ColumnsOnlyDrilldownLevelReturnsOnes(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize({DrilldownLevel({[Geography].[Country].[All]},,,INCLUDE_CALC_MEMBERS)}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	requireFields(t, tab.Fields, []string{
		"[Geography].[Country].[All]",
		"[Geography].[Country].&[JP]",
		"[Geography].[Country].&[US]",
	})
	if len(tab.Rows) != 1 {
		t.Fatalf("expected one row, got %d", len(tab.Rows))
	}
	if got := asStrings(tab.Rows[0]); strings.Join(got, ",") != "1,1,1" {
		t.Fatalf("unexpected row values: %#v", got)
	}
}

func TestTabularPresence_ColumnsOnlyAllMembersProbeNullVector(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {AddCalculatedMembers({[Geography].[Country].[(All)].Members})} " +
		"DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES CELL_ORDINAL"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	requireFields(t, tab.Fields, []string{"[Geography].[Country].[All]"})
	if len(tab.Rows) != 1 || len(tab.Rows[0]) != 1 || tab.Rows[0][0] != nil {
		t.Fatalf("expected single nil vector row, got %#v", tab.Rows)
	}
}

func TestTabularPresence_ColumnsOnlyChildrenProbeNullVector(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {AddCalculatedMembers({[Geography].[Country].[All].Children})} " +
		"DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES CELL_ORDINAL"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	requireFields(t, tab.Fields, []string{
		"[Geography].[Country].&[JP]",
		"[Geography].[Country].&[US]",
	})
	if len(tab.Rows) != 1 || len(tab.Rows[0]) != 2 || tab.Rows[0][0] != nil || tab.Rows[0][1] != nil {
		t.Fatalf("expected [nil,nil] row, got %#v", tab.Rows)
	}
}

func TestTabularPresence_SparseDrilldownLevelRowsUseGlobalPresenceVector(t *testing.T) {
	d := mustNewSparsePresenceDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize({DrilldownLevel({[Category].[Category].[All]},,,INCLUDE_CALC_MEMBERS)}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY Hierarchize({DrilldownLevel({[Country].[Country].[All]},,,INCLUDE_CALC_MEMBERS)}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sparse Presence] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	requireFields(t, tab.Fields, []string{
		"[Country].[Country].[Country].[PARENT_UNIQUE_NAME]",
		"[Country].[Country].[Country].[HIERARCHY_UNIQUE_NAME]",
		"[Category].[Category].[All]",
		"[Category].[Category].&[X]",
		"[Category].[Category].&[Y]",
	})
	if len(tab.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(tab.Rows))
	}
	for i := range tab.Rows {
		if got := asStrings(tab.Rows[i][2:]); strings.Join(got, ",") != "1,1,1" {
			t.Fatalf("unexpected row[%d] tail values: %#v", i, got)
		}
	}
}

func TestTabularPresence_SparseColumnsCrossJoinUsesGlobalSecondDimensionDomain(t *testing.T) {
	d := mustNewSparsePresenceDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize(DrilldownMember(CrossJoin(" +
		"{[Country].[Country].[All],[Country].[Country].[Country].AllMembers}, " +
		"{([Category].[Category].[All])}), " +
		"[Country].[Country].[Country].AllMembers, [Category].[Category])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sparse Presence] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	requireFields(t, tab.Fields, []string{
		"[Country].[Country].[All].[Category].[Category].[All]",
		"[Country].[Country].&[A].[Category].[Category].[All]",
		"[Country].[Country].&[A].[Category].[Category].&[X]",
		"[Country].[Country].&[A].[Category].[Category].&[Y]",
		"[Country].[Country].&[B].[Category].[Category].[All]",
		"[Country].[Country].&[B].[Category].[Category].&[X]",
		"[Country].[Country].&[B].[Category].[Category].&[Y]",
	})
	if len(tab.Rows) != 1 {
		t.Fatalf("expected one row, got %d", len(tab.Rows))
	}
	for _, v := range tab.Rows[0] {
		if v == nil || *v != "1" {
			t.Fatalf("expected all ones, got %#v", asStrings(tab.Rows[0]))
		}
	}
}

func TestTabularPresence_SparseColumnsNestedDrilldownConditionsThirdDomain(t *testing.T) {
	d := mustNewSparsePresence3Dispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(CrossJoin(" +
		"{[Country].[Country].[All],[Country].[Country].[Country].AllMembers}, " +
		"{([Category].[Category].[All],[Segment].[Segment].[All])}), " +
		"[Country].[Country].[Country].AllMembers, [Category].[Category]), " +
		"[Category].[Category].[Category].AllMembers, [Segment].[Segment])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS " +
		"FROM [Sparse Presence3] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	requireFields(t, tab.Fields, []string{
		"[Country].[Country].[All].[Category].[Category].[All].[Segment].[Segment].[All]",
		"[Country].[Country].&[A].[Category].[Category].[All].[Segment].[Segment].[All]",
		"[Country].[Country].&[A].[Category].[Category].&[X].[Segment].[Segment].[All]",
		"[Country].[Country].&[A].[Category].[Category].&[X].[Segment].[Segment].&[U]",
		"[Country].[Country].&[A].[Category].[Category].&[Y].[Segment].[Segment].[All]",
		"[Country].[Country].&[A].[Category].[Category].&[Y].[Segment].[Segment].&[V]",
		"[Country].[Country].&[B].[Category].[Category].[All].[Segment].[Segment].[All]",
		"[Country].[Country].&[B].[Category].[Category].&[X].[Segment].[Segment].[All]",
		"[Country].[Country].&[B].[Category].[Category].&[X].[Segment].[Segment].&[U]",
		"[Country].[Country].&[B].[Category].[Category].&[Y].[Segment].[Segment].[All]",
		"[Country].[Country].&[B].[Category].[Category].&[Y].[Segment].[Segment].&[V]",
	})
	if len(tab.Rows) != 1 {
		t.Fatalf("expected one row, got %d", len(tab.Rows))
	}
	for _, v := range tab.Rows[0] {
		if v == nil || *v != "1" {
			t.Fatalf("expected all ones, got %#v", asStrings(tab.Rows[0]))
		}
	}
}

func TestTabularPresence_SparseColumnsDrilldownExclusionKeepsExcludedParentAtAll(t *testing.T) {
	d := mustNewSparsePresenceDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize(DrilldownMember(CrossJoin(" +
		"{[Country].[Country].[All],[Country].[Country].[Country].AllMembers}, " +
		"{([Category].[Category].[All])}), " +
		"{-{[Country].[Country].&[A]}}, [Category].[Category])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY {[Measures].[Amount]} ON ROWS " +
		"FROM [Sparse Presence] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))

	hasAAll := false
	hasAChildren := false
	hasBAll := false
	hasBChildren := false
	for _, field := range tab.Fields {
		if field == "[Country].[Country].&[A].[Category].[Category].[All]" {
			hasAAll = true
		}
		if strings.HasPrefix(field, "[Country].[Country].&[A].[Category].[Category].&[") {
			hasAChildren = true
		}
		if field == "[Country].[Country].&[B].[Category].[Category].[All]" {
			hasBAll = true
		}
		if strings.HasPrefix(field, "[Country].[Country].&[B].[Category].[Category].&[") {
			hasBChildren = true
		}
	}
	if !hasAAll || hasAChildren || !hasBAll || !hasBChildren {
		t.Fatalf("unexpected drilldown exclusion field layout: %#v", tab.Fields)
	}
}

func TestTabularPresence_DrilldownMemberPresenceRepeatsDeepMembersPerParent(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize(" +
		"{DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Product].[Product Category].[All])}), " +
		"[Geography].[Country].[Country].AllMembers, [Product].[Product Category])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))

	countryOnly := 0
	both := 0
	countryVectors := map[string]bool{}
	bothCounts := map[string]int{}
	for _, row := range tab.Rows {
		if len(row) < 5 {
			continue
		}
		isCountry := row[0] != nil
		isProduct := row[2] != nil
		if isCountry && !isProduct {
			countryOnly++
			key := strings.Join(asStrings(row[4:]), "|")
			countryVectors[key] = true
		}
		if isCountry && isProduct {
			both++
			key := strings.Join(asStrings(row[4:]), "|")
			bothCounts[key]++
		}
	}
	if countryOnly != 2 || both != 6 {
		t.Fatalf("unexpected row partition counts countryOnly=%d both=%d", countryOnly, both)
	}
	if len(countryVectors) != 1 {
		t.Fatalf("expected one shared country presence vector, got %d", len(countryVectors))
	}
	if len(bothCounts) != 3 {
		t.Fatalf("expected 3 distinct deep vectors, got %d", len(bothCounts))
	}
	for _, n := range bothCounts {
		if n != 2 {
			t.Fatalf("expected each deep vector repeated twice, got counts=%#v", bothCounts)
		}
	}
}

func TestTabularPresence_TabularMeasureCrossJoinLayoutFlattensAxisTuples(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY CrossJoin(" +
		"{[Measures].[Revenue],[Measures].[Cost]}, " +
		"Hierarchize({DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)})) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY Hierarchize({DrilldownLevel({[Geography].[Country].[All]},,,INCLUDE_CALC_MEMBERS)}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	if len(tab.Fields) < 2 || tab.Fields[0] != "[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]" || tab.Fields[1] != "[Geography].[Country].[Country].[HIERARCHY_UNIQUE_NAME]" {
		t.Fatalf("unexpected first fields: %#v", tab.Fields)
	}
	hasRevenue := false
	hasCost := false
	for _, f := range tab.Fields {
		if strings.Contains(f, "[Measures].[Revenue]") {
			hasRevenue = true
		}
		if strings.Contains(f, "[Measures].[Cost]") {
			hasCost = true
		}
	}
	if !hasRevenue || !hasCost || len(tab.Fields) <= 10 || len(tab.Rows) < 2 {
		t.Fatalf("unexpected flattened layout: fields=%d rows=%d hasRevenue=%v hasCost=%v", len(tab.Fields), len(tab.Rows), hasRevenue, hasCost)
	}
}

func TestTabularPresence_MeasuresOnRowsUsesAxisFlattening(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY {[Geography].[Country].Members} ON COLUMNS, " +
		"NON EMPTY {[Measures].[Revenue],[Measures].[Cost]} ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	hasJP := false
	hasUS := false
	for _, f := range tab.Fields {
		if strings.Contains(f, "[Geography].[Country].&[JP]") {
			hasJP = true
		}
		if strings.Contains(f, "[Geography].[Country].&[US]") {
			hasUS = true
		}
	}
	if !hasJP || !hasUS || len(tab.Rows) != 2 {
		t.Fatalf("unexpected tabular rows layout fields=%#v rows=%d", tab.Fields, len(tab.Rows))
	}
}

func TestTabularPresence_DerivedParentUniqueNameForRowMembers(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY {[Measures].[Revenue]} ON COLUMNS, " +
		"NON EMPTY {[Geography].[Country].Members} ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	parentCol := "[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]"
	idx := mustIndex(tab.Fields, parentCol)
	if idx < 0 {
		t.Fatalf("missing parent column %q", parentCol)
	}
	memberParentValues := []string{}
	for _, row := range tab.Rows {
		if len(row) <= idx {
			continue
		}
		if row[idx] != nil {
			memberParentValues = append(memberParentValues, *row[idx])
		}
	}
	if len(memberParentValues) == 0 {
		t.Fatal("expected non-empty parent values")
	}
	for _, v := range memberParentValues {
		if v != "[Geography].[Country].[All]" {
			t.Fatalf("unexpected parent value %q", v)
		}
	}
}

func TestTabularPresence_RowCrossJoinNestedDimSetExpandsRows(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY Hierarchize({DrilldownLevel({[Product].[Product Category].[All]},,,INCLUDE_CALC_MEMBERS)}) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, " +
		"NON EMPTY CrossJoin({[Measures].[Revenue],[Measures].[Cost]}, " +
		"Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Order Date].[Month].[All])}), " +
		"[Geography].[Country].[Country].AllMembers, [Order Date].[Month]))) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	hasProductField := false
	for _, f := range tab.Fields {
		if strings.Contains(f, "[Product].[Product Category]") {
			hasProductField = true
			break
		}
	}
	if !hasProductField || len(tab.Rows) <= 2 {
		t.Fatalf("expected expanded rows with product fields, got fields=%#v rows=%d", tab.Fields, len(tab.Rows))
	}
}

func TestTabularPresence_RowCrossJoinKeepsAllBranchForOuterDrilldownSet(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY {[Product].[Product Category].[Product Category].Members} ON COLUMNS, " +
		"NON EMPTY CrossJoin(CrossJoin(" +
		"Hierarchize({DrilldownLevel({[Geography].[Country].[All]},,,INCLUDE_CALC_MEMBERS)}), " +
		"{[Measures].[Revenue]}), " +
		"Hierarchize(DrilldownMember(" +
		"CrossJoin({[Product].[Product Category].[All],[Product].[Product Category].[Product Category].AllMembers}, " +
		"{([Order Date].[Month].[All])}), " +
		"[Product].[Product Category].[Product Category].AllMembers, [Order Date].[Month]))) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	cParent := mustIndex(tab.Fields, "[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]")
	cHier := mustIndex(tab.Fields, "[Geography].[Country].[Country].[HIERARCHY_UNIQUE_NAME]")
	pParent := mustIndex(tab.Fields, "[Product].[Product Category].[Product Category].[PARENT_UNIQUE_NAME]")
	pHier := mustIndex(tab.Fields, "[Product].[Product Category].[Product Category].[HIERARCHY_UNIQUE_NAME]")
	mParent := mustIndex(tab.Fields, "[Order Date].[Month].[Month].[PARENT_UNIQUE_NAME]")
	mHier := mustIndex(tab.Fields, "[Order Date].[Month].[Month].[HIERARCHY_UNIQUE_NAME]")
	if cParent < 0 || cHier < 0 || pParent < 0 || pHier < 0 || mParent < 0 || mHier < 0 {
		t.Fatalf("missing required row property columns: %#v", tab.Fields)
	}

	matchingRows := 0
	propPrefixLen := 0
	for _, name := range tab.Fields {
		if strings.HasSuffix(name, "[PARENT_UNIQUE_NAME]") || strings.HasSuffix(name, "[HIERARCHY_UNIQUE_NAME]") {
			propPrefixLen++
		} else {
			break
		}
	}
	hasAggValues := false
	for _, row := range tab.Rows {
		if len(row) <= mHier || len(row) < propPrefixLen {
			continue
		}
		if row[cParent] == nil && row[cHier] == nil &&
			row[pParent] != nil && row[pHier] != nil &&
			row[mParent] != nil && row[mHier] != nil {
			matchingRows++
			for _, v := range row[propPrefixLen:] {
				if v != nil {
					hasAggValues = true
					break
				}
			}
		}
	}
	if matchingRows == 0 || !hasAggValues {
		t.Fatalf("expected rows preserving outer [All] branch with aggregated values; matching=%d hasAgg=%v", matchingRows, hasAggValues)
	}
}

func TestTabularPresence_RowCrossJoinKeepsMiddleAllWithLateDrilldownLevel(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY {[Geography].[Country].[Country].Members} ON COLUMNS, " +
		"NON EMPTY CrossJoin(CrossJoin(" +
		"Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Product].[Product Category].[All])}), " +
		"[Geography].[Country].[Country].AllMembers, [Product].[Product Category])), " +
		"{[Measures].[Revenue]}), " +
		"Hierarchize({DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)})) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	cParent := mustIndex(tab.Fields, "[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]")
	pParent := mustIndex(tab.Fields, "[Product].[Product Category].[Product Category].[PARENT_UNIQUE_NAME]")
	pHier := mustIndex(tab.Fields, "[Product].[Product Category].[Product Category].[HIERARCHY_UNIQUE_NAME]")
	mParent := mustIndex(tab.Fields, "[Order Date].[Month].[Month].[PARENT_UNIQUE_NAME]")
	mHier := mustIndex(tab.Fields, "[Order Date].[Month].[Month].[HIERARCHY_UNIQUE_NAME]")
	if cParent < 0 || pParent < 0 || pHier < 0 || mParent < 0 || mHier < 0 {
		t.Fatalf("missing required row property columns: %#v", tab.Fields)
	}

	midAll := 0
	hasCountryAll := false
	hasCountryMember := false
	for _, row := range tab.Rows {
		if len(row) <= mHier {
			continue
		}
		if row[pParent] == nil && row[pHier] == nil && row[mParent] != nil && row[mHier] != nil {
			midAll++
			if row[cParent] == nil {
				hasCountryAll = true
			} else {
				hasCountryMember = true
			}
		}
	}
	if midAll == 0 || !hasCountryAll || !hasCountryMember {
		t.Fatalf("unexpected middle-all layout midAll=%d hasCountryAll=%v hasCountryMember=%v", midAll, hasCountryAll, hasCountryMember)
	}
}

func TestTabularPresence_RowDrilldownExclusionReducesDeepRows(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	basePrefix := "" +
		"SELECT NON EMPTY {[Geography].[Country].Members} ON COLUMNS, " +
		"NON EMPTY CrossJoin({[Measures].[Revenue]}, " +
		"Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Order Date].[Month].[All])}), "
	suffix := "" +
		", [Order Date].[Month]))) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	rowsAll := tabularFieldsAndRows(mustDispatchExecute(t, d, basePrefix+"{[Geography].[Country].[Country].AllMembers}"+suffix, "Tabular")).Rows
	rowsExcl := tabularFieldsAndRows(mustDispatchExecute(t, d, basePrefix+"{-{[Geography].[Country].&[US]}}"+suffix, "Tabular")).Rows
	if len(rowsExcl) >= len(rowsAll) {
		t.Fatalf("expected exclusion to reduce row count all=%d excl=%d", len(rowsAll), len(rowsExcl))
	}
}

func TestTabularPresence_RowDrilldownEmitsSubtotalsBeforeLeafRows(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT NON EMPTY {[Measures].[Revenue]} ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Order Date].[Month].[All])}), " +
		"[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	parentCols := []int{}
	for i, name := range tab.Fields {
		if strings.HasSuffix(name, "[PARENT_UNIQUE_NAME]") {
			parentCols = append(parentCols, i)
		}
	}
	if len(parentCols) < 2 {
		t.Fatalf("expected at least 2 parent columns, got %#v", tab.Fields)
	}
	cIdx, mIdx := parentCols[0], parentCols[1]
	depth := make([][2]bool, 0, len(tab.Rows))
	for _, row := range tab.Rows {
		if len(row) <= mIdx {
			continue
		}
		depth = append(depth, [2]bool{row[cIdx] != nil, row[mIdx] != nil})
	}
	if len(depth) == 0 || depth[0] != [2]bool{false, false} {
		t.Fatalf("expected first row grand total, got %#v", depth)
	}
	firstLeaf := -1
	for i, dflag := range depth {
		if dflag == [2]bool{true, true} {
			firstLeaf = i
			break
		}
	}
	if firstLeaf < 0 {
		t.Fatal("expected at least one leaf row")
	}
	hasSubtotal := false
	for i := 1; i < firstLeaf; i++ {
		if depth[i] == [2]bool{true, false} {
			hasSubtotal = true
		}
		if depth[i] != [2]bool{false, false} && depth[i] != [2]bool{true, false} {
			t.Fatalf("unexpected pre-leaf depth flag at row %d: %#v", i, depth[i])
		}
	}
	if !hasSubtotal {
		t.Fatal("expected first-level subtotal rows before first leaf")
	}
}

func countDrilldownNodes(expr any) int {
	switch v := expr.(type) {
	case mdx.DrillDownMember:
		return 1 + countDrilldownNodes(v.BaseSet) + countDrilldownNodes(v.ExpandSet)
	case *mdx.DrillDownMember:
		if v == nil {
			return 0
		}
		return 1 + countDrilldownNodes(v.BaseSet) + countDrilldownNodes(v.ExpandSet)
	case mdx.CrossJoin:
		total := 0
		for _, set := range v.Sets {
			total += countDrilldownNodes(set)
		}
		return total
	case *mdx.CrossJoin:
		if v == nil {
			return 0
		}
		total := 0
		for _, set := range v.Sets {
			total += countDrilldownNodes(set)
		}
		return total
	case mdx.SetExpression:
		total := 0
		for _, item := range v.Items {
			total += countDrilldownNodes(item)
		}
		return total
	case *mdx.SetExpression:
		if v == nil {
			return 0
		}
		total := 0
		for _, item := range v.Items {
			total += countDrilldownNodes(item)
		}
		return total
	case mdx.Hierarchize:
		return countDrilldownNodes(v.InnerSet)
	case *mdx.Hierarchize:
		if v == nil {
			return 0
		}
		return countDrilldownNodes(v.InnerSet)
	case mdx.DrillDownLevel:
		return countDrilldownNodes(v.BaseSet)
	case *mdx.DrillDownLevel:
		if v == nil {
			return 0
		}
		return countDrilldownNodes(v.BaseSet)
	default:
		return 0
	}
}

func TestTabularPresence_FindDrilldownCollectsNestedNodes(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdxText := "" +
		"SELECT {[Measures].[Revenue]} ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(CrossJoin(" +
		"{[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Order Date].[Month].[All],[Product].[Product Category].[All])}), " +
		"{-{[Geography].[Country].&[US]}}, [Order Date].[Month]), " +
		"[Order Date].[Month].[Month].AllMembers, [Product].[Product Category])) " +
		"ON ROWS FROM [Sample Sales] CELL PROPERTIES VALUE"
	query, err := d.Execute.Parser.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if query.Rows == nil {
		t.Fatal("expected rows axis")
	}
	if got := countDrilldownNodes(query.Rows.Expression); got != 2 {
		t.Fatalf("expected 2 nested drilldown nodes, got %d", got)
	}
}

func TestTabularPresence_RowPropPrefixUsesLevelNameNotAllLevel(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Revenue]} ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Order Date].[Month].[All])}), " +
		"[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	hasCountry := false
	hasMonth := false
	hasAllLevel := false
	for _, f := range tab.Fields {
		if f == "[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]" {
			hasCountry = true
		}
		if f == "[Order Date].[Month].[Month].[PARENT_UNIQUE_NAME]" {
			hasMonth = true
		}
		if strings.Contains(f, ".[(All)].[PARENT_UNIQUE_NAME]") {
			hasAllLevel = true
		}
	}
	if !hasCountry || !hasMonth || hasAllLevel {
		t.Fatalf("unexpected row prop prefix fields: %#v", tab.Fields)
	}
}

func TestTabularPresence_AllPlaceholdersEmitNullRowProperties(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {[Measures].[Revenue]} ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Order Date].[Month].[All])}), " +
		"[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	cp := mustIndex(tab.Fields, "[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]")
	ch := mustIndex(tab.Fields, "[Geography].[Country].[Country].[HIERARCHY_UNIQUE_NAME]")
	mp := mustIndex(tab.Fields, "[Order Date].[Month].[Month].[PARENT_UNIQUE_NAME]")
	mh := mustIndex(tab.Fields, "[Order Date].[Month].[Month].[HIERARCHY_UNIQUE_NAME]")
	if cp < 0 || ch < 0 || mp < 0 || mh < 0 || len(tab.Rows) < 2 {
		t.Fatalf("missing required fields/rows fields=%#v rows=%d", tab.Fields, len(tab.Rows))
	}
	if tab.Rows[0][cp] != nil || tab.Rows[0][ch] != nil || tab.Rows[0][mp] != nil || tab.Rows[0][mh] != nil {
		t.Fatalf("expected grand total row to have nil placeholders, got %#v", asStrings(tab.Rows[0]))
	}
	if tab.Rows[1][cp] == nil || tab.Rows[1][ch] == nil || tab.Rows[1][mp] != nil || tab.Rows[1][mh] != nil {
		t.Fatalf("expected first subtotal row to have country props but nil month props, got %#v", asStrings(tab.Rows[1]))
	}
}

func TestTabularPresence_NonEmptyAxesWithNoRowsReturnsEmptyRowset(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"WITH MEASURE 'sample_sales'[CIMCount of Quantity] = COUNT('sample_sales'[Quantity]) " +
		"SELECT NON EMPTY {[Measures].[CIMCount of Quantity]} ON COLUMNS, " +
		"NON EMPTY {[Geography].[Country].[Country].Members} ON ROWS " +
		"FROM [Sample Sales] " +
		"WHERE ([Geography].[Country].&[ZZ]) " +
		"CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	if len(tab.Fields) != 0 || len(tab.Rows) != 0 {
		t.Fatalf("expected empty rowset, got fields=%#v rows=%#v", tab.Fields, tab.Rows)
	}
}

func TestTabularPresence_CChildrenProbeExpectedShapeAndCounts(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"WITH MEMBER [Measures].cChildren As " +
		"'AddCalculatedMembers([Geography].[Country].currentmember.children).count' " +
		"Set FilteredMembers As '{[Geography].[Country].&[JP],[Geography].[Country].&[US]}' " +
		"Select {[Measures].cChildren} on ROWS, " +
		"Hierarchize(Generate(FilteredMembers, Ascendants([Geography].[Country].currentmember))) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS " +
		"FROM [Sample Sales]"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))
	requireFields(t, tab.Fields, []string{
		"[Measures].[MeasuresLevel].[MEMBER_CAPTION]",
		"[Geography].[Country].[All]",
		"[Geography].[Country].&[JP]",
		"[Geography].[Country].&[US]",
	})
	if len(tab.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(tab.Rows))
	}
	if got := asStrings(tab.Rows[0]); strings.Join(got, ",") != "cChildren,2,0,0" {
		t.Fatalf("unexpected cChildren row: %#v", got)
	}
}

func TestTabularPresence_RowDrilldownSubtotalsRespectMinAggregation(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"WITH MEASURE 'sample_sales'[CIMMin of Revenue] = MIN('sample_sales'[Revenue]) " +
		"SELECT {[Measures].[CIMMin of Revenue]} ON COLUMNS, " +
		"NON EMPTY Hierarchize(DrilldownMember(" +
		"CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, " +
		"{([Order Date].[Month].[All])}), " +
		"[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sample Sales] CELL PROPERTIES VALUE"
	tab := tabularFieldsAndRows(mustDispatchExecute(t, d, mdx, "Tabular"))

	expectedRows, err := d.Execute.Backend.Execute(`SELECT MIN("Revenue") AS __v FROM sample_sales`)
	if err != nil || len(expectedRows) == 0 {
		t.Fatalf("expected min query failed: err=%v rows=%d", err, len(expectedRows))
	}
	expected := toFloat64(expectedRows[0]["__v"])

	parentCols := []int{}
	valueIdx := -1
	for i, name := range tab.Fields {
		if strings.HasSuffix(name, "[PARENT_UNIQUE_NAME]") || strings.HasSuffix(name, "[HIERARCHY_UNIQUE_NAME]") {
			parentCols = append(parentCols, i)
		} else if valueIdx < 0 {
			valueIdx = i
		}
	}
	if valueIdx < 0 {
		t.Fatalf("could not find value column in fields=%#v", tab.Fields)
	}

	var grandTotalRow []*string
	for _, row := range tab.Rows {
		allNil := true
		for _, idx := range parentCols {
			if idx >= len(row) {
				allNil = false
				break
			}
			if row[idx] != nil {
				allNil = false
				break
			}
		}
		if allNil {
			grandTotalRow = row
			break
		}
	}
	if grandTotalRow == nil || grandTotalRow[valueIdx] == nil {
		t.Fatalf("could not find grand total row/value in rows=%#v", tab.Rows)
	}
	got, err := strconv.ParseFloat(*grandTotalRow[valueIdx], 64)
	if err != nil {
		t.Fatalf("invalid grand total numeric value: %v", err)
	}
	if got != expected {
		t.Fatalf("unexpected grand total min value got=%v want=%v", got, expected)
	}
}
