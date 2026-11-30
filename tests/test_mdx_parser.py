"""
Tests for MDX parser — validates parsing of Excel PivotTable MDX patterns.

Run: pytest tests/test_mdx_parser.py -v
"""
import pytest
from piv_server.mdx.parser import (
    MdxParser, MdxQuery, MeasureRef, MembersFunction, ChildrenFunction, CrossJoin,
    collapse_mdx_whitespace,
    DrillDownMember, Hierarchize, SetExpression
)


@pytest.fixture
def parser():
    return MdxParser()


class TestMdxParserBasic:
    def test_collapse_mdx_whitespace_preserves_bracketed_spaces(self):
        text = "SELECT\n  {[Measures].[Row Count]}\nON COLUMNS WHERE ([D].[L].&[        ])"
        got = collapse_mdx_whitespace(text)
        assert "[D].[L].&[        ]" in got
        assert "  " not in got.replace("[        ]", "")

    def test_simple_select(self, parser):
        mdx = "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales]"
        q = parser.parse(mdx)
        assert q.cube == "Sales"
        assert q.columns is not None
        assert q.rows is None

    def test_select_with_rows(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sample Sales]"
        )
        q = parser.parse(mdx)
        assert q.cube == "Sample Sales"
        assert q.columns is not None
        assert q.rows is not None

    def test_select_with_rows_only_axis(self, parser):
        mdx = (
            "SELECT NON EMPTY {[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sample Sales]"
        )
        q = parser.parse(mdx)
        assert q.cube == "Sample Sales"
        assert q.columns is None
        assert q.rows is not None
        assert q.rows.non_empty is True

    def test_multiple_measures(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        items = q.columns.expression.items
        assert len(items) == 2
        assert isinstance(items[0], MeasureRef)
        assert items[0].name == "Revenue"
        assert items[1].name == "Cost"

    def test_members_function(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Product].[Product].[Product Category].MEMBERS} ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        row_items = q.rows.expression.items
        assert len(row_items) == 1
        assert isinstance(row_items[0], MembersFunction)
        assert row_items[0].member_ref.dimension == "Product"
        assert row_items[0].member_ref.level == "Product Category"

    def test_with_measure_prefix_is_ignored_for_axis_parsing(self, parser):
        mdx = (
            "WITH MEASURE 'Sales'[CIMSum of Revenue] = SUM('Sales'[Revenue]) "
            "SELECT NON EMPTY CrossJoin({[Measures].[CIMSum of Revenue]}, "
            "{[Geography].[Geography].[Country].Members}) ON COLUMNS, "
            "NON EMPTY {[Product].[Product].[Product Category].Members} ON ROWS "
            "FROM [Sales] CELL PROPERTIES VALUE"
        )
        q = parser.parse(mdx)
        assert q.cube == "Sales"
        assert q.columns is not None
        assert q.columns.non_empty is True
        assert isinstance(q.columns.expression, CrossJoin)
        assert q.rows is not None
        assert q.rows.non_empty is True
        assert "CIMSum of Revenue" in q.with_measures
        assert q.with_measures["CIMSum of Revenue"] == ("sum", "Revenue")

    def test_parser_captures_dimension_and_cell_properties(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} DIMENSION PROPERTIES PARENT_UNIQUE_NAME ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} "
            "DIMENSION PROPERTIES HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sales] CELL PROPERTIES VALUE, FORMATTED_VALUE"
        )
        q = parser.parse(mdx)
        assert q.dimension_properties == ["PARENT_UNIQUE_NAME", "HIERARCHY_UNIQUE_NAME"]
        assert q.dimension_property_axes == {"Axis0", "Axis1"}
        assert q.cell_properties == ["VALUE", "FORMATTED_VALUE"]


class TestMdxParserCrossjoin:
    def test_crossjoin(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "CROSSJOIN({[Geography].[Geography].[Country].MEMBERS}, "
            "{[Product].[Product].[Product Category].MEMBERS}) ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        assert isinstance(q.rows.expression, CrossJoin)
        assert len(q.rows.expression.sets) == 2

    def test_non_empty_crossjoin(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY CROSSJOIN({[Geography].[Geography].[Country].MEMBERS}, "
            "{[Product].[Product].[Product Category].MEMBERS}) ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        assert q.rows.non_empty is True
        assert isinstance(q.rows.expression, CrossJoin)


class TestMdxParserSlicer:
    def test_where_slicer(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sales] "
            "WHERE ([Product].[Product].[Product Category].&[Electronics])"
        )
        q = parser.parse(mdx)
        assert len(q.slicer) == 1
        assert q.slicer[0].dimension == "Product"
        assert q.slicer[0].member == "Electronics"

    def test_where_slicer_hierarchy_member_without_explicit_level(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS "
            "FROM [Sales] "
            "WHERE ([financials].[Discount Band].&[High])"
        )
        q = parser.parse(mdx)
        assert len(q.slicer) == 1
        assert q.slicer[0].dimension == "financials"
        assert q.slicer[0].hierarchy == "Discount Band"
        assert q.slicer[0].level == ""
        assert q.slicer[0].member == "High"
        assert q.slicer[0].has_member_key is True

    def test_where_slicer_empty_member_key_marks_member_key_presence(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS "
            "FROM [Sales] "
            "WHERE ([financials].[Discount Band].&[])"
        )
        q = parser.parse(mdx)
        assert len(q.slicer) == 1
        assert q.slicer[0].dimension == "financials"
        assert q.slicer[0].hierarchy == "Discount Band"
        assert q.slicer[0].member == ""
        assert q.slicer[0].has_member_key is True

    def test_where_slicer_preserves_member_key_whitespace(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS "
            "FROM [Sales] "
            "WHERE ([financials].[Discount Band].&[        ])"
        )
        q = parser.parse(mdx)
        assert len(q.slicer) == 1
        assert q.slicer[0].member == "        "
        assert len(q.slicer[0].member) == 8
        assert q.slicer[0].has_member_key is True

    def test_from_subselect_members_are_parsed_as_slicer_filters(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].Members} ON ROWS "
            "FROM (SELECT ({[Product].[Category].&[Electronics],[Product].[Category].&[Home]}, "
            "{[Geography].[Country].&[US],[Geography].[Country].&[JP]}) ON COLUMNS FROM [Sales])"
        )
        q = parser.parse(mdx)
        pairs = {(s.dimension, s.hierarchy, s.member) for s in q.slicer}
        assert ("Product", "Category", "Electronics") in pairs
        assert ("Product", "Category", "Home") in pairs
        assert ("Geography", "Country", "US") in pairs
        assert ("Geography", "Country", "JP") in pairs
        assert len(q.slicer) == 4

    def test_subselect_slicer_is_merged_with_where_slicer(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS "
            "FROM (SELECT ({[Product].[Category].&[Electronics]}) ON COLUMNS FROM [Sales]) "
            "WHERE ([Geography].[Country].&[US])"
        )
        q = parser.parse(mdx)
        pairs = {(s.dimension, s.hierarchy, s.member) for s in q.slicer}
        assert ("Product", "Category", "Electronics") in pairs
        assert ("Geography", "Country", "US") in pairs
        assert len(q.slicer) == 2


class TestMdxParserHierarchize:
    def test_hierarchize(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "HIERARCHIZE({[Geography].[Geography].[Country].MEMBERS}) ON ROWS "
            "FROM [Sales]"
        )
        q = parser.parse(mdx)
        assert isinstance(q.rows.expression, Hierarchize)

    def test_drilldownmember_parses_exclusion_set_and_target_hierarchy(self, parser):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember("
            "CrossJoin({[financials].[Country].[All],[financials].[Country].[Country].AllMembers}, "
            "{([financials].[Month Name].[All])}), "
            "{-{[financials].[Country].&[Canada]}}, [financials].[Month Name])) "
            "ON ROWS FROM [Sales]"
        )
        q = parser.parse(mdx)
        ddm = q.rows.expression.inner_set
        assert isinstance(ddm, DrillDownMember)
        assert ddm.target_hierarchy is not None
        assert ddm.target_hierarchy.dimension == "financials"
        assert ddm.target_hierarchy.hierarchy == "Month Name"
        assert len(ddm.exclude_members) == 1
        assert ddm.exclude_members[0].member == "Canada"

    def test_children_function_is_parsed(self, parser):
        mdx = (
            "SELECT {AddCalculatedMembers({[Product].[Category].[All].Children})} "
            "ON COLUMNS FROM [Sales]"
        )
        q = parser.parse(mdx)
        items = q.columns.expression.items
        assert len(items) == 1
        nested = items[0]
        assert isinstance(nested, SetExpression)
        assert len(nested.items) == 1
        assert isinstance(nested.items[0], ChildrenFunction)
        assert nested.items[0].member_ref.dimension == "Product"
        assert nested.items[0].member_ref.hierarchy == "Category"
        assert nested.items[0].member_ref.level == "All"
