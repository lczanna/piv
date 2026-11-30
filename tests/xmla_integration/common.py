"""
Integration tests — full SOAP request through dispatcher to XML response.

Tests the complete flow: SOAP XML in -> dispatcher -> handler -> XML out.
No HTTP server needed — tests the dispatcher directly.

Run: pytest tests/test_xmla_integration.py -v
"""
import pytest
import duckdb
from lxml import etree

from piv_cli.infer.model_builder import ModelBuilder
from piv_server.models.cube_config import (
    CatalogConfig,
    CubeConfig,
    DimensionConfig,
    LevelConfig,
    MeasureConfig,
    SourceConfig,
)
from piv_server.xmla.execute import ExecuteHandler
from piv_server.xmla.dispatcher import XmlaDispatcher
from piv_server.xmla.namespaces import SOAP_NS, XMLA_NS, ROWSET_NS, MDDATASET_NS, XSD_NS

__all__ = [
    "pytest",
    "duckdb",
    "etree",
    "ModelBuilder",
    "CatalogConfig",
    "CubeConfig",
    "DimensionConfig",
    "LevelConfig",
    "MeasureConfig",
    "SourceConfig",
    "ExecuteHandler",
    "XmlaDispatcher",
    "SOAP_NS",
    "XMLA_NS",
    "ROWSET_NS",
    "MDDATASET_NS",
    "XSD_NS",
    "_soap_discover",
    "_soap_execute",
    "_tabular_fields_and_rows",
    "dispatcher",
]


def _soap_discover(request_type: str) -> etree._Element:
    xml = f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>{request_type}</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>"""
    return etree.fromstring(xml.encode())


def _soap_execute(mdx: str, fmt: str = "") -> etree._Element:
    # Escape & in MDX for XML
    mdx_escaped = mdx.replace("&", "&amp;")
    props = ""
    if fmt:
        props = f"<Format>{fmt}</Format>"
    xml = f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>{mdx_escaped}</xmla:Statement>
      </xmla:Command>
      <xmla:Properties><xmla:PropertyList>{props}</xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>"""
    return etree.fromstring(xml.encode())


def _tabular_fields_and_rows(resp: etree._Element) -> tuple[list[str], list[list[str | None]]]:
    field_pairs: list[tuple[str, str]] = []
    for el in resp.findall(f".//{{{XSD_NS}}}element"):
        logical = el.get("{urn:schemas-microsoft-com:xml-sql}field")
        if logical:
            field_pairs.append((el.get("name") or "", logical))

    rows: list[list[str | None]] = []
    for row_el in resp.findall(f".//{{{ROWSET_NS}}}row"):
        row: list[str | None] = []
        for xml_name, _logical_name in field_pairs:
            child = row_el.find(f"{{{ROWSET_NS}}}{xml_name}")
            row.append(child.text if child is not None else None)
        rows.append(row)
    return [logical for _, logical in field_pairs], rows


@pytest.fixture
def dispatcher():
    """Create a dispatcher with sample sales data loaded into DuckDB."""
    conn = duckdb.connect(":memory:")
    conn.execute("CREATE TABLE sample_sales AS SELECT * FROM read_csv_auto('tests/fixtures/sample_sales.csv')")
    builder = ModelBuilder(conn)
    config = builder.build("sample_sales")
    return XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)
