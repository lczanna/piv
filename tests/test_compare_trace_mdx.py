import json
from pathlib import Path

from lab.compare_trace_mdx import (
    _dedupe_by_last_occurrence,
    _is_plausible_mdx,
    _load_baseline_queries,
    _normalize_cell,
    _normalize_field_name,
    _select_queries,
    _weighted_occurrence_count,
)


def test_select_queries_defaults_to_recent_tail():
    queries = ["q0", "q1", "q2", "q3"]
    assert _select_queries(queries, max_queries=2, from_start=False) == ["q2", "q3"]
    assert _select_queries(queries, max_queries=10, from_start=False) == queries


def test_select_queries_from_start_mode():
    queries = ["q0", "q1", "q2", "q3"]
    assert _select_queries(queries, max_queries=2, from_start=True) == ["q0", "q1"]


def test_dedupe_by_last_occurrence_keeps_recent_order():
    queries = ["q0", "q1", "q0", "q2", "q1"]
    assert _dedupe_by_last_occurrence(queries) == ["q0", "q2", "q1"]


def test_weighted_occurrence_count_for_unique_mode():
    counts = {"q0": 10, "q1": 3}
    assert _weighted_occurrence_count(["q0", "q1"], counts, include_duplicates=False) == 13


def test_weighted_occurrence_count_for_duplicate_mode():
    counts = {"q0": 10, "q1": 3}
    assert _weighted_occurrence_count(["q0", "q1", "q1"], counts, include_duplicates=True) == 3


def test_load_baseline_queries_reads_mdx_entries(tmp_path: Path):
    payload = {
        "results": [
            {"mdx": "SELECT A FROM [Model] CELL PROPERTIES VALUE"},
            {"mdx": "SELECT B FROM [Model] CELL PROPERTIES VALUE"},
            {"not_mdx": "ignored"},
            {"mdx": ""},
        ]
    }
    path = tmp_path / "baseline.json"
    path.write_text(json.dumps(payload), encoding="utf-8")

    got = _load_baseline_queries(path)
    assert got == {
        "SELECT A FROM [Model] CELL PROPERTIES VALUE",
        "SELECT B FROM [Model] CELL PROPERTIES VALUE",
    }


def test_is_plausible_mdx_filters_trace_noise_blobs():
    good = (
        "SELECT NON EMPTY {[countries].[Country].[Country].Members} ON COLUMNS "
        "FROM [Model] CELL PROPERTIES VALUE"
    )
    noisy = (
        "SELECT NON EMPTY CrossJoin({[Measures].[X]}, {[Y]}) Query (1, 29) "
        "The '[X]' member was not found in the cube when the string, [Measures].[X], "
        "was parsed. 85FF9769-3FE3-4AED-94FC-B76C11AA22BB HOST\\user "
        "FROM [Model] CELL PROPERTIES VALUE"
    )
    assert _is_plausible_mdx(good) is True
    assert _is_plausible_mdx(noisy) is False


def test_normalize_cell_absorbs_small_float_ulp_drift():
    assert _normalize_cell(16893702.259999998) == _normalize_cell(16893702.26)
    assert _normalize_cell(5.617910868926868e68) == _normalize_cell(5.617910868926712e68)


def test_normalize_cell_handles_infinity_text_and_numeric():
    assert _normalize_cell("inf") == _normalize_cell(float("inf"))
    assert _normalize_cell("-infinity") == _normalize_cell(float("-inf"))


def test_normalize_field_name_absorbs_member_key_float_artifacts():
    pbi = "[financials].[Discounts].&[1696.8000000000002].[Measures].[CIMSum of Gross Sales]"
    ours = "[financials].[Discounts].&[1696.8000000000001].[Measures].[CIMSum of Gross Sales]"
    assert _normalize_field_name(pbi, sig_digits=14) == _normalize_field_name(ours, sig_digits=14)


def test_normalize_field_name_keeps_non_numeric_member_keys_unchanged():
    field = "[Geography].[Country].&[United States of America].[Measures].[CIMSum of Sales]"
    assert _normalize_field_name(field, sig_digits=14) == field


def test_normalize_field_name_can_be_disabled():
    pbi = "[financials].[Discounts].&[1949.6399999999999].[Measures].[CIMSum of Gross Sales]"
    ours = "[financials].[Discounts].&[1949.6399999999998].[Measures].[CIMSum of Gross Sales]"
    assert _normalize_field_name(pbi, sig_digits=0) != _normalize_field_name(ours, sig_digits=0)
