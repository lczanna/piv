"""XMLA integration scenario tests."""

from .common import *

class TestCrossJoinDimWithMeasuresOnColumns:
    """Tests for CrossJoin(Dim, Measures) and CrossJoin(Measures, Dim) on COLUMNS."""

    def test_crossjoin_month_measures_on_columns(self, dispatcher):
        """CrossJoin(Month, Measures) — dim first, measures second."""
        mdx = (
            "SELECT NON EMPTY CrossJoin("
            "Hierarchize({DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)}), "
            "{[Measures].[Revenue],[Measures].[Quantity]}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY {[Geography].[City].Members} "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        # AxesInfo Axis0 should have [Month].[Month] first, then [Measures]
        axis0_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='Axis0']")
        hiers = [h.get("name") for h in axis0_info.findall(f"{{{MDDATASET_NS}}}HierarchyInfo")]
        assert hiers == ["[Order Date].[Month]", "[Measures]"]

        # Each Axis0 tuple should have 2 members: Month + Measure
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(tuples) > 0
        for t in tuples:
            members = t.findall(f"{{{MDDATASET_NS}}}Member")
            assert len(members) == 2, "Each crossjoin tuple should have 2 members"
            assert members[0].get("Hierarchy") == "[Order Date].[Month]"
            assert members[1].get("Hierarchy") == "[Measures]"

    def test_crossjoin_measures_city_on_columns(self, dispatcher):
        """CrossJoin(Measures, City) — measures first, dim second."""
        mdx = (
            "SELECT NON EMPTY CrossJoin("
            "{[Measures].[Revenue],[Measures].[Quantity]}, "
            "Hierarchize({DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)})) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY {[Order Date].[Month].Members} "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        # AxesInfo Axis0 should have [Measures] first, then [City].[City]
        axis0_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='Axis0']")
        hiers = [h.get("name") for h in axis0_info.findall(f"{{{MDDATASET_NS}}}HierarchyInfo")]
        assert hiers == ["[Measures]", "[Geography].[City]"]

        # Each Axis0 tuple: Measure first, then City
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(tuples) > 0
        for t in tuples:
            members = t.findall(f"{{{MDDATASET_NS}}}Member")
            assert len(members) == 2
            assert members[0].get("Hierarchy") == "[Measures]"
            assert members[1].get("Hierarchy") == "[Geography].[City]"

    def test_crossjoin_axis1_deduplicated(self, dispatcher):
        """With crossjoin on columns, Axis1 should have unique row combos only."""
        mdx = (
            "SELECT NON EMPTY CrossJoin("
            "Hierarchize({DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)}), "
            "{[Measures].[Revenue]}) ON COLUMNS, "
            "NON EMPTY {[Geography].[City].Members} ON ROWS "
            "FROM [Sample Sales]"
        )
        resp = dispatcher.handle(_soap_execute(mdx))
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        tuples = axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")
        captions = [t.find(f".//{{{MDDATASET_NS}}}Caption").text for t in tuples]
        assert len(captions) == len(set(captions)), "Axis1 should have no duplicate rows"

    def test_mixed_rows_columns_layout_has_axes_and_cells(self, dispatcher):
        """Regression for Excel layout: values + city on columns, region/country/month on rows."""
        mdx = (
            "SELECT NON EMPTY CrossJoin("
            "{[Measures].[Quantity],[Measures].[Revenue]}, "
            "Hierarchize({DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)})) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember(DrilldownMember("
            "CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, "
            "{([Geography].[Country].[All],[Order Date].[Month].[All])}), "
            "[Geography].[Region].[Region].AllMembers, [Geography].[Country]), "
            "[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        axis0_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='Axis0']")
        axis1_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='Axis1']")
        assert axis0_info is not None
        assert axis1_info is not None

        axis0_hiers = [h.get("name") for h in axis0_info.findall(f"{{{MDDATASET_NS}}}HierarchyInfo")]
        axis1_hiers = [h.get("name") for h in axis1_info.findall(f"{{{MDDATASET_NS}}}HierarchyInfo")]
        assert axis0_hiers == ["[Measures]", "[Geography].[City]"]
        assert axis1_hiers == ["[Geography].[Region]", "[Geography].[Country]", "[Order Date].[Month]"]

        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        axis0_tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
        axis1_tuples = axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(axis0_tuples) > 0
        assert len(axis1_tuples) > 0

        # CellData can be sparse, but must contain values for the layout.
        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(cells) > 0
        assert any(c.find(f"{{{MDDATASET_NS}}}Value") is not None for c in cells)
