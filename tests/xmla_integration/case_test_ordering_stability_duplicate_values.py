"""XMLA integration scenario tests."""

from .common import *


def _build_mixed_capacity_dispatcher():
    """Dispatcher backed by mixed numeric/text member keys for ordering checks."""
    conn = duckdb.connect(":memory:")
    conn.execute('CREATE TABLE mixed_capacity ("Capacity" VARCHAR)')
    conn.executemany(
        "INSERT INTO mixed_capacity VALUES (?)",
        [("1",), ("10",), ("2",), ("A",), ("2",), ("10",), ("1",)],
    )
    builder = ModelBuilder(conn)
    config = builder.build_flat("mixed_capacity")
    return XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)


def _axis_leaf_captions(resp: etree._Element, axis_name: str) -> list[str]:
    axis = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='{axis_name}']")
    assert axis is not None
    out: list[str] = []
    for tup in axis.findall(f".//{{{MDDATASET_NS}}}Tuple"):
        member = tup.find(f"{{{MDDATASET_NS}}}Member")
        if member is None:
            continue
        lnum = member.findtext(f"{{{MDDATASET_NS}}}LNum")
        caption = member.findtext(f"{{{MDDATASET_NS}}}Caption")
        if lnum == "0":
            continue
        if caption is None:
            continue
        out.append(caption)
    return out


class TestOrderingStabilityDuplicateValues:
    """Adding duplicate value fields should not reorder row member captions."""

    def test_duplicate_values_keeps_member_order_stable(self):
        mixed_capacity_dispatcher = _build_mixed_capacity_dispatcher()
        single_value_mdx = (
            "SELECT NON EMPTY Hierarchize("
            "{DrilldownLevel({[Mixed Capacity].[Capacity].[All]},,,INCLUDE_CALC_MEMBERS)}"
            ") DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME "
            "ON COLUMNS FROM [Mixed Capacity] CELL PROPERTIES VALUE"
        )
        duplicate_values_mdx = (
            "SELECT {[Measures].[Row Count],[Measures].[Row Count]} "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY Hierarchize("
            "{DrilldownLevel({[Mixed Capacity].[Capacity].[All]},,,INCLUDE_CALC_MEMBERS)}"
            ") DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Mixed Capacity] CELL PROPERTIES VALUE"
        )

        single_resp = mixed_capacity_dispatcher.handle(_soap_execute(single_value_mdx, fmt="Native"))
        duplicate_resp = mixed_capacity_dispatcher.handle(_soap_execute(duplicate_values_mdx, fmt="Native"))

        single_order = _axis_leaf_captions(single_resp, "Axis0")
        duplicate_order = _axis_leaf_captions(duplicate_resp, "Axis1")

        assert single_order == ["1", "2", "10", "A"]
        assert duplicate_order == single_order
