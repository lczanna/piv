"""XMLA integration scenario tests."""

from .common import *

class TestMultipleMeasures:
    """Tests for queries with multiple measures on COLUMNS."""

    def test_two_measures_on_axis0(self, dispatcher):
        """Both Quantity and Revenue should appear as separate tuples on Axis0."""
        mdx = (
            "SELECT {[Measures].[Quantity],[Measures].[Revenue]} "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY {[Geography].[City].Members} "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(tuples) == 2
        captions = [t.find(f".//{{{MDDATASET_NS}}}Caption").text for t in tuples]
        assert "Quantity" in captions
        assert "Revenue" in captions

    def test_two_measures_cell_ordinals(self, dispatcher):
        """With 2 measures and N rows, cells should be: row0×m0, row0×m1, row1×m0, ..."""
        mdx = (
            "SELECT {[Measures].[Quantity],[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY {[Geography].[City].Members} ON ROWS "
            "FROM [Sample Sales]"
        )
        resp = dispatcher.handle(_soap_execute(mdx))
        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        ordinals = sorted(int(c.get("CellOrdinal")) for c in cells)
        # 7 cities × 2 measures = 14 cells
        assert len(cells) == 14
        assert ordinals == list(range(14))

    def test_four_measures_all_present(self, dispatcher):
        """All 4 measures (Revenue, Quantity, Cost, Discount Pct) should be on Axis0."""
        mdx = (
            "SELECT {[Measures].[Quantity],[Measures].[Revenue],"
            "[Measures].[Discount Pct],[Measures].[Cost]} ON COLUMNS, "
            "NON EMPTY {[Geography].[City].Members} ON ROWS "
            "FROM [Sample Sales]"
        )
        resp = dispatcher.handle(_soap_execute(mdx))
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        captions = [t.find(f".//{{{MDDATASET_NS}}}Caption").text
                     for t in axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")]
        assert len(captions) == 4
        assert set(captions) == {"Quantity", "Revenue", "Discount Pct", "Cost"}
