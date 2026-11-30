"""XMLA integration scenario tests."""

from .common import *

class TestLNameFormat:
    """LName (Level Unique Name) must be the full path: [Dim].[Hier].[Level]."""

    def test_dimension_member_lname_has_three_parts(self, dispatcher):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY {[Geography].[City].Members} ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        for member in axis1.findall(f".//{{{MDDATASET_NS}}}Member"):
            lname = member.findtext(f"{{{MDDATASET_NS}}}LName")
            assert lname is not None
            # Should be like [Geography].[City].[City]
            parts = lname.split("].[")
            assert len(parts) == 3, f"LName should have 3 parts, got: {lname}"

    def test_slicer_all_member_lname(self, dispatcher):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[City].Members} ON ROWS FROM [Sample Sales]"
        )
        resp = dispatcher.handle(_soap_execute(mdx))
        slicer = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='SlicerAxis']")
        for member in slicer.findall(f".//{{{MDDATASET_NS}}}Member"):
            hier = member.get("Hierarchy")
            if hier == "[Measures]":
                continue
            lname = member.findtext(f"{{{MDDATASET_NS}}}LName")
            # Flat hierarchy: slicer members point to data level [Dim].[Level].[Level]
            assert lname.count("[") == 3, f"Slicer member LName should have 3 brackets: {lname}"
