"""Shared aggregation/context helpers for execute response builders."""

from __future__ import annotations

import math
import re
from dataclasses import dataclass, field
from decimal import Decimal, DecimalException

from piv_server.mdx.parser import MemberRef

_MISSING = object()
_SQL_EXPR_KEYWORDS_RE = re.compile(
    r"\bEXTRACT\b|\bCASE\b|\bCAST\b|\bSTRFTIME\b|\bDATE_TRUNC\b",
    re.IGNORECASE,
)


def aggregate_numbers(values: list, agg_name: str):
    nums: list[float] = []
    for value in values:
        try:
            nums.append(float(value))
        except Exception:
            continue
    if not nums:
        return None
    if agg_name in {"sum", "count"}:
        return sum(nums)
    if agg_name == "min":
        return min(nums)
    if agg_name == "max":
        return max(nums)
    if agg_name in {"avg", "average"}:
        return sum(nums) / len(nums)
    if agg_name == "product":
        return math.prod(nums)
    return sum(nums)


def measure_agg_by_col(cube, translated, measure_cols: list[str]) -> dict[str, str]:
    out: dict[str, str] = {}
    calc_defs = getattr(translated, "measure_definitions", {}) or {}
    for mcol in measure_cols:
        mdef = cube.find_measure(mcol)
        if mdef:
            out[mcol] = mdef.aggregation.lower()
        else:
            calc_spec = calc_defs.get(mcol)
            out[mcol] = (str(calc_spec[0]).lower() if calc_spec else "sum")
    return out


@dataclass
class MeasureContextEvaluator:
    """Compute exact measure values for arbitrary row/column tuple contexts."""

    handler: object
    translated: object
    cube: object
    mdx_ast: object
    row_dims: list[tuple[str, str, str]]
    col_dims: list[tuple[str, str, str]]
    _context_cache: dict[tuple, object | None] = field(default_factory=dict)
    _slicer_where_parts: list[str] = field(default_factory=list)
    _row_level_columns: list[str | None] = field(default_factory=list)
    _col_level_columns: list[str | None] = field(default_factory=list)

    def __post_init__(self):
        for dn, ln, _alias in self.row_dims:
            found = self.cube.find_level(dn, ln)
            self._row_level_columns.append(found[1].column if found else None)
        for dn, ln, _alias in self.col_dims:
            found = self.cube.find_level(dn, ln)
            self._col_level_columns.append(found[1].column if found else None)
        self._slicer_where_parts = self._build_slicer_where_parts()

    @staticmethod
    def _qi(identifier: str) -> str:
        safe = str(identifier).replace('"', '""')
        return '"' + safe + '"'

    @staticmethod
    def _qv(value) -> str:
        return f"'{str(value).replace(chr(39), chr(39) + chr(39))}'"

    def _sql_column_expr(self, column: str) -> str:
        col = (column or "").strip()
        if not col:
            return col
        if _SQL_EXPR_KEYWORDS_RE.search(col):
            return col
        if "(" in col or ")" in col:
            return col
        if "." in col and not col.startswith('"'):
            parts = [p.strip() for p in col.split(".")]
            return ".".join(self._qi(p.strip('"')) for p in parts if p)
        return self._qi(col.strip('"'))

    def _build_slicer_where_parts(self) -> list[str]:
        grouped_slicer: dict[str, list[str]] = {}
        for ref in (getattr(self.mdx_ast, "slicer", None) or []):
            if not isinstance(ref, MemberRef):
                continue
            if ref.dimension == "Measures" or not ref.member:
                continue
            dim = self.cube.find_dimension(ref.dimension)
            if not dim:
                continue
            level_name = ref.level or ref.hierarchy
            if not level_name:
                continue
            for level in dim.hierarchy:
                if level.name != level_name:
                    continue
                key = self._sql_column_expr(level.column)
                grouped_slicer.setdefault(key, [])
                if ref.member not in grouped_slicer[key]:
                    grouped_slicer[key].append(ref.member)
                break

        where_parts: list[str] = []
        for col_sql, members in grouped_slicer.items():
            where_parts.append(self._build_member_filter_condition(col_sql, members))
        return where_parts

    @staticmethod
    def _is_numeric_member_token(value: str) -> bool:
        text = (value or "").strip()
        if not text:
            return False
        try:
            Decimal(text)
            return True
        except (DecimalException, ValueError):
            return False

    @staticmethod
    def _is_null_member_token(value: str) -> bool:
        return (value or "").strip() == "None"

    def _build_member_filter_condition(self, col_sql: str, members: list[str]) -> str:
        deduped: list[str] = []
        seen: set[str] = set()
        for member in members:
            text = "" if member is None else str(member)
            if text in seen:
                continue
            seen.add(text)
            deduped.append(text)

        numeric_tokens: list[str] = []
        text_tokens: list[str] = []
        include_null = False
        for token in deduped:
            if self._is_null_member_token(token):
                include_null = True
                text_tokens.append(token)
                continue
            if self._is_numeric_member_token(token):
                numeric_tokens.append(token)
            else:
                text_tokens.append(token)

        predicates: list[str] = []
        if numeric_tokens:
            if len(numeric_tokens) == 1:
                predicates.append(f"{col_sql} = {self._qv(numeric_tokens[0])}")
            else:
                predicates.append(
                    f"{col_sql} IN ({', '.join(self._qv(token) for token in numeric_tokens)})"
                )

        if text_tokens:
            text_expr = f"CAST({col_sql} AS VARCHAR)" if (numeric_tokens or include_null) else col_sql
            if len(text_tokens) == 1:
                predicates.append(f"{text_expr} = {self._qv(text_tokens[0])}")
            else:
                predicates.append(
                    f"{text_expr} IN ({', '.join(self._qv(token) for token in text_tokens)})"
                )

        if include_null:
            predicates.append(f"{col_sql} IS NULL")

        if not predicates:
            return "1=1"
        if len(predicates) == 1:
            return predicates[0]
        return f"({' OR '.join(predicates)})"

    def _single_member_match_condition(self, col_sql: str, member_value: str) -> str:
        token = "" if member_value is None else str(member_value)
        if self._is_null_member_token(token):
            return f"(CAST({col_sql} AS VARCHAR) = {self._qv(token)} OR {col_sql} IS NULL)"
        if self._is_numeric_member_token(token):
            qv = self._qv(token)
            return f"({col_sql} = {qv} OR CAST({col_sql} AS VARCHAR) = {qv})"
        qv = self._qv(token)
        return f"({col_sql} = {qv} OR CAST({col_sql} AS VARCHAR) = {qv})"

    def _agg_expr_for_measure(self, measure_alias: str) -> str | None:
        mdef = self.cube.find_measure(measure_alias)
        calc_defs = getattr(self.translated, "measure_definitions", {}) or {}
        calc_spec = calc_defs.get(measure_alias)
        if mdef:
            agg = mdef.aggregation.lower()
            source_col = mdef.column
        elif calc_spec:
            agg = str(calc_spec[0]).lower()
            source_col = str(calc_spec[1])
        else:
            return None
        # Row-count measures use "*" as the source marker and must remain unquoted.
        if source_col == "*" and agg == "count":
            return "COUNT(*)"

        col = self._sql_column_expr(source_col)
        if agg == "sum":
            return f"SUM({col})"
        if agg == "count":
            return f"COUNT({col})"
        if agg == "distinctcount":
            return f"COUNT(DISTINCT {col})"
        if agg == "min":
            return f"MIN({col})"
        if agg == "max":
            return f"MAX({col})"
        if agg in {"avg", "average"}:
            return f"AVG({col})"
        if agg == "product":
            return f"PRODUCT({col})"
        return f"SUM({col})"

    def value(self, measure_alias: str, row_tuple: tuple, col_tuple: tuple):
        key = (measure_alias, row_tuple, col_tuple)
        if key in self._context_cache:
            return self._context_cache[key]

        agg_expr = self._agg_expr_for_measure(measure_alias)
        if not agg_expr:
            self._context_cache[key] = None
            return None

        where_parts: list[str] = list(self._slicer_where_parts)
        for idx, value in enumerate(row_tuple):
            if value is None:
                continue
            col_name = self._row_level_columns[idx] if idx < len(self._row_level_columns) else None
            if col_name:
                where_parts.append(self._single_member_match_condition(self._sql_column_expr(col_name), value))
        for idx, value in enumerate(col_tuple):
            if value is None:
                continue
            col_name = self._col_level_columns[idx] if idx < len(self._col_level_columns) else None
            if col_name:
                where_parts.append(self._single_member_match_condition(self._sql_column_expr(col_name), value))

        table = self.cube.get_table(self.handler.backend_type)
        sql = f"SELECT {agg_expr} AS __v FROM {table}"
        if where_parts:
            sql += " WHERE " + " AND ".join(where_parts)
        backend = self.handler._get_backend()
        execute_arrow = getattr(backend, "execute_arrow", None)
        if callable(execute_arrow):
            try:
                arrow_table = execute_arrow(sql)
                if arrow_table is not None:
                    if int(getattr(arrow_table, "num_rows", 0)) == 0:
                        self._context_cache[key] = 0 if agg_expr.startswith("COUNT(") else None
                        return self._context_cache[key]
                    values = arrow_table.column("__v").to_pylist()
                    value = values[0] if values else None
                    self._context_cache[key] = value
                    return value
            except Exception:
                if agg_expr.startswith("COUNT(DISTINCT"):
                    raise
        try:
            rows_ctx = backend.execute(sql)
        except Exception:
            if agg_expr.startswith("COUNT(DISTINCT"):
                raise
            self._context_cache[key] = None
            return None
        if not rows_ctx:
            self._context_cache[key] = 0 if agg_expr.startswith("COUNT(") else None
            return self._context_cache[key]
        value = rows_ctx[0].get("__v")
        self._context_cache[key] = value
        return value

    def _agg_kind_for_measure(self, measure_alias: str) -> str | None:
        mdef = self.cube.find_measure(measure_alias)
        calc_defs = getattr(self.translated, "measure_definitions", {}) or {}
        calc_spec = calc_defs.get(measure_alias)
        if mdef:
            return str(mdef.aggregation).lower()
        if calc_spec:
            return str(calc_spec[0]).lower()
        return None

    @staticmethod
    def _normalize_context_tuple(parts: tuple, expected_len: int) -> tuple:
        values: list[str | None] = []
        for idx in range(expected_len):
            raw = parts[idx] if idx < len(parts) else None
            if raw is None:
                values.append(None)
            else:
                values.append(str(raw))
        return tuple(values)

    @staticmethod
    def _context_from_group_row(raw_value, grouped_flag) -> str | None:
        # GROUPING()=1 means subtotal/wildcard context.
        if int(grouped_flag or 0) == 1:
            return None
        # Preserve null members as textual "None" to align with axis tuples.
        if raw_value is None:
            return "None"
        return str(raw_value)

    @staticmethod
    def _ordered_unique(items):
        out = []
        seen = set()
        for item in items:
            if item in seen:
                continue
            seen.add(item)
            out.append(item)
        return out

    def _normalized_unique_contexts(self, tuples: list[tuple], expected_len: int) -> list[tuple]:
        out: list[tuple] = []
        seen: set[tuple] = set()
        for item in tuples:
            norm = self._normalize_context_tuple(tuple(item), expected_len)
            if norm in seen:
                continue
            seen.add(norm)
            out.append(norm)
        return out

    def _execute_grouping_sets_columns(
        self,
        sql: str,
        column_names: list[str],
    ) -> tuple[dict[str, list], int] | None:
        backend = self.handler._get_backend()
        execute_arrow_columns = getattr(backend, "execute_arrow_columns", None)
        if callable(execute_arrow_columns):
            try:
                column_values = execute_arrow_columns(sql, column_names)
                row_count = len(column_values[column_names[0]]) if column_names else 0
                return column_values, row_count
            except Exception:
                return None

        execute_arrow = getattr(backend, "execute_arrow", None)
        if not callable(execute_arrow):
            return None
        try:
            table = execute_arrow(sql)
        except Exception:
            return None
        if table is None:
            return None
        row_count = int(getattr(table, "num_rows", 0))
        available = set(getattr(table, "column_names", []))
        out: dict[str, list] = {}
        for name in column_names:
            if name in available:
                out[name] = table.column(name).to_pylist()
            else:
                out[name] = [None] * row_count
        return out, row_count

    def _batch_values_for_matrix_overlapping(
        self,
        *,
        agg_specs: list[tuple[str, str, str, str]],
        row_cols: list[str],
        col_cols: list[str],
        norm_rows: list[tuple],
        norm_cols: list[tuple],
    ) -> dict[tuple[str, tuple, tuple], object] | None:
        # Overlap strategy: compute on union physical columns once, then map back
        # to (row_tuple, col_tuple) contexts.
        all_cols: list[str] = []
        col_idx_by_name: dict[str, int] = {}
        for col_name in row_cols + col_cols:
            if col_name in col_idx_by_name:
                continue
            col_idx_by_name[col_name] = len(all_cols)
            all_cols.append(col_name)
        all_col_exprs = [self._sql_column_expr(col_name) for col_name in all_cols]

        pair_to_combined: dict[tuple[tuple, tuple], tuple] = {}
        combined_contexts: list[tuple] = []
        seen_combined: set[tuple] = set()
        conflict_pairs: set[tuple[tuple, tuple]] = set()

        for row_key in norm_rows:
            for col_key in norm_cols:
                combined = [None] * len(all_cols)
                conflict = False

                for idx, value in enumerate(row_key):
                    if value is None:
                        continue
                    col_name = row_cols[idx]
                    pos = col_idx_by_name[col_name]
                    prev = combined[pos]
                    if prev is not None and prev != value:
                        conflict = True
                        break
                    combined[pos] = value
                if conflict:
                    conflict_pairs.add((row_key, col_key))
                    continue

                for idx, value in enumerate(col_key):
                    if value is None:
                        continue
                    col_name = col_cols[idx]
                    pos = col_idx_by_name[col_name]
                    prev = combined[pos]
                    if prev is not None and prev != value:
                        conflict = True
                        break
                    combined[pos] = value
                if conflict:
                    conflict_pairs.add((row_key, col_key))
                    continue

                combined_key = tuple(combined)
                pair_to_combined[(row_key, col_key)] = combined_key
                if combined_key not in seen_combined:
                    seen_combined.add(combined_key)
                    combined_contexts.append(combined_key)

        if not combined_contexts:
            # Only conflicting contexts requested; return count-like zeros below.
            combined_contexts = []

        grouping_sets: set[tuple[int, ...]] = set()
        for combined_key in combined_contexts:
            grouping_set = tuple(idx for idx, part in enumerate(combined_key) if part is not None)
            grouping_sets.add(grouping_set)
        if not grouping_sets:
            grouping_sets.add(tuple())
        included_indices = {idx for grouping_set in grouping_sets for idx in grouping_set}

        select_parts: list[str] = []
        for idx, col_expr in enumerate(all_col_exprs):
            if idx in included_indices:
                select_parts.append(f"{col_expr} AS {self._qi(f'__uk{idx}')}")
                select_parts.append(f"GROUPING({col_expr}) AS {self._qi(f'__guk{idx}')}")
            else:
                select_parts.append(f"NULL AS {self._qi(f'__uk{idx}')}")
                select_parts.append(f"1 AS {self._qi(f'__guk{idx}')}")
        for _measure_alias, _agg_kind, agg_alias, agg_expr in agg_specs:
            select_parts.append(f"{agg_expr} AS {self._qi(agg_alias)}")

        where_parts: list[str] = list(self._slicer_where_parts)
        table = self.cube.get_table(self.handler.backend_type)
        sql = f"SELECT {', '.join(select_parts)} FROM {table}"
        if where_parts:
            sql += " WHERE " + " AND ".join(where_parts)

        def _grouping_set_sql(indices: tuple[int, ...]) -> str:
            if not indices:
                return "()"
            return "(" + ", ".join(all_col_exprs[idx] for idx in indices) + ")"

        ordered_sets = sorted(grouping_sets, key=lambda item: (-len(item), item))
        sql += " GROUP BY GROUPING SETS (" + ", ".join(_grouping_set_sql(gs) for gs in ordered_sets) + ")"

        combined_set = set(combined_contexts)
        combined_value_map: dict[tuple[str, tuple], object] = {}
        projected_columns = [f"__uk{idx}" for idx in range(len(all_cols))]
        projected_columns.extend(f"__guk{idx}" for idx in range(len(all_cols)))
        projected_columns.extend(agg_alias for _measure_alias, _agg_kind, agg_alias, _agg_expr in agg_specs)
        projected = self._execute_grouping_sets_columns(sql, projected_columns)
        if projected is not None:
            column_values, row_count = projected
            uk_columns = [column_values[f"__uk{idx}"] for idx in range(len(all_cols))]
            guk_columns = [column_values[f"__guk{idx}"] for idx in range(len(all_cols))]
            agg_columns = {
                measure_alias: column_values[agg_alias]
                for measure_alias, _agg_kind, agg_alias, _agg_expr in agg_specs
            }
            for row_idx in range(row_count):
                combined_key = tuple(
                    self._context_from_group_row(uk_columns[idx][row_idx], guk_columns[idx][row_idx])
                    for idx in range(len(all_cols))
                )
                if combined_key not in combined_set:
                    continue
                for measure_alias, _agg_kind, _agg_alias, _agg_expr in agg_specs:
                    value = agg_columns[measure_alias][row_idx]
                    if value is None:
                        continue
                    combined_value_map[(measure_alias, combined_key)] = value
        else:
            try:
                result_rows = self.handler._get_backend().execute(sql)
            except Exception:
                return None
            for row in result_rows:
                combined_key = tuple(
                    self._context_from_group_row(row.get(f"__uk{idx}"), row.get(f"__guk{idx}"))
                    for idx in range(len(all_cols))
                )
                if combined_key not in combined_set:
                    continue
                for measure_alias, _agg_kind, agg_alias, _agg_expr in agg_specs:
                    value = row.get(agg_alias)
                    if value is None:
                        continue
                    combined_value_map[(measure_alias, combined_key)] = value

        count_like = {m for m, agg_kind, _alias, _expr in agg_specs if agg_kind in {"count", "distinctcount"}}
        value_map: dict[tuple[str, tuple, tuple], object] = {}
        for row_key in norm_rows:
            for col_key in norm_cols:
                pair = (row_key, col_key)
                combined_key = pair_to_combined.get(pair)
                for measure_alias, agg_kind, _agg_alias, _agg_expr in agg_specs:
                    if combined_key is None:
                        if agg_kind in {"count", "distinctcount"}:
                            value_map[(measure_alias, row_key, col_key)] = 0
                        continue
                    value = combined_value_map.get((measure_alias, combined_key), _MISSING)
                    if value is _MISSING:
                        if measure_alias in count_like:
                            value_map[(measure_alias, row_key, col_key)] = 0
                        continue
                    value_map[(measure_alias, row_key, col_key)] = value

        # Explicitly populate conflicting count-like contexts.
        if conflict_pairs and count_like:
            for row_key, col_key in conflict_pairs:
                for measure_alias in count_like:
                    value_map[(measure_alias, row_key, col_key)] = 0

        return value_map

    def batch_values_for_matrix(
        self,
        *,
        measure_aliases: list[str],
        row_tuples: list[tuple],
        col_tuples: list[tuple],
    ) -> dict[tuple[str, tuple, tuple], object] | None:
        """Compute a matrix of row/column contexts in one DuckDB GROUPING SETS query.

        Returns {(measure_alias, normalized_row_tuple, normalized_col_tuple): value}.
        """
        if not measure_aliases or not row_tuples or not col_tuples:
            return {}

        row_len_full = len(self._row_level_columns)
        col_len_full = len(self._col_level_columns)

        norm_rows_full = self._normalized_unique_contexts(row_tuples, row_len_full)
        norm_cols_full = self._normalized_unique_contexts(col_tuples, col_len_full)
        if not norm_rows_full or not norm_cols_full:
            return {}

        row_indices = [idx for idx, col in enumerate(self._row_level_columns) if col is not None]
        col_indices = [idx for idx, col in enumerate(self._col_level_columns) if col is not None]
        row_cols = [self._row_level_columns[idx] for idx in row_indices]
        col_cols = [self._col_level_columns[idx] for idx in col_indices]
        row_len = len(row_cols)
        col_len = len(col_cols)

        def _project_context(parts: tuple, indices: list[int]) -> tuple:
            if not indices:
                return ()
            return tuple(parts[idx] for idx in indices)

        norm_rows = self._ordered_unique(_project_context(row_key, row_indices) for row_key in norm_rows_full)
        norm_cols = self._ordered_unique(_project_context(col_key, col_indices) for col_key in norm_cols_full)
        if not norm_rows or not norm_cols:
            return {}

        unique_measures = self._ordered_unique(measure_aliases)
        agg_specs: list[tuple[str, str, str, str]] = []
        for idx, measure_alias in enumerate(unique_measures):
            agg_expr = self._agg_expr_for_measure(measure_alias)
            agg_kind = self._agg_kind_for_measure(measure_alias)
            if not agg_expr or not agg_kind:
                continue
            agg_specs.append((measure_alias, agg_kind, f"__m{idx}", agg_expr))
        if not agg_specs:
            return None

        # Overlap-safe strategy: aggregate by union physical contexts and map
        # back to matrix keys.
        if set(row_cols) & set(col_cols):
            projected_value_map = self._batch_values_for_matrix_overlapping(
                agg_specs=agg_specs,
                row_cols=row_cols,
                col_cols=col_cols,
                norm_rows=norm_rows,
                norm_cols=norm_cols,
            )
            if projected_value_map is None:
                return None
        else:
            row_patterns = {
                tuple(part is not None for part in rk)
                for rk in norm_rows
            }
            col_patterns = {
                tuple(part is not None for part in ck)
                for ck in norm_cols
            }
            all_cols = row_cols + col_cols
            all_col_exprs = [self._sql_column_expr(col_name) for col_name in all_cols]
            grouping_sets: set[tuple[int, ...]] = set()
            for row_pattern in row_patterns:
                for col_pattern in col_patterns:
                    indices: list[int] = []
                    for idx, include in enumerate(row_pattern):
                        if include:
                            indices.append(idx)
                    for idx, include in enumerate(col_pattern):
                        if include:
                            indices.append(row_len + idx)
                    grouping_sets.add(tuple(indices))
            if not grouping_sets:
                grouping_sets.add(tuple())
            included_indices = {idx for grouping_set in grouping_sets for idx in grouping_set}

            select_parts: list[str] = []
            for idx, col_name in enumerate(row_cols):
                col_expr = self._sql_column_expr(col_name)
                if idx in included_indices:
                    select_parts.append(f"{col_expr} AS {self._qi(f'__rk{idx}')}")
                    select_parts.append(f"GROUPING({col_expr}) AS {self._qi(f'__grk{idx}')}")
                else:
                    select_parts.append(f"NULL AS {self._qi(f'__rk{idx}')}")
                    select_parts.append(f"1 AS {self._qi(f'__grk{idx}')}")
            for idx, col_name in enumerate(col_cols):
                col_expr = self._sql_column_expr(col_name)
                col_pos = row_len + idx
                if col_pos in included_indices:
                    select_parts.append(f"{col_expr} AS {self._qi(f'__ck{idx}')}")
                    select_parts.append(f"GROUPING({col_expr}) AS {self._qi(f'__gck{idx}')}")
                else:
                    select_parts.append(f"NULL AS {self._qi(f'__ck{idx}')}")
                    select_parts.append(f"1 AS {self._qi(f'__gck{idx}')}")
            for _measure_alias, _agg_kind, agg_alias, agg_expr in agg_specs:
                select_parts.append(f"{agg_expr} AS {self._qi(agg_alias)}")

            where_parts: list[str] = list(self._slicer_where_parts)
            table = self.cube.get_table(self.handler.backend_type)
            sql = f"SELECT {', '.join(select_parts)} FROM {table}"
            if where_parts:
                sql += " WHERE " + " AND ".join(where_parts)

            def _grouping_set_sql(indices: tuple[int, ...]) -> str:
                if not indices:
                    return "()"
                return "(" + ", ".join(all_col_exprs[idx] for idx in indices) + ")"

            ordered_sets = sorted(grouping_sets, key=lambda item: (-len(item), item))
            sql += " GROUP BY GROUPING SETS (" + ", ".join(_grouping_set_sql(gs) for gs in ordered_sets) + ")"

            row_set = set(norm_rows)
            col_set = set(norm_cols)
            projected_value_map: dict[tuple[str, tuple, tuple], object] = {}
            projected_columns = [f"__rk{idx}" for idx in range(row_len)]
            projected_columns.extend(f"__grk{idx}" for idx in range(row_len))
            projected_columns.extend(f"__ck{idx}" for idx in range(col_len))
            projected_columns.extend(f"__gck{idx}" for idx in range(col_len))
            projected_columns.extend(agg_alias for _measure_alias, _agg_kind, agg_alias, _agg_expr in agg_specs)
            projected = self._execute_grouping_sets_columns(sql, projected_columns)
            if projected is not None:
                column_values, row_count = projected
                rk_columns = [column_values[f"__rk{idx}"] for idx in range(row_len)]
                grk_columns = [column_values[f"__grk{idx}"] for idx in range(row_len)]
                ck_columns = [column_values[f"__ck{idx}"] for idx in range(col_len)]
                gck_columns = [column_values[f"__gck{idx}"] for idx in range(col_len)]
                agg_columns = {
                    measure_alias: column_values[agg_alias]
                    for measure_alias, _agg_kind, agg_alias, _agg_expr in agg_specs
                }
                for row_idx in range(row_count):
                    row_key = tuple(
                        self._context_from_group_row(rk_columns[idx][row_idx], grk_columns[idx][row_idx])
                        for idx in range(row_len)
                    )
                    col_key = tuple(
                        self._context_from_group_row(ck_columns[idx][row_idx], gck_columns[idx][row_idx])
                        for idx in range(col_len)
                    )
                    if row_key not in row_set or col_key not in col_set:
                        continue
                    for measure_alias, _agg_kind, _agg_alias, _agg_expr in agg_specs:
                        value = agg_columns[measure_alias][row_idx]
                        if value is None:
                            continue
                        projected_value_map[(measure_alias, row_key, col_key)] = value
            else:
                try:
                    result_rows = self.handler._get_backend().execute(sql)
                except Exception:
                    return None
                for row in result_rows:
                    row_key = tuple(
                        self._context_from_group_row(row.get(f"__rk{idx}"), row.get(f"__grk{idx}"))
                        for idx in range(row_len)
                    )
                    col_key = tuple(
                        self._context_from_group_row(row.get(f"__ck{idx}"), row.get(f"__gck{idx}"))
                        for idx in range(col_len)
                    )
                    if row_key not in row_set or col_key not in col_set:
                        continue
                    for measure_alias, _agg_kind, agg_alias, _agg_expr in agg_specs:
                        value = row.get(agg_alias)
                        if value is None:
                            continue
                        projected_value_map[(measure_alias, row_key, col_key)] = value

        # Fill empty count-like contexts as 0 for parity with per-context COUNT().
        count_like_measures = {m for m, agg_kind, _alias, _expr in agg_specs if agg_kind in {"count", "distinctcount"}}
        if count_like_measures:
            for measure_alias in count_like_measures:
                for row_key in norm_rows:
                    for col_key in norm_cols:
                        projected_value_map.setdefault((measure_alias, row_key, col_key), 0)

        # If all requested dimensions are resolvable, projected keys already
        # match full normalized tuples.
        if len(row_indices) == row_len_full and len(col_indices) == col_len_full:
            return projected_value_map

        # Expand projected values back to full row/column contexts, keeping
        # unresolved dimensions as transparent pass-through coordinates.
        full_value_map: dict[tuple[str, tuple, tuple], object] = {}
        for measure_alias, agg_kind, _agg_alias, _agg_expr in agg_specs:
            for full_row in norm_rows_full:
                projected_row = _project_context(full_row, row_indices)
                for full_col in norm_cols_full:
                    projected_col = _project_context(full_col, col_indices)
                    value = projected_value_map.get((measure_alias, projected_row, projected_col), _MISSING)
                    if value is _MISSING:
                        if agg_kind in {"count", "distinctcount"}:
                            full_value_map[(measure_alias, full_row, full_col)] = 0
                        continue
                    full_value_map[(measure_alias, full_row, full_col)] = value
        return full_value_map

    def batch_values_for_rows(
        self,
        *,
        measure_aliases: list[str],
        row_tuples: list[tuple],
        col_tuple: tuple = (),
    ) -> dict[tuple[str, tuple], object]:
        """Compatibility wrapper for row-only batching."""
        matrix_values = self.batch_values_for_matrix(
            measure_aliases=measure_aliases,
            row_tuples=row_tuples,
            col_tuples=[col_tuple],
        )
        if matrix_values is None:
            return {}
        norm_col = self._normalize_context_tuple(tuple(col_tuple), len(self._col_level_columns))
        out: dict[tuple[str, tuple], object] = {}
        for (measure_alias, row_key, col_key), value in matrix_values.items():
            if col_key == norm_col:
                out[(measure_alias, row_key)] = value
        return out
