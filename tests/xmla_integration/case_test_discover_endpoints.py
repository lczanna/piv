"""XMLA integration scenario tests."""

from .common import *

class TestDiscoverEndpoints:
    def test_discover_datasources(self, dispatcher):
        resp = dispatcher.handle(_soap_discover("DISCOVER_DATASOURCES"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        assert len(rows) == 1
        name = rows[0].findtext(f"{{{ROWSET_NS}}}DataSourceName")
        assert name == "piv-server"

    def test_dbschema_catalogs(self, dispatcher):
        resp = dispatcher.handle(_soap_discover("DBSCHEMA_CATALOGS"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        assert len(rows) == 1
        assert rows[0].findtext(f"{{{ROWSET_NS}}}CATALOG_NAME") == "auto"

    def test_mdschema_cubes(self, dispatcher):
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_CUBES"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        assert len(rows) == 1
        assert rows[0].findtext(f"{{{ROWSET_NS}}}CUBE_NAME") == "Sample Sales"

    def test_mdschema_dimensions_includes_measures(self, dispatcher):
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_DIMENSIONS"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        dim_names = [r.findtext(f"{{{ROWSET_NS}}}DIMENSION_NAME") for r in rows]
        assert "Measures" in dim_names
        # Dimensions are grouped by config dimension name
        assert "Geography" in dim_names
        assert "Product" in dim_names
        assert "Order Date" in dim_names

    def test_mdschema_measures(self, dispatcher):
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_MEASURES"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        measure_names = [r.findtext(f"{{{ROWSET_NS}}}MEASURE_NAME") for r in rows]
        assert "Revenue" in measure_names
        assert "Cost" in measure_names
        assert "Quantity" in measure_names

    def test_mdschema_measuregroups_emit_rows_without_explicit_measuregroup_filter(self, dispatcher):
        resp_groups = dispatcher.handle(_soap_discover("MDSCHEMA_MEASUREGROUPS"))
        group_rows = resp_groups.findall(f".//{{{ROWSET_NS}}}row")
        assert group_rows
        group_names = [r.findtext(f"{{{ROWSET_NS}}}MEASUREGROUP_NAME") for r in group_rows]
        assert "Geography" in group_names

        resp_dims = dispatcher.handle(_soap_discover("MDSCHEMA_MEASUREGROUP_DIMENSIONS"))
        dim_rows = resp_dims.findall(f".//{{{ROWSET_NS}}}row")
        assert dim_rows
        dim_unames = [r.findtext(f"{{{ROWSET_NS}}}DIMENSION_UNIQUE_NAME") for r in dim_rows]
        assert "[Measures]" in dim_unames
        assert "[Geography]" in dim_unames
        assert "[Product]" in dim_unames
        assert "[Order Date]" in dim_unames

    def test_mdschema_properties_member_value_rows_exist_for_filter_metadata(self, dispatcher):
        discover_with_restrictions = etree.fromstring(
            b"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>MDSCHEMA_PROPERTIES</xmla:RequestType>
      <xmla:Restrictions>
        <xmla:RestrictionList>
          <CUBE_NAME>Sample Sales</CUBE_NAME>
          <PROPERTY_NAME>MEMBER_VALUE</PROPERTY_NAME>
          <PROPERTY_TYPE>5</PROPERTY_TYPE>
          <PROPERTY_VISIBILITY>3</PROPERTY_VISIBILITY>
        </xmla:RestrictionList>
      </xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>"""
        )
        resp = dispatcher.handle(discover_with_restrictions)
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        assert rows
        property_names = {r.findtext(f"{{{ROWSET_NS}}}PROPERTY_NAME") for r in rows}
        assert property_names == {"MEMBER_VALUE"}
        hierarchy_names = {r.findtext(f"{{{ROWSET_NS}}}HIERARCHY_UNIQUE_NAME") for r in rows}
        assert "[Product].[Product Subcategory]" in hierarchy_names
        row_schema = {
            el.get("name"): el.get("type")
            for el in resp.findall(
                f".//{{{XSD_NS}}}complexType[@name='row']/{{{XSD_NS}}}sequence/{{{XSD_NS}}}element"
            )
        }
        assert row_schema.get("PROPERTY_TYPE") == "xsd:short"
        assert row_schema.get("DATA_TYPE") == "xsd:unsignedShort"
        assert row_schema.get("PROPERTY_ORIGIN") == "xsd:unsignedShort"
        assert row_schema.get("PROPERTY_IS_VISIBLE") == "xsd:boolean"

    def test_mdschema_members_numeric_columns_use_unsigned_int_schema(self, dispatcher):
        discover_with_restrictions = etree.fromstring(
            b"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>MDSCHEMA_MEMBERS</xmla:RequestType>
      <xmla:Restrictions>
        <xmla:RestrictionList>
          <CUBE_NAME>Sample Sales</CUBE_NAME>
          <MEMBER_UNIQUE_NAME>[Geography].[Country].[All]</MEMBER_UNIQUE_NAME>
          <TREE_OP>8</TREE_OP>
        </xmla:RestrictionList>
      </xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>"""
        )
        resp = dispatcher.handle(discover_with_restrictions)
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        assert rows
        row_schema = {
            el.get("name"): el.get("type")
            for el in resp.findall(
                f".//{{{XSD_NS}}}complexType[@name='row']/{{{XSD_NS}}}sequence/{{{XSD_NS}}}element"
            )
        }
        assert row_schema.get("LEVEL_NUMBER") == "xsd:unsignedInt"
        assert row_schema.get("MEMBER_ORDINAL") == "xsd:unsignedInt"
        assert row_schema.get("CHILDREN_CARDINALITY") == "xsd:unsignedInt"
        assert row_schema.get("PARENT_LEVEL") == "xsd:unsignedInt"
        assert row_schema.get("PARENT_COUNT") == "xsd:unsignedInt"

    def test_mdschema_hierarchies(self, dispatcher):
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_HIERARCHIES"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        hier_names = [r.findtext(f"{{{ROWSET_NS}}}HIERARCHY_NAME") for r in rows]
        assert "Country" in hier_names
        assert "Region" in hier_names
        assert "Product Category" in hier_names
        country = next(r for r in rows if r.findtext(f"{{{ROWSET_NS}}}HIERARCHY_UNIQUE_NAME") == "[Geography].[Country]")
        assert country.findtext(f"{{{ROWSET_NS}}}STRUCTURE") == "2"
        assert country.findtext(f"{{{ROWSET_NS}}}HIERARCHY_ORIGIN") == "2"
        assert country.findtext(f"{{{ROWSET_NS}}}INSTANCE_SELECTION") == "2"

    def test_mdschema_levels_has_all_level(self, dispatcher):
        """Hierarchies should have an (All) level at LEVEL_NUMBER=0."""
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_LEVELS"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        level_names = [r.findtext(f"{{{ROWSET_NS}}}LEVEL_NAME") for r in rows]
        assert "(All)" in level_names
        assert "Country" in level_names
        assert "Region" in level_names
        assert "City" in level_names
        assert "Year" in level_names
        assert "Quarter" in level_names
        assert "Month" in level_names

    def test_mdschema_levels_numbering(self, dispatcher):
        """(All) level at LEVEL_NUMBER=0, data level at LEVEL_NUMBER=1."""
        resp = dispatcher.handle(_soap_discover("MDSCHEMA_LEVELS"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        # Filter to Country hierarchy [Geography].[Country]
        country_rows = [r for r in rows
                        if r.findtext(f"{{{ROWSET_NS}}}HIERARCHY_UNIQUE_NAME") == "[Geography].[Country]"]
        level_nums = sorted(int(float(r.findtext(f"{{{ROWSET_NS}}}LEVEL_NUMBER"))) for r in country_rows)
        assert level_nums == [0, 1]  # (All) at 0, Country data at 1

    def test_unknown_discover_returns_empty(self, dispatcher):
        resp = dispatcher.handle(_soap_discover("UNKNOWN_ROWSET_TYPE"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")
        assert len(rows) == 0

    def test_response_is_valid_soap(self, dispatcher):
        """Every response should be a proper SOAP envelope."""
        resp = dispatcher.handle(_soap_discover("DISCOVER_DATASOURCES"))
        assert resp.tag == f"{{{SOAP_NS}}}Envelope"
        body = resp.find(f"{{{SOAP_NS}}}Body")
        assert body is not None
