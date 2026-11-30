from lxml import etree

from piv_cli.infer.model_builder import ModelBuilder
from piv_server.app import _extract_execute_cache_metadata, _is_base_collapsed_statement
from piv_server.xmla.execute import ExecuteHandler


def _soap_execute_with_session(statement: str, *, fmt: str = "Tabular", session_id: str = "ABC123"):
    statement_escaped = statement.replace("&", "&amp;")
    xml = f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header>
    <xmla:Session SessionId="{session_id}"/>
  </soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>{statement_escaped}</xmla:Statement>
      </xmla:Command>
      <xmla:Properties>
        <xmla:PropertyList>
          <xmla:Format>{fmt}</xmla:Format>
        </xmla:PropertyList>
      </xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>"""
    return etree.fromstring(xml.encode("utf-8"))


def test_extract_execute_cache_metadata_normalizes_statement_and_format():
    statement = "SELECT  {[Measures].[Revenue]}   ON COLUMNS   FROM [Sample Sales]"
    soap = _soap_execute_with_session(statement, fmt="TABULAR", session_id="S1")

    metadata = _extract_execute_cache_metadata(soap)

    assert metadata is not None
    key, normalized_statement, fmt = metadata
    assert key[0] == "S1"
    assert key[1] == "tabular"
    assert len(key[2]) == 40  # sha1 hex digest
    assert normalized_statement == "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sample Sales]"
    assert fmt == "tabular"


def test_base_collapsed_statement_detection():
    collapsed = "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sample Sales]"
    expanded = (
        "SELECT Hierarchize(DrilldownMember({[Geography].[Country].[All]}, "
        "{[Geography].[Country].&[USA]})) ON ROWS FROM [Sample Sales]"
    )

    assert _is_base_collapsed_statement(collapsed) is True
    assert _is_base_collapsed_statement(expanded) is False


def test_predictive_prewarm_statements_yield_drilldown_candidates():
    import duckdb

    conn = duckdb.connect(":memory:")
    conn.execute("CREATE TABLE sample_sales AS SELECT * FROM read_csv_auto('tests/fixtures/sample_sales.csv')")
    model_builder = ModelBuilder(conn)
    config = model_builder.build("sample_sales")
    handler = ExecuteHandler(config, backend_type="duckdb", conn=conn)
    mdx = (
        "SELECT NON EMPTY {[Measures].[Revenue]} ON COLUMNS, "
        "NON EMPTY {[Geography].[Country].Members} ON ROWS "
        "FROM [Sample Sales] CELL PROPERTIES VALUE"
    )

    candidates = handler.predictive_prewarm_statements(mdx, max_members=2)

    assert candidates
    assert any("DRILLDOWNLEVEL(" in statement.upper() for statement in candidates)
    assert any("DRILLDOWNMEMBER(" in statement.upper() for statement in candidates)
    assert len(candidates) == len(set(candidates))
