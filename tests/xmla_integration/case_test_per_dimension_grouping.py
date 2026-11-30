"""XMLA integration scenario tests."""

from .common import *

class TestPerDimensionGrouping:
    """DIMENSION_UNIQUE_NAME is per-dimension so the field list groups hierarchies together."""

    def test_dimension_uname_is_per_dimension(self, dispatcher):
        """DIMENSION_UNIQUE_NAME should be bare [Dim], not [Dim].[Level]."""
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_DIMENSIONS"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        dim_unames = [r.findtext(f"{{{ROWSET_NS}}}DIMENSION_UNIQUE_NAME") for r in rows]
        # One row per dimension with bare unique name
        assert "[Geography]" in dim_unames
        assert "[Product]" in dim_unames
        assert "[Order Date]" in dim_unames
        # Per-hierarchy names should NOT appear in DIMENSIONS
        assert "[Geography].[City]" not in dim_unames
        assert "[Geography].[Country]" not in dim_unames

    def test_dimension_name_matches_caption_for_grouping(self, dispatcher):
        """DIMENSION_NAME and DIMENSION_CAPTION should both be the dim name for field list grouping."""
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_DIMENSIONS"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        geo_rows = [r for r in rows if r.findtext(f"{{{ROWSET_NS}}}DIMENSION_UNIQUE_NAME") == "[Geography]"]
        assert len(geo_rows) == 1  # exactly one row for Geography dimension
        assert geo_rows[0].findtext(f"{{{ROWSET_NS}}}DIMENSION_NAME") == "Geography"
        assert geo_rows[0].findtext(f"{{{ROWSET_NS}}}DIMENSION_CAPTION") == "Geography"
