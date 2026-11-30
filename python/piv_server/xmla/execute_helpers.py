"""Helper functions shared by XMLA Execute response builders."""

from __future__ import annotations

from collections import defaultdict
from collections.abc import Mapping
from decimal import Decimal, DecimalException
from functools import lru_cache
import re
from typing import Iterable

_MIDNIGHT_DATETIME_RE = re.compile(r"\d{4}-\d{2}-\d{2} 00:00:00(?:\.0+)?")
_FLOAT_LIKE_MEMBER_RE = re.compile(r"[+-]?(?:\d+\.\d+(?:[eE][+-]?\d+)?|\d+(?:[eE][+-]?\d+))")


def row_prefix_counts(row_keys: list[tuple]) -> Mapping[tuple, int]:
    """Return prefix counts for row key tuple prefixes."""
    counts: dict[tuple, int] = defaultdict(int)
    for row_key in row_keys:
        for idx in range(len(row_key)):
            counts[row_key[: idx + 1]] += 1
    return counts


def member_sort_key(value: str | None) -> tuple[int, float | str]:
    """Sort None first, then numeric text, then lexical text."""
    if value in (None, ""):
        return (0, "")
    text = str(value)
    try:
        return (1, float(text))
    except Exception:
        return (2, text)


def ordered_sorted_unique(values: Iterable[object]) -> list[str]:
    """Return unique non-empty values sorted with SSAS-friendly ordering."""
    seen: set[str] = set()
    out: list[str] = []
    for value in values:
        if value in (None, ""):
            continue
        text = str(value)
        if text in seen:
            continue
        seen.add(text)
        out.append(text)
    return sorted(out, key=member_sort_key)


@lru_cache(maxsize=32768)
def member_literal_from_text(text: str) -> str:
    """Normalize member key text to SSAS-like unique-name literals."""
    if _MIDNIGHT_DATETIME_RE.fullmatch(text):
        return text.split(".", 1)[0].replace(" ", "T")

    stripped = text.strip()
    if _FLOAT_LIKE_MEMBER_RE.fullmatch(stripped):
        try:
            num = Decimal(stripped)
            if num == 0:
                return "0"
            mantissa, exponent = f"{num.normalize():E}".split("E", 1)
            mantissa = mantissa.rstrip("0").rstrip(".")
            if "." not in mantissa:
                mantissa += "."
            return f"{mantissa}E{int(exponent)}"
        except (DecimalException, ValueError):
            return text
    return text


def member_literal(value: str | int | float | None) -> str:
    return member_literal_from_text("" if value is None else str(value))


def sort_dim_tuples(dim_tuples: list[tuple]) -> list[tuple]:
    """Sort tuples with numeric-aware member ordering per position."""
    return sorted(dim_tuples, key=lambda tup: tuple(member_sort_key(v) for v in tup))


def build_drilldown_row_tuples(
    row_keys: list[tuple],
    dim_count: int,
    *,
    dim_defs: list[tuple[str, str, str]],
    drilldowns: list | None,
    keep_target_depth_for_exclusions: bool = False,
) -> list[tuple]:
    """Build ordered drilldown tuples with [All]-suffix subtotal rows."""
    drilldowns = drilldowns or []
    excluded_by_dim_idx: dict[int, set[str]] = {}
    excluded_max_depth_by_dim_idx: dict[int, int] = {}

    if dim_defs and drilldowns:
        for drilldown in drilldowns:
            target = getattr(drilldown, "target_hierarchy", None)
            excludes = getattr(drilldown, "exclude_members", None) or []
            if not target or not excludes:
                continue
            target_level = target.level or target.hierarchy
            target_idx = next(
                (
                    idx
                    for idx, (dim_name, level_name, _alias) in enumerate(dim_defs)
                    if dim_name == target.dimension and level_name == target_level
                ),
                None,
            )
            if target_idx is None or target_idx <= 0:
                continue

            parent_idx = target_idx - 1
            keep_depth = target_idx + 1 if keep_target_depth_for_exclusions else parent_idx + 1
            prev_keep = excluded_max_depth_by_dim_idx.get(parent_idx, parent_idx + 1)
            if keep_depth > prev_keep:
                excluded_max_depth_by_dim_idx[parent_idx] = keep_depth

            parent_dim, parent_level, _ = dim_defs[parent_idx]
            for excluded_member in excludes:
                excluded_level = excluded_member.level or excluded_member.hierarchy
                member_key_present = getattr(
                    excluded_member,
                    "has_member_key",
                    getattr(excluded_member, "member", None) is not None,
                )
                if (
                    excluded_member.dimension == parent_dim
                    and excluded_level == parent_level
                    and member_key_present
                ):
                    excluded_by_dim_idx.setdefault(parent_idx, set()).add(excluded_member.member)

    all_tuple = (None,) * dim_count
    none_suffixes = [(None,) * suffix_len for suffix_len in range(dim_count + 1)]
    out: list[tuple] = [all_tuple]
    seen: set[tuple] = {all_tuple}
    for row_key in row_keys:
        for depth in range(1, dim_count + 1):
            skip = False
            for dim_idx, excluded_values in excluded_by_dim_idx.items():
                max_keep_depth = excluded_max_depth_by_dim_idx.get(dim_idx, dim_idx + 1)
                if depth > max_keep_depth and row_key[dim_idx] in excluded_values:
                    skip = True
                    break
            if skip:
                continue
            item = row_key[:depth] + none_suffixes[dim_count - depth]
            if item not in seen:
                seen.add(item)
                out.append(item)
    return out


def build_column_drill_tuples(
    base_keys: list[tuple],
    *,
    col_dims: list[tuple[str, str, str]],
    col_drilldowns: list,
    col_drilldownlevels: list,
) -> list[tuple]:
    """Build ordered Axis0 tuples for DrilldownMember/DrilldownLevel patterns."""
    if not base_keys:
        return list(base_keys)

    if len(col_dims) > 2 and (col_drilldowns or col_drilldownlevels):
        return build_drilldown_row_tuples(
            base_keys,
            len(col_dims),
            dim_defs=col_dims,
            drilldowns=col_drilldowns,
        )

    if len(col_dims) != 2 or not (col_drilldowns or col_drilldownlevels):
        return list(base_keys)

    parent_dim, parent_level, _ = col_dims[0]
    target_dim, target_level, _ = col_dims[1]
    excluded_parents: set[str] = set()
    has_targeted_drilldown = False

    for drilldown in col_drilldowns:
        target = getattr(drilldown, "target_hierarchy", None)
        excludes = getattr(drilldown, "exclude_members", None) or []
        if not target:
            continue
        drilldown_level = target.level or target.hierarchy
        if target.dimension != target_dim or drilldown_level != target_level:
            continue
        has_targeted_drilldown = True
        for excluded_member in excludes:
            excluded_level = excluded_member.level or excluded_member.hierarchy
            member_key_present = getattr(
                excluded_member,
                "has_member_key",
                getattr(excluded_member, "member", None) is not None,
            )
            if (
                excluded_member.dimension == parent_dim
                and excluded_level == parent_level
                and member_key_present
            ):
                excluded_parents.add(excluded_member.member)

    include_all_parent_children = bool(col_drilldownlevels) and not bool(col_drilldowns)

    # Build parent/child domains in one pass to avoid O(parents * rows) scans.
    parent_seen: set[str] = set()
    parent_values: list[str] = []
    child_sets_by_parent: dict[str, set[str]] = {}
    all_child_seen: set[str] = set()
    all_child_values: list[str] = []
    for key in base_keys:
        parent_raw = key[0] if len(key) > 0 else None
        child_raw = key[1] if len(key) > 1 else None
        if parent_raw in (None, ""):
            continue
        parent = str(parent_raw)
        if parent not in parent_seen:
            parent_seen.add(parent)
            parent_values.append(parent)
            child_sets_by_parent[parent] = set()
        if child_raw in (None, ""):
            continue
        child = str(child_raw)
        child_set = child_sets_by_parent[parent]
        if child not in child_set:
            child_set.add(child)
        if child not in all_child_seen:
            all_child_seen.add(child)
            all_child_values.append(child)

    parent_values.sort(key=member_sort_key)
    child_values_by_parent: dict[str, list[str]] = {}
    for parent, children in child_sets_by_parent.items():
        child_values_by_parent[parent] = sorted(children, key=member_sort_key)
    all_child_values.sort(key=member_sort_key)

    out_tuples: list[tuple] = []
    seen_tuples: set[tuple] = set()

    def append_tuple(parent_val: str | None, child_val: str | None) -> None:
        item = (parent_val, child_val)
        if item in seen_tuples:
            return
        seen_tuples.add(item)
        out_tuples.append(item)

    append_tuple(None, None)
    if include_all_parent_children:
        for child in all_child_values:
            append_tuple(None, child)

    for parent in parent_values:
        children = child_values_by_parent.get(parent, [])
        emit_parent_subtotal = bool(excluded_parents) or (len(children) != 1)
        if emit_parent_subtotal:
            append_tuple(parent, None)
        if has_targeted_drilldown and parent in excluded_parents:
            continue
        for child in children:
            append_tuple(parent, child)

    return out_tuples
