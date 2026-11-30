package execute

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"piv/internal/mdx"
	"piv/internal/model"
	sqlbackend "piv/internal/sql"
)

type prelimitSQLBackendStub struct {
	sqlText string
}

func (b *prelimitSQLBackendStub) Execute(query string) ([]sqlbackend.Row, error) {
	b.sqlText = query
	return nil, nil
}

func (b *prelimitSQLBackendStub) ExecuteArrow(query string) (*sqlbackend.ColumnarResult, error) {
	b.sqlText = query
	return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
		"block":                       {nil, "A", "A", "A", "B"},
		"case_number":                 {nil, nil, "A1", "A2", "B1"},
		"Row_Count":                   {int64(10), int64(3), int64(1), int64(2), nil},
		dataLimitSQLDepthColumn:       {0, 1, 2, 2, 2},
		dataLimitSQLIsOthersColumn:    {false, false, false, false, true},
		dataLimitSQLHiddenCountColumn: {2, 2, 2, 2, 2},
		dataLimitSQLLeafCountColumn:   {4, 4, 4, 4, 4},
		dataLimitSQLOverflowDepth:     {2, 2, 2, 2, 2},
		dataLimitSQLTotalValueColumn:  {int64(10), int64(10), int64(10), int64(10), int64(10)},
	}), nil
}

func (b *prelimitSQLBackendStub) ExecuteArrowColumns(query string, _ []string) (*sqlbackend.ColumnarResult, error) {
	return b.ExecuteArrow(query)
}

func (b *prelimitSQLBackendStub) GetDistinctValues(string, string, *int) ([]string, error) {
	return nil, nil
}

func (b *prelimitSQLBackendStub) GetApproxCountDistinct(string, string) (int, error) {
	return 0, nil
}

func (b *prelimitSQLBackendStub) GetTopDistinctValues(string, string, int) ([]string, error) {
	return nil, nil
}

func (b *prelimitSQLBackendStub) SearchDistinctValues(string, string, string, int, string) ([]string, error) {
	return nil, nil
}

type stagedPrelimitBackendStub struct {
	queries []string
}

func (b *stagedPrelimitBackendStub) Execute(query string) ([]sqlbackend.Row, error) {
	b.queries = append(b.queries, query)
	return nil, nil
}

func (b *stagedPrelimitBackendStub) ExecuteArrow(query string) (*sqlbackend.ColumnarResult, error) {
	b.queries = append(b.queries, query)
	time.Sleep(time.Millisecond)
	switch {
	case strings.Contains(query, dataLimitSQLChildCountColumn) && strings.Contains(query, "__piv_d2_ranked"):
		cols := map[string][]any{
			"block":                      {"A", "A", "A", "B"},
			"case_number":                {"A1", "A2", "A3", "B1"},
			"Row_Count":                  {int64(1), int64(2), int64(3), int64(4)},
			dataLimitSQLRankColumn:       {int64(1), int64(2), int64(3), int64(1)},
			dataLimitSQLChildCountColumn: {int64(3), int64(3), int64(3), int64(1)},
		}
		if strings.Contains(query, `"Latitude"`) {
			cols["Latitude"] = []any{float64(10), float64(20), float64(30), float64(40)}
		}
		return sqlbackend.NewColumnarResultFromAnyColumns(cols), nil
	case strings.Contains(query, dataLimitSQLChildCountColumn):
		cols := map[string][]any{
			"block":                      {"A", "B"},
			"Row_Count":                  {int64(6), int64(4)},
			dataLimitSQLRankColumn:       {int64(1), int64(2)},
			dataLimitSQLChildCountColumn: {int64(2), int64(2)},
		}
		if strings.Contains(query, `"Latitude"`) {
			cols["Latitude"] = []any{float64(60), float64(40)}
		}
		return sqlbackend.NewColumnarResultFromAnyColumns(cols), nil
	case strings.Contains(query, "__piv_hidden_groups"):
		cols := map[string][]any{}
		if strings.Contains(query, `"Avg_Latitude"`) {
			cols["Avg_Latitude"] = []any{float64(80)}
		}
		if strings.Contains(query, `"Min_Latitude"`) {
			cols["Min_Latitude"] = []any{float64(70)}
		}
		return sqlbackend.NewColumnarResultFromAnyColumns(cols), nil
	case strings.Contains(query, `AS "Avg_Latitude"`) && !strings.Contains(query, "GROUP BY"):
		return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
			"Avg_Latitude": {float64(50)},
		}), nil
	case strings.Contains(query, `AS "Row_Count"`) && !strings.Contains(query, "GROUP BY"):
		cols := map[string][]any{
			"Row_Count": {int64(10)},
		}
		if strings.Contains(query, `"Latitude"`) {
			cols["Latitude"] = []any{float64(100)}
		}
		return sqlbackend.NewColumnarResultFromAnyColumns(cols), nil
	case strings.Contains(query, dataLimitSQLCountColumn):
		count := int64(1)
		if strings.Contains(query, `"case_number"`) {
			count = 4
		} else if strings.Contains(query, `"block"`) {
			count = 2
		}
		return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
			dataLimitSQLCountColumn: {count},
		}), nil
	case strings.Contains(query, `"case_number"`):
		cols := map[string][]any{
			"block":       {"A", "A", "A"},
			"case_number": {"A1", "A2", "A3"},
			"Row_Count":   {int64(1), int64(2), int64(3)},
		}
		if strings.Contains(query, `"Latitude"`) {
			cols["Latitude"] = []any{float64(10), float64(20), float64(30)}
		}
		if strings.Contains(query, `"Avg_Latitude"`) {
			cols["Avg_Latitude"] = []any{float64(10), float64(20), float64(30)}
		}
		return sqlbackend.NewColumnarResultFromAnyColumns(cols), nil
	default:
		cols := map[string][]any{
			"block":     {"A", "B"},
			"Row_Count": {int64(6), int64(4)},
		}
		if strings.Contains(query, `"Latitude"`) {
			cols["Latitude"] = []any{float64(60), float64(40)}
		}
		if strings.Contains(query, `"Avg_Latitude"`) {
			cols["Avg_Latitude"] = []any{float64(30), float64(40)}
		}
		return sqlbackend.NewColumnarResultFromAnyColumns(cols), nil
	}
}

func (b *stagedPrelimitBackendStub) ExecuteArrowColumns(query string, _ []string) (*sqlbackend.ColumnarResult, error) {
	return b.ExecuteArrow(query)
}

func (b *stagedPrelimitBackendStub) GetDistinctValues(string, string, *int) ([]string, error) {
	return nil, nil
}

func (b *stagedPrelimitBackendStub) GetApproxCountDistinct(string, string) (int, error) {
	return 0, nil
}

func (b *stagedPrelimitBackendStub) GetTopDistinctValues(string, string, int) ([]string, error) {
	return nil, nil
}

func (b *stagedPrelimitBackendStub) SearchDistinctValues(string, string, string, int, string) ([]string, error) {
	return nil, nil
}

type stagedCrossAxisPrelimitBackendStub struct {
	queries []string
}

func (b *stagedCrossAxisPrelimitBackendStub) Execute(query string) ([]sqlbackend.Row, error) {
	b.queries = append(b.queries, query)
	return nil, nil
}

func (b *stagedCrossAxisPrelimitBackendStub) ExecuteArrow(query string) (*sqlbackend.ColumnarResult, error) {
	b.queries = append(b.queries, query)
	time.Sleep(time.Millisecond)
	switch {
	case strings.Contains(query, "__piv_visible_values"):
		return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
			"month":                    {nil, nil, "2026-01", "2026-01", "2026-02", "2026-02", "Others (1 row not shown)", "Others (1 row not shown)"},
			"arrest":                   {false, true, false, true, false, true, false, true},
			"Y_Coordinate":             {int64(100), int64(200), int64(10), int64(20), int64(30), int64(40), int64(60), int64(140)},
			dataLimitSQLIsOthersColumn: {false, false, false, false, false, false, true, true},
		}), nil
	case strings.Contains(query, dataLimitSQLCountColumn):
		return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
			dataLimitSQLCountColumn: {int64(3)},
		}), nil
	case strings.Contains(query, `AS "Y_Coordinate"`) && !strings.Contains(query, "GROUP BY"):
		return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
			"Y_Coordinate": {int64(300)},
		}), nil
	default:
		return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
			"month":        {"2026-01", "2026-02", "2026-03"},
			"Y_Coordinate": {int64(30), int64(70), int64(200)},
		}), nil
	}
}

func (b *stagedCrossAxisPrelimitBackendStub) ExecuteArrowColumns(query string, _ []string) (*sqlbackend.ColumnarResult, error) {
	return b.ExecuteArrow(query)
}

func (b *stagedCrossAxisPrelimitBackendStub) GetDistinctValues(string, string, *int) ([]string, error) {
	return nil, nil
}

func (b *stagedCrossAxisPrelimitBackendStub) GetApproxCountDistinct(string, string) (int, error) {
	return 0, nil
}

func (b *stagedCrossAxisPrelimitBackendStub) GetTopDistinctValues(string, string, int) ([]string, error) {
	return nil, nil
}

func (b *stagedCrossAxisPrelimitBackendStub) SearchDistinctValues(string, string, string, int, string) ([]string, error) {
	return nil, nil
}

func clearStagedLevelCountMemoryCacheForTest() {
	stagedLevelCountCache.mu.Lock()
	defer stagedLevelCountCache.mu.Unlock()
	stagedLevelCountCache.entries = map[string]stagedLevelCount{}
}

func clearStagedQueryResultCacheForTest() {
	stagedQueryResultCache.mu.Lock()
	defer stagedQueryResultCache.mu.Unlock()
	stagedQueryResultCache.entries = map[string]*sqlbackend.ColumnarResult{}
}

func TestPrelimitedVisibleAxisSQLPushIsDefaultEnabled(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_SQL_PUSH", "")
	backend := &prelimitSQLBackendStub{}
	target := mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number"}
	query := &mdx.MdxQuery{
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownMember{
					BaseSet: mdx.CrossJoin{Sets: []any{
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "All"},
							mdx.MembersFunction{MemberRef: mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "Block"}},
						}},
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number", Level: "All"},
						}},
					}},
					TargetHierarchy: &target,
				},
			},
		},
	}
	source, handled, _, err := tryExecutePrelimitedVisibleAxisSQL(
		backend,
		nil,
		&sqlbackend.TranslatedQuery{
			SQL:                `SELECT block, case_number, COUNT(*) AS Row_Count FROM crimes GROUP BY block, case_number ORDER BY block, case_number`,
			RowDimensions:      []string{"block", "case_number"},
			MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{"Row_Count": {Agg: "count", Column: "*"}},
		},
		LayoutPlan{
			RowDims: []string{"block", "case_number"},
			RowLevels: []sqlbackend.DimensionLevel{
				{Dimension: "Crime", Level: "Block"},
				{Dimension: "Crime", Level: "Case Number"},
			},
			MeasureAliases: []string{"Row_Count"},
		},
		query,
		renderOptions{VisibleRowLimit: 2},
	)
	if err != nil {
		t.Fatalf("tryExecutePrelimitedVisibleAxisSQL returned error: %v", err)
	}
	if !handled || source == nil {
		t.Fatalf("expected default SQL prelimit to handle the request")
	}
	if !strings.Contains(backend.sqlText, "WITH base AS") || !strings.Contains(backend.sqlText, "ROW_NUMBER() OVER") {
		t.Fatalf("expected pushed-down prelimit SQL, got:\n%s", backend.sqlText)
	}
	prelimited, ok := source.(prelimitedAxisSource)
	if !ok {
		t.Fatalf("expected prelimited axis source, got %T", source)
	}
	tuples, limit, ok := prelimited.prelimitedAxis(visibleAxisLimitAxis1, []string{"block", "case_number"})
	if !ok {
		t.Fatalf("expected prelimited row axis")
	}
	if limit.hiddenCount != 2 || len(tuples) != 5 {
		t.Fatalf("unexpected prelimit shape: limit=%#v tuples=%d", limit, len(tuples))
	}
	lastTuple := tuples[len(tuples)-1]
	lastMember := lastTuple.Members[len(lastTuple.Members)-1]
	if got := lastMember.Caption; got != "Others (2 rows not shown)" {
		t.Fatalf("expected Others tuple, got %q", got)
	}
}

func TestPrelimitedVisibleAxisSQLUsesStagedSourceWhenAvailable(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_SQL_PUSH", "")
	t.Setenv("PIV_DATA_LIMIT_SQL_STAGED", "")
	backend := &stagedPrelimitBackendStub{}
	target := mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number"}
	query := &mdx.MdxQuery{
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownMember{
					BaseSet: mdx.CrossJoin{Sets: []any{
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "All"},
							mdx.MembersFunction{MemberRef: mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "Block"}},
						}},
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number", Level: "All"},
						}},
					}},
					TargetHierarchy: &target,
				},
			},
		},
	}
	source, handled, profile, err := tryExecutePrelimitedVisibleAxisSQL(
		backend,
		nil,
		&sqlbackend.TranslatedQuery{
			SQL:           `SELECT block, case_number, COUNT(*) AS Row_Count FROM crimes GROUP BY block, case_number ORDER BY block, case_number`,
			SourceSQL:     "crimes",
			DimensionSQL:  map[string]string{"block": `"Block"`, "case_number": `"Case Number"`},
			MeasureSQL:    map[string]string{"Row_Count": "COUNT(*)"},
			RowDimensions: []string{"block", "case_number"},
			Measures:      []string{"Row_Count"},
			MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
				"Row_Count": {Agg: "count", Column: "*"},
			},
		},
		LayoutPlan{
			RowDims: []string{"block", "case_number"},
			RowLevels: []sqlbackend.DimensionLevel{
				{Dimension: "Crime", Level: "Block"},
				{Dimension: "Crime", Level: "Case Number"},
			},
			MeasureAliases: []string{"Row_Count"},
		},
		query,
		renderOptions{VisibleRowLimit: 2},
	)
	if err != nil {
		t.Fatalf("tryExecutePrelimitedVisibleAxisSQL returned error: %v", err)
	}
	if !handled || source == nil {
		t.Fatalf("expected staged SQL prelimit to handle the request")
	}
	if profile.SQLElapsed <= 0 || !profile.Columnar || profile.Rows != 7 {
		t.Fatalf("expected staged query profile, got %#v", profile)
	}
	joined := strings.Join(backend.queries, "\n---\n")
	if strings.Contains(joined, "WITH base AS") {
		t.Fatalf("expected staged prelimit SQL without full rollup CTE, got:\n%s", joined)
	}
	if !strings.Contains(joined, dataLimitSQLChildCountColumn) || !strings.Contains(joined, qIdent(dataLimitSQLRankColumn)+" <= 3") {
		t.Fatalf("expected staged per-parent SQL to request visible children plus first hidden child, got:\n%s", joined)
	}
	if !strings.Contains(joined, "__piv_parent") {
		t.Fatalf("expected deeper staged Top-N SQL to reuse already-fetched parent keys, got:\n%s", joined)
	}
	prelimited, ok := source.(prelimitedAxisSource)
	if !ok {
		t.Fatalf("expected prelimited axis source, got %T", source)
	}
	tuples, limit, ok := prelimited.prelimitedAxis(visibleAxisLimitAxis1, []string{"block", "case_number"})
	if !ok {
		t.Fatalf("expected prelimited row axis")
	}
	if limit.hiddenCount != 1 || len(tuples) != 7 {
		t.Fatalf("unexpected prelimit shape: limit=%#v tuples=%d", limit, len(tuples))
	}
	if got := tuples[4].Members[len(tuples[4].Members)-1].Caption; got != "Others (1 row not shown)" {
		t.Fatalf("expected per-parent Others tuple after A's visible children, got %q", got)
	}
	values, ok := prelimited.prelimitedCellValues(visibleAxisLimitAxis1, []string{"Row_Count"})
	if !ok {
		t.Fatalf("expected prelimited cell values")
	}
	if got, want := values[4], int64(3); got != want {
		t.Fatalf("Others value got %#v want %#v", got, want)
	}
}

func TestPromotedTopNCacheUsesLargestConfiguredWindowForFirstLevel(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_PROMOTE_TOPN_CACHE", "1")
	t.Setenv("PIV_DATA_LIMIT_PROMOTED_TOPN_LIMIT", "5000")

	if got, want := promotedStagedDepthRowsFetchLimit(1, 1001), 5001; got != want {
		t.Fatalf("promoted first-depth fetch limit = %d, want %d", got, want)
	}
	if got, want := promotedStagedPerParentVisibleLimit(1, 1000), 5000; got != want {
		t.Fatalf("promoted first-depth per-parent visible limit = %d, want %d", got, want)
	}
	if got := promotedStagedDepthRowsFetchLimit(2, 1001); got != 1001 {
		t.Fatalf("deeper fetch limit should not be promoted, got %d", got)
	}
	if got := promotedStagedPerParentVisibleLimit(2, 1000); got != 1000 {
		t.Fatalf("deeper per-parent limit should not be promoted, got %d", got)
	}
}

func TestPromotedTopNCacheDoesNotPromoteByDefault(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_PROMOTE_TOPN_CACHE", "")
	t.Setenv("PIV_DATA_LIMIT_PROMOTED_TOPN_LIMIT", "5000")

	if got, want := promotedStagedDepthRowsFetchLimit(1, 1001), 1001; got != want {
		t.Fatalf("default first-depth fetch limit = %d, want %d", got, want)
	}
	if got, want := promotedStagedPerParentVisibleLimit(1, 1000), 1000; got != want {
		t.Fatalf("default first-depth per-parent visible limit = %d, want %d", got, want)
	}
}

func TestStagedPerParentDepthVisibleLimitUsesGlobalTupleBudget(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES", "25000")

	if got, want := stagedPerParentDepthVisibleLimit(1, 1000, 0), 1000; got != want {
		t.Fatalf("first level must keep selected top-N limit, got %d want %d", got, want)
	}
	if got, want := stagedPerParentDepthVisibleLimit(2, 1000, 1000), 25; got != want {
		t.Fatalf("second level should divide tuple budget across visible parents, got %d want %d", got, want)
	}
	if got, want := stagedPerParentDepthVisibleLimit(3, 1000, 40000), 1; got != want {
		t.Fatalf("child window must keep at least one visible child per parent, got %d want %d", got, want)
	}
}

func TestStagedPerParentDepthVisibleLimitDefaultProtectsNestedFanout(t *testing.T) {
	if got, want := stagedPerParentDepthVisibleLimit(2, 1000, 1000), 5; got != want {
		t.Fatalf("default nested depth limit got %d want %d", got, want)
	}
}

func TestStagedPerParentDepthVisibleLimitCanBeDisabled(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES", "0")

	if got, want := stagedPerParentDepthVisibleLimit(2, 1000, 1000), 1000; got != want {
		t.Fatalf("disabled tuple budget should preserve selected top-N limit, got %d want %d", got, want)
	}
}

func TestStagedPerParentUsesDepthBudgetForVisibleChildren(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES", "2")

	backend := &stagedPrelimitBackendStub{}
	translated := &sqlbackend.TranslatedQuery{
		SQL:           `SELECT block, case_number, COUNT(*) AS Row_Count FROM crimes GROUP BY block, case_number ORDER BY block, case_number`,
		SourceSQL:     "crimes",
		DimensionSQL:  map[string]string{"block": `"Block"`, "case_number": `"Case Number"`},
		MeasureSQL:    map[string]string{"Row_Count": "COUNT(*)"},
		RowDimensions: []string{"block", "case_number"},
		Measures:      []string{"Row_Count"},
		MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
			"Row_Count": {Agg: "count", Column: "*"},
		},
	}
	request := prelimitedAxisRequest{
		axis: visibleAxisLimitAxis1,
		dims: []dimDef{
			{Dimension: "Crime", Level: "Block", Alias: "block"},
			{Dimension: "Crime", Level: "Case Number", Alias: "case_number"},
		},
		aliases:        []string{"block", "case_number"},
		measureAliases: []string{"Row_Count"},
	}
	source, handled, _, err := tryExecuteStagedPerParentPrelimitedVisibleAxisSQL(
		&stagedPrelimitRunner{backend: backend},
		translated,
		request,
		100,
		map[string]any{"Row_Count": int64(10)},
		[]int{0, 2, 1000},
		1000,
	)
	if err != nil || !handled || source == nil {
		t.Fatalf("staged per-parent execution got handled=%t source=%T err=%v", handled, source, err)
	}
	prelimited, ok := source.(prelimitedAxisSource)
	if !ok {
		t.Fatalf("expected prelimited axis source, got %T", source)
	}
	tuples, _, ok := prelimited.prelimitedAxis(visibleAxisLimitAxis1, []string{"block", "case_number"})
	if !ok {
		t.Fatalf("expected prelimited row axis")
	}
	captions := make([]string, 0, len(tuples))
	for _, tuple := range tuples {
		if len(tuple.Members) == 0 {
			continue
		}
		captions = append(captions, tuple.Members[len(tuple.Members)-1].Caption)
	}
	joinedCaptions := strings.Join(captions, "|")
	if strings.Contains(joinedCaptions, "A2") || strings.Contains(joinedCaptions, "A3") {
		t.Fatalf("depth budget leaked hidden child rows into visible tuples: %s", joinedCaptions)
	}
	if !strings.Contains(joinedCaptions, "Others (2 rows not shown)") {
		t.Fatalf("expected depth-budget Others tuple, got: %s", joinedCaptions)
	}
	joinedQueries := strings.Join(backend.queries, "\n---\n")
	if !strings.Contains(joinedQueries, "__piv_d2_ranked") || !strings.Contains(joinedQueries, qIdent(dataLimitSQLRankColumn)+" <= 2") {
		t.Fatalf("deeper staged SQL did not request the depth-budget sentinel row:\n%s", joinedQueries)
	}
}

func TestPrelimitedVisibleAxisSQLUsesStagedSourceForMultipleMeasures(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_SQL_PUSH", "")
	t.Setenv("PIV_DATA_LIMIT_SQL_STAGED", "")
	backend := &stagedPrelimitBackendStub{}
	target := mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number"}
	query := &mdx.MdxQuery{
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownMember{
					BaseSet: mdx.CrossJoin{Sets: []any{
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "All"},
							mdx.MembersFunction{MemberRef: mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "Block"}},
						}},
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number", Level: "All"},
						}},
					}},
					TargetHierarchy: &target,
				},
			},
		},
	}
	source, handled, profile, err := tryExecutePrelimitedVisibleAxisSQL(
		backend,
		nil,
		&sqlbackend.TranslatedQuery{
			SQL:           `SELECT block, case_number, COUNT(*) AS Row_Count, SUM("Latitude") AS Latitude FROM crimes GROUP BY block, case_number ORDER BY block, case_number`,
			SourceSQL:     "crimes",
			DimensionSQL:  map[string]string{"block": `"Block"`, "case_number": `"Case Number"`},
			MeasureSQL:    map[string]string{"Row_Count": "COUNT(*)", "Latitude": `SUM("Latitude")`},
			RowDimensions: []string{"block", "case_number"},
			Measures:      []string{"Row_Count", "Latitude"},
			MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
				"Row_Count": {Agg: "count", Column: "*"},
				"Latitude":  {Agg: "sum", Column: "Latitude"},
			},
		},
		LayoutPlan{
			RowDims: []string{"block", "case_number"},
			RowLevels: []sqlbackend.DimensionLevel{
				{Dimension: "Crime", Level: "Block"},
				{Dimension: "Crime", Level: "Case Number"},
			},
			MeasureAliases: []string{"Row_Count", "Latitude"},
		},
		query,
		renderOptions{VisibleRowLimit: 2},
	)
	if err != nil {
		t.Fatalf("tryExecutePrelimitedVisibleAxisSQL returned error: %v", err)
	}
	if !handled || source == nil || profile.Rows != 7 {
		t.Fatalf("expected staged SQL prelimit to handle multi-measure request, handled=%t source=%T profile=%#v", handled, source, profile)
	}
	prelimited, ok := source.(prelimitedAxisSource)
	if !ok {
		t.Fatalf("expected prelimited axis source, got %T", source)
	}
	values, ok := prelimited.prelimitedCellValues(visibleAxisLimitAxis1, []string{"Row_Count", "Latitude"})
	if !ok {
		t.Fatalf("expected prelimited multi-measure cell values")
	}
	if got, want := len(values), 14; got != want {
		t.Fatalf("cell value count got %d want %d", got, want)
	}
	if got, want := values[8], int64(3); got != want {
		t.Fatalf("Others Row Count got %#v want %#v", got, want)
	}
	if got, want := values[9], int64(30); got != want {
		t.Fatalf("Others Latitude got %#v want %#v", got, want)
	}
}

func TestPrelimitedVisibleAxisSQLPushesRowLimitBeforeCrossAxisGrouping(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_SQL_PUSH", "")
	t.Setenv("PIV_DATA_LIMIT_SQL_STAGED", "")
	backend := &stagedCrossAxisPrelimitBackendStub{}
	query := &mdx.MdxQuery{
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownLevel{
					BaseSet: mdx.SetExpression{Items: []any{
						mdx.MemberRef{Dimension: "Date", Hierarchy: "Month", Level: "All"},
					}},
				},
			},
		},
		Columns: &mdx.AxisExpression{
			Axis: "COLUMNS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownLevel{
					BaseSet: mdx.SetExpression{Items: []any{
						mdx.MemberRef{Dimension: "Crime", Hierarchy: "Arrest", Level: "All"},
					}},
				},
			},
		},
	}
	source, handled, profile, err := tryExecutePrelimitedVisibleAxisSQL(
		backend,
		nil,
		&sqlbackend.TranslatedQuery{
			SQL:              `SELECT month, arrest, SUM("Y Coordinate") AS Y_Coordinate FROM crimes GROUP BY month, arrest ORDER BY month, arrest`,
			SourceSQL:        "crimes",
			DimensionSQL:     map[string]string{"month": `"Month"`, "arrest": `"Arrest"`},
			MeasureSQL:       map[string]string{"Y_Coordinate": `SUM("Y Coordinate")`},
			RowDimensions:    []string{"month"},
			ColumnDimensions: []string{"arrest"},
			Measures:         []string{"Y_Coordinate"},
			MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
				"Y_Coordinate": {Agg: "sum", Column: "Y Coordinate"},
			},
		},
		LayoutPlan{
			RowDims: []string{"month"},
			RowLevels: []sqlbackend.DimensionLevel{
				{Dimension: "Date", Level: "Month"},
			},
			ColumnDims: []string{"arrest"},
			ColumnLevels: []sqlbackend.DimensionLevel{
				{Dimension: "Crime", Level: "Arrest"},
			},
			MeasureAliases: []string{"Y_Coordinate"},
		},
		query,
		renderOptions{VisibleRowLimit: 2},
	)
	if err != nil {
		t.Fatalf("tryExecutePrelimitedVisibleAxisSQL returned error: %v", err)
	}
	if !handled || source == nil {
		t.Fatalf("expected cross-axis staged prelimit to handle the request")
	}
	if profile.Rows != 8 {
		t.Fatalf("expected final cross-axis payload rows, got profile %#v", profile)
	}
	joined := strings.Join(backend.queries, "\n---\n")
	if !strings.Contains(joined, "__piv_visible_values") || !strings.Contains(joined, "__piv_visible_totals") {
		t.Fatalf("expected SQL to materialize only visible row-window plus Others, got:\n%s", joined)
	}
	if strings.Contains(joined, "WITH __piv_visible(") || strings.Contains(joined, "CAST((\"Month\") AS VARCHAR)") {
		t.Fatalf("cross-axis prelimit must not use the old inline string VALUES join:\n%s", joined)
	}
	if strings.Contains(joined, "GROUP BY month, arrest") {
		t.Fatalf("cross-axis prelimit should not execute the original full row-column grouping:\n%s", joined)
	}
	prelimited, ok := source.(prelimitedAxisSource)
	if !ok {
		t.Fatalf("expected prelimited axis source, got %T", source)
	}
	tuples, limit, ok := prelimited.prelimitedAxis(visibleAxisLimitAxis1, []string{"month"})
	if !ok {
		t.Fatalf("expected prelimited row axis")
	}
	if limit.hiddenCount != 1 || len(tuples) != 4 {
		t.Fatalf("unexpected cross-axis limit shape: limit=%#v tuples=%d", limit, len(tuples))
	}
	if _, ok := prelimited.prelimitedCellValues(visibleAxisLimitAxis1, []string{"Y_Coordinate"}); ok {
		t.Fatalf("cross-axis source must let layout evaluate row-column cells from grouped rows")
	}
	colKeys := source.DistinctKeys([]string{"arrest"}, true)
	if got, want := len(colKeys), 2; got != want {
		t.Fatalf("expected two arrest column members from cross-axis source, got %d: %#v", got, colKeys)
	}
}

func TestSingleLevelCrossAxisPrelimitUsesKnownRowsAdditivePlan(t *testing.T) {
	sqlText := buildStagedCrossAxisPrelimitedValuesSQL(
		&sqlbackend.TranslatedQuery{
			SourceSQL:    "chicago_crimes",
			DimensionSQL: map[string]string{"case_number": `"Case Number"`, "arrest": `"Arrest"`},
			MeasureSQL:   map[string]string{"Row_Count": `COUNT(*)`},
			MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
				"Row_Count": {Agg: "count", Column: "*"},
			},
			HavingSQL: "COUNT(*) IS NOT NULL",
		},
		prelimitedAxisRequest{
			axis:           visibleAxisLimitAxis0,
			aliases:        []string{"case_number"},
			otherAliases:   []string{"arrest"},
			measureAliases: []string{"Row_Count"},
		},
		[]stagedCrossAxisTupleRow{
			{order: 0, depth: 0, values: []string{tupleNilSentinel}},
			{order: 1, depth: 1, values: []string{"HJ590064"}},
			{order: 2, depth: 1, values: []string{"HZ140230"}},
		},
		[]stagedCrossAxisTupleRow{
			{order: 3, depth: 1, values: []string{"Others (8499293 rows not shown)"}},
		},
	)
	if !strings.Contains(sqlText, "__piv_visible_rows") || !strings.Contains(sqlText, "__piv_visible_totals") {
		t.Fatalf("expected known-row additive cross-axis plan, got:\n%s", sqlText)
	}
	if strings.Contains(sqlText, "__piv_cell_groups") || strings.Contains(sqlText, "__piv_ranked_rows") {
		t.Fatalf("known-row additive plan must not rank/group every target member:\n%s", sqlText)
	}
	if got := strings.Count(sqlText, "FROM chicago_crimes"); got != 2 {
		t.Fatalf("known-row additive plan should scan root and visible rows only, got %d scans:\n%s", got, sqlText)
	}
	if !strings.Contains(sqlText, `JOIN __piv_visible_rows v ON "Case Number" IS NOT DISTINCT FROM v."case_number"`) {
		t.Fatalf("expected visible values to join the already-known Top N rows, got:\n%s", sqlText)
	}
	if !strings.Contains(sqlText, `r."Row_Count" - COALESCE(v."Row_Count", 0) AS "Row_Count"`) {
		t.Fatalf("expected Others to be derived by subtracting visible totals from root totals, got:\n%s", sqlText)
	}
}

func TestHierarchicalCrossAxisPrelimitAcceptsPerParentOthersRows(t *testing.T) {
	othersA := "Others (2 rows not shown)"
	othersB := "Others (3 rows not shown)"
	axisSource := &prelimitedAxisRenderSource{
		axis:    visibleAxisLimitAxis1,
		aliases: []string{"month", "block"},
		tuples: []axisRenderTuple{
			{DimValues: []string{tupleNilSentinel, tupleNilSentinel}},
			{DimValues: []string{"2026-01", tupleNilSentinel}},
			{DimValues: []string{"2026-01", "A"}},
			{DimValues: []string{"2026-01", othersA}, Members: []axisRenderMember{{Caption: othersA}}},
			{DimValues: []string{"2026-02", tupleNilSentinel}},
			{DimValues: []string{"2026-02", "B"}},
			{DimValues: []string{"2026-02", othersB}, Members: []axisRenderMember{{Caption: othersB}}},
		},
		limit: visibleAxisLimit{axis: visibleAxisLimitAxis1, visibleCount: 5, hiddenCount: 5},
	}

	visibleRows, othersRows, ok := stagedCrossAxisTupleRows(axisSource, 2)
	if !ok {
		t.Fatalf("expected hierarchical cross-axis rows to be usable")
	}
	if got, want := len(visibleRows), 5; got != want {
		t.Fatalf("visible row count got %d want %d", got, want)
	}
	if got, want := len(othersRows), 2; got != want {
		t.Fatalf("Others row count got %d want %d", got, want)
	}

	sqlText := buildStagedCrossAxisPrelimitedValuesSQL(
		&sqlbackend.TranslatedQuery{
			SourceSQL:        "crimes",
			DimensionSQL:     map[string]string{"month": `"Month"`, "block": `"Block"`, "arrest": `"Arrest"`},
			MeasureSQL:       map[string]string{"Y_Coordinate": `SUM("Y Coordinate")`},
			RowDimensions:    []string{"month", "block"},
			ColumnDimensions: []string{"arrest"},
			Measures:         []string{"Y_Coordinate"},
			MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
				"Y_Coordinate": {Agg: "sum", Column: "Y Coordinate"},
			},
		},
		prelimitedAxisRequest{
			axis: visibleAxisLimitAxis1,
			dims: []dimDef{
				{Dimension: "Date", Level: "Month", Alias: "month"},
				{Dimension: "Crime", Level: "Block", Alias: "block"},
			},
			aliases: []string{"month", "block"},
			otherDims: []dimDef{
				{Dimension: "Crime", Level: "Arrest", Alias: "arrest"},
			},
			otherAliases:   []string{"arrest"},
			measureAliases: []string{"Y_Coordinate"},
		},
		visibleRows,
		othersRows,
	)
	if !strings.Contains(sqlText, "__piv_d2_ranked") || !strings.Contains(sqlText, "__piv_d2_hidden_values") {
		t.Fatalf("expected SQL to rank children and aggregate per-parent Others rows inside DuckDB, got:\n%s", sqlText)
	}
	if !strings.Contains(sqlText, qIdent(dataLimitSQLStringColumn("block"))) || !strings.Contains(sqlText, "Others (") {
		t.Fatalf("expected SQL to emit string override captions for per-parent Others rows, got:\n%s", sqlText)
	}
	if strings.Contains(sqlText, "WITH __piv_visible(") || strings.Contains(sqlText, "__piv_others") || strings.Contains(sqlText, "LEFT JOIN __piv_visible") {
		t.Fatalf("hierarchical cross-axis prelimit must not use the old inline VALUES join path:\n%s", sqlText)
	}
	if strings.Contains(sqlText, "GROUP BY month, block, arrest") {
		t.Fatalf("hierarchical cross-axis prelimit must not fall back to original full grouping:\n%s", sqlText)
	}
}

func TestPrelimitedCrossAxisPayloadUsesStringOverridesForOthers(t *testing.T) {
	others := "Others (2 rows not shown)"
	payload := sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
		"month":                           {"2026-01"},
		"block":                           {nil},
		dataLimitSQLStringColumn("block"): {others},
		"arrest":                          {true},
		"Row_Count":                       {int64(3)},
	})
	axisSource := &prelimitedAxisRenderSource{
		axis:           visibleAxisLimitAxis1,
		aliases:        []string{"month", "block"},
		measureAliases: []string{"Row_Count"},
		tuples: []axisRenderTuple{
			{DimValues: []string{"2026-01", others}, Members: []axisRenderMember{{Caption: others}}},
		},
		limit: visibleAxisLimit{axis: visibleAxisLimitAxis1, visibleCount: 1, hiddenCount: 2},
	}
	source := buildPrelimitedCrossAxisSourceFromPayload(
		payload,
		axisSource,
		prelimitedAxisRequest{
			aliases:        []string{"month", "block"},
			otherAliases:   []string{"arrest"},
			measureAliases: []string{"Row_Count"},
		},
	)
	if source == nil || source.RowCount() != 1 {
		t.Fatalf("expected cross-axis source")
	}
	if got := source.StringValue(0, "block"); got != others {
		t.Fatalf("string override got %q want %q", got, others)
	}
	if got := source.StringValue(0, "month"); got != "2026-01" {
		t.Fatalf("visible typed value string got %q", got)
	}
}

func TestHierarchicalCrossAxisPrelimitLayoutUsesMaterializedCells(t *testing.T) {
	othersA := "Others (2 rows not shown)"
	othersB := "Others (3 rows not shown)"
	axisTuples := []axisRenderTuple{
		{DimValues: []string{tupleNilSentinel, tupleNilSentinel}},
		{DimValues: []string{"2026-01", tupleNilSentinel}},
		{DimValues: []string{"2026-01", "A"}},
		{DimValues: []string{"2026-01", othersA}, Members: []axisRenderMember{{Caption: othersA}}},
		{DimValues: []string{"2026-02", tupleNilSentinel}},
		{DimValues: []string{"2026-02", "B"}},
		{DimValues: []string{"2026-02", othersB}, Members: []axisRenderMember{{Caption: othersB}}},
	}
	rows := []sqlbackend.Row{
		{"month": nil, "block": nil, "arrest": "true", "Row_Count": int64(60)},
		{"month": "2026-01", "block": nil, "arrest": "true", "Row_Count": int64(40)},
		{"month": "2026-01", "block": "A", "arrest": "true", "Row_Count": int64(10)},
		{"month": "2026-01", "block": othersA, "arrest": "true", "Row_Count": int64(30)},
		{"month": "2026-02", "block": nil, "arrest": "true", "Row_Count": int64(20)},
		{"month": "2026-02", "block": "B", "arrest": "true", "Row_Count": int64(7)},
		{"month": "2026-02", "block": othersB, "arrest": "true", "Row_Count": int64(13)},
	}
	stringRows := []map[string]string{
		{"month": tupleNilSentinel, "block": tupleNilSentinel, "arrest": "true", "Row_Count": "60"},
		{"month": "2026-01", "block": tupleNilSentinel, "arrest": "true", "Row_Count": "40"},
		{"month": "2026-01", "block": "A", "arrest": "true", "Row_Count": "10"},
		{"month": "2026-01", "block": othersA, "arrest": "true", "Row_Count": "30"},
		{"month": "2026-02", "block": tupleNilSentinel, "arrest": "true", "Row_Count": "20"},
		{"month": "2026-02", "block": "B", "arrest": "true", "Row_Count": "7"},
		{"month": "2026-02", "block": othersB, "arrest": "true", "Row_Count": "13"},
	}
	source := &prelimitedCrossAxisRenderSource{
		prelimitedAxisRenderSource: &prelimitedAxisRenderSource{
			axis:           visibleAxisLimitAxis1,
			aliases:        []string{"month", "block"},
			measureAliases: []string{"Row_Count"},
			tuples:         axisTuples,
			rows:           rows,
			stringRows:     stringRows,
			limit:          visibleAxisLimit{axis: visibleAxisLimitAxis1, visibleCount: 5, hiddenCount: 5},
		},
		otherAliases: []string{"arrest"},
	}
	axis0Tuples := []axisRenderTuple{{DimValues: []string{"true"}, MeasureAlias: "Row_Count"}}

	values, ok := evaluateCellsForVisibleLimit(
		nil,
		&sqlbackend.TranslatedQuery{MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{"Row_Count": {Agg: "count"}}},
		nil,
		nil,
		nil,
		nil,
		source,
		axis0Tuples,
		axisTuples,
		axis0Tuples,
		axisTuples,
		[]string{"month", "block"},
		[]string{"arrest"},
		[]string{"Row_Count"},
		renderOptions{},
		source.limit,
	)
	if !ok {
		t.Fatalf("expected materialized cross-axis cells to bypass full layout evaluation")
	}
	want := []any{int64(60), int64(40), int64(10), int64(30), int64(20), int64(7), int64(13)}
	if len(values) != len(want) {
		t.Fatalf("value length got %d want %d: %#v", len(values), len(want), values)
	}
	for idx := range want {
		if values[idx] != want[idx] {
			t.Fatalf("value[%d] got %#v want %#v; all=%#v", idx, values[idx], want[idx], values)
		}
	}
}

func TestStagedMetadataDepthCountUsesExactCardinalityAndRollups(t *testing.T) {
	metaPath := filepath.Join(t.TempDir(), "source.metadata.json")
	if err := os.WriteFile(metaPath, []byte(`{
  "columns": [
    {"name": "Block", "exact_cardinality": 65634},
    {"name": "Case Number", "approx_cardinality": 8500000},
    {"name": "Date Year", "exact_cardinality": 25},
    {"name": "Date Month", "exact_cardinality": 300}
  ],
  "rollups": [
    {"levels": ["Date Year", "Date Month"], "counts": [
      {"depth": 1, "cardinality": 25},
      {"depth": 2, "cardinality": 300}
    ]}
  ]
}`), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	cube := &model.CubeConfig{
		Name: "Chicago",
		Source: model.SourceConfig{DuckDB: map[string]any{
			"metadata_path": metaPath,
		}},
	}
	translated := &sqlbackend.TranslatedQuery{
		SourceSQL:    "crimes",
		DimensionSQL: map[string]string{"block": `"Block"`, "year": `"Date Year"`, "month": `"Date Month"`},
		MeasureSQL:   map[string]string{"Row_Count": "COUNT(*)"},
		HavingSQL:    "COUNT(*) IS NOT NULL",
	}
	if got, ok := stagedMetadataDepthCount(cube, translated, []string{"block"}); !ok || got.Count != 65634 || !got.Exact {
		t.Fatalf("expected exact single-column metadata count, got ok=%v count=%#v", ok, got)
	}
	translated.DimensionSQL["case_number"] = `"Case Number"`
	if got, ok := stagedMetadataDepthCount(cube, translated, []string{"case_number"}); !ok || got.Count != 8500000 || got.Exact {
		t.Fatalf("expected approximate single-column metadata count, got ok=%v count=%#v", ok, got)
	}
	if got, ok := stagedMetadataDepthCount(cube, translated, []string{"year", "month"}); !ok || got.Count != 300 || !got.Exact {
		t.Fatalf("expected exact rollup metadata count, got ok=%v count=%#v", ok, got)
	}
	translated.WhereSQL = `"Arrest" = true`
	if _, ok := stagedMetadataDepthCount(cube, translated, []string{"block"}); ok {
		t.Fatalf("filtered counts should not use unfiltered metadata")
	}
}

func TestResolvePrelimitedAxisRequestPrefersHigherCardinalityColumnAxis(t *testing.T) {
	metaPath := filepath.Join(t.TempDir(), "source.metadata.json")
	if err := os.WriteFile(metaPath, []byte(`{
  "columns": [
    {"name": "Arrest", "exact_cardinality": 2},
    {"name": "Case Number", "approx_cardinality": 8500000}
  ]
}`), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	cube := &model.CubeConfig{
		Name: "Chicago",
		Source: model.SourceConfig{DuckDB: map[string]any{
			"metadata_path": metaPath,
		}},
	}
	translated := &sqlbackend.TranslatedQuery{
		RowDimensions:    []string{"arrest"},
		ColumnDimensions: []string{"case_number"},
		DimensionSQL: map[string]string{
			"arrest":      `"Arrest"`,
			"case_number": `"Case Number"`,
		},
		MeasureSQL: map[string]string{"Row_Count": "COUNT(*)"},
		HavingSQL:  "COUNT(*) IS NOT NULL",
	}
	plan := LayoutPlan{
		RowDims:    []string{"Arrest"},
		ColumnDims: []string{"Case Number"},
		RowLevels: []sqlbackend.DimensionLevel{
			{Dimension: "Arrest", Level: "Arrest"},
		},
		ColumnLevels: []sqlbackend.DimensionLevel{
			{Dimension: "Case Number", Level: "Case Number"},
		},
		MeasureAliases: []string{"Row_Count"},
	}
	query := &mdx.MdxQuery{
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.Hierarchize{InnerSet: mdx.DrillDownLevel{BaseSet: mdx.SetExpression{Items: []any{
				mdx.MemberRef{Dimension: "Arrest", Hierarchy: "Arrest", Level: "All"},
			}}}},
		},
		Columns: &mdx.AxisExpression{
			Axis: "COLUMNS",
			Expression: mdx.Hierarchize{InnerSet: mdx.DrillDownLevel{BaseSet: mdx.SetExpression{Items: []any{
				mdx.MemberRef{Dimension: "Case Number", Hierarchy: "Case Number", Level: "All"},
			}}}},
		},
	}

	request, ok := resolvePrelimitedAxisRequest(cube, translated, plan, query, renderOptions{VisibleRowLimit: 1000})
	if !ok {
		t.Fatalf("expected prelimited request")
	}
	if request.axis != visibleAxisLimitAxis0 {
		t.Fatalf("expected high-cardinality column axis to be prelimited, got %s", request.axis.name())
	}
	if !sameStringSlice(request.aliases, []string{"case_number"}) || !sameStringSlice(request.otherAliases, []string{"arrest"}) {
		t.Fatalf("unexpected request aliases: aliases=%v other=%v", request.aliases, request.otherAliases)
	}
}

func TestResolvePrelimitedAxisRequestPrefersHighCardinalityColumnAxisFromExcelMDX(t *testing.T) {
	metaPath := filepath.Join(t.TempDir(), "source.metadata.json")
	if err := os.WriteFile(metaPath, []byte(`{
  "version": 1,
  "row_count": 8500901,
  "columns": [
    {"name": "Arrest", "exact_cardinality": 2, "approx_cardinality": 2},
    {"name": "Case Number", "approx_cardinality": 7383173}
  ]
}`), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	cube := &model.CubeConfig{
		Name: "Chicago Crimes",
		Source: model.SourceConfig{DuckDB: map[string]any{
			"path":          ":memory:",
			"table":         "chicago_crimes",
			"metadata_path": metaPath,
		}},
		Measures: []model.MeasureConfig{
			{Name: "Row Count", Column: "*", Aggregation: "count"},
		},
		Dimensions: []model.DimensionConfig{
			{Name: "Arrest", Hierarchy: []model.LevelConfig{{Name: "Arrest", Column: "Arrest"}}},
			{Name: "Case Number", Hierarchy: []model.LevelConfig{{Name: "Case Number", Column: "Case Number"}}},
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*cube}}, nil)
	statement := `SELECT NON EMPTY Hierarchize({DrilldownLevel({[Case Number].[Case Number].[All]},,,INCLUDE_CALC_MEMBERS)}) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME,[Case Number].[Case Number]KEY0,[Case Number].[Case Number]NAME,[Case Number].[Case Number]MEMBER_VALUE ON COLUMNS , NON EMPTY Hierarchize({DrilldownLevel({[Arrest].[Arrest].[All]},,,INCLUDE_CALC_MEMBERS)}) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME,[Arrest].[Arrest]KEY0,[Arrest].[Arrest]NAME,[Arrest].[Arrest]MEMBER_VALUE ON ROWS  FROM [Chicago Crimes] WHERE ([Measures].[Row Count]) CELL PROPERTIES VALUE`

	prepared, _, err := h.prepareExecutePlan(statement)
	if err != nil {
		t.Fatalf("prepareExecutePlan error: %v", err)
	}
	request, ok := resolvePrelimitedAxisRequest(prepared.Cube, prepared.Translated, prepared.Layout, prepared.Query, renderOptions{VisibleRowLimit: 1000})
	if !ok {
		t.Fatalf("expected prelimited request; rowDims=%#v colDims=%#v rowAliases=%#v colAliases=%#v dimSQL=%#v", prepared.Layout.RowDims, prepared.Layout.ColumnDims, prepared.Translated.RowDimensions, prepared.Translated.ColumnDimensions, prepared.Translated.DimensionSQL)
	}
	if request.axis != visibleAxisLimitAxis0 {
		t.Fatalf("expected high-cardinality column axis prelimit, got axis=%s aliases=%#v other=%#v rowDims=%#v colDims=%#v dimSQL=%#v", request.axis.name(), request.aliases, request.otherAliases, prepared.Layout.RowDims, prepared.Layout.ColumnDims, prepared.Translated.DimensionSQL)
	}
	if !sameStringSlice(request.aliases, []string{"Case_Number_Case_Number"}) || !sameStringSlice(request.otherAliases, []string{"Arrest_Arrest"}) {
		t.Fatalf("unexpected request aliases: aliases=%v other=%v", request.aliases, request.otherAliases)
	}
}

func TestBuildStagedMetadataCountPrelimitedAxisSourceUsesTopValues(t *testing.T) {
	metaPath := filepath.Join(t.TempDir(), "source.metadata.json")
	if err := os.WriteFile(metaPath, []byte(`{
  "version": 2,
  "row_count": 100,
  "columns": [
    {"name": "Case Number", "approx_cardinality": 5, "top_values": [
      {"value": "A", "count": 30},
      {"value": "B", "count": 20},
      {"value": "C", "count": 15},
      {"value": "D", "count": 10}
    ]}
  ]
}`), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	cube := &model.CubeConfig{
		Name: "Chicago",
		Source: model.SourceConfig{DuckDB: map[string]any{
			"metadata_path": metaPath,
		}},
	}
	translated := &sqlbackend.TranslatedQuery{
		DimensionSQL:       map[string]string{"Case_Number_Case_Number": `"Case Number"`},
		MeasureSQL:         map[string]string{"Row_Count": "COUNT(*)"},
		MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{"Row_Count": {Agg: "count"}},
		HavingSQL:          "COUNT(*) IS NOT NULL",
	}
	request := prelimitedAxisRequest{
		axis:           visibleAxisLimitAxis0,
		dims:           []dimDef{{Dimension: "Case Number", Level: "Case Number", Alias: "Case_Number_Case_Number"}},
		aliases:        []string{"Case_Number_Case_Number"},
		measureAliases: []string{"Row_Count"},
	}
	source, ok := buildStagedMetadataCountPrelimitedAxisSource(cube, translated, request, 2, map[string]any{"Row_Count": int64(100)})
	if !ok || source == nil {
		t.Fatalf("expected metadata top-values source")
	}
	if source.RowCount() != 4 {
		t.Fatalf("expected root, two visible members, and Others rows, got %d", source.RowCount())
	}
	if source.limit.visibleCount != 3 || source.limit.hiddenCount != 3 {
		t.Fatalf("unexpected limit: %#v", source.limit)
	}
	if got := source.StringValue(1, "Case_Number_Case_Number"); got != "A" {
		t.Fatalf("first visible member got %q", got)
	}
	if got := source.StringValue(2, "Case_Number_Case_Number"); got != "B" {
		t.Fatalf("second visible member got %q", got)
	}
	if got, _ := source.Value(3, "Row_Count"); got != int64(50) {
		t.Fatalf("Others count got %#v", got)
	}
	if !axisTupleIsDataLimitOthers(source.tuples[3]) {
		t.Fatalf("last tuple should be Data Limit Others: %#v", source.tuples[3])
	}
	// Cardinality came from an approximate estimate, so the label must say so.
	if got := source.tuples[3].Members[0].Caption; got != "Others (about 3 rows not shown)" {
		t.Fatalf("approximate Others caption got %q", got)
	}
}

func TestBuildStagedMetadataCountPrelimitedAxisSourceServesSumMeasures(t *testing.T) {
	metaPath := filepath.Join(t.TempDir(), "source.metadata.json")
	if err := os.WriteFile(metaPath, []byte(`{
  "version": 2,
  "row_count": 100,
  "columns": [
    {"name": "Case Number", "approx_cardinality": 5, "exact_cardinality": 5, "top_values": [
      {"value": "A", "count": 30, "sums": {"Ward": 90.5}},
      {"value": "B", "count": 20, "sums": {"Ward": 40}},
      {"value": "C", "count": 15, "sums": {"Ward": 30}},
      {"value": "D", "count": 10, "sums": {"Ward": 20}}
    ]}
  ]
}`), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	cube := &model.CubeConfig{
		Name: "Chicago",
		Source: model.SourceConfig{DuckDB: map[string]any{
			"metadata_path": metaPath,
		}},
	}
	translated := &sqlbackend.TranslatedQuery{
		DimensionSQL: map[string]string{"Case_Number_Case_Number": `"Case Number"`},
		MeasureSQL:   map[string]string{"Row_Count": "COUNT(*)", "Ward_Sum": `SUM("Ward")`},
		MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
			"Row_Count": {Agg: "count"},
			"Ward_Sum":  {Agg: "sum", Column: "Ward"},
		},
		HavingSQL: "COUNT(*) IS NOT NULL",
	}
	request := prelimitedAxisRequest{
		axis:           visibleAxisLimitAxis0,
		dims:           []dimDef{{Dimension: "Case Number", Level: "Case Number", Alias: "Case_Number_Case_Number"}},
		aliases:        []string{"Case_Number_Case_Number"},
		measureAliases: []string{"Row_Count", "Ward_Sum"},
	}
	totals := map[string]any{"Row_Count": int64(100), "Ward_Sum": 200.5}
	source, ok := buildStagedMetadataCountPrelimitedAxisSource(cube, translated, request, 2, totals)
	if !ok || source == nil {
		t.Fatalf("expected metadata source to serve count-ranked sum measures")
	}
	if got, _ := source.Value(0, "Ward_Sum"); got != 200.5 {
		t.Fatalf("root sum got %#v", got)
	}
	if got, _ := source.Value(1, "Ward_Sum"); got != 90.5 {
		t.Fatalf("first visible sum got %#v", got)
	}
	// Others = 200.5 - (90.5 + 40) for the sum, 100 - 50 for the count.
	if got, _ := source.Value(3, "Ward_Sum"); got != int64(70) {
		t.Fatalf("Others sum got %#v", got)
	}
	if got, _ := source.Value(3, "Row_Count"); got != int64(50) {
		t.Fatalf("Others count got %#v", got)
	}

	// A sum measure without persisted member sums must fall back.
	translated.MeasureDefinitions["Ward_Sum"] = sqlbackend.MeasureDefinition{Agg: "sum", Column: "Latitude"}
	if _, ok := buildStagedMetadataCountPrelimitedAxisSource(cube, translated, request, 2, totals); ok {
		t.Fatalf("expected fallback when member sums are missing")
	}
}

func TestBuildStagedMetadataCountPrelimitedAxisSourceExactCaption(t *testing.T) {
	metaPath := filepath.Join(t.TempDir(), "source.metadata.json")
	if err := os.WriteFile(metaPath, []byte(`{
  "version": 2,
  "row_count": 100,
  "columns": [
    {"name": "Case Number", "approx_cardinality": 5, "exact_cardinality": 5, "top_values": [
      {"value": "A", "count": 30},
      {"value": "B", "count": 20},
      {"value": "C", "count": 15},
      {"value": "D", "count": 10}
    ]}
  ]
}`), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	cube := &model.CubeConfig{
		Name: "Chicago",
		Source: model.SourceConfig{DuckDB: map[string]any{
			"metadata_path": metaPath,
		}},
	}
	translated := &sqlbackend.TranslatedQuery{
		DimensionSQL:       map[string]string{"Case_Number_Case_Number": `"Case Number"`},
		MeasureSQL:         map[string]string{"Row_Count": "COUNT(*)"},
		MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{"Row_Count": {Agg: "count"}},
		HavingSQL:          "COUNT(*) IS NOT NULL",
	}
	request := prelimitedAxisRequest{
		axis:           visibleAxisLimitAxis0,
		dims:           []dimDef{{Dimension: "Case Number", Level: "Case Number", Alias: "Case_Number_Case_Number"}},
		aliases:        []string{"Case_Number_Case_Number"},
		measureAliases: []string{"Row_Count"},
	}
	source, ok := buildStagedMetadataCountPrelimitedAxisSource(cube, translated, request, 2, map[string]any{"Row_Count": int64(100)})
	if !ok || source == nil {
		t.Fatalf("expected metadata top-values source")
	}
	if got := source.tuples[3].Members[0].Caption; got != "Others (3 rows not shown)" {
		t.Fatalf("exact Others caption got %q", got)
	}
}

func TestStagedLevelCountDiskCachePersistsAndInvalidates(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", "1")
	t.Setenv("PIV_DATA_LIMIT_LEVEL_COUNT_DISK_CACHE", "1")
	clearStagedLevelCountMemoryCacheForTest()
	defer clearStagedLevelCountMemoryCacheForTest()

	dir := t.TempDir()
	metaPath := filepath.Join(dir, "source.metadata.json")
	writeMetadata := func(modTime string) {
		t.Helper()
		body := `{
  "version": 1,
  "source_size": 12345,
  "source_mod_time": "` + modTime + `",
  "generated_at": "2026-04-29T00:00:00Z",
  "row_count": 8100000,
  "columns": [],
  "rollups": []
}`
		if err := os.WriteFile(metaPath, []byte(body), 0o644); err != nil {
			t.Fatalf("write metadata: %v", err)
		}
	}
	writeMetadata("2026-04-29T01:00:00Z")

	cube := &model.CubeConfig{
		Name: "Chicago",
		Source: model.SourceConfig{DuckDB: map[string]any{
			"path":          filepath.Join(dir, "chicago.csv"),
			"table":         "crimes",
			"metadata_path": metaPath,
		}},
	}
	translated := &sqlbackend.TranslatedQuery{
		SourceSQL:    "crimes",
		DimensionSQL: map[string]string{"block": `"Block"`, "case_number": `"Case Number"`},
	}

	firstBackend := &stagedPrelimitBackendStub{}
	firstCount, err := executeStagedDepthCount(&stagedPrelimitRunner{backend: firstBackend}, cube, translated, []string{"block", "case_number"})
	if err != nil {
		t.Fatalf("first executeStagedDepthCount returned error: %v", err)
	}
	if firstCount.Count != 4 || !firstCount.Exact || len(firstBackend.queries) != 1 {
		t.Fatalf("expected first count to use SQL once, count=%#v queries=%d", firstCount, len(firstBackend.queries))
	}
	if _, err := os.Stat(stagedLevelCountDiskCachePath(cube)); err != nil {
		t.Fatalf("expected level-count disk cache: %v", err)
	}

	clearStagedLevelCountMemoryCacheForTest()
	secondBackend := &stagedPrelimitBackendStub{}
	secondCount, err := executeStagedDepthCount(&stagedPrelimitRunner{backend: secondBackend}, cube, translated, []string{"block", "case_number"})
	if err != nil {
		t.Fatalf("second executeStagedDepthCount returned error: %v", err)
	}
	if secondCount != firstCount || len(secondBackend.queries) != 0 {
		t.Fatalf("expected second count to come from disk cache, count=%#v queries=%d", secondCount, len(secondBackend.queries))
	}

	writeMetadata("2026-04-29T02:00:00Z")
	clearStagedLevelCountMemoryCacheForTest()
	thirdBackend := &stagedPrelimitBackendStub{}
	thirdCount, err := executeStagedDepthCount(&stagedPrelimitRunner{backend: thirdBackend}, cube, translated, []string{"block", "case_number"})
	if err != nil {
		t.Fatalf("third executeStagedDepthCount returned error: %v", err)
	}
	if thirdCount != firstCount || len(thirdBackend.queries) != 1 {
		t.Fatalf("expected metadata fingerprint change to invalidate disk cache, count=%#v queries=%d", thirdCount, len(thirdBackend.queries))
	}
}

func TestStagedLevelCountDiskCacheUsesSourceFingerprintFallback(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", "1")
	t.Setenv("PIV_DATA_LIMIT_LEVEL_COUNT_DISK_CACHE", "1")
	clearStagedLevelCountMemoryCacheForTest()
	defer clearStagedLevelCountMemoryCacheForTest()

	dir := t.TempDir()
	cachePath := filepath.Join(dir, "source.levelcounts.json")
	cube := &model.CubeConfig{
		Name: "Chicago",
		Source: model.SourceConfig{DuckDB: map[string]any{
			"path":                   ":memory:",
			"table":                  "crimes",
			"source_path":            filepath.Join(dir, "chicago.csv"),
			"source_size":            12345,
			"source_mod_time":        "2026-04-29T01:00:00Z",
			"level_count_cache_path": cachePath,
		}},
	}
	translated := &sqlbackend.TranslatedQuery{
		SourceSQL:    "crimes",
		DimensionSQL: map[string]string{"block": `"Block"`, "case_number": `"Case Number"`},
	}

	firstBackend := &stagedPrelimitBackendStub{}
	if count, err := executeStagedDepthCount(&stagedPrelimitRunner{backend: firstBackend}, cube, translated, []string{"block", "case_number"}); err != nil || count.Count != 4 {
		t.Fatalf("first count got count=%#v err=%v", count, err)
	}
	if len(firstBackend.queries) != 1 {
		t.Fatalf("expected first fallback count to use SQL once, queries=%d", len(firstBackend.queries))
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected fallback level-count disk cache: %v", err)
	}

	clearStagedLevelCountMemoryCacheForTest()
	secondBackend := &stagedPrelimitBackendStub{}
	if count, err := executeStagedDepthCount(&stagedPrelimitRunner{backend: secondBackend}, cube, translated, []string{"block", "case_number"}); err != nil || count.Count != 4 {
		t.Fatalf("second count got count=%#v err=%v", count, err)
	}
	if len(secondBackend.queries) != 0 {
		t.Fatalf("expected second fallback count to come from disk cache, queries=%d", len(secondBackend.queries))
	}

	cube.Source.DuckDB["source_mod_time"] = "2026-04-29T02:00:00Z"
	clearStagedLevelCountMemoryCacheForTest()
	thirdBackend := &stagedPrelimitBackendStub{}
	if count, err := executeStagedDepthCount(&stagedPrelimitRunner{backend: thirdBackend}, cube, translated, []string{"block", "case_number"}); err != nil || count.Count != 4 {
		t.Fatalf("third count got count=%#v err=%v", count, err)
	}
	if len(thirdBackend.queries) != 1 {
		t.Fatalf("expected source fingerprint change to invalidate fallback disk cache, queries=%d", len(thirdBackend.queries))
	}
}

func TestStagedQueryResultCacheAvoidsRepeatedVisibleWindowSQL(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", "1")
	t.Setenv("PIV_DATA_LIMIT_LEVEL_COUNT_DISK_CACHE", "1")
	t.Setenv("PIV_DATA_LIMIT_QUERY_RESULT_CACHE", "1")
	clearStagedLevelCountMemoryCacheForTest()
	clearStagedQueryResultCacheForTest()
	defer clearStagedLevelCountMemoryCacheForTest()
	defer clearStagedQueryResultCacheForTest()

	dir := t.TempDir()
	cube := &model.CubeConfig{
		Name: "Chicago",
		Source: model.SourceConfig{DuckDB: map[string]any{
			"path":                   ":memory:",
			"table":                  "crimes",
			"source_path":            filepath.Join(dir, "chicago.csv"),
			"source_size":            12345,
			"source_mod_time":        "2026-04-29T01:00:00Z",
			"level_count_cache_path": filepath.Join(dir, "source.levelcounts.json"),
		}},
	}
	translated := &sqlbackend.TranslatedQuery{
		SQL:           `SELECT block, case_number, COUNT(*) AS Row_Count FROM crimes GROUP BY block, case_number ORDER BY block, case_number`,
		SourceSQL:     "crimes",
		DimensionSQL:  map[string]string{"block": `"Block"`, "case_number": `"Case Number"`},
		MeasureSQL:    map[string]string{"Row_Count": "COUNT(*)"},
		RowDimensions: []string{"block", "case_number"},
		Measures:      []string{"Row_Count"},
		MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
			"Row_Count": {Agg: "count", Column: "*"},
		},
	}
	request := prelimitedAxisRequest{
		axis: visibleAxisLimitAxis1,
		dims: []dimDef{
			{Dimension: "Crime", Level: "Block", Alias: "block"},
			{Dimension: "Crime", Level: "Case Number", Alias: "case_number"},
		},
		aliases:        []string{"block", "case_number"},
		measureAliases: []string{"Row_Count"},
	}

	firstBackend := &stagedPrelimitBackendStub{}
	firstSource, handled, _, err := tryExecuteStagedPrelimitedVisibleAxisSQL(firstBackend, cube, translated, request, 2)
	if err != nil || !handled || firstSource == nil {
		t.Fatalf("first staged execution got handled=%t source=%T err=%v", handled, firstSource, err)
	}
	if len(firstBackend.queries) == 0 {
		t.Fatalf("expected first staged execution to populate query caches")
	}

	secondBackend := &stagedPrelimitBackendStub{}
	secondSource, handled, _, err := tryExecuteStagedPrelimitedVisibleAxisSQL(secondBackend, cube, translated, request, 2)
	if err != nil || !handled || secondSource == nil {
		t.Fatalf("second staged execution got handled=%t source=%T err=%v", handled, secondSource, err)
	}
	if len(secondBackend.queries) != 0 {
		t.Fatalf("expected repeated staged execution to use cached query results, queries=%d", len(secondBackend.queries))
	}
}

func TestPrelimitedVisibleAxisSQLUsesHiddenQueryForAverageOthers(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_SQL_PUSH", "")
	t.Setenv("PIV_DATA_LIMIT_SQL_STAGED", "")
	backend := &stagedPrelimitBackendStub{}
	target := mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number"}
	query := &mdx.MdxQuery{
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownMember{
					BaseSet: mdx.CrossJoin{Sets: []any{
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "All"},
							mdx.MembersFunction{MemberRef: mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "Block"}},
						}},
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number", Level: "All"},
						}},
					}},
					TargetHierarchy: &target,
				},
			},
		},
	}
	source, handled, _, err := tryExecutePrelimitedVisibleAxisSQL(
		backend,
		nil,
		&sqlbackend.TranslatedQuery{
			SQL:           `SELECT block, case_number, AVG("Latitude") AS Avg_Latitude FROM crimes GROUP BY block, case_number ORDER BY block, case_number`,
			SourceSQL:     "crimes",
			DimensionSQL:  map[string]string{"block": `"Block"`, "case_number": `"Case Number"`},
			MeasureSQL:    map[string]string{"Avg_Latitude": `AVG("Latitude")`},
			RowDimensions: []string{"block", "case_number"},
			Measures:      []string{"Avg_Latitude"},
			MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
				"Avg_Latitude": {Agg: "avg", Column: "Latitude"},
			},
		},
		LayoutPlan{
			RowDims: []string{"block", "case_number"},
			RowLevels: []sqlbackend.DimensionLevel{
				{Dimension: "Crime", Level: "Block"},
				{Dimension: "Crime", Level: "Case Number"},
			},
			MeasureAliases: []string{"Avg_Latitude"},
		},
		query,
		renderOptions{VisibleRowLimit: 2},
	)
	if err != nil {
		t.Fatalf("tryExecutePrelimitedVisibleAxisSQL returned error: %v", err)
	}
	if !handled || source == nil {
		t.Fatalf("expected staged SQL prelimit to handle average request")
	}
	joined := strings.Join(backend.queries, "\n---\n")
	if !strings.Contains(joined, "__piv_hidden_groups") || !strings.Contains(joined, `AVG("Latitude") AS "Avg_Latitude"`) {
		t.Fatalf("expected exact hidden-window aggregate SQL for average Others, got:\n%s", joined)
	}
	prelimited, ok := source.(prelimitedAxisSource)
	if !ok {
		t.Fatalf("expected prelimited axis source, got %T", source)
	}
	values, ok := prelimited.prelimitedCellValues(visibleAxisLimitAxis1, []string{"Avg_Latitude"})
	if !ok {
		t.Fatalf("expected prelimited average values")
	}
	if got, want := values[len(values)-1], float64(80); got != want {
		t.Fatalf("Others average got %#v want %#v", got, want)
	}
}

func TestBuildPrelimitedAxisSourceFromLeafPayloadAggregatesOthers(t *testing.T) {
	payload := sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
		"a":         {"A", "A", "B", "B", "C"},
		"b":         {"X", "Y", "X", "Y", "X"},
		"Row_Count": {int64(10), int64(5), int64(3), int64(2), int64(1)},
	})
	request := prelimitedAxisRequest{
		axis:           visibleAxisLimitAxis0,
		dims:           []dimDef{{Dimension: "T", Level: "A", Alias: "a"}, {Dimension: "T", Level: "B", Alias: "b"}},
		aliases:        []string{"a", "b"},
		measureAliases: []string{"Row_Count"},
	}

	source := buildPrelimitedAxisSourceFromLeafPayload(payload, nil, request, 6)
	if source == nil {
		t.Fatalf("expected prelimited source")
	}
	if source.limit.visibleCount != 5 || source.limit.hiddenCount != 4 {
		t.Fatalf("unexpected limit: %#v", source.limit)
	}
	if got, want := len(source.tuples), 6; got != want {
		t.Fatalf("tuple count got %d want %d", got, want)
	}
	last := source.tuples[len(source.tuples)-1]
	if len(last.Members) == 0 || last.Members[len(last.Members)-1].Caption != "Others (4 rows not shown)" {
		t.Fatalf("expected Others tuple, got %#v", last)
	}
	if got, want := source.valuesByAlias["Row_Count"][len(source.valuesByAlias["Row_Count"])-1], int64(11); got != want {
		t.Fatalf("Others value got %#v want %#v", got, want)
	}
}

func TestStagedMetadataSourceServesSumRankedWindow(t *testing.T) {
	metaPath := filepath.Join(t.TempDir(), "source.metadata.json")
	if err := os.WriteFile(metaPath, []byte(`{
  "version": 3,
  "row_count": 100,
  "columns": [
    {"name": "Customer", "approx_cardinality": 4, "exact_cardinality": 4,
     "top_values": [
      {"value": "A", "count": 40, "sums": {"Revenue": 10}},
      {"value": "B", "count": 30, "sums": {"Revenue": 500}},
      {"value": "C", "count": 20, "sums": {"Revenue": 300}}
     ],
     "top_values_by_sum": {"Revenue": [
      {"value": "B", "count": 30, "sums": {"Revenue": 500}},
      {"value": "C", "count": 20, "sums": {"Revenue": 300}},
      {"value": "D", "count": 10, "sums": {"Revenue": 190}}
     ]}}
  ]
}`), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	cube := &model.CubeConfig{
		Name:   "Sales",
		Source: model.SourceConfig{DuckDB: map[string]any{"metadata_path": metaPath}},
	}
	translated := &sqlbackend.TranslatedQuery{
		DimensionSQL: map[string]string{"Customer": `"Customer"`},
		MeasureSQL:   map[string]string{"Revenue": `SUM("Revenue")`, "Row_Count": "COUNT(*)"},
		MeasureDefinitions: map[string]sqlbackend.MeasureDefinition{
			"Revenue":   {Agg: "sum", Column: "Revenue"},
			"Row_Count": {Agg: "count"},
		},
	}
	request := prelimitedAxisRequest{
		axis:           visibleAxisLimitAxis0,
		dims:           []dimDef{{Dimension: "Sales", Level: "Customer", Alias: "Customer"}},
		aliases:        []string{"Customer"},
		measureAliases: []string{"Revenue", "Row_Count"},
	}
	totals := map[string]any{"Revenue": 1000.0, "Row_Count": int64(100)}
	source, ok := buildStagedMetadataCountPrelimitedAxisSource(cube, translated, request, 2, totals)
	if !ok || source == nil {
		t.Fatalf("expected SUM-ranked metadata window")
	}
	// Ranked by Revenue: B, C visible; Others = 1000-800 revenue, 100-50 rows.
	if got, _ := source.Value(1, "Revenue"); got != 500.0 {
		t.Fatalf("first visible member should be B (500), got %#v", got)
	}
	if got, _ := source.Value(2, "Row_Count"); got != int64(20) {
		t.Fatalf("second visible count got %#v", got)
	}
	if got, _ := source.Value(3, "Revenue"); got != int64(200) {
		t.Fatalf("Others revenue got %#v", got)
	}
	if got, _ := source.Value(3, "Row_Count"); got != int64(50) {
		t.Fatalf("Others count got %#v", got)
	}

	// A SUM over a column without a persisted ranking must fall back.
	translated.MeasureDefinitions["Revenue"] = sqlbackend.MeasureDefinition{Agg: "sum", Column: "Cost"}
	if _, ok := buildStagedMetadataCountPrelimitedAxisSource(cube, translated, request, 2, totals); ok {
		t.Fatalf("expected fallback without a SUM ranking for the first measure")
	}
	// AVG can never be served from stored windows.
	translated.MeasureDefinitions["Revenue"] = sqlbackend.MeasureDefinition{Agg: "avg", Column: "Revenue"}
	if _, ok := buildStagedMetadataCountPrelimitedAxisSource(cube, translated, request, 2, totals); ok {
		t.Fatalf("expected fallback for AVG")
	}
}
