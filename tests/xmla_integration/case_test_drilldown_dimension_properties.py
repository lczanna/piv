"""XMLA integration scenario tests."""

from .common import *

class TestDrilldownDimensionProperties:
    """Tests for the Excel drilldown MDX pattern with DIMENSION PROPERTIES.

    This is the exact pattern Excel sends when a user drags a field into
    the PivotTable. The previous bug was that PARENT_UNIQUE_NAME was emitted
    as an empty element for root/All members on the SlicerAxis, which caused
    MSOLAP to reject the response with a null-in-non-nullable-column error.
    """

    DRILLDOWN_MDX = (
        "SELECT NON EMPTY Hierarchize("
        "{DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)}"
        ") DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME "
        "ON COLUMNS FROM [Sample Sales] CELL PROPERTIES VALUE"
    )

    def test_drilldown_returns_valid_mddataset(self, dispatcher):
        """Drilldown MDX should return a valid MDDataSet response."""
        resp = dispatcher.handle(_soap_execute(self.DRILLDOWN_MDX, fmt="Native"))
        root = resp.find(f".//{{{MDDATASET_NS}}}root")
        assert root is not None
        axes = root.find(f"{{{MDDATASET_NS}}}Axes")
        assert axes is not None

    def test_drilldown_axis0_has_city_members(self, dispatcher):
        """Axis0 should have 7 city member tuples (one per city in data)."""
        resp = dispatcher.handle(_soap_execute(self.DRILLDOWN_MDX, fmt="Native"))
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        assert axis0 is not None
        tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(tuples) == 7  # 7 distinct cities in sample data

    def test_drilldown_axis0_members_have_dim_properties(self, dispatcher):
        """Axis0 members should have HIERARCHY_UNIQUE_NAME.
        PARENT_UNIQUE_NAME is omitted for flat hierarchies (no All parent)."""
        resp = dispatcher.handle(_soap_execute(self.DRILLDOWN_MDX, fmt="Native"))
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        members = axis0.findall(f".//{{{MDDATASET_NS}}}Member")
        assert len(members) > 0
        for member in members:
            hun = member.findtext(f"{{{MDDATASET_NS}}}HIERARCHY_UNIQUE_NAME")
            assert hun is not None and hun != "", (
                f"HIERARCHY_UNIQUE_NAME missing or empty for member: "
                f"{member.findtext(f'{{{MDDATASET_NS}}}Caption')}"
            )

    def test_slicer_axis_no_dim_properties(self, dispatcher):
        """SlicerAxis members must NOT have PARENT_UNIQUE_NAME/HIERARCHY_UNIQUE_NAME.

        DIMENSION PROPERTIES was requested ON COLUMNS, so SlicerAxis should not
        include those properties. Previously this emitted empty elements that
        caused MSOLAP to reject the response.
        """
        resp = dispatcher.handle(_soap_execute(self.DRILLDOWN_MDX, fmt="Native"))
        slicer = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='SlicerAxis']")
        assert slicer is not None
        for member in slicer.findall(f".//{{{MDDATASET_NS}}}Member"):
            pun = member.find(f"{{{MDDATASET_NS}}}PARENT_UNIQUE_NAME")
            assert pun is None, "SlicerAxis member should not have PARENT_UNIQUE_NAME"
            hun = member.find(f"{{{MDDATASET_NS}}}HIERARCHY_UNIQUE_NAME")
            assert hun is None, "SlicerAxis member should not have HIERARCHY_UNIQUE_NAME"

    def test_axes_info_dim_properties_only_on_axis0(self, dispatcher):
        """AxesInfo should only declare PARENT_UNIQUE_NAME on Axis0, not SlicerAxis."""
        resp = dispatcher.handle(_soap_execute(self.DRILLDOWN_MDX, fmt="Native"))
        # Axis0 AxisInfo should have PARENT_UNIQUE_NAME in HierarchyInfo
        axis0_info = resp.find(
            f".//{{{MDDATASET_NS}}}AxisInfo[@name='Axis0']"
        )
        assert axis0_info is not None
        hi_props = axis0_info.findall(f".//{{{MDDATASET_NS}}}PARENT_UNIQUE_NAME")
        assert len(hi_props) > 0, "Axis0 AxesInfo should declare PARENT_UNIQUE_NAME"

        # SlicerAxis AxisInfo should NOT have PARENT_UNIQUE_NAME
        slicer_info = resp.find(
            f".//{{{MDDATASET_NS}}}AxisInfo[@name='SlicerAxis']"
        )
        if slicer_info is not None:
            slicer_props = slicer_info.findall(f".//{{{MDDATASET_NS}}}PARENT_UNIQUE_NAME")
            assert len(slicer_props) == 0, (
                "SlicerAxis AxesInfo should NOT declare PARENT_UNIQUE_NAME"
            )

    def test_cell_properties_value_only(self, dispatcher):
        """When CELL PROPERTIES VALUE is specified, only Value should be in CellData."""
        resp = dispatcher.handle(_soap_execute(self.DRILLDOWN_MDX, fmt="Native"))
        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(cells) > 0
        for cell in cells:
            assert cell.find(f"{{{MDDATASET_NS}}}Value") is not None
            # FmtValue and FormatString should NOT be present
            assert cell.find(f"{{{MDDATASET_NS}}}FmtValue") is None, (
                "FmtValue should not be emitted when CELL PROPERTIES VALUE only"
            )
            assert cell.find(f"{{{MDDATASET_NS}}}FormatString") is None, (
                "FormatString should not be emitted when CELL PROPERTIES VALUE only"
            )

    def test_hierarchy_info_extra_props_have_type(self, dispatcher):
        """Extra properties in HierarchyInfo should have type='xsd:string' (Mondrian pattern)."""
        resp = dispatcher.handle(_soap_execute(self.DRILLDOWN_MDX, fmt="Native"))
        axis0_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='Axis0']")
        pun_els = axis0_info.findall(f".//{{{MDDATASET_NS}}}PARENT_UNIQUE_NAME")
        for el in pun_els:
            assert el.get("type") == "xsd:string", (
                "PARENT_UNIQUE_NAME in HierarchyInfo should have type='xsd:string'"
            )
