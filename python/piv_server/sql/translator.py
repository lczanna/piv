"""
MDX-to-SQL Translator — Converts parsed MDX AST to SQL.

Core insight: Excel PivotTable MDX is GROUP BY with hierarchical drill-down.
  [Dim].[Level].Members  →  GROUP BY level_column
  CROSSJOIN(A, B)        →  GROUP BY a_col, b_col  
  NON EMPTY              →  HAVING agg(...) IS NOT NULL
  WHERE (member)         →  SQL WHERE column = 'value'
  [Measures].[Revenue]   →  SUM(revenue) in SELECT
"""
from __future__ import annotations
import logging
import os
import re
from dataclasses import dataclass, field

from piv_server.mdx.parser import (
    MdxQuery, AxisExpression, SetExpression, MeasureRef, MembersFunction,
    ChildrenFunction, CrossJoin, DrillDownMember, DrillDownLevel, Hierarchize, MemberRef
)
from piv_server.models.cube_config import CubeConfig

logger = logging.getLogger(__name__)
_BRACKET_PARTS_RE = re.compile(r"\[([^\]]+)\]")
_SQL_FUNCTION_CALL_RE = re.compile(r"^[A-Z_][A-Z0-9_]*\(", re.IGNORECASE)
_NUMERIC_MEMBER_RE = re.compile(r"[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?")


def _is_sql_column_expression(column: str) -> bool:
    col = (column or "").strip()
    if not col:
        return False
    upper = col.upper()
    if upper.startswith("CASE ") and " END" in upper:
        return True
    if _SQL_FUNCTION_CALL_RE.search(col) and col.endswith(")"):
        return True
    if "::" in col:
        return True
    return False


@dataclass
class TranslatedQuery:
    sql: str
    columns: list[str]
    measures: list[str]
    dimensions: list[str]
    dimension_levels: list[tuple[str, str]]  # [(dim_name, level_name)]
    presence_mode: bool = False
    measure_definitions: dict[str, tuple[str, str]] = field(default_factory=dict)
    measure_display_names: dict[str, str] = field(default_factory=dict)
    measure_format_columns: dict[str, str] = field(default_factory=dict)


class MdxToSqlTranslator:
    def __init__(self, cube: CubeConfig, backend: str = "duckdb"):
        self.cube = cube
        self.backend = backend

    def translate(self, query: MdxQuery) -> TranslatedQuery:
        table = self.cube.get_table(self.backend)
        with_measures = query.with_measures or {}

        measures = self._extract_measures(query.columns, with_measures)
        if not measures and query.rows:
            measures = self._extract_measures(query.rows, with_measures)
        if not measures:
            measures = self._extract_slicer_measures(query.slicer, with_measures)
        presence_mode = False
        if not measures:
            # For dimension-only pivot requests (no explicit measure axis/slicer),
            # return tuple-presence markers instead of injecting a numeric measure.
            measures = [("__PivotExists", "literal", "1")]
            presence_mode = True

        dim_levels = []
        if query.rows:
            dim_levels.extend(self._extract_dimensions(query.rows))
        if query.columns:
            dim_levels.extend(self._extract_dimensions(query.columns))
        # Preserve order while removing duplicates
        deduped: list[tuple[str, str, str]] = []
        seen: set[tuple[str, str, str]] = set()
        for d in dim_levels:
            if d in seen:
                continue
            seen.add(d)
            deduped.append(d)
        dim_levels = deduped

        select_parts = []
        result_cols, result_measures, result_dims = [], [], []
        measure_definitions: dict[str, tuple[str, str]] = {}
        measure_display_names: dict[str, str] = {}
        measure_format_columns: dict[str, str] = {}
        emit_measure_fmt = os.getenv("PIV_SQL_FMTVALUE", "1").strip().lower() in {"1", "true", "yes", "on"}
        emit_count_fmt_in_sql = os.getenv("PIV_SQL_FMTVALUE_COUNT_IN_SQL", "0").strip().lower() in {
            "1",
            "true",
            "yes",
            "on",
        }

        for dim_name, level_name, column in dim_levels:
            alias = f"{dim_name}_{level_name}".replace(" ", "_")
            select_parts.append(f"{self._sql_column_expr(column)} AS {self._qi(alias)}")
            result_cols.append(alias)
            result_dims.append(alias)

        # Reuse identical measure projections (Excel can request the same measure
        # multiple times, e.g. "Row Count" + "% of Column Total").
        projected_measure_specs: dict[str, tuple[str, str]] = {}
        projected_measure_sql: dict[str, str] = {}
        measure_key_to_alias: dict[tuple[str, str, str], str] = {}
        for measure_name, agg_name, measure_col in measures:
            measure_key = (measure_name, agg_name, measure_col)
            alias = measure_key_to_alias.get(measure_key)
            if alias is None:
                base_alias = measure_name.replace(" ", "_")
                alias = base_alias
                if agg_name == "literal":
                    agg_sql = measure_col
                else:
                    agg_sql = self._agg_sql(agg_name, measure_col)
                if alias in projected_measure_specs:
                    existing_agg, existing_col = projected_measure_specs[alias]
                    existing_sql = projected_measure_sql[alias]
                    if existing_agg != agg_name or existing_col != measure_col or existing_sql != agg_sql:
                        suffix = 2
                        while f"{base_alias}{suffix}" in projected_measure_specs:
                            suffix += 1
                        alias = f"{base_alias}{suffix}"
                if alias not in projected_measure_specs:
                    select_parts.append(f"{agg_sql} AS {self._qi(alias)}")
                    result_cols.append(alias)
                    projected_measure_specs[alias] = (agg_name, measure_col)
                    projected_measure_sql[alias] = agg_sql
                    measure_display_names[alias] = measure_name
                    if agg_name != "literal":
                        measure_definitions[alias] = (agg_name, measure_col)
                    if emit_measure_fmt and agg_name != "literal":
                        if agg_name != "count" or emit_count_fmt_in_sql:
                            fmt_alias = f"__fmt_{alias}"
                            select_parts.append(f"FORMAT('{{}}', {agg_sql}) AS {self._qi(fmt_alias)}")
                            measure_format_columns[alias] = fmt_alias
                measure_key_to_alias[measure_key] = alias
            result_measures.append(alias)

        where_parts = self._build_where(query.slicer)
        group_by = list(result_dims)

        sql = f"SELECT {', '.join(select_parts)}\nFROM {table}"
        if where_parts:
            sql += f"\nWHERE {' AND '.join(where_parts)}"
        if group_by:
            sql += f"\nGROUP BY {', '.join(self._qi(g) for g in group_by)}"
        if query.rows and query.rows.non_empty and result_measures and not presence_mode:
            conditions: list[str] = []
            seen_conditions: set[str] = set()
            for measure_alias in dict.fromkeys(result_measures):
                spec = measure_definitions.get(measure_alias)
                if not spec:
                    continue
                agg_name, measure_col = spec
                cond = f"{self._agg_sql(agg_name, measure_col)} IS NOT NULL"
                if cond in seen_conditions:
                    continue
                seen_conditions.add(cond)
                conditions.append(cond)
            if conditions:
                sql += f"\nHAVING {' OR '.join(conditions)}"
        # Presence-mode queries are used to enumerate dimensional tuples.
        # Sorting very large high-cardinality groups can dominate response time,
        # and downstream tuple shaping does not require DB-side ordering.
        if group_by and not presence_mode:
            sql += f"\nORDER BY {', '.join(self._qi(g) for g in group_by)}"

        logger.info(f"Generated SQL:\n{sql}")
        return TranslatedQuery(
            sql=sql, columns=result_cols, measures=result_measures,
            dimensions=result_dims,
            dimension_levels=[(d, l) for d, l, _ in dim_levels],
            presence_mode=presence_mode,
            measure_definitions=measure_definitions,
            measure_display_names=measure_display_names,
            measure_format_columns=measure_format_columns,
        )

    def _extract_measures(
        self, axis: AxisExpression | None, with_measures: dict[str, tuple[str, str]]
    ) -> list[tuple[str, str, str]]:
        if axis is None:
            return []
        measures = []
        for item in self._flatten_set(axis.expression):
            if isinstance(item, MeasureRef):
                mc = self.cube.find_measure(item.name)
                if mc:
                    measures.append((mc.name, mc.aggregation, mc.column))
                    continue
                calc = self._resolve_with_measure(item.name, with_measures)
                if calc:
                    agg, column = calc
                    measures.append((item.name, agg, column))
        return measures

    def _extract_slicer_measures(
        self, slicer: list[MemberRef], with_measures: dict[str, tuple[str, str]]
    ) -> list[tuple[str, str, str]]:
        measures: list[tuple[str, str, str]] = []
        for ref in slicer:
            if ref.dimension != "Measures":
                continue
            measure_name = ref.member or ref.level or ref.hierarchy
            if not measure_name:
                continue
            # Excel/Power BI use __Default measure as an internal presence marker.
            # Treat it as "no explicit measure selected" for probe/parity behavior.
            if measure_name.strip().lower() == "__default measure":
                continue
            mc = self.cube.find_measure(measure_name)
            if mc:
                measures.append((mc.name, mc.aggregation, mc.column))
                continue
            calc = self._resolve_with_measure(measure_name, with_measures)
            if calc:
                agg, column = calc
                measures.append((measure_name, agg, column))
        return measures

    @staticmethod
    def _resolve_with_measure(
        name: str, with_measures: dict[str, tuple[str, str]]
    ) -> tuple[str, str] | None:
        if not with_measures:
            return None
        key = (name or "").strip()
        if not key:
            return None
        if key in with_measures:
            return with_measures[key]
        norm = key.casefold()
        alt = key.replace("_", " ").casefold()
        for k, v in with_measures.items():
            kn = str(k).casefold()
            if kn == norm or kn == alt:
                return v
        return None

    @staticmethod
    def _resolve_level_from_candidates(
        dim, level_candidates: list[str]
    ) -> tuple[str, str, str] | None:
        for candidate in level_candidates:
            if not candidate:
                continue
            for lev in dim.hierarchy:
                if lev.name == candidate:
                    return (dim.name, lev.name, lev.column)
        return None

    def _resolve_dimension_level(
        self, dimension_name: str, level_candidates: list[str]
    ) -> tuple[str, str, str] | None:
        for candidate in level_candidates:
            if not candidate:
                continue
            result = self.cube.find_level(dimension_name, candidate)
            if result:
                dim, level = result
                return (dim.name, level.name, level.column)
        dim = self.cube.find_dimension(dimension_name)
        if not dim:
            return None
        return self._resolve_level_from_candidates(dim, level_candidates)

    def _resolve_member_ref_dimension(self, item: MemberRef) -> tuple[str, str, str] | None:
        if item.dimension == "Measures":
            return None
        dim = self.cube.find_dimension(item.dimension)
        if not dim:
            return None
        candidates: list[str] = []
        if item.level and item.level not in {"All", "(All)"}:
            candidates.append(item.level)
        if item.hierarchy:
            candidates.append(item.hierarchy)
        if item.level and item.level in {"All", "(All)"}:
            candidates.append(item.level)
        return self._resolve_level_from_candidates(dim, candidates)

    def _resolve_string_dimension(self, item: str) -> tuple[str, str, str] | None:
        parts = _BRACKET_PARTS_RE.findall(item)
        if not parts:
            return None
        dim_name = parts[0]
        if dim_name == "Measures":
            return None
        dim = self.cube.find_dimension(dim_name)
        if not dim:
            return None
        hierarchy = parts[1] if len(parts) > 1 else ""
        level = parts[2] if len(parts) > 2 else ""
        candidates: list[str] = []
        if level and level not in {"All", "(All)"}:
            candidates.append(level)
        if hierarchy:
            candidates.append(hierarchy)
        if level and level in {"All", "(All)"}:
            candidates.append(level)
        return self._resolve_level_from_candidates(dim, candidates)

    def _extract_dimensions(self, axis: AxisExpression | None) -> list[tuple[str, str, str]]:
        if axis is None:
            return []
        dims: list[tuple[str, str, str]] = []
        for item in self._flatten_set(axis.expression):
            resolved = None
            if isinstance(item, (MembersFunction, ChildrenFunction)):
                ref = item.member_ref
                resolved = self._resolve_dimension_level(ref.dimension, [ref.level, ref.hierarchy])
            elif isinstance(item, MemberRef):
                resolved = self._resolve_member_ref_dimension(item)
            elif isinstance(item, str):
                resolved = self._resolve_string_dimension(item)
            if resolved:
                dims.append(resolved)
        return dims

    def _build_where(self, slicer: list[MemberRef]) -> list[str]:
        grouped: dict[str, list[str]] = {}
        for ref in slicer:
            if ref.member and ref.dimension != "Measures":
                dim = self.cube.find_dimension(ref.dimension)
                if dim:
                    level_name = ref.level or ref.hierarchy
                    for level in dim.hierarchy:
                        if level.name == level_name:
                            col_expr = self._sql_column_expr(level.column)
                            grouped.setdefault(col_expr, [])
                            if ref.member not in grouped[col_expr]:
                                grouped[col_expr].append(ref.member)
                            break
        conditions: list[str] = []
        for col_expr, members in grouped.items():
            conditions.append(self._build_member_filter_condition(col_expr, members))
        return conditions

    @staticmethod
    def _is_numeric_member_token(value: str) -> bool:
        text = (value or "").strip()
        if not text:
            return False
        return _NUMERIC_MEMBER_RE.fullmatch(text) is not None

    @staticmethod
    def _is_null_member_token(value: str) -> bool:
        return (value or "").strip() == "None"

    def _build_member_filter_condition(self, col_expr: str, members: list[str]) -> str:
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
                predicates.append(f"{col_expr} = {self._qv(numeric_tokens[0])}")
            else:
                quoted = ", ".join(self._qv(token) for token in numeric_tokens)
                predicates.append(f"{col_expr} IN ({quoted})")

        if text_tokens:
            text_expr = f"CAST({col_expr} AS VARCHAR)" if (numeric_tokens or include_null) else col_expr
            if len(text_tokens) == 1:
                predicates.append(f"{text_expr} = {self._qv(text_tokens[0])}")
            else:
                quoted = ", ".join(self._qv(token) for token in text_tokens)
                predicates.append(f"{text_expr} IN ({quoted})")

        if include_null:
            predicates.append(f"{col_expr} IS NULL")

        if not predicates:
            return "1=1"
        if len(predicates) == 1:
            return predicates[0]
        return f"({' OR '.join(predicates)})"

    def _flatten_set(self, expr) -> list:
        if isinstance(expr, SetExpression):
            out = []
            for i in expr.items: out.extend(self._flatten_set(i))
            return out
        elif isinstance(expr, CrossJoin):
            out = []
            for s in expr.sets: out.extend(self._flatten_set(s))
            return out
        elif isinstance(expr, Hierarchize):
            return self._flatten_set(expr.inner_set)
        elif isinstance(expr, DrillDownLevel):
            return self._flatten_set(expr.base_set)
        elif isinstance(expr, DrillDownMember):
            return self._flatten_set(expr.base_set)
        return [expr]

    def _agg_sql(self, agg: str, col: str) -> str:
        c = self._sql_column_expr(col) if col != "*" else col
        ops = {"sum": "SUM", "count": "COUNT", "distinctcount": "COUNT(DISTINCT",
               "min": "MIN", "max": "MAX", "avg": "AVG", "average": "AVG",
               "product": "PRODUCT"}
        fn = ops.get(agg.lower(), "SUM")
        if "DISTINCT" in fn:
            return f"{fn} {c})"
        return f"{fn}({c})"

    def _sql_column_expr(self, column: str) -> str:
        col = (column or "").strip()
        if not col:
            return col
        # Keep SQL expressions untouched, but do not mistake regular column
        # names like "Case Number" for CASE expressions.
        if _is_sql_column_expression(col):
            return col
        # Quote dotted identifiers part-by-part.
        if "." in col and not col.startswith('"'):
            parts = [p.strip() for p in col.split(".")]
            return ".".join(self._qi(p.strip('"')) for p in parts if p)
        return self._qi(col.strip('"'))

    def _qi(self, name: str) -> str:
        return f'"{name.replace(chr(34), chr(34) + chr(34))}"'

    def _qv(self, value: str) -> str:
        return f"'{value.replace(chr(39), chr(39)+chr(39))}'"
