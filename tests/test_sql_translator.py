"""
Tests for MDX-to-SQL translator.

Run: pytest tests/test_sql_translator.py -v
"""
import pytest
from piv_server.mdx.parser import MdxParser
from piv_server.sql.translator import MdxToSqlTranslator
from piv_server.models.cube_config import (
    CubeConfig, SourceConfig, MeasureConfig, DimensionConfig, LevelConfig
)


@pytest.fixture
def sample_cube():
    return CubeConfig(
        name="Sales",
        source=SourceConfig(duckdb={"path": ":memory:", "table": "sales"}),
        measures=[
            MeasureConfig(name="Revenue", column="revenue", aggregation="sum", format_string="#,##0.00"),
            MeasureConfig(name="Cost", column="cost", aggregation="sum", format_string="#,##0.00"),
            MeasureConfig(name="Quantity", column="quantity", aggregation="sum", format_string="#,##0"),
        ],
        dimensions=[
            DimensionConfig(name="Geography", type="regular", hierarchy=[
                LevelConfig(name="Country", column="country"),
                LevelConfig(name="Region", column="region"),
                LevelConfig(name="City", column="city"),
            ]),
            DimensionConfig(name="Product", type="regular", hierarchy=[
                LevelConfig(name="Category", column="product_category"),
                LevelConfig(name="Subcategory", column="product_subcategory"),
            ]),
        ],
    )


@pytest.fixture
def parser():
    return MdxParser()


class TestSqlTranslation:
    def test_simple_group_by(self, sample_cube, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        translator = MdxToSqlTranslator(sample_cube)
        result = translator.translate(q)

        assert "SUM" in result.sql
        assert '"revenue"' in result.sql
        assert "country" in result.sql
        assert "GROUP BY" in result.sql
        assert len(result.measures) == 1
        assert len(result.dimensions) == 1

    def test_multiple_measures(self, sample_cube, parser):
        mdx = (
            "SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        translator = MdxToSqlTranslator(sample_cube)
        result = translator.translate(q)

        assert len(result.measures) == 2
        assert "Revenue" in result.sql
        assert "Cost" in result.sql

    def test_duplicate_measure_is_projected_once(self, sample_cube, parser):
        mdx = (
            "SELECT {[Measures].[Revenue], [Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY {[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(sample_cube).translate(q)

        assert result.measures == ["Revenue", "Revenue"]
        assert result.sql.count('SUM("revenue") AS "Revenue"') == 1
        assert result.sql.count('SUM("revenue") IS NOT NULL') == 1

    def test_crossjoin_multiple_group_by(self, sample_cube, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "CROSSJOIN({[Geography].[Geography].[Country].MEMBERS}, "
            "{[Product].[Product].[Category].MEMBERS}) ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        translator = MdxToSqlTranslator(sample_cube)
        result = translator.translate(q)

        assert len(result.dimensions) == 2
        assert "country" in result.sql
        assert "product_category" in result.sql

    def test_non_empty_generates_having(self, sample_cube, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY {[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        translator = MdxToSqlTranslator(sample_cube)
        result = translator.translate(q)

        assert "HAVING" in result.sql

    def test_non_empty_multiple_measures_uses_or(self, sample_cube, parser):
        """NON EMPTY with multiple measures should use OR (keep row if ANY measure has data)."""
        mdx = (
            "SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS, "
            "NON EMPTY {[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        translator = MdxToSqlTranslator(sample_cube)
        result = translator.translate(q)

        assert "HAVING" in result.sql
        having_clause = result.sql.split("HAVING")[1]
        assert " OR " in having_clause
        assert " AND " not in having_clause

    def test_where_slicer_generates_where(self, sample_cube, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sales] "
            "WHERE ([Product].[Product].[Category].&[Electronics])"
        )
        q = parser.parse(mdx)
        translator = MdxToSqlTranslator(sample_cube)
        result = translator.translate(q)

        assert "WHERE" in result.sql
        assert "'Electronics'" in result.sql

    def test_multiple_members_on_same_level_translate_to_in_clause(self, sample_cube, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS "
            "FROM [Sales] "
            "WHERE ([Product].[Category].&[Electronics],[Product].[Category].&[Home])"
        )
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(sample_cube).translate(q)
        assert '"product_category" IN (\'Electronics\', \'Home\')' in result.sql

    def test_mixed_numeric_and_none_members_generate_safe_where_clause(self, parser):
        cube = CubeConfig(
            name="Model",
            source=SourceConfig(duckdb={"path": ":memory:", "table": "fact"}),
            measures=[MeasureConfig(name="Row Count", column="*", aggregation="count")],
            dimensions=[
                DimensionConfig(
                    name="Price",
                    type="regular",
                    hierarchy=[LevelConfig(name="Unit_Price", column="Unit_Price")],
                ),
            ],
        )
        mdx = (
            "SELECT {[Measures].[Row Count]} ON COLUMNS "
            "FROM [Model] "
            "WHERE ([Price].[Unit_Price].&[1.E0],[Price].[Unit_Price].&[None])"
        )
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(cube).translate(q)
        assert '"Unit_Price" = \'1.E0\'' in result.sql
        assert 'CAST("Unit_Price" AS VARCHAR) = \'None\'' in result.sql
        assert '"Unit_Price" IS NULL' in result.sql
        assert '"Unit_Price" IN (\'1.E0\', \'None\')' not in result.sql

    def test_subselect_filters_translate_to_in_and_across_levels(self, sample_cube, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].Members} ON ROWS "
            "FROM (SELECT ({[Product].[Category].&[Electronics],[Product].[Category].&[Home]}, "
            "{[Geography].[Country].&[US],[Geography].[Country].&[JP]}) ON COLUMNS FROM [Sales])"
        )
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(sample_cube).translate(q)
        assert '"product_category" IN (\'Electronics\', \'Home\')' in result.sql
        assert '"country" IN (\'US\', \'JP\')' in result.sql

    def test_columns_only_no_group_by(self, sample_cube, parser):
        mdx = "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales]"
        q = parser.parse(mdx)
        translator = MdxToSqlTranslator(sample_cube)
        result = translator.translate(q)

        assert "GROUP BY" not in result.sql
        assert len(result.dimensions) == 0
        assert len(result.measures) == 1

    def test_dimension_only_query_uses_presence_mode_marker(self, sample_cube, parser):
        mdx = (
            "SELECT NON EMPTY {[Geography].[Geography].[Country].Members} ON COLUMNS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        translator = MdxToSqlTranslator(sample_cube)
        result = translator.translate(q)

        assert result.presence_mode is True
        assert result.measures == ["__PivotExists"]
        assert '1 AS "__PivotExists"' in result.sql
        assert "SUM(" not in result.sql
        assert "ORDER BY" not in result.sql

    def test_default_measure_slicer_is_treated_as_presence_mode(self, parser):
        cube = CubeConfig(
            name="Sales",
            source=SourceConfig(duckdb={"path": ":memory:", "table": "sales"}),
            measures=[
                MeasureConfig(name="Revenue", column="revenue", aggregation="sum"),
                MeasureConfig(name="__Default measure", column="revenue", aggregation="sum"),
            ],
            dimensions=[
                DimensionConfig(name="Geography", type="regular", hierarchy=[
                    LevelConfig(name="Country", column="country"),
                ]),
            ],
        )
        mdx = (
            "SELECT NON EMPTY {[Geography].[Geography].[Country].Members} ON COLUMNS "
            "FROM [Sales] "
            "WHERE ([Measures].[__Default measure])"
        )
        q = parser.parse(mdx)
        translator = MdxToSqlTranslator(cube)
        result = translator.translate(q)

        assert result.presence_mode is True
        assert result.measures == ["__PivotExists"]
        assert '1 AS "__PivotExists"' in result.sql

    def test_dimension_columns_with_spaces_are_quoted(self, parser):
        cube = CubeConfig(
            name="Model",
            source=SourceConfig(duckdb={"path": ":memory:", "table": "financials_fact"}),
            measures=[MeasureConfig(name="CIMSum of Gross Sales", column="Gross Sales", aggregation="sum")],
            dimensions=[
                DimensionConfig(
                    name="financials",
                    type="regular",
                    hierarchy=[
                        LevelConfig(name="Month Name", column="Month Name"),
                        LevelConfig(name="Discount Band", column="Discount Band"),
                    ],
                ),
            ],
        )
        mdx = (
            "SELECT {[Measures].[CIMSum of Gross Sales]} ON COLUMNS, "
            "{[financials].[Month Name].[Month Name].Members} ON ROWS "
            "FROM [Model]"
        )
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(cube).translate(q)
        assert '"Month Name" AS "financials_Month_Name"' in result.sql
        assert 'SUM("Gross Sales") AS "CIMSum_of_Gross_Sales"' in result.sql

    def test_drilldown_level_column_name_containing_case_is_quoted(self, parser):
        cube = CubeConfig(
            name="Chicago Crimes",
            source=SourceConfig(duckdb={"path": ":memory:", "table": "chicago_crimes"}),
            measures=[MeasureConfig(name="Row Count", column="*", aggregation="count")],
            dimensions=[
                DimensionConfig(
                    name="Chicago Crimes",
                    type="regular",
                    hierarchy=[LevelConfig(name="Case Number", column="Case Number")],
                ),
            ],
        )
        mdx = (
            "SELECT NON EMPTY Hierarchize({DrilldownLevel({[Chicago Crimes].[Case Number].[All]},,,INCLUDE_CALC_MEMBERS)}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Chicago Crimes] "
            "WHERE ([Measures].[Row Count]) "
            "CELL PROPERTIES VALUE"
        )
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(cube).translate(q)
        assert "Case Number AS" not in result.sql
        assert '"Case Number" AS "Chicago_Crimes_Case_Number"' in result.sql

    def test_sql_column_expr_keeps_expressions_but_quotes_plain_identifiers(self, sample_cube):
        translator = MdxToSqlTranslator(sample_cube)
        cases = {
            "Case Number": '"Case Number"',
            "Location (zip)": '"Location (zip)"',
            "schema.column": '"schema"."column"',
            'quoted"name': '"quoted""name"',
            'EXTRACT(year FROM "Date")': 'EXTRACT(year FROM "Date")',
            'CAST("Amount" AS DOUBLE)': 'CAST("Amount" AS DOUBLE)',
            'CASE WHEN "x" IS NULL THEN 0 ELSE 1 END': 'CASE WHEN "x" IS NULL THEN 0 ELSE 1 END',
            'date_trunc(\'month\', "Date")': 'date_trunc(\'month\', "Date")',
        }
        for column, expected in cases.items():
            assert translator._sql_column_expr(column) == expected

    def test_with_measure_definition_translates_without_predeclared_measure(self, parser):
        cube = CubeConfig(
            name="Model",
            source=SourceConfig(duckdb={"path": ":memory:", "table": "financials_fact"}),
            measures=[],
            dimensions=[],
        )
        mdx = (
            "WITH MEASURE 'financials'[CIMSum of Gross Sales] = SUM('financials'[Gross Sales]) "
            "SELECT {[Measures].[CIMSum of Gross Sales]} ON COLUMNS FROM [Model]"
        )
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(cube).translate(q)

        assert "CIMSum_of_Gross_Sales" in result.measures
        assert 'SUM("Gross Sales") AS "CIMSum_of_Gross_Sales"' in result.sql
        assert result.measure_definitions["CIMSum_of_Gross_Sales"] == ("sum", "Gross Sales")
        assert result.measure_display_names["CIMSum_of_Gross_Sales"] == "CIMSum of Gross Sales"

    def test_with_measure_preserves_exact_display_name_with_underscores(self, parser):
        cube = CubeConfig(
            name="Model",
            source=SourceConfig(duckdb={"path": ":memory:", "table": "financials_fact"}),
            measures=[],
            dimensions=[],
        )
        mdx = (
            "WITH MEASURE 'financials'[CIMSum of Unit_Price] = SUM('financials'[Unit_Price]) "
            "SELECT {[Measures].[CIMSum of Unit_Price]} ON COLUMNS FROM [Model]"
        )
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(cube).translate(q)
        assert result.measure_display_names["CIMSum_of_Unit_Price"] == "CIMSum of Unit_Price"

    def test_slicer_uses_quoted_level_column_with_spaces(self, parser):
        cube = CubeConfig(
            name="Model",
            source=SourceConfig(duckdb={"path": ":memory:", "table": "financials_fact"}),
            measures=[MeasureConfig(name="CIMSum of Gross Sales", column="Gross Sales", aggregation="sum")],
            dimensions=[
                DimensionConfig(
                    name="financials",
                    type="regular",
                    hierarchy=[LevelConfig(name="Discount Band", column="Discount Band")],
                ),
            ],
        )
        mdx = (
            "SELECT {[Measures].[CIMSum of Gross Sales]} ON COLUMNS "
            "FROM [Model] "
            "WHERE ([financials].[Discount Band].&[High])"
        )
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(cube).translate(q)
        assert 'WHERE "Discount Band" = \'High\'' in result.sql

    def test_product_aggregation_uses_duckdb_product(self, parser):
        cube = CubeConfig(
            name="Model",
            source=SourceConfig(duckdb={"path": ":memory:", "table": "financials_fact"}),
            measures=[MeasureConfig(name="CIMProduct of Discounts", column="Discounts", aggregation="product")],
            dimensions=[],
        )
        mdx = "SELECT {[Measures].[CIMProduct of Discounts]} ON COLUMNS FROM [Model]"
        q = parser.parse(mdx)
        result = MdxToSqlTranslator(cube).translate(q)
        assert 'PRODUCT("Discounts") AS "CIMProduct_of_Discounts"' in result.sql
