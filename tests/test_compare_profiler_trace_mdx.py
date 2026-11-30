import json
from pathlib import Path

from lab.compare_profiler_trace_mdx import (
    _extract_profiler_queries,
    _load_queries_from_json,
    _looks_like_mdx,
    _parse_event_ids,
)


def test_looks_like_mdx_accepts_with_prefix():
    q = "WITH MEASURE X AS 1 SELECT {} ON COLUMNS FROM [Model] CELL PROPERTIES VALUE"
    assert _looks_like_mdx(q) is True


def test_parse_event_ids_csv():
    assert _parse_event_ids("9,10") == {"9", "10"}
    assert _parse_event_ids("") is None
    assert _parse_event_ids(None) is None


def test_extract_profiler_queries_filters_by_event_and_app(tmp_path: Path):
    xml = """<?xml version="1.0" encoding="utf-16"?>
<TraceData xmlns="http://tempuri.org/TracePersistence.xsd">
  <Header />
  <Events>
    <Event id="9">
      <Column id="37">Excel</Column>
      <Column id="42">WITH MEASURE X AS 1 SELECT {} ON COLUMNS FROM [Model] CELL PROPERTIES VALUE</Column>
    </Event>
    <Event id="10">
      <Column id="37">Excel</Column>
      <Column id="42">WITH MEASURE X AS 1 SELECT {} ON COLUMNS FROM [Model] CELL PROPERTIES VALUE</Column>
    </Event>
    <Event id="9">
      <Column id="37">Power BI Desktop</Column>
      <Column id="42">SELECT {} ON COLUMNS FROM [Model] CELL PROPERTIES VALUE</Column>
    </Event>
  </Events>
</TraceData>
"""
    path = tmp_path / "trace.xml"
    path.write_text(xml, encoding="utf-16")

    got = _extract_profiler_queries(
        path,
        text_column_id="42",
        app_column_id="37",
        app_name="Excel",
        event_ids={"9"},
        max_runtime_seconds=300.0,
    )

    assert got == ["WITH MEASURE X AS 1 SELECT {} ON COLUMNS FROM [Model] CELL PROPERTIES VALUE"]


def test_load_queries_from_json_expands_occurrences(tmp_path: Path):
    payload = {
        "queries": [
            {"mdx": "SELECT {} ON COLUMNS FROM [Model]", "occurrences_total": 3},
            {"mdx": "SELECT {} ON ROWS FROM [Model]", "occurrences_total": 1},
        ]
    }
    path = tmp_path / "queries.json"
    path.write_text(json.dumps(payload), encoding="utf-8")

    got = _load_queries_from_json(path)

    assert got == [
        "SELECT {} ON COLUMNS FROM [Model]",
        "SELECT {} ON COLUMNS FROM [Model]",
        "SELECT {} ON COLUMNS FROM [Model]",
        "SELECT {} ON ROWS FROM [Model]",
    ]
