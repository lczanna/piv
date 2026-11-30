"""XMLA integration scenario tests."""

from .common import *

class TestHierarchyInfoAndMemberMatching:
    """MSOLAP requires HierarchyInfo name to exactly match Member Hierarchy attribute."""

    def test_hierarchyinfo_name_matches_member_hierarchy(self, dispatcher):
        """AxesInfo HierarchyInfo name must equal the Hierarchy attr on Member elements."""
        mdx = (
            "SELECT {[Measures].[Revenue]} DIMENSION PROPERTIES "
            "PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY {[Geography].[City].Members} DIMENSION PROPERTIES "
            "PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))
        for axis in resp.findall(f".//{{{MDDATASET_NS}}}Axis"):
            aname = axis.get("name")
            # Get HierarchyInfo names from AxesInfo
            ai = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='{aname}']")
            if ai is None:
                continue
            declared = {h.get("name") for h in ai.findall(f"{{{MDDATASET_NS}}}HierarchyInfo")}
            # Get Member Hierarchy attrs
            for member in axis.findall(f".//{{{MDDATASET_NS}}}Member"):
                hier = member.get("Hierarchy")
                assert hier in declared, (
                    f"Member Hierarchy='{hier}' on {aname} not in AxesInfo: {declared}"
                )

    def test_measures_no_dimension_properties(self, dispatcher):
        """[Measures] HierarchyInfo must NOT have PARENT_UNIQUE_NAME/HIERARCHY_UNIQUE_NAME."""
        mdx = (
            "SELECT {[Measures].[Revenue],[Measures].[Quantity]} DIMENSION PROPERTIES "
            "PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY {[Geography].[City].Members} DIMENSION PROPERTIES "
            "PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))
        axis0_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='Axis0']")
        measures_hi = None
        for hi in axis0_info.findall(f"{{{MDDATASET_NS}}}HierarchyInfo"):
            if hi.get("name") == "[Measures]":
                measures_hi = hi
                break
        assert measures_hi is not None
        pun = measures_hi.find(f"{{{MDDATASET_NS}}}PARENT_UNIQUE_NAME")
        assert pun is None, "[Measures] should not declare PARENT_UNIQUE_NAME"
