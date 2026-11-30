from __future__ import annotations

from pathlib import Path

from tools.analyze_prewarm_hit_rate import (
    ExecuteFixture,
    analyze_hit_rate,
    extract_execute_fixtures,
    predictive_prewarm_candidates,
)


def test_predictive_prewarm_candidates_basic():
    statement = "SELECT {[Dim].[Level].Members} ON ROWS FROM [Cube]"
    assert predictive_prewarm_candidates(statement) == [
        "SELECT {[Dim].[Level].Children} ON ROWS FROM [Cube]",
        "SELECT {[DIM].[LEVEL].CHILDREN} ON ROWS FROM [CUBE]",
    ]


def test_predictive_prewarm_candidates_skips_drilldown():
    statement = "SELECT DrilldownLevel({[Dim].[Level].Members}) ON ROWS FROM [Cube]"
    assert predictive_prewarm_candidates(statement) == []


def test_predictive_prewarm_candidates_adds_cchildren_probe_for_all_members():
    statement = (
        "SELECT {AddCalculatedMembers({[Product].[Product Category].[(All)].Members})} "
        "DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS FROM [Sample Sales] CELL PROPERTIES CELL_ORDINAL"
    )
    candidates = predictive_prewarm_candidates(statement)
    assert any("Set FilteredMembers As '{[Product].[Product Category].[All]}'" in c for c in candidates)


def test_analyze_hit_rate_with_lookahead():
    fixtures = [
        ExecuteFixture(
            name="a.xml",
            statement="SELECT {[D].[L].Members} ON ROWS FROM [Cube]",
        ),
        ExecuteFixture(
            name="b.xml",
            statement="SELECT {[X].[Y].Members} ON ROWS FROM [Cube]",
        ),
        ExecuteFixture(
            name="c.xml",
            statement="SELECT {[D].[L].Children} ON ROWS FROM [Cube]",
        ),
    ]
    report = analyze_hit_rate(fixtures, lookahead=2)
    assert report["opportunities"] == 2
    assert report["hits"] == 1
    assert report["hit_rate_opportunities"] == 0.5


def test_extract_execute_fixtures_filters_non_execute(tmp_path: Path):
    execute_xml = """<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sample Sales]</xmla:Statement>
      </xmla:Command>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>
"""
    discover_xml = """<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover />
  </soap:Body>
</soap:Envelope>
"""
    (tmp_path / "req_001.xml").write_text(execute_xml, encoding="utf-8")
    (tmp_path / "req_002.xml").write_text(discover_xml, encoding="utf-8")

    fixtures = extract_execute_fixtures(tmp_path)
    assert len(fixtures) == 1
    assert fixtures[0].name == "req_001.xml"
