package execute

import (
	"fmt"
	"strings"
	"testing"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
)

type aggBackendStub struct {
	sqlCalls                 []string
	executeCalls             int
	executeArrowCalls        int
	executeArrowColumnsCalls int
	executeFn                func(string) ([]sql.Row, error)
	executeArrowFn           func(string) (*sql.ColumnarResult, error)
	executeArrowColumnsFn    func(string, []string) (*sql.ColumnarResult, error)
}

func (b *aggBackendStub) Execute(sqlText string) ([]sql.Row, error) {
	b.executeCalls++
	b.sqlCalls = append(b.sqlCalls, sqlText)
	if b.executeFn != nil {
		return b.executeFn(sqlText)
	}
	return []sql.Row{{"__v": 1}}, nil
}

func (b *aggBackendStub) ExecuteArrow(sqlText string) (*sql.ColumnarResult, error) {
	b.executeArrowCalls++
	if b.executeArrowFn != nil {
		return b.executeArrowFn(sqlText)
	}
	return nil, fmt.Errorf("no arrow payload configured")
}

func (b *aggBackendStub) ExecuteArrowColumns(sqlText string, columns []string) (*sql.ColumnarResult, error) {
	b.executeArrowColumnsCalls++
	if b.executeArrowColumnsFn != nil {
		return b.executeArrowColumnsFn(sqlText, columns)
	}
	return nil, fmt.Errorf("no projected arrow payload configured")
}

func (b *aggBackendStub) GetDistinctValues(_ string, _ string, _ *int) ([]string, error) {
	return nil, nil
}

func (b *aggBackendStub) GetApproxCountDistinct(_ string, _ string) (int, error) {
	return 0, nil
}

func (b *aggBackendStub) GetTopDistinctValues(_ string, _ string, _ int) ([]string, error) {
	return nil, nil
}

func (b *aggBackendStub) SearchDistinctValues(_ string, _ string, _ string, _ int, _ string) ([]string, error) {
	return nil, nil
}

func sampleAggregationCube() *model.CubeConfig {
	return &model.CubeConfig{
		Name: "Model",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "fact"},
		},
		Measures: []model.MeasureConfig{
			{Name: "Row Count", Column: "*", Aggregation: "count"},
			{Name: "Amount", Column: "amount", Aggregation: "sum"},
		},
		Dimensions: []model.DimensionConfig{
			{
				Name:      "D",
				Hierarchy: []model.LevelConfig{{Name: "K", Column: "k"}},
			},
		},
	}
}

func sampleAggregationCubeTwoDims() *model.CubeConfig {
	return &model.CubeConfig{
		Name: "Model",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "fact"},
		},
		Measures: []model.MeasureConfig{
			{Name: "Row Count", Column: "*", Aggregation: "count"},
		},
		Dimensions: []model.DimensionConfig{
			{
				Name:      "D",
				Hierarchy: []model.LevelConfig{{Name: "K", Column: "k"}},
			},
			{
				Name:      "C",
				Hierarchy: []model.LevelConfig{{Name: "L", Column: "l"}},
			},
		},
	}
}

func newAggregationEvaluator(
	backend sql.Backend,
	cube *model.CubeConfig,
	mdxAST *mdx.MdxQuery,
	rowDims []dimDef,
	colDims []dimDef,
) *MeasureContextEvaluator {
	if mdxAST == nil {
		mdxAST = &mdx.MdxQuery{}
	}
	return newMeasureContextEvaluator(
		backend,
		"duckdb",
		&sql.TranslatedQuery{MeasureDefinitions: map[string]sql.MeasureDefinition{}},
		cube,
		mdxAST,
		rowDims,
		colDims,
	)
}

func groupingCallCount(calls []string) int {
	count := 0
	for _, call := range calls {
		if strings.Contains(call, "GROUP BY GROUPING SETS") {
			count++
		}
	}
	return count
}

func matrixValue(
	e *MeasureContextEvaluator,
	values map[matrixValueKey]any,
	measure string,
	row []string,
	col []string,
) any {
	return values[e.matrixKey(measure, row, col)]
}

func rowValue(
	e *MeasureContextEvaluator,
	values map[rowValueKey]any,
	measure string,
	row []string,
) any {
	return values[e.rowKey(measure, row)]
}

func TestAggExprForMeasureUsesUnquotedStarForRowCount(t *testing.T) {
	e := newAggregationEvaluator(&aggBackendStub{}, sampleAggregationCube(), nil, nil, nil)
	if got := e.aggExprForMeasure("Row_Count"); got != "COUNT(*)" {
		t.Fatalf("unexpected row-count agg expr: %s", got)
	}
}

func TestAggExprForMeasureQuotesRegularColumns(t *testing.T) {
	e := newAggregationEvaluator(&aggBackendStub{}, sampleAggregationCube(), nil, nil, nil)
	if got := e.aggExprForMeasure("Amount"); got != `SUM("amount")` {
		t.Fatalf("unexpected amount agg expr: %s", got)
	}
}

func TestBuildSlicerWherePartsHandlesMixedNumericAndNoneMembers(t *testing.T) {
	mdxAST := &mdx.MdxQuery{
		Slicer: []mdx.MemberRef{
			{Dimension: "D", Hierarchy: "K", Level: "K", Member: "1.E0"},
			{Dimension: "D", Hierarchy: "K", Level: "K", Member: "None"},
		},
	}
	e := newAggregationEvaluator(&aggBackendStub{}, sampleAggregationCube(), mdxAST, nil, nil)
	whereSQL := strings.Join(e.slicerWhereParts, " AND ")
	if !strings.Contains(whereSQL, `"k" = '1.E0'`) {
		t.Fatalf("missing numeric slicer predicate: %s", whereSQL)
	}
	if !strings.Contains(whereSQL, `CAST("k" AS VARCHAR) = 'None'`) {
		t.Fatalf("missing textual none slicer predicate: %s", whereSQL)
	}
	if !strings.Contains(whereSQL, `"k" IS NULL`) {
		t.Fatalf("missing null slicer predicate: %s", whereSQL)
	}
}

func TestBatchValuesForRowsUsesSingleRollupQuery(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(sqlText string) ([]sql.Row, error) {
			if strings.Contains(sqlText, "GROUP BY GROUPING SETS") {
				return []sql.Row{
					{"__rk0": nil, "__grk0": 1, "__m0": 3},
					{"__rk0": "A", "__grk0": 0, "__m0": 2},
					{"__rk0": "B", "__grk0": 0, "__m0": 1},
				}, nil
			}
			return []sql.Row{{"__v": 0}}, nil
		},
	}
	e := newAggregationEvaluator(
		backend,
		sampleAggregationCube(),
		nil,
		[]dimDef{{Dimension: "D", Level: "K", Alias: "D_K"}},
		nil,
	)

	values := e.BatchValuesForRows(
		[]string{"Row_Count", "Row_Count"},
		[][]string{{tupleNilSentinel}, {"A"}, {"B"}},
		[]string{},
	)

	if groupingCallCount(backend.sqlCalls) != 1 {
		t.Fatalf("expected one grouping-sets call, got %d", groupingCallCount(backend.sqlCalls))
	}
	if !strings.Contains(backend.sqlCalls[len(backend.sqlCalls)-1], `COUNT(*) AS "__m0"`) {
		t.Fatalf("expected count projection in grouping query: %s", backend.sqlCalls[len(backend.sqlCalls)-1])
	}
	if !strings.Contains(backend.sqlCalls[len(backend.sqlCalls)-1], `ORDER BY "__rk0" NULLS LAST, "__grk0" ASC`) {
		t.Fatalf("expected ordered grouping query: %s", backend.sqlCalls[len(backend.sqlCalls)-1])
	}
	if got := rowValue(e, values, "Row_Count", []string{tupleNilSentinel}); got != 3 {
		t.Fatalf("unexpected all-row value: %v", got)
	}
	if got := rowValue(e, values, "Row_Count", []string{"A"}); got != 2 {
		t.Fatalf("unexpected A value: %v", got)
	}
	if got := rowValue(e, values, "Row_Count", []string{"B"}); got != 1 {
		t.Fatalf("unexpected B value: %v", got)
	}
}

func TestBatchValuesForMatrixDistinguishesNullMemberAndWildcardContext(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(sqlText string) ([]sql.Row, error) {
			if strings.Contains(sqlText, "GROUP BY GROUPING SETS") {
				return []sql.Row{
					{"__rk0": "A", "__grk0": 0, "__ck0": "X", "__gck0": 0, "__m0": 5},
					{"__rk0": "A", "__grk0": 0, "__ck0": nil, "__gck0": 1, "__m0": 5},
					{"__rk0": nil, "__grk0": 0, "__ck0": "X", "__gck0": 0, "__m0": 2},
					{"__rk0": nil, "__grk0": 1, "__ck0": nil, "__gck0": 1, "__m0": 7},
				}, nil
			}
			return []sql.Row{{"__v": 0}}, nil
		},
	}
	e := newAggregationEvaluator(
		backend,
		sampleAggregationCubeTwoDims(),
		nil,
		[]dimDef{{Dimension: "D", Level: "K", Alias: "D_K"}},
		[]dimDef{{Dimension: "C", Level: "L", Alias: "C_L"}},
	)

	values := e.BatchValuesForMatrix(
		[]string{"Row_Count"},
		[][]string{{"A"}, {"None"}, {tupleNilSentinel}},
		[][]string{{"X"}, {tupleNilSentinel}},
	)

	if groupingCallCount(backend.sqlCalls) != 1 {
		t.Fatalf("expected one grouping-sets call, got %d", groupingCallCount(backend.sqlCalls))
	}
	if !strings.Contains(backend.sqlCalls[len(backend.sqlCalls)-1], `ORDER BY "__rk0" NULLS LAST, "__grk0" ASC, "__ck0" NULLS LAST, "__gck0" ASC`) {
		t.Fatalf("expected ordered matrix grouping query: %s", backend.sqlCalls[len(backend.sqlCalls)-1])
	}
	if got := matrixValue(e, values, "Row_Count", []string{"None"}, []string{"X"}); got != 2 {
		t.Fatalf("unexpected null-member matrix value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{tupleNilSentinel}, []string{tupleNilSentinel}); got != 7 {
		t.Fatalf("unexpected wildcard subtotal matrix value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{tupleNilSentinel}, []string{"X"}); got != nil {
		t.Fatalf("expected missing count-like context to remain nil, got: %v", got)
	}
}

func TestBatchValuesForMatrixHandlesOverlappingRowColColumns(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(sqlText string) ([]sql.Row, error) {
			if strings.Contains(sqlText, "GROUP BY GROUPING SETS") {
				return []sql.Row{
					{"__uk0": "A", "__guk0": 0, "__m0": 2},
					{"__uk0": "B", "__guk0": 0, "__m0": 1},
					{"__uk0": nil, "__guk0": 1, "__m0": 3},
				}, nil
			}
			return []sql.Row{{"__v": 0}}, nil
		},
	}
	e := newAggregationEvaluator(
		backend,
		sampleAggregationCube(),
		nil,
		[]dimDef{{Dimension: "D", Level: "K", Alias: "D_K"}},
		[]dimDef{{Dimension: "D", Level: "K", Alias: "D_K"}},
	)

	values := e.BatchValuesForMatrix(
		[]string{"Row_Count"},
		[][]string{{"A"}, {tupleNilSentinel}},
		[][]string{{"A"}, {"B"}, {tupleNilSentinel}},
	)

	if groupingCallCount(backend.sqlCalls) != 1 {
		t.Fatalf("expected one grouping-sets call, got %d", groupingCallCount(backend.sqlCalls))
	}
	if !strings.Contains(backend.sqlCalls[len(backend.sqlCalls)-1], `ORDER BY "__uk0" NULLS LAST, "__guk0" ASC`) {
		t.Fatalf("expected ordered overlap grouping query: %s", backend.sqlCalls[len(backend.sqlCalls)-1])
	}
	if !strings.Contains(backend.sqlCalls[len(backend.sqlCalls)-1], "__uk0") {
		t.Fatalf("expected overlap projection alias __uk0 in sql: %s", backend.sqlCalls[len(backend.sqlCalls)-1])
	}
	if got := matrixValue(e, values, "Row_Count", []string{"A"}, []string{"A"}); got != 2 {
		t.Fatalf("unexpected A/A value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{"A"}, []string{tupleNilSentinel}); got != 2 {
		t.Fatalf("unexpected A/* value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{tupleNilSentinel}, []string{"A"}); got != 2 {
		t.Fatalf("unexpected */A value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{tupleNilSentinel}, []string{tupleNilSentinel}); got != 3 {
		t.Fatalf("unexpected */* value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{"A"}, []string{"B"}); got != nil {
		t.Fatalf("expected conflicting count-like context to remain nil, got: %v", got)
	}
}

func TestValuePrefersExecuteArrowWhenAvailable(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(_ string) ([]sql.Row, error) {
			return nil, fmt.Errorf("execute should not be used")
		},
		executeArrowFn: func(_ string) (*sql.ColumnarResult, error) {
			return sql.NewColumnarResultFromAnyColumns(map[string][]any{"__v": {42}}), nil
		},
	}
	e := newAggregationEvaluator(backend, sampleAggregationCube(), nil, nil, nil)

	value := e.Value("Row_Count", nil, nil)
	if value != 42 {
		t.Fatalf("unexpected arrow value: %v", value)
	}
	if backend.executeArrowCalls != 1 {
		t.Fatalf("expected one execute_arrow call, got %d", backend.executeArrowCalls)
	}
	if backend.executeCalls != 0 {
		t.Fatalf("expected zero execute calls, got %d", backend.executeCalls)
	}
}

func TestBatchValuesForMatrixPrefersExecuteArrowColumns(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(_ string) ([]sql.Row, error) {
			return nil, fmt.Errorf("execute should not be used")
		},
		executeArrowColumnsFn: func(_ string, _ []string) (*sql.ColumnarResult, error) {
			return sql.NewColumnarResultFromAnyColumns(map[string][]any{
				"__rk0":  {"A", "A"},
				"__grk0": {0, 0},
				"__ck0":  {"X", nil},
				"__gck0": {0, 1},
				"__m0":   {5, 6},
			}), nil
		},
	}
	e := newAggregationEvaluator(
		backend,
		sampleAggregationCubeTwoDims(),
		nil,
		[]dimDef{{Dimension: "D", Level: "K", Alias: "D_K"}},
		[]dimDef{{Dimension: "C", Level: "L", Alias: "C_L"}},
	)

	values := e.BatchValuesForMatrix(
		[]string{"Row_Count"},
		[][]string{{"A"}},
		[][]string{{"X"}, {tupleNilSentinel}},
	)

	if got := matrixValue(e, values, "Row_Count", []string{"A"}, []string{"X"}); got != 5 {
		t.Fatalf("unexpected A/X value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{"A"}, []string{tupleNilSentinel}); got != 6 {
		t.Fatalf("unexpected A/* value: %v", got)
	}
	if backend.executeArrowColumnsCalls != 1 {
		t.Fatalf("expected one execute_arrow_columns call, got %d", backend.executeArrowColumnsCalls)
	}
	if backend.executeCalls != 0 {
		t.Fatalf("expected zero execute calls, got %d", backend.executeCalls)
	}
}

func TestBatchValuesForRowsPreservesEmptyStringMemberVsWildcard(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(sqlText string) ([]sql.Row, error) {
			if strings.Contains(sqlText, "GROUP BY GROUPING SETS") {
				return []sql.Row{
					{"__rk0": "", "__grk0": 0, "__m0": 137867},
					{"__rk0": nil, "__grk0": 1, "__m0": 254072},
				}, nil
			}
			return []sql.Row{{"__v": 0}}, nil
		},
	}
	e := newAggregationEvaluator(
		backend,
		sampleAggregationCube(),
		nil,
		[]dimDef{{Dimension: "D", Level: "K", Alias: "D_K"}},
		nil,
	)

	values := e.BatchValuesForRows(
		[]string{"Row_Count"},
		[][]string{{""}, {tupleNilSentinel}},
		[]string{},
	)

	if got := rowValue(e, values, "Row_Count", []string{""}); got != 137867 {
		t.Fatalf("unexpected empty-string member value: %v", got)
	}
	if got := rowValue(e, values, "Row_Count", []string{tupleNilSentinel}); got != 254072 {
		t.Fatalf("unexpected wildcard subtotal value: %v", got)
	}
}

func TestValueTreatsEmptyStringMemberAsConcreteFilter(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(_ string) ([]sql.Row, error) {
			return []sql.Row{{"__v": 1}}, nil
		},
	}
	e := newAggregationEvaluator(
		backend,
		sampleAggregationCube(),
		nil,
		[]dimDef{{Dimension: "D", Level: "K", Alias: "D_K"}},
		nil,
	)

	_ = e.Value("Row_Count", []string{""}, []string{})
	if len(backend.sqlCalls) == 0 {
		t.Fatalf("expected captured SQL call")
	}
	sqlText := backend.sqlCalls[len(backend.sqlCalls)-1]
	if !strings.Contains(sqlText, `"k" = ''`) {
		t.Fatalf("expected empty-string concrete filter in sql, got: %s", sqlText)
	}
}

func TestBatchValuesForMatrixIgnoresUnresolvableLevelColumns(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(sqlText string) ([]sql.Row, error) {
			if strings.Contains(sqlText, "GROUP BY GROUPING SETS") {
				return []sql.Row{
					{"__rk0": "A", "__grk0": 0, "__ck0": "X", "__gck0": 0, "__m0": 5},
					{"__rk0": "A", "__grk0": 0, "__ck0": nil, "__gck0": 1, "__m0": 6},
				}, nil
			}
			return []sql.Row{{"__v": 0}}, nil
		},
	}
	e := newAggregationEvaluator(
		backend,
		sampleAggregationCubeTwoDims(),
		nil,
		[]dimDef{
			{Dimension: "Missing", Level: "Nope", Alias: "Missing_Nope"},
			{Dimension: "D", Level: "K", Alias: "D_K"},
		},
		[]dimDef{
			{Dimension: "C", Level: "L", Alias: "C_L"},
			{Dimension: "Missing2", Level: "Nope", Alias: "Missing2_Nope"},
		},
	)

	values := e.BatchValuesForMatrix(
		[]string{"Row_Count"},
		[][]string{{"left", "A"}, {"right", "A"}},
		[][]string{{"X", "c1"}, {"X", "c2"}, {tupleNilSentinel, tupleNilSentinel}},
	)

	if got := matrixValue(e, values, "Row_Count", []string{"left", "A"}, []string{"X", "c1"}); got != 5 {
		t.Fatalf("unexpected left/Xc1 value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{"right", "A"}, []string{"X", "c2"}); got != 5 {
		t.Fatalf("unexpected right/Xc2 value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{"left", "A"}, []string{tupleNilSentinel, tupleNilSentinel}); got != 6 {
		t.Fatalf("unexpected left/* value: %v", got)
	}
	if got := matrixValue(e, values, "Row_Count", []string{"right", "A"}, []string{tupleNilSentinel, tupleNilSentinel}); got != 6 {
		t.Fatalf("unexpected right/* value: %v", got)
	}
	if groupingCallCount(backend.sqlCalls) != 1 {
		t.Fatalf("expected one grouping query, got %d", groupingCallCount(backend.sqlCalls))
	}
}

func TestSQLColumnExprHandlesQualifiedAndFunctionColumns(t *testing.T) {
	e := newAggregationEvaluator(&aggBackendStub{}, sampleAggregationCube(), nil, nil, nil)
	if got := e.sqlColumnExpr("analytics.sales"); got != `"analytics"."sales"` {
		t.Fatalf("unexpected qualified expression: %s", got)
	}
	fnExpr := `DATE_TRUNC('month', order_date)`
	if got := e.sqlColumnExpr(fnExpr); got != fnExpr {
		t.Fatalf("unexpected function expression rewrite: %s", got)
	}
}

func TestBuildMemberFilterConditionCombinesNumericTextAndNullTokens(t *testing.T) {
	e := newAggregationEvaluator(&aggBackendStub{}, sampleAggregationCube(), nil, nil, nil)
	cond := e.buildMemberFilterCondition(`"k"`, []string{"1", "1", "A", "None"})
	if !strings.Contains(cond, `"k" = '1'`) {
		t.Fatalf("missing numeric predicate in %s", cond)
	}
	if !strings.Contains(cond, `CAST("k" AS VARCHAR) IN ('A', 'None')`) {
		t.Fatalf("missing text/null cast predicate in %s", cond)
	}
	if !strings.Contains(cond, `"k" IS NULL`) {
		t.Fatalf("missing null predicate in %s", cond)
	}
}

func TestExecuteGroupingSetsColumnsBackfillsMissingProjectedColumns(t *testing.T) {
	backend := &aggBackendStub{
		executeArrowColumnsFn: func(_ string, _ []string) (*sql.ColumnarResult, error) {
			return nil, fmt.Errorf("projected arrow unavailable")
		},
		executeArrowFn: func(_ string) (*sql.ColumnarResult, error) {
			return sql.NewColumnarResultFromAnyColumns(map[string][]any{
				"__rk0":  {"A"},
				"__grk0": {0},
				"__m0":   {5},
			}), nil
		},
	}
	e := newAggregationEvaluator(backend, sampleAggregationCubeTwoDims(), nil, nil, nil)
	cols, rowCount, ok := e.executeGroupingSetsColumns("SELECT 1", []string{"__rk0", "__grk0", "__ck0", "__m0"})
	if !ok {
		t.Fatalf("expected arrow fallback columns to succeed")
	}
	if rowCount != 1 {
		t.Fatalf("unexpected row count: %d", rowCount)
	}
	if got, _ := cols.Value(0, "__ck0"); got != nil {
		t.Fatalf("expected missing projected column backfilled with nil, got %#v", got)
	}
}

func TestIntFromAnyCoversCommonCoercions(t *testing.T) {
	cases := []struct {
		Value any
		Want  int
	}{
		{Value: nil, Want: 0},
		{Value: int8(7), Want: 7},
		{Value: uint16(9), Want: 9},
		{Value: float64(3.9), Want: 3},
		{Value: true, Want: 1},
		{Value: false, Want: 0},
		{Value: " 12 ", Want: 12},
		{Value: "not-a-number", Want: 0},
	}
	for _, tc := range cases {
		if got := intFromAny(tc.Value); got != tc.Want {
			t.Fatalf("intFromAny(%v)=%d want %d", tc.Value, got, tc.Want)
		}
	}
}

func TestValueArrowNilHandlingByAggKind(t *testing.T) {
	backend := &aggBackendStub{
		executeArrowFn: func(_ string) (*sql.ColumnarResult, error) {
			return sql.NewColumnarResultFromAnyColumns(map[string][]any{"__v": {nil}}), nil
		},
	}
	e := newAggregationEvaluator(backend, sampleAggregationCube(), nil, nil, nil)
	if got := e.Value("Row_Count", nil, nil); got != 0 {
		t.Fatalf("expected count-like nil value to coerce to 0, got %v", got)
	}
	if got := e.Value("Amount", nil, nil); got != nil {
		t.Fatalf("expected non-count nil value to stay nil, got %v", got)
	}
}
