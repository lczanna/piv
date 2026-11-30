from __future__ import annotations

import json
from pathlib import Path

from lab.generate_pbi_win32com_action_mdx import (
    _default_feature_quotas,
    _mdx_feature_flags,
    _mdx_signature,
    _missing_feature_quotas,
    _save_outputs,
    _select_diverse_queries,
    _slice_new_occurrences,
)


def test_slice_new_occurrences_keeps_strict_suffix_growth() -> None:
    before = ["q0", "q1"]
    after = ["q0", "q1", "q2", "q3"]
    assert _slice_new_occurrences(before, after) == ["q2", "q3"]


def test_slice_new_occurrences_handles_trace_rollover_overlap() -> None:
    before = ["q0", "q1", "q2"]
    after = ["q1", "q2", "q3"]
    assert _slice_new_occurrences(before, after) == ["q3"]


def test_mdx_signature_normalizes_variable_member_keys_and_numeric_tokens() -> None:
    q1 = "SELECT {[financials].[Discounts].&[1696.8000000000002]} ON COLUMNS FROM [Model]"
    q2 = "SELECT {[financials].[Discounts].&[1949.6399999999999]} ON COLUMNS FROM [Model]"
    assert _mdx_signature(q1) == _mdx_signature(q2)


def test_mdx_feature_flags_detect_expected_query_families() -> None:
    query = (
        "WITH MEMBER [Measures].[X] AS 1 "
        "SELECT NON EMPTY CrossJoin({[Dim].[A].Members}, {[Measures].[X]}) ON COLUMNS "
        "FROM (SELECT {[Dim].[B].&[1]} ON COLUMNS FROM [Model]) "
        "WHERE ([Dim].[C].&[2])"
    )
    flags = _mdx_feature_flags(query)
    assert {"with_clause", "crossjoin", "members", "subselect", "where", "non_empty"} <= flags


def test_select_diverse_queries_prioritizes_feature_coverage() -> None:
    queries = [
        "WITH MEMBER [Measures].[X] AS 1 SELECT {[Measures].[X]} ON COLUMNS FROM [Model]",
        "SELECT CrossJoin({[Dim].[A].Members}, {[Measures].[X]}) ON COLUMNS FROM [Model]",
        "SELECT DrilldownLevel({[Dim].[A].[All]}) ON ROWS FROM [Model]",
        "SELECT {[Measures].[X]} ON COLUMNS FROM (SELECT {[Dim].[A].&[1]} ON COLUMNS FROM [Model]) WHERE ([Dim].[B].&[2])",
    ]

    selected = _select_diverse_queries(queries, 3)

    assert len(selected["queries"]) == 3
    flags = selected["feature_counts_selected"]
    assert flags.get("with_clause", 0) >= 1
    assert flags.get("crossjoin", 0) >= 1
    assert flags.get("subselect", 0) >= 1
    assert flags.get("where", 0) >= 1


def test_default_and_missing_feature_quotas() -> None:
    quotas = _default_feature_quotas(120)
    assert quotas["crossjoin"] == 8
    assert quotas["where"] == 6

    missing = _missing_feature_quotas({"crossjoin": 6, "where": 2}, quotas)
    assert missing["crossjoin"] == 2
    assert missing["where"] == 4


def test_save_outputs_writes_expected_payloads(tmp_path: Path) -> None:
    out_json = tmp_path / "queries.json"
    out_mdx = tmp_path / "queries.mdx"
    out_actions = tmp_path / "actions.json"

    _save_outputs(
        out_json=out_json,
        out_mdx=out_mdx,
        out_actions=out_actions,
        pbi_port=62665,
        trace_path=tmp_path / "trace.trc",
        actions_requested=3,
        actions_succeeded=2,
        attempts=5,
        action_log=[{"action": "add_row", "ok": True}],
        mdx_all=["Q0", "Q1", "Q2"],
        mdx_saved=["Q1", "Q2"],
        diversity_summary={"missing_quotas": {"crossjoin": 1}},
    )

    payload = json.loads(out_json.read_text(encoding="utf-8"))
    assert payload["pbi_port"] == 62665
    assert payload["queries_saved"] == 2
    assert payload["diversity"]["missing_quotas"]["crossjoin"] == 1

    mdx_lines = out_mdx.read_text(encoding="utf-8").splitlines()
    assert mdx_lines[0] == "-- query_index=0"
    assert "Q2" in mdx_lines

    actions_payload = json.loads(out_actions.read_text(encoding="utf-8"))
    assert actions_payload["actions_requested"] == 3
    assert actions_payload["actions"][0]["action"] == "add_row"