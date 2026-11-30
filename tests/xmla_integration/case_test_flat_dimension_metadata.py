"""XMLA integration scenario tests."""

from .common import *

class TestFlatDimensionMetadata:
    """Dimensions are grouped by config dim name, hierarchies are flat (no All level)."""

    def test_flat_dimensions_grouped_by_dim(self, dispatcher):
        """Dimensions should be grouped under config names (Geography, Product, etc.)."""
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_DIMENSIONS"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        dim_names = [r.findtext(f"{{{ROWSET_NS}}}DIMENSION_NAME") for r in rows]
        # Should have parent dimension group names
        assert "Geography" in dim_names
        assert "Product" in dim_names
        assert "Order Date" in dim_names

    def test_flat_hierarchy_unique_names(self, dispatcher):
        """Hierarchy unique names should be [Dim].[Level] format."""
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_HIERARCHIES"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        hier_unames = [r.findtext(f"{{{ROWSET_NS}}}HIERARCHY_UNIQUE_NAME") for r in rows]
        assert "[Geography].[City]" in hier_unames
        assert "[Geography].[Country]" in hier_unames
        assert "[Order Date].[Month]" in hier_unames

    def test_measures_members_listed(self, dispatcher):
        """MDSCHEMA_MEMBERS should list actual measures, not __Default."""
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_MEMBERS"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        member_names = [r.findtext(f"{{{ROWSET_NS}}}MEMBER_NAME") for r in rows]
        assert "Revenue" not in member_names
        assert "Quantity" not in member_names

        discover_with_measures = etree.fromstring(
            b"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>MDSCHEMA_MEMBERS</xmla:RequestType>
      <xmla:Restrictions>
        <xmla:RestrictionList>
          <DIMENSION_UNIQUE_NAME>[Measures]</DIMENSION_UNIQUE_NAME>
          <HIERARCHY_UNIQUE_NAME>[Measures]</HIERARCHY_UNIQUE_NAME>
        </xmla:RestrictionList>
      </xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>"""
        )
        explicit_resp = dispatcher.handle(discover_with_measures)
        explicit_rows = explicit_resp.findall(f".//{{{ROWSET_NS}}}row")
        explicit_member_names = [
            r.findtext(f"{{{ROWSET_NS}}}MEMBER_NAME") for r in explicit_rows
        ]
        assert "Revenue" in explicit_member_names
        assert "Quantity" in explicit_member_names
