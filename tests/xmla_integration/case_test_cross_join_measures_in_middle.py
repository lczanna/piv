"""XMLA integration scenario tests."""

from .common import *

class TestCrossJoinMeasuresInMiddle:
    """CrossJoin(CrossJoin(City, Measures), Month) — measures between two dims."""

    def test_crossjoin_city_measures_month(self, dispatcher):
        """City × Measures × Month on COLUMNS, Country on ROWS."""
        mdx = (
            "SELECT NON EMPTY CrossJoin(CrossJoin("
            "Hierarchize({DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)}), "
            "{[Measures].[Revenue],[Measures].[Quantity]}), "
            "Hierarchize({DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)})) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY {[Geography].[Country].Members} "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        # AxesInfo should have City, Measures, Month in that order
        axis0_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='Axis0']")
        hiers = [h.get("name") for h in axis0_info.findall(f"{{{MDDATASET_NS}}}HierarchyInfo")]
        assert hiers == ["[Geography].[City]", "[Measures]", "[Order Date].[Month]"]

        # Each tuple should have 3 members: City, Measure, Month
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(tuples) > 0
        for t in tuples:
            members = t.findall(f"{{{MDDATASET_NS}}}Member")
            assert len(members) == 3
            assert members[0].get("Hierarchy") == "[Geography].[City]"
            assert members[1].get("Hierarchy") == "[Measures]"
            assert members[2].get("Hierarchy") == "[Order Date].[Month]"

        # Axis1 should have Country members
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        assert axis1 is not None
        axis1_tuples = axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(axis1_tuples) == 2  # JP and US

        # Cell data should exist
        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(cells) > 0
