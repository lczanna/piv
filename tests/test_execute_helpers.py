from dataclasses import dataclass

from piv_server.xmla.execute_helpers import (
    build_column_drill_tuples,
    build_drilldown_row_tuples,
    ordered_sorted_unique,
    row_prefix_counts,
    sort_dim_tuples,
)


@dataclass
class _MemberRef:
    dimension: str
    hierarchy: str | None = None
    level: str | None = None
    member: str | None = None
    has_member_key: bool = False


@dataclass
class _Drilldown:
    target_hierarchy: _MemberRef
    exclude_members: list[_MemberRef]


def test_ordered_sorted_unique_numeric_then_text():
    values = ["10", "2", "A", "2", None, "B", ""]
    assert ordered_sorted_unique(values) == ["2", "10", "A", "B"]


def test_sort_dim_tuples_numeric_aware():
    tuples = [("10", "B"), ("2", "A"), ("2", "C")]
    assert sort_dim_tuples(tuples) == [("2", "A"), ("2", "C"), ("10", "B")]


def test_build_drilldown_row_tuples_emits_prefixes():
    dim_defs = [("Geo", "Country", "Geo_Country"), ("Geo", "City", "Geo_City")]
    row_keys = [("USA", "Seattle"), ("USA", "Portland")]
    got = build_drilldown_row_tuples(
        row_keys,
        dim_count=2,
        dim_defs=dim_defs,
        drilldowns=[],
    )
    assert got == [
        (None, None),
        ("USA", None),
        ("USA", "Seattle"),
        ("USA", "Portland"),
    ]


def test_build_column_drill_tuples_honors_exclusions():
    col_dims = [("Geo", "Country", "Geo_Country"), ("Geo", "City", "Geo_City")]
    drilldowns = [
        _Drilldown(
            target_hierarchy=_MemberRef(dimension="Geo", hierarchy="City", level="City"),
            exclude_members=[
                _MemberRef(
                    dimension="Geo",
                    hierarchy="Country",
                    level="Country",
                    member="USA",
                    has_member_key=True,
                )
            ],
        )
    ]
    base_keys = [("USA", "Seattle"), ("CAN", "Vancouver")]

    got = build_column_drill_tuples(
        base_keys,
        col_dims=col_dims,
        col_drilldowns=drilldowns,
        col_drilldownlevels=[],
    )

    assert got == [
        (None, None),
        ("CAN", None),
        ("CAN", "Vancouver"),
        ("USA", None),
    ]


def test_row_prefix_counts():
    counts = row_prefix_counts([("A", "X"), ("A", "Y"), ("B", "Z")])
    assert counts[("A",)] == 2
    assert counts[("A", "X")] == 1
    assert counts[("B",)] == 1


def test_build_drilldown_row_tuples_honors_empty_member_exclusion():
    dim_defs = [("Geo", "Country", "Geo_Country"), ("Geo", "City", "Geo_City")]
    row_keys = [
        ("", "Seattle"),
        ("", "Portland"),
        ("USA", "Seattle"),
    ]
    drilldowns = [
        _Drilldown(
            target_hierarchy=_MemberRef(dimension="Geo", hierarchy="City", level="City"),
            exclude_members=[
                _MemberRef(
                    dimension="Geo",
                    hierarchy="Country",
                    level="Country",
                    member="",
                    has_member_key=True,
                )
            ],
        )
    ]

    got = build_drilldown_row_tuples(
        row_keys,
        dim_count=2,
        dim_defs=dim_defs,
        drilldowns=drilldowns,
    )

    assert got == [
        (None, None),
        ("", None),
        ("USA", None),
        ("USA", "Seattle"),
    ]
