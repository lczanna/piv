"""XMLA integration scenario tests."""

from .common import *

class TestMeasuresOnSlicerAxis:
    """When no measure is on an explicit axis, [Measures] should be on SlicerAxis."""

    def test_measures_on_slicer_when_only_dimension_on_columns(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY Hierarchize("
            "{DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)}"
            ") DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME "
            "ON COLUMNS FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))
        slicer_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='SlicerAxis']")
        hiers = [h.get("name") for h in slicer_info.findall(f"{{{MDDATASET_NS}}}HierarchyInfo")]
        assert "[Measures]" in hiers

    def test_measures_not_on_slicer_when_on_columns(self, dispatcher):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[City].Members} ON ROWS FROM [Sample Sales]"
        )
        resp = dispatcher.handle(_soap_execute(mdx))
        slicer_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='SlicerAxis']")
        hiers = [h.get("name") for h in slicer_info.findall(f"{{{MDDATASET_NS}}}HierarchyInfo")]
        assert "[Measures]" not in hiers
