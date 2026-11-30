"""MDSCHEMA member/property rowset builders.

These handlers are intentionally separated from discover.py to keep
high-complexity metadata paths easier to navigate and test.
"""

from __future__ import annotations
import re


def _parse_tree_op_flags(restrictions: dict) -> tuple[bool, bool]:
    tree_op_text = str(restrictions.get("TREE_OP") or restrictions.get("TREE_OPERATION") or "").strip()
    try:
        tree_op_mask = int(tree_op_text) if tree_op_text else None
    except Exception:
        tree_op_mask = None
    if tree_op_mask is None:
        return True, True
    want_self = bool(tree_op_mask & (8 | 64 | 256 | 512 | 1024))
    want_children = bool(tree_op_mask & (1 | 16 | 64 | 512))
    return want_self, want_children


def _restriction_scalar(value: object | None) -> str | None:
    if isinstance(value, list):
        for item in value:
            text = str(item or "").strip()
            if text:
                return text
        return None
    text = str(value or "").strip()
    return text or None


def _extract_member_key(member_unique_name: str | None) -> str | None:
    if not member_unique_name:
        return None
    value = str(member_unique_name).strip()
    if not value:
        return None
    match = re.search(r"\.\&\[(.*)\]\s*$", value)
    if not match:
        return None
    raw = match.group(1)
    if not raw:
        return ""
    return raw.replace("]]", "]")


def _member_row(
    handler,
    cube_name: str,
    dim_uname: str,
    hier_uname: str,
    level_uname: str,
    level_number: str,
    member_ordinal: str,
    member_name: str,
    member_uname: str,
    member_type: str,
    member_caption: str,
    children_cardinality: str,
    parent_level: str | None,
    parent_uname: str | None,
    parent_count: str,
    member_key: str,
) -> dict:
    return {
        "CATALOG_NAME": handler.config.catalog,
        "SCHEMA_NAME": None,
        "CUBE_NAME": cube_name,
        "DIMENSION_UNIQUE_NAME": dim_uname,
        "HIERARCHY_UNIQUE_NAME": hier_uname,
        "LEVEL_UNIQUE_NAME": level_uname,
        "LEVEL_NUMBER": level_number,
        "MEMBER_ORDINAL": member_ordinal,
        "MEMBER_NAME": member_name,
        "MEMBER_UNIQUE_NAME": member_uname,
        "MEMBER_TYPE": member_type,
        "MEMBER_GUID": None,
        "MEMBER_CAPTION": member_caption,
        "CHILDREN_CARDINALITY": children_cardinality,
        "PARENT_LEVEL": parent_level,
        "PARENT_UNIQUE_NAME": parent_uname,
        "PARENT_COUNT": parent_count,
        "DESCRIPTION": None,
        "EXPRESSION": None,
        "MEMBER_KEY": member_key,
        "IS_PLACEHOLDERMEMBER": "False",
        "IS_DATAMEMBER": "False",
        "SCOPE": None,
    }


def _append_measure_member_rows(
    handler,
    cube,
    rows: list[dict],
    *,
    dim_filter,
    hier_filter,
    level_filter,
    member_filter,
) -> None:
    explicit_measures = any(v not in (None, "") for v in (dim_filter, hier_filter, level_filter, member_filter))
    if not explicit_measures:
        return
    if not handler._matches_identifier(dim_filter, "[Measures]", "Measures"):
        return
    if not handler._matches_identifier(hier_filter, "[Measures]", "Measures"):
        return
    measures_level_uname = "[Measures].[MeasuresLevel]"
    for idx, measure in enumerate(cube.measures):
        if not getattr(measure, "visible", True):
            continue
        member_uname = f"[Measures].[{measure.name}]"
        if member_filter not in (None, "") and not handler._matches_identifier(
            member_filter, member_uname, measure.name
        ):
            continue
        if not handler._matches_identifier(level_filter, measures_level_uname, "MeasuresLevel"):
            continue
        rows.append(
            _member_row(
                handler,
                cube_name=cube.name,
                dim_uname="[Measures]",
                hier_uname="[Measures]",
                level_uname=measures_level_uname,
                level_number="0.0",
                member_ordinal=f"{float(idx):.1f}",
                member_name=measure.name,
                member_uname=member_uname,
                member_type="2",
                member_caption=measure.name,
                children_cardinality="0.0",
                parent_level=None,
                parent_uname=None,
                parent_count="0.0",
                member_key=measure.name,
            )
        )


def _load_level_values_with_policy(
    handler,
    *,
    cube_name: str,
    table: str,
    level_column: str,
    member_filter: str | None,
    search_text: str | None,
) -> tuple[list[str], int]:
    exact_member_key = _extract_member_key(member_filter)
    values = handler.get_level_member_values(
        cube_name=cube_name,
        table=table,
        level_column=level_column,
        search_text=search_text,
        exact_value=exact_member_key,
        limit=handler.member_search_limit() if (search_text or exact_member_key is not None) else None,
    )
    cardinality = handler.get_level_cardinality(
        cube_name=cube_name,
        table=table,
        level_column=level_column,
    )
    return values, cardinality


def _append_level_member_rows(
    handler,
    cube,
    dim,
    level,
    values: list[str],
    rows: list[dict],
    *,
    all_children_cardinality: int,
    level_filter,
    member_filter,
    want_self: bool,
    want_children: bool,
) -> None:
    hier_uname = f"[{dim.name}].[{level.name}]"
    dim_uname = f"[{dim.name}]"
    leaf_level_uname = f"{hier_uname}.[{level.name}]"
    all_level_uname = f"{hier_uname}.[(All)]"
    all_member_uname = f"{hier_uname}.[All]"

    if (want_self or want_children) and handler._matches_identifier(level_filter, all_level_uname, "(All)"):
        if member_filter in (None, "") or handler._matches_identifier(member_filter, all_member_uname, "All"):
            rows.append(
                _member_row(
                    handler,
                    cube_name=cube.name,
                    dim_uname=dim_uname,
                    hier_uname=hier_uname,
                    level_uname=all_level_uname,
                    level_number="0.0",
                    member_ordinal="0.0",
                    member_name="All",
                    member_uname=all_member_uname,
                    member_type="2",
                    member_caption="All",
                    children_cardinality=f"{float(max(0, all_children_cardinality)):.1f}",
                    parent_level=None,
                    parent_uname=None,
                    parent_count="0.0",
                    member_key="0",
                )
            )

    if not (want_self or want_children):
        return
    if not handler._matches_identifier(level_filter, leaf_level_uname, level.name):
        return
    for idx, value in enumerate(values):
        value_str = str(value)
        member_uname = f"{hier_uname}.&[{value_str}]"
        if member_filter not in (None, "") and not handler._matches_identifier(
            member_filter, member_uname, value_str
        ):
            continue
        rows.append(
            _member_row(
                handler,
                cube_name=cube.name,
                dim_uname=dim_uname,
                hier_uname=hier_uname,
                level_uname=leaf_level_uname,
                level_number="1.0",
                member_ordinal=f"{float(idx):.1f}",
                member_name=value_str,
                member_uname=member_uname,
                member_type="1",
                member_caption=value_str,
                children_cardinality="0.0",
                parent_level="0.0",
                parent_uname=all_member_uname,
                parent_count="1.0",
                member_key=value_str,
            )
        )


def build_mdschema_members(handler, restrictions: dict) -> list[dict]:
    rows: list[dict] = []
    dim_filter = restrictions.get("DIMENSION_UNIQUE_NAME")
    hier_filter = restrictions.get("HIERARCHY_UNIQUE_NAME")
    level_filter = restrictions.get("LEVEL_UNIQUE_NAME")
    member_filter = _restriction_scalar(restrictions.get("MEMBER_UNIQUE_NAME"))
    search_text = _restriction_scalar(restrictions.get("MEMBER_NAME"))
    if search_text is None:
        search_text = _restriction_scalar(restrictions.get("MEMBER_CAPTION"))
    want_self, want_children = _parse_tree_op_flags(restrictions)

    for cube in handler._iter_filtered_cubes(restrictions):
        _append_measure_member_rows(
            handler,
            cube,
            rows,
            dim_filter=dim_filter,
            hier_filter=hier_filter,
            level_filter=level_filter,
            member_filter=member_filter,
        )

        table = cube.get_table(handler.backend_type)
        for dim in cube.dimensions:
            for level in dim.hierarchy:
                hier_uname = f"[{dim.name}].[{level.name}]"
                if not handler._matches_identifier(dim_filter, f"[{dim.name}]", dim.name, hier_uname):
                    continue
                if not handler._matches_identifier(hier_filter, hier_uname, level.name):
                    continue
                if not bool(getattr(level, "visible", True)) and level_filter in (None, ""):
                    continue
                values, cardinality = _load_level_values_with_policy(
                    handler,
                    cube_name=cube.name,
                    table=table,
                    level_column=level.column,
                    member_filter=member_filter,
                    search_text=search_text,
                )
                _append_level_member_rows(
                    handler,
                    cube,
                    dim,
                    level,
                    values,
                    rows,
                    all_children_cardinality=cardinality,
                    level_filter=level_filter,
                    member_filter=member_filter,
                    want_self=want_self,
                    want_children=want_children,
                )
    return rows


def build_mdschema_properties(handler, restrictions: dict) -> list[dict]:
    rows: list[dict] = []
    dim_filter = restrictions.get("DIMENSION_UNIQUE_NAME")
    hier_filter = restrictions.get("HIERARCHY_UNIQUE_NAME")
    level_filter = restrictions.get("LEVEL_UNIQUE_NAME")
    prop_type_filter = restrictions.get("PROPERTY_TYPE")
    prop_name_filter = restrictions.get("PROPERTY_NAME")
    visibility_filter = restrictions.get("PROPERTY_VISIBILITY")

    def matches_any(filter_value: object | None, *candidates: object | None) -> bool:
        if isinstance(filter_value, list):
            return any(handler._matches_identifier(v, *candidates) for v in filter_value)
        return handler._matches_identifier(filter_value, *candidates)

    def matches_int(filter_value: object | None, candidate: int) -> bool:
        if isinstance(filter_value, list):
            return any(matches_int(v, candidate) for v in filter_value)
        if filter_value in (None, ""):
            return True
        try:
            return int(str(filter_value).strip()) == candidate
        except Exception:
            return False

    # Excel filter interactions ask for member properties with TYPE=5, VISIBILITY=3.
    # Returning an empty rowset here causes pivot-field orientation failures.
    if not matches_int(prop_type_filter, 5):
        return rows
    if not matches_int(visibility_filter, 3):
        return rows

    property_specs = (
        ("KEY0", "KEY0"),
        ("NAME", "NAME"),
        ("MEMBER_VALUE", "MEMBER_VALUE"),
    )

    for cube in handler._iter_filtered_cubes(restrictions):
        for dim in cube.dimensions:
            dim_uname = f"[{dim.name}]"
            if not matches_any(dim_filter, dim_uname, dim.name):
                continue
            for level in dim.hierarchy:
                hier_uname = f"[{dim.name}].[{level.name}]"
                if not matches_any(hier_filter, hier_uname, level.name):
                    continue

                all_level_uname = f"{hier_uname}.[(All)]"
                data_level_uname = f"{hier_uname}.[{level.name}]"
                level_rows = (
                    (all_level_uname, "130"),
                    (data_level_uname, handler._level_dbtype(cube, level.column)),
                )

                for level_uname, member_value_type in level_rows:
                    if not matches_any(level_filter, level_uname, level.name, "(All)"):
                        continue

                    for prop_name, prop_caption in property_specs:
                        if not matches_any(prop_name_filter, prop_name):
                            continue
                        data_type = member_value_type if prop_name == "MEMBER_VALUE" else "130"
                        rows.append(
                            {
                                "CATALOG_NAME": handler.config.catalog,
                                "SCHEMA_NAME": None,
                                "CUBE_NAME": cube.name,
                                "DIMENSION_UNIQUE_NAME": dim_uname,
                                "HIERARCHY_UNIQUE_NAME": hier_uname,
                                "LEVEL_UNIQUE_NAME": level_uname,
                                "MEMBER_UNIQUE_NAME": None,
                                "PROPERTY_TYPE": 5,
                                "PROPERTY_NAME": prop_name,
                                "PROPERTY_CAPTION": prop_caption,
                                "DATA_TYPE": int(data_type),
                                "CHARACTER_MAXIMUM_LENGTH": None,
                                "CHARACTER_OCTET_LENGTH": None,
                                "NUMERIC_PRECISION": None,
                                "NUMERIC_SCALE": None,
                                "DESCRIPTION": None,
                                "PROPERTY_CONTENT_TYPE": None,
                                "SQL_COLUMN_NAME": None,
                                "LANGUAGE": None,
                                "PROPERTY_ORIGIN": 2,
                                "PROPERTY_ATTRIBUTE_HIERARCHY_NAME": None,
                                "PROPERTY_CARDINALITY": None,
                                "MIME_TYPE": None,
                                "PROPERTY_IS_VISIBLE": True,
                            }
                        )
    return rows
