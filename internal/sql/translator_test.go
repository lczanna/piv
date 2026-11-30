package sql

import (
	"strings"
	"testing"

	"piv/internal/mdx"
	"piv/internal/model"
)

func sampleCube() *model.CubeConfig {
	return &model.CubeConfig{
		Name: "Sales",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "sales"},
		},
		Measures: []model.MeasureConfig{
			{Name: "Revenue", Column: "revenue", Aggregation: "sum", FormatString: "#,##0.00"},
			{Name: "Cost", Column: "cost", Aggregation: "sum", FormatString: "#,##0.00"},
			{Name: "Quantity", Column: "quantity", Aggregation: "sum", FormatString: "#,##0"},
		},
		Dimensions: []model.DimensionConfig{
			{
				Name: "Geography",
				Type: "regular",
				Hierarchy: []model.LevelConfig{
					{Name: "Country", Column: "country"},
					{Name: "Region", Column: "region"},
					{Name: "City", Column: "city"},
				},
			},
			{
				Name: "Product",
				Type: "regular",
				Hierarchy: []model.LevelConfig{
					{Name: "Category", Column: "product_category"},
					{Name: "Subcategory", Column: "product_subcategory"},
				},
			},
		},
	}
}

func parseMDX(t *testing.T, text string) *mdx.MdxQuery {
	t.Helper()
	p := &mdx.Parser{}
	q, err := p.Parse(text)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	return q
}

func TestTranslateSimpleGroupBy(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue]} ON COLUMNS, {[Geography].[Geography].[Country].MEMBERS} ON ROWS FROM [Sales]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}

	if !strings.Contains(out.SQL, "SUM") || !strings.Contains(out.SQL, `"revenue"`) {
		t.Fatalf("expected revenue sum in SQL, got:\n%s", out.SQL)
	}
	if !strings.Contains(out.SQL, "GROUP BY") {
		t.Fatalf("expected GROUP BY in SQL, got:\n%s", out.SQL)
	}
	if len(out.Measures) != 1 {
		t.Fatalf("expected one measure, got %d", len(out.Measures))
	}
	if len(out.Dimensions) != 1 {
		t.Fatalf("expected one dimension, got %d", len(out.Dimensions))
	}
	if len(out.RowDimensions) != 1 || out.RowDimensions[0] != "Geography_Country" {
		t.Fatalf("expected row dimension alias, got %#v", out.RowDimensions)
	}
	if len(out.RowDimensionLevels) != 1 || out.RowDimensionLevels[0].Dimension != "Geography" || out.RowDimensionLevels[0].Level != "Country" {
		t.Fatalf("unexpected row dimension levels: %#v", out.RowDimensionLevels)
	}
	if len(out.ColumnDimensions) != 0 {
		t.Fatalf("expected no column dimensions, got %#v", out.ColumnDimensions)
	}
}

func TestTranslateMultipleMeasures(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS, {[Geography].[Geography].[Country].MEMBERS} ON ROWS FROM [Sales]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}

	if len(out.Measures) != 2 {
		t.Fatalf("expected two measure refs, got %d", len(out.Measures))
	}
	if !strings.Contains(out.SQL, "Revenue") || !strings.Contains(out.SQL, "Cost") {
		t.Fatalf("expected both measures in SQL, got:\n%s", out.SQL)
	}
}

func TestTranslateSkipsUnusedSQLFormattedValueProjectionByDefault(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales] CELL PROPERTIES VALUE")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}

	if strings.Contains(out.SQL, "__fmt_") || strings.Contains(out.SQL, "FORMAT(") {
		t.Fatalf("did not expect unused formatted-value SQL projection, got:\n%s", out.SQL)
	}
	if len(out.MeasureFormatColumns) != 0 {
		t.Fatalf("did not expect measure format columns, got %#v", out.MeasureFormatColumns)
	}
}

func TestTranslateCanEmitSQLFormattedValueProjectionWhenEnabled(t *testing.T) {
	t.Setenv("PIV_SQL_FMTVALUE", "1")

	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales] CELL PROPERTIES VALUE, FORMATTED_VALUE")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}

	if !strings.Contains(out.SQL, `FORMAT('{}', SUM("revenue")) AS "__fmt_Revenue"`) {
		t.Fatalf("expected opt-in formatted-value SQL projection, got:\n%s", out.SQL)
	}
	if out.MeasureFormatColumns["Revenue"] != "__fmt_Revenue" {
		t.Fatalf("unexpected measure format columns: %#v", out.MeasureFormatColumns)
	}
}

func TestTranslateDuplicateMeasureProjectedOnce(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue], [Measures].[Revenue]} ON COLUMNS, NON EMPTY {[Geography].[Geography].[Country].MEMBERS} ON ROWS FROM [Sales]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}

	if len(out.Measures) != 2 || out.Measures[0] != out.Measures[1] {
		t.Fatalf("expected duplicate measure aliases, got %#v", out.Measures)
	}
	if strings.Count(out.SQL, `SUM("revenue") AS "Revenue"`) != 1 {
		t.Fatalf("expected one projected revenue alias, got:\n%s", out.SQL)
	}
}

func TestTranslateNonEmptySumMeasuresDoNotDropAllNullGroups(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS, NON EMPTY {[Geography].[Geography].[Country].MEMBERS} ON ROWS FROM [Sales]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if strings.Contains(out.SQL, "HAVING") {
		t.Fatalf("did not expect NON EMPTY to drop all-null SUM groups; got:\n%s", out.SQL)
	}
}

func TestTranslateWhereSlicerGeneratesWhere(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue]} ON COLUMNS, {[Geography].[Geography].[Country].MEMBERS} ON ROWS FROM [Sales] WHERE ([Product].[Product].[Category].&[Electronics])")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !strings.Contains(out.SQL, "WHERE") || !strings.Contains(out.SQL, "'Electronics'") {
		t.Fatalf("expected slicer WHERE in SQL, got:\n%s", out.SQL)
	}
}

func TestTranslateRowsAllMemberDoesNotGroupBy(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Sample Sales",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "sample_sales"},
		},
		Measures: []model.MeasureConfig{
			{Name: "Row Count", Column: "order_id", Aggregation: "count"},
		},
		Dimensions: []model.DimensionConfig{
			{
				Name: "Sample Sales",
				Hierarchy: []model.LevelConfig{
					{Name: "product_category", Column: "product_category"},
				},
			},
		},
	}
	q := parseMDX(t, "SELECT NON EMPTY Hierarchize(AddCalculatedMembers({[Measures].[Row Count]})) ON COLUMNS, NON EMPTY Hierarchize(AddCalculatedMembers({[Sample Sales].[product_category].[All]})) ON ROWS FROM [Sample Sales]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if len(out.Dimensions) != 0 {
		t.Fatalf("expected no grouped dimensions for [All] row axis, got %#v", out.Dimensions)
	}
	if strings.Contains(out.SQL, "GROUP BY") {
		t.Fatalf("did not expect GROUP BY for [All] row axis, got:\n%s", out.SQL)
	}
}

func TestTranslatePresenceModeRowsMembersSkipsOrderBy(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT NON EMPTY {[Geography].[Geography].[Country].Members} ON ROWS FROM [Sales]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !out.PresenceMode {
		t.Fatal("expected presence mode query")
	}
	if strings.Contains(out.SQL, "ORDER BY") {
		t.Fatalf("did not expect ORDER BY in presence mode, got:\n%s", out.SQL)
	}
}

func TestTranslateDefaultMeasureSlicerUsesPresenceMode(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Sales",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "sales"},
		},
		Measures: []model.MeasureConfig{
			{Name: "Revenue", Column: "revenue", Aggregation: "sum"},
			{Name: "__Default measure", Column: "revenue", Aggregation: "sum"},
		},
		Dimensions: []model.DimensionConfig{
			{Name: "Geography", Type: "regular", Hierarchy: []model.LevelConfig{{Name: "Country", Column: "country"}}},
		},
	}
	q := parseMDX(t, "SELECT NON EMPTY {[Geography].[Geography].[Country].Members} ON COLUMNS FROM [Sales] WHERE ([Measures].[__Default measure])")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !out.PresenceMode {
		t.Fatal("expected presence mode true")
	}
	if len(out.Measures) != 1 || out.Measures[0] != "__PivotExists" {
		t.Fatalf("expected __PivotExists measure, got %#v", out.Measures)
	}
	if !strings.Contains(out.SQL, `1 AS "__PivotExists"`) {
		t.Fatalf("expected presence marker projection in SQL, got:\n%s", out.SQL)
	}
}

func TestTranslatePresenceModeWithoutRealAxesDoesNotScanSource(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Sales",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "sales"},
		},
		Measures: []model.MeasureConfig{
			{Name: "Revenue", Column: "revenue", Aggregation: "sum"},
		},
		Dimensions: []model.DimensionConfig{},
	}
	q := parseMDX(t, "SELECT {} ON COLUMNS FROM [Sales] WHERE ([Data Limit].[Data Limit].&[Top 1000])")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !out.PresenceMode {
		t.Fatal("expected presence mode true")
	}
	if strings.Contains(out.SQL, "FROM sales") {
		t.Fatalf("presence query with no real axes should not scan source, got:\n%s", out.SQL)
	}
	if strings.TrimSpace(out.SQL) != `SELECT 1 AS "__PivotExists"` {
		t.Fatalf("unexpected presence SQL:\n%s", out.SQL)
	}
}

func TestTranslateDimensionColumnsWithSpacesQuoted(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Model",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "financials_fact"},
		},
		Measures: []model.MeasureConfig{
			{Name: "CIMSum of Gross Sales", Column: "Gross Sales", Aggregation: "sum"},
		},
		Dimensions: []model.DimensionConfig{
			{
				Name: "financials",
				Type: "regular",
				Hierarchy: []model.LevelConfig{
					{Name: "Month Name", Column: "Month Name"},
					{Name: "Discount Band", Column: "Discount Band"},
				},
			},
		},
	}
	q := parseMDX(t, "SELECT {[Measures].[CIMSum of Gross Sales]} ON COLUMNS, {[financials].[Month Name].[Month Name].Members} ON ROWS FROM [Model]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !strings.Contains(out.SQL, `"Month Name" AS "financials_Month_Name"`) {
		t.Fatalf("expected quoted month column alias, got:\n%s", out.SQL)
	}
	if !strings.Contains(out.SQL, `SUM("Gross Sales") AS "CIMSum_of_Gross_Sales"`) {
		t.Fatalf("expected quoted measure column, got:\n%s", out.SQL)
	}
}

func TestTranslateDrilldownLevelColumnNameContainingCaseIsQuoted(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Chicago Crimes",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "chicago_crimes"},
		},
		Measures: []model.MeasureConfig{
			{Name: "Row Count", Column: "*", Aggregation: "count"},
		},
		Dimensions: []model.DimensionConfig{
			{
				Name: "Chicago Crimes",
				Type: "regular",
				Hierarchy: []model.LevelConfig{
					{Name: "Case Number", Column: "Case Number"},
				},
			},
		},
	}
	q := parseMDX(t, "SELECT NON EMPTY Hierarchize({DrilldownLevel({[Chicago Crimes].[Case Number].[All]},,,INCLUDE_CALC_MEMBERS)}) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS FROM [Chicago Crimes] WHERE ([Measures].[Row Count]) CELL PROPERTIES VALUE")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if strings.Contains(out.SQL, "Case Number AS") {
		t.Fatalf("did not expect raw CASE-like column name in SQL, got:\n%s", out.SQL)
	}
	if !strings.Contains(out.SQL, `"Case Number" AS "Chicago_Crimes_Case_Number"`) {
		t.Fatalf("expected quoted Case Number column, got:\n%s", out.SQL)
	}
}

func TestSQLColumnExprKeepsExpressionsButQuotesPlainIdentifiers(t *testing.T) {
	translator := NewTranslator(sampleCube(), "duckdb")
	tests := []struct {
		name   string
		column string
		want   string
	}{
		{name: "case word in identifier", column: "Case Number", want: `"Case Number"`},
		{name: "parentheses in identifier", column: "Location (zip)", want: `"Location (zip)"`},
		{name: "dotted identifier", column: "schema.column", want: `"schema"."column"`},
		{name: "embedded quote", column: `quoted"name`, want: `"quoted""name"`},
		{name: "extract expression", column: `EXTRACT(year FROM "Date")`, want: `EXTRACT(year FROM "Date")`},
		{name: "cast expression", column: `CAST("Amount" AS DOUBLE)`, want: `CAST("Amount" AS DOUBLE)`},
		{name: "case expression", column: `CASE WHEN "x" IS NULL THEN 0 ELSE 1 END`, want: `CASE WHEN "x" IS NULL THEN 0 ELSE 1 END`},
		{name: "function expression", column: `date_trunc('month', "Date")`, want: `date_trunc('month', "Date")`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := translator.sqlColumnExpr(tt.column); got != tt.want {
				t.Fatalf("sqlColumnExpr(%q) = %q, want %q", tt.column, got, tt.want)
			}
		})
	}
}

func TestTranslateWithMeasureDefinitionWithoutPredeclaredMeasure(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Model",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "financials_fact"},
		},
	}
	q := parseMDX(t, "WITH MEASURE 'financials'[CIMSum of Gross Sales] = SUM('financials'[Gross Sales]) SELECT {[Measures].[CIMSum of Gross Sales]} ON COLUMNS FROM [Model]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}

	if !strings.Contains(strings.Join(out.Measures, ","), "CIMSum_of_Gross_Sales") {
		t.Fatalf("expected projected calculated measure alias, got %#v", out.Measures)
	}
	if !strings.Contains(out.SQL, `SUM("Gross Sales") AS "CIMSum_of_Gross_Sales"`) {
		t.Fatalf("expected calculated measure SQL projection, got:\n%s", out.SQL)
	}
	def, ok := out.MeasureDefinitions["CIMSum_of_Gross_Sales"]
	if !ok || def.Agg != "sum" || def.Column != "Gross Sales" {
		t.Fatalf("unexpected measure definition: %#v", def)
	}
	if out.MeasureDisplayNames["CIMSum_of_Gross_Sales"] != "CIMSum of Gross Sales" {
		t.Fatalf("unexpected display name map: %#v", out.MeasureDisplayNames)
	}
}

func TestTranslateProductAggregationUsesProduct(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Model",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "financials_fact"},
		},
		Measures: []model.MeasureConfig{
			{Name: "CIMProduct of Discounts", Column: "Discounts", Aggregation: "product"},
		},
	}
	q := parseMDX(t, "SELECT {[Measures].[CIMProduct of Discounts]} ON COLUMNS FROM [Model]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !strings.Contains(out.SQL, `PRODUCT("Discounts") AS "CIMProduct_of_Discounts"`) {
		t.Fatalf("expected PRODUCT aggregation in SQL, got:\n%s", out.SQL)
	}
}

func TestTranslateCrossJoinMultipleGroupBy(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue]} ON COLUMNS, CROSSJOIN({[Geography].[Geography].[Country].MEMBERS}, {[Product].[Product].[Category].MEMBERS}) ON ROWS FROM [Sales]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if len(out.Dimensions) != 2 {
		t.Fatalf("expected two grouped dimensions, got %#v", out.Dimensions)
	}
	if !strings.Contains(out.SQL, `"country"`) || !strings.Contains(out.SQL, `"product_category"`) {
		t.Fatalf("expected both crossjoin columns in SQL, got:\n%s", out.SQL)
	}
}

func TestTranslateMultipleMembersOnSameLevelToInClause(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales] WHERE ([Product].[Category].&[Electronics],[Product].[Category].&[Home])")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !strings.Contains(out.SQL, `"product_category" IN ('Electronics', 'Home')`) {
		t.Fatalf("expected IN-clause slicer filter, got:\n%s", out.SQL)
	}
}

func TestTranslateMixedNumericAndNoneMembersGenerateSafeWhereClause(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Model",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "fact"},
		},
		Measures: []model.MeasureConfig{
			{Name: "Row Count", Column: "*", Aggregation: "count"},
		},
		Dimensions: []model.DimensionConfig{
			{
				Name: "Price",
				Hierarchy: []model.LevelConfig{
					{Name: "Unit_Price", Column: "Unit_Price"},
				},
			},
		},
	}
	q := parseMDX(t, "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model] WHERE ([Price].[Unit_Price].&[1.E0],[Price].[Unit_Price].&[None])")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !strings.Contains(out.SQL, `"Unit_Price" = '1.E0'`) {
		t.Fatalf("expected numeric branch in WHERE clause, got:\n%s", out.SQL)
	}
	if !strings.Contains(out.SQL, `CAST("Unit_Price" AS VARCHAR) = 'None'`) {
		t.Fatalf("expected text/null-safe branch in WHERE clause, got:\n%s", out.SQL)
	}
	if !strings.Contains(out.SQL, `"Unit_Price" IS NULL`) {
		t.Fatalf("expected explicit NULL branch in WHERE clause, got:\n%s", out.SQL)
	}
	if strings.Contains(out.SQL, `"Unit_Price" IN ('1.E0', 'None')`) {
		t.Fatalf("did not expect unsafe merged IN-clause for mixed numeric/null tokens, got:\n%s", out.SQL)
	}
}

func TestTranslateSubselectFiltersAcrossLevels(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue]} ON COLUMNS, {[Geography].[Geography].[Country].Members} ON ROWS FROM (SELECT ({[Product].[Category].&[Electronics],[Product].[Category].&[Home]}, {[Geography].[Country].&[US],[Geography].[Country].&[JP]}) ON COLUMNS FROM [Sales])")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !strings.Contains(out.SQL, `"product_category" IN ('Electronics', 'Home')`) {
		t.Fatalf("expected Product subselect filter in WHERE clause, got:\n%s", out.SQL)
	}
	if !strings.Contains(out.SQL, `"country" IN ('US', 'JP')`) {
		t.Fatalf("expected Geography subselect filter in WHERE clause, got:\n%s", out.SQL)
	}
}

func TestTranslateColumnsOnlyNoGroupBy(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if strings.Contains(out.SQL, "GROUP BY") {
		t.Fatalf("did not expect GROUP BY for columns-only measure query, got:\n%s", out.SQL)
	}
	if len(out.Dimensions) != 0 {
		t.Fatalf("expected zero grouped dimensions, got %#v", out.Dimensions)
	}
}

func TestTranslateDimensionOnlyColumnsUsesPresenceModeWithoutOrderBy(t *testing.T) {
	cube := sampleCube()
	q := parseMDX(t, "SELECT NON EMPTY {[Geography].[Geography].[Country].Members} ON COLUMNS FROM [Sales]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !out.PresenceMode {
		t.Fatal("expected presence mode for dimension-only query")
	}
	if len(out.Measures) != 1 || out.Measures[0] != "__PivotExists" {
		t.Fatalf("expected __PivotExists only measure, got %#v", out.Measures)
	}
	if !strings.Contains(out.SQL, `1 AS "__PivotExists"`) {
		t.Fatalf("expected presence projection in SQL, got:\n%s", out.SQL)
	}
	if strings.Contains(out.SQL, "ORDER BY") {
		t.Fatalf("did not expect ORDER BY for columns-only presence-mode query, got:\n%s", out.SQL)
	}
}

func TestTranslateWithMeasurePreservesDisplayNameWithUnderscore(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Model",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "financials_fact"},
		},
	}
	q := parseMDX(t, "WITH MEASURE 'financials'[CIMSum of Unit_Price] = SUM('financials'[Unit_Price]) SELECT {[Measures].[CIMSum of Unit_Price]} ON COLUMNS FROM [Model]")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if out.MeasureDisplayNames["CIMSum_of_Unit_Price"] != "CIMSum of Unit_Price" {
		t.Fatalf("expected exact display name with underscore, got %#v", out.MeasureDisplayNames)
	}
}

func TestTranslateSlicerUsesQuotedLevelColumnWithSpaces(t *testing.T) {
	cube := &model.CubeConfig{
		Name: "Model",
		Source: model.SourceConfig{
			DuckDB: map[string]any{"path": ":memory:", "table": "financials_fact"},
		},
		Measures: []model.MeasureConfig{
			{Name: "CIMSum of Gross Sales", Column: "Gross Sales", Aggregation: "sum"},
		},
		Dimensions: []model.DimensionConfig{
			{
				Name: "financials",
				Hierarchy: []model.LevelConfig{
					{Name: "Discount Band", Column: "Discount Band"},
				},
			},
		},
	}
	q := parseMDX(t, "SELECT {[Measures].[CIMSum of Gross Sales]} ON COLUMNS FROM [Model] WHERE ([financials].[Discount Band].&[High])")
	out, err := NewTranslator(cube, "duckdb").Translate(q)
	if err != nil {
		t.Fatalf("translate failed: %v", err)
	}
	if !strings.Contains(out.SQL, `WHERE "Discount Band" = 'High'`) {
		t.Fatalf("expected quoted slicer level column, got:\n%s", out.SQL)
	}
}
