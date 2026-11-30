from pathlib import Path

from lab.consolidate_profiler_queries import (
    build_consolidated_corpus,
    write_consolidated_corpus,
)


def test_build_consolidated_corpus_merges_queries_across_traces(tmp_path: Path):
    q_a = "SELECT {} ON COLUMNS FROM [Model] CELL PROPERTIES VALUE"
    q_b = "WITH MEMBER [Measures].[x] AS 1 SELECT {} ON COLUMNS FROM [Model] CELL PROPERTIES VALUE"
    q_c = "SELECT {[Measures].[y]} ON COLUMNS FROM [Model] CELL PROPERTIES VALUE"

    xml_1 = f"""<?xml version="1.0" encoding="utf-16"?>
<TraceData xmlns="http://tempuri.org/TracePersistence.xsd">
  <Header />
  <Events>
    <Event id="9"><Column id="37">Excel</Column><Column id="42">{q_a}</Column></Event>
    <Event id="9"><Column id="37">Excel</Column><Column id="42">{q_b}</Column></Event>
    <Event id="9"><Column id="37">Excel</Column><Column id="42">{q_a}</Column></Event>
  </Events>
</TraceData>
"""
    xml_2 = f"""<?xml version="1.0" encoding="utf-16"?>
<TraceData xmlns="http://tempuri.org/TracePersistence.xsd">
  <Header />
  <Events>
    <Event id="9"><Column id="37">Excel</Column><Column id="42">{q_b}</Column></Event>
    <Event id="9"><Column id="37">Excel</Column><Column id="42">{q_c}</Column></Event>
    <Event id="10"><Column id="37">Excel</Column><Column id="42">{q_a}</Column></Event>
    <Event id="9"><Column id="37">Power BI Desktop</Column><Column id="42">{q_a}</Column></Event>
  </Events>
</TraceData>
"""

    trace_1 = tmp_path / "trace.xml"
    trace_1.write_text(xml_1, encoding="utf-16")
    trace_2 = tmp_path / "trace2.xml"
    trace_2.write_text(xml_2, encoding="utf-16")

    payload = build_consolidated_corpus(
        [trace_1, trace_2],
        text_column_id="42",
        app_column_id="37",
        app_name="Excel",
        event_ids={"9"},
        max_runtime_seconds=300.0,
    )

    assert payload["queries_extracted_total"] == 5
    assert payload["queries_extracted_unique"] == 3
    assert [q["mdx"] for q in payload["queries"]] == [q_a, q_b, q_c]
    assert payload["queries"][0]["occurrences_total"] == 2
    assert payload["queries"][1]["occurrences_total"] == 2
    assert payload["queries"][2]["occurrences_total"] == 1
    assert payload["queries"][1]["occurrences_by_trace"][str(trace_1)] == 1
    assert payload["queries"][1]["occurrences_by_trace"][str(trace_2)] == 1


def test_write_consolidated_corpus_writes_json_and_mdx(tmp_path: Path):
    payload = {
        "queries": [
            {"index": 0, "mdx": "SELECT {} ON COLUMNS FROM [Model]", "occurrences_total": 3},
            {"index": 1, "mdx": "SELECT {} ON ROWS FROM [Model]", "occurrences_total": 1},
        ]
    }
    out_json = tmp_path / "queries.json"
    out_mdx = tmp_path / "queries.mdx"

    write_consolidated_corpus(payload, out_json, out_mdx)

    assert out_json.exists()
    assert out_mdx.exists()
    mdx_text = out_mdx.read_text(encoding="utf-8")
    assert "-- query_index=0 occurrences_total=3" in mdx_text
    assert "SELECT {} ON ROWS FROM [Model]" in mdx_text
