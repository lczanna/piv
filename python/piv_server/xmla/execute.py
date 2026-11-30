"""
XMLA Execute Handler - processes MDX queries from Excel.

Flow: MDX string -> parse -> translate to SQL -> execute -> XMLA response.
"""
import logging
import os
import re
import time
from collections import OrderedDict
from dataclasses import dataclass, field
from lxml import etree

from piv_server.models.cube_config import CatalogConfig, CubeConfig
from piv_server.mdx.parser import (
    MdxParser,
    collapse_mdx_whitespace,
    AxisExpression,
    SetExpression,
    ChildrenFunction,
    MembersFunction,
    CrossJoin,
    DrillDownMember,
    DrillDownLevel,
    Hierarchize,
    MemberRef,
    MeasureRef,
)
from piv_server.sql.translator import MdxToSqlTranslator
from piv_server.sql.backend import create_backend, SqlBackend
from piv_server.xmla.execute_probes import CChildrenProbeMixin
from piv_server.xmla.execute_tabular import TabularExecuteMixin
from piv_server.xmla.execute_mddataset import MdDatasetExecuteMixin
from piv_server.xmla.execute_helpers import (
    member_literal,
    member_literal_from_text,
)

logger = logging.getLogger(__name__)
_XML_ROW_FIELD_SANITIZE_RE = re.compile(r"[^A-Za-z0-9_]")
_DIMENSION_PROPERTIES_RE = re.compile(
    r"DIMENSION\s+PROPERTIES\s+(.+?)\s+ON\s+(COLUMNS|ROWS)",
    re.IGNORECASE | re.DOTALL,
)
_CELL_PROPERTIES_RE = re.compile(r"CELL\s+PROPERTIES\s+(.+?)$", re.IGNORECASE)
_DIMENSION_PROPERTIES_SUFFIX_RE = re.compile(r"\s+DIMENSION\s+PROPERTIES\s+[\w\s,]+$", re.IGNORECASE)


@dataclass
class AxisAnalysis:
    dims: list[tuple[str, str, str]] = field(default_factory=list)
    has_measures: bool = False
    drilldowns: list = field(default_factory=list)
    drilldownlevels: list = field(default_factory=list)
    has_all_member: bool = False
    has_non_all_dim_member: bool = False

    @property
    def has_all_only(self) -> bool:
        return (
            self.has_all_member
            and not self.has_non_all_dim_member
            and not self.drilldowns
            and not self.drilldownlevels
        )


class ExecuteHandler(CChildrenProbeMixin, TabularExecuteMixin, MdDatasetExecuteMixin):
    def __init__(
        self,
        config: CatalogConfig,
        backend_type: str = "duckdb",
        conn=None,
        distinct_values_cache: dict[tuple[str, str, str, str, int], list[str]] | None = None,
        cardinality_cache: dict[tuple[str, str, str], int] | None = None,
    ):
        self.config = config
        self.backend_type = backend_type
        self.parser = MdxParser()
        self._slicer_hierarchy_cache: dict[int, list[tuple[str, str, str]]] = {}
        self._distinct_values_cache: dict[tuple[str, str, str, str, int], list[str]] = (
            distinct_values_cache if distinct_values_cache is not None else {}
        )
        self._cardinality_cache: dict[tuple[str, str, str], int] = (
            cardinality_cache if cardinality_cache is not None else {}
        )
        self._member_low_cardinality_max = self._env_int(
            "PIV_MEMBER_LOW_CARDINALITY_MAX",
            default=1000,
            min_value=1,
        )
        self._member_high_cardinality_max = self._env_int(
            "PIV_MEMBER_HIGH_CARDINALITY_MAX",
            default=max(5000, self._member_low_cardinality_max),
            min_value=self._member_low_cardinality_max,
        )
        self._member_mid_top_limit = self._env_int(
            "PIV_MEMBER_MID_CARDINALITY_TOP_LIMIT",
            default=200,
            min_value=1,
        )
        self._axis1_fragment_cache_size = self._env_int(
            "PIV_AXIS1_FRAGMENT_CACHE_SIZE",
            default=2,
            min_value=0,
        )
        self._axis1_fragment_cache_max_bytes = self._env_int(
            "PIV_AXIS1_FRAGMENT_CACHE_MAX_BYTES",
            default=128 * 1024 * 1024,
            min_value=0,
        )
        self._axis1_fragment_cache: OrderedDict[tuple, bytes] = OrderedDict()
        if conn is not None:
            from piv_server.sql.backend import DuckDbBackend
            self.backend = DuckDbBackend(conn=conn)
        else:
            self.backend = None

    def _get_backend(self) -> SqlBackend:
        if self.backend is None:
            self.backend = create_backend(self.backend_type)
        return self.backend

    @staticmethod
    def _env_int(name: str, *, default: int, min_value: int = 0) -> int:
        raw = os.getenv(name, str(default)).strip()
        try:
            parsed = int(raw)
        except ValueError:
            parsed = default
        return max(min_value, parsed)

    @staticmethod
    def _quote_identifier(name: str) -> str:
        escaped = str(name).replace('"', '""')
        return f'"{escaped}"'

    def _get_level_cardinality(self, cube_name: str, table: str, level_column: str) -> int:
        cache_key = (cube_name, table, level_column)
        cached = self._cardinality_cache.get(cache_key)
        if cached is not None:
            return cached

        backend = self._get_backend()
        cardinality = 0
        try:
            cardinality = backend.get_approx_count_distinct(table, level_column)
        except Exception:
            logger.debug("Approx cardinality failed for %s.%s", table, level_column, exc_info=True)
            try:
                column_q = self._quote_identifier(level_column)
                sql = f"SELECT COUNT(DISTINCT {column_q}) AS c FROM {table}"
                rows = backend.execute(sql)
                if rows:
                    cardinality = max(0, int(rows[0].get("c") or 0))
            except Exception:
                cardinality = 0

        self._cardinality_cache[cache_key] = cardinality
        return cardinality

    def _classify_level_cardinality(self, cardinality: int) -> str:
        if cardinality <= self._member_low_cardinality_max:
            return "low"
        if cardinality <= self._member_high_cardinality_max:
            return "mid"
        return "high"

    def handle(self, execute_element: etree._Element, mdx_statement: str) -> etree._Element | bytes:
        total_started = time.perf_counter()
        if not mdx_statement.strip():
            return self._build_empty_response()

        exec_format = self._get_execute_property(execute_element, "Format").lower()
        logger.debug("XMLA Execute format=%s", exec_format or "native-default")
        logger.debug("XMLA MDX:\n%s", mdx_statement)

        # 1. Parse MDX
        parse_started = time.perf_counter()
        mdx_ast = self.parser.parse(mdx_statement)
        parse_ms = (time.perf_counter() - parse_started) * 1000.0

        # 2. Find cube
        cube = self.config.find_cube(mdx_ast.cube)
        if not cube:
            raise ValueError(f"Unknown cube: {mdx_ast.cube}")

        # Excel filter expansion probe:
        # WITH MEMBER [Measures].cChildren AS '...currentmember.children).count'
        # Handle this explicitly for both Tabular and Native formats.
        if exec_format == "tabular":
            cchildren = self._try_build_cchildren_tabular_response(mdx_statement, cube)
        else:
            cchildren = self._try_build_cchildren_mddataset_response(mdx_statement, cube)
        if cchildren is not None:
            return cchildren

        # 3. Translate to SQL
        translate_started = time.perf_counter()
        translator = MdxToSqlTranslator(cube, self.backend_type)
        translated = translator.translate(mdx_ast)
        translate_ms = (time.perf_counter() - translate_started) * 1000.0
        logger.debug("Translated SQL:\n%s", translated.sql)

        # 4. Execute
        execute_started = time.perf_counter()
        backend = self._get_backend()
        arrow_table = None
        execute_arrow = getattr(backend, "execute_arrow", None)
        if callable(execute_arrow):
            try:
                arrow_table = execute_arrow(translated.sql)
            except Exception:
                logger.debug("Arrow execution failed", exc_info=True)
        if arrow_table is None:
            raise RuntimeError("Arrow execution is required for Execute responses")
        execute_ms = (time.perf_counter() - execute_started) * 1000.0

        # 5. Format response
        format_started = time.perf_counter()
        if exec_format == "tabular":
            out = self._build_tabular_rowset_response(
                translated,
                cube,
                mdx_ast,
                arrow_table=arrow_table,
            )
            logger.info(
                "EXECUTE perf format=tabular rows=%d parse_ms=%.2f translate_ms=%.2f sql_ms=%.2f format_ms=%.2f total_ms=%.2f",
                int(getattr(arrow_table, "num_rows", 0)),
                parse_ms,
                translate_ms,
                execute_ms,
                (time.perf_counter() - format_started) * 1000.0,
                (time.perf_counter() - total_started) * 1000.0,
            )
            return out

        dim_props = list(getattr(mdx_ast, "dimension_properties", []) or [])
        dim_prop_axes = set(getattr(mdx_ast, "dimension_property_axes", set()) or set())
        if not dim_props and not dim_prop_axes:
            dim_props, dim_prop_axes = self._extract_dimension_properties(mdx_statement)
        cell_props = list(getattr(mdx_ast, "cell_properties", []) or [])
        if not cell_props:
            cell_props = self._extract_cell_properties(mdx_statement)
        out = self._build_mddataset_response(
            translated, cube, arrow_table, mdx_ast, dim_props,
            dim_prop_axes=dim_prop_axes, cell_props=cell_props,
        )
        logger.info(
            "EXECUTE perf format=native rows=%d parse_ms=%.2f translate_ms=%.2f sql_ms=%.2f format_ms=%.2f total_ms=%.2f",
            int(getattr(arrow_table, "num_rows", 0)),
            parse_ms,
            translate_ms,
            execute_ms,
            (time.perf_counter() - format_started) * 1000.0,
            (time.perf_counter() - total_started) * 1000.0,
        )
        return out

    def _get_cached_level_domain_values(
        self,
        cube: CubeConfig,
        dim_name: str,
        level_name: str,
        *,
        limit: int | None = None,
    ) -> list[str]:
        found = cube.find_level(dim_name, level_name)
        if not found:
            return []
        _dim, level = found
        table = cube.get_table(self.backend_type)
        backend = self._get_backend()
        cardinality = self._get_level_cardinality(cube.name, table, level.column)
        tier = self._classify_level_cardinality(cardinality)
        row_limit = int(limit) if limit is not None and int(limit) > 0 else None

        if tier == "low":
            cache_key = (cube.name, table, level.column, "full", -1)
            cached = self._distinct_values_cache.get(cache_key)
            if cached is None:
                try:
                    cached = backend.get_distinct_values(table, level.column, limit=None)
                except Exception:
                    cached = []
                self._distinct_values_cache[cache_key] = cached
            return cached if row_limit is None else cached[:row_limit]

        if tier == "mid":
            top_limit = self._member_mid_top_limit if row_limit is None else max(1, row_limit)
            cache_key = (cube.name, table, level.column, "top", int(top_limit))
            cached = self._distinct_values_cache.get(cache_key)
            if cached is None:
                try:
                    cached = backend.get_top_distinct_values(table, level.column, limit=top_limit)
                except Exception:
                    cached = []
                self._distinct_values_cache[cache_key] = cached
            return cached if row_limit is None else cached[:row_limit]

        return []

    @staticmethod
    def _split_axis_expression_modifiers(raw_expr: str) -> tuple[str, str, str]:
        expr = (raw_expr or "").strip()
        prefix = ""
        if expr.upper().startswith("NON EMPTY "):
            prefix = "NON EMPTY "
            expr = expr[10:].lstrip()
        suffix = ""
        m = _DIMENSION_PROPERTIES_SUFFIX_RE.search(expr)
        if m:
            suffix = expr[m.start():]
            expr = expr[:m.start()].rstrip()
        return prefix, expr, suffix

    @staticmethod
    def _replace_axis_expression(
        normalized_statement: str,
        *,
        old_expr: str,
        axis_keyword: str,
        new_expr: str,
    ) -> str:
        token = f"{old_expr} ON {axis_keyword}"
        replacement = f"{new_expr} ON {axis_keyword}"
        if token in normalized_statement:
            return normalized_statement.replace(token, replacement, 1)
        pattern = re.compile(
            re.escape(old_expr) + r"\s+ON\s+" + re.escape(axis_keyword),
            re.IGNORECASE,
        )
        return pattern.sub(replacement, normalized_statement, count=1)

    def predictive_prewarm_statements(self, mdx_statement: str, *, max_members: int = 3) -> list[str]:
        """Predict likely next drill interactions and return candidate MDX strings."""
        normalized = collapse_mdx_whitespace((mdx_statement or "").strip())
        if not normalized:
            return []
        try:
            mdx_ast = self.parser.parse(normalized)
        except Exception:
            return []
        cube = self.config.find_cube(mdx_ast.cube)
        if cube is None:
            return []

        out: list[str] = []
        seen: set[str] = {normalized}

        def add_candidate(candidate: str) -> None:
            candidate_norm = collapse_mdx_whitespace((candidate or "").strip())
            if not candidate_norm or candidate_norm in seen:
                return
            seen.add(candidate_norm)
            out.append(candidate_norm)

        def expand_axis(
            *,
            axis_keyword: str,
            raw_expr: str,
            axis_expr_obj,
            level_dims: list[tuple[str, str, str]],
        ) -> None:
            if not raw_expr or axis_expr_obj is None:
                return
            if self._find_drilldown(axis_expr_obj.expression) or self._find_drilldownlevel(axis_expr_obj.expression):
                return
            prefix, core_expr, suffix = self._split_axis_expression_modifiers(raw_expr)
            if not core_expr:
                return

            ddlevel_expr = f"{prefix}Hierarchize(DrilldownLevel({core_expr})){suffix}"
            add_candidate(
                self._replace_axis_expression(
                    normalized,
                    old_expr=raw_expr,
                    axis_keyword=axis_keyword,
                    new_expr=ddlevel_expr,
                )
            )

            if not level_dims:
                return
            dim_name, level_name, _alias = level_dims[0]
            values = self._get_cached_level_domain_values(cube, dim_name, level_name, limit=max_members)
            for value in values[:max_members]:
                member_uname = f"[{dim_name}].[{level_name}].&[{self._member_literal(value)}]"
                ddmember_expr = (
                    f"{prefix}Hierarchize(DrilldownMember({core_expr}, {{{member_uname}}})){suffix}"
                )
                add_candidate(
                    self._replace_axis_expression(
                        normalized,
                        old_expr=raw_expr,
                        axis_keyword=axis_keyword,
                        new_expr=ddmember_expr,
                    )
                )

        expand_axis(
            axis_keyword="ROWS",
            raw_expr=getattr(mdx_ast, "raw_rows_expr", ""),
            axis_expr_obj=getattr(mdx_ast, "rows", None),
            level_dims=self._resolve_axis_dimensions(getattr(mdx_ast, "rows", None), cube),
        )
        expand_axis(
            axis_keyword="COLUMNS",
            raw_expr=getattr(mdx_ast, "raw_columns_expr", ""),
            axis_expr_obj=getattr(mdx_ast, "columns", None),
            level_dims=self._resolve_axis_dimensions(getattr(mdx_ast, "columns", None), cube),
        )
        return out

    def _get_execute_property(self, execute_element: etree._Element, name: str) -> str:
        """Read XMLA Execute PropertyList values by local-name (namespace-tolerant)."""
        if execute_element is None:
            return ""
        target = name.lower()
        for el in execute_element.xpath(".//*[local-name()='PropertyList']/*"):
            if etree.QName(el).localname.lower() == target:
                return (el.text or "").strip()
        return ""

    def _xml_row_field_name(self, name: str, idx: int) -> str:
        """
        Build a valid XML element name for rowset field elements.
        Keep names stable and readable while avoiding QName-invalid chars.
        """
        safe = _XML_ROW_FIELD_SANITIZE_RE.sub("_", name or "")
        if not safe:
            safe = f"F{idx}"
        if safe[0].isdigit():
            safe = f"F_{safe}"
        return safe

    @staticmethod
    def _member_literal_from_text(text: str) -> str:
        return member_literal_from_text(text)

    @staticmethod
    def _member_literal(value: str | int | float | None) -> str:
        return member_literal(value)

    def _extract_dimension_properties(self, mdx_statement: str) -> tuple[list[str], set[str]]:
        """Extract requested DIMENSION PROPERTIES and ALL target axes from Excel MDX.

        Returns (property_list, axis_names_set) where axis_names_set contains
        all axes that requested DIMENSION PROPERTIES (e.g. {"Axis0", "Axis1"}).
        """
        if not mdx_statement:
            return [], set()
        axes = set()
        seen = set()
        out = []
        for m in _DIMENSION_PROPERTIES_RE.finditer(mdx_statement):
            raw = m.group(1)
            axis_keyword = m.group(2).upper()
            axis_name = "Axis0" if axis_keyword == "COLUMNS" else "Axis1"
            axes.add(axis_name)
            for p in raw.split(','):
                name = p.strip().upper()
                if name and name not in seen:
                    seen.add(name)
                    out.append(name)
        return out, axes

    def _extract_cell_properties(self, mdx_statement: str) -> list[str]:
        """Extract requested CELL PROPERTIES from Excel MDX.

        Returns list like ["VALUE"] or ["VALUE", "FORMATTED_VALUE"].
        If no CELL PROPERTIES clause, returns default set.
        """
        if not mdx_statement:
            return ["VALUE", "FORMATTED_VALUE", "FORMAT_STRING"]
        m = _CELL_PROPERTIES_RE.search(mdx_statement)
        if not m:
            return ["VALUE", "FORMATTED_VALUE", "FORMAT_STRING"]
        raw = m.group(1)
        props = []
        for p in raw.split(','):
            name = p.strip().upper()
            if name:
                props.append(name)
        return props if props else ["VALUE", "FORMATTED_VALUE", "FORMAT_STRING"]

    def _all_slicer_hierarchy_candidates(self, cube: CubeConfig) -> list[tuple[str, str, str]]:
        """Return cached [(dim_name, level_name, hierarchy_uname)] for slicer fallback axis."""
        cache_key = id(cube)
        cached = self._slicer_hierarchy_cache.get(cache_key)
        if cached is not None:
            return cached
        entries: list[tuple[str, str, str]] = []
        for dim in cube.dimensions:
            for level in dim.hierarchy:
                entries.append((dim.name, level.name, f"[{dim.name}].[{level.name}]"))
        self._slicer_hierarchy_cache[cache_key] = entries
        return entries

    def _resolve_ref_level(
        self,
        cube: CubeConfig,
        dimension: str,
        hierarchy: str,
        level: str,
    ) -> tuple[str, str] | None:
        result = cube.find_level(dimension, level)
        if not result and hierarchy:
            result = cube.find_level(dimension, hierarchy)
        if result:
            dim, lvl = result
            return dim.name, lvl.name

        dim = cube.find_dimension(dimension)
        if not dim:
            return None
        for candidate in (level, hierarchy):
            if not candidate:
                continue
            for lev in dim.hierarchy:
                if lev.name == candidate:
                    return dim.name, lev.name
        return None

    def _analyze_axis(self, axis: AxisExpression | None, cube: CubeConfig) -> AxisAnalysis:
        if axis is None:
            return AxisAnalysis()

        analysis = AxisAnalysis()
        seen_dims: set[tuple[str, str]] = set()

        def _append_dim(dim_name: str, level_name: str) -> None:
            key = (dim_name, level_name)
            if key in seen_dims:
                return
            seen_dims.add(key)
            alias = f"{dim_name}_{level_name}".replace(" ", "_")
            analysis.dims.append((dim_name, level_name, alias))

        def _visit(expr) -> None:
            if isinstance(expr, DrillDownMember):
                analysis.drilldowns.append(expr)
                _visit(expr.base_set)
                expand_set = getattr(expr, "expand_set", None)
                if expand_set is not None:
                    _visit(expand_set)
                return
            if isinstance(expr, DrillDownLevel):
                analysis.drilldownlevels.append(expr)
                _visit(expr.base_set)
                return
            if isinstance(expr, Hierarchize):
                _visit(expr.inner_set)
                return
            if isinstance(expr, SetExpression):
                for item in expr.items:
                    _visit(item)
                return
            if isinstance(expr, CrossJoin):
                for sub in expr.sets:
                    _visit(sub)
                return

            if isinstance(expr, MeasureRef):
                analysis.has_measures = True
                return

            if isinstance(expr, MembersFunction):
                ref = expr.member_ref
                if ref.dimension == "Measures":
                    analysis.has_measures = True
                    return
                lvl = (ref.level or "").strip()
                if lvl in {"All", "(All)"}:
                    analysis.has_all_member = True
                else:
                    analysis.has_non_all_dim_member = True
                resolved = self._resolve_ref_level(cube, ref.dimension, ref.hierarchy, ref.level)
                if resolved:
                    _append_dim(*resolved)
                return

            if isinstance(expr, ChildrenFunction):
                ref = expr.member_ref
                if ref.dimension == "Measures":
                    analysis.has_measures = True
                    return
                analysis.has_non_all_dim_member = True
                resolved = self._resolve_ref_level(cube, ref.dimension, ref.hierarchy, ref.level)
                if resolved:
                    _append_dim(*resolved)
                return

            if isinstance(expr, MemberRef):
                if expr.dimension == "Measures":
                    analysis.has_measures = True
                    return
                lvl = (expr.level or "").strip()
                if lvl in {"All", "(All)"}:
                    analysis.has_all_member = True
                else:
                    analysis.has_non_all_dim_member = True
                resolved = self._resolve_ref_level(cube, expr.dimension, expr.hierarchy, expr.level)
                if resolved:
                    _append_dim(*resolved)
                return

        _visit(axis.expression)
        return analysis

    def _flatten_set(self, expr) -> list:
        if isinstance(expr, SetExpression):
            out = []
            for i in expr.items:
                out.extend(self._flatten_set(i))
            return out
        if isinstance(expr, CrossJoin):
            out = []
            for s in expr.sets:
                out.extend(self._flatten_set(s))
            return out
        if isinstance(expr, Hierarchize):
            return self._flatten_set(expr.inner_set)
        if isinstance(expr, DrillDownLevel):
            return self._flatten_set(expr.base_set)
        if isinstance(expr, DrillDownMember):
            return self._flatten_set(expr.base_set)
        return [expr]

    def _axis_has_all_only(self, axis) -> bool:
        """Return True when axis contains only [dim].[hier].[All] MemberRefs.

        This is the "collapsed / initial state" Excel sends after it learns
        about ALL_MEMBER: the axis holds just the [All] placeholder and we
        should return a single aggregate row, not individual members.
        Returns False for data-member sets, but treats `[(All)].Members`
        probes as all-only.
        """
        if axis is None:
            return False
        if self._find_drilldown(axis.expression):
            return False
        if self._find_drilldownlevel(axis.expression):
            return False
        has_all = False
        for item in self._flatten_set(axis.expression):
            if isinstance(item, MembersFunction):
                lvl = (item.member_ref.level or "").strip()
                if lvl in {"All", "(All)"}:
                    has_all = True
                    continue
                return False
            if isinstance(item, MeasureRef):
                continue
            if isinstance(item, MemberRef):
                if item.dimension == "Measures":
                    continue
                if item.level in {"All", "(All)"}:
                    has_all = True
                else:
                    return False  # specific data member â€” not all-only
        return has_all

    def _find_drilldown(self, expr) -> list:
        """Recursively collect all DrillDownMember nodes in an expression."""
        if isinstance(expr, DrillDownMember):
            result = [expr]
            result.extend(self._find_drilldown(expr.base_set))
            expand_set = getattr(expr, "expand_set", None)
            if expand_set is not None:
                result.extend(self._find_drilldown(expand_set))
            return result
        result = []
        if isinstance(expr, Hierarchize):
            result.extend(self._find_drilldown(expr.inner_set))
        elif isinstance(expr, DrillDownLevel):
            result.extend(self._find_drilldown(expr.base_set))
        elif isinstance(expr, SetExpression):
            for item in expr.items:
                result.extend(self._find_drilldown(item))
        elif isinstance(expr, CrossJoin):
            for s in expr.sets:
                result.extend(self._find_drilldown(s))
        return result

    def _find_drilldownlevel(self, expr) -> list:
        """Recursively collect all DrillDownLevel nodes in an expression."""
        if isinstance(expr, DrillDownLevel):
            return [expr]
        result = []
        if isinstance(expr, Hierarchize):
            result.extend(self._find_drilldownlevel(expr.inner_set))
        elif isinstance(expr, DrillDownMember):
            result.extend(self._find_drilldownlevel(expr.base_set))
        elif isinstance(expr, SetExpression):
            for item in expr.items:
                result.extend(self._find_drilldownlevel(item))
        elif isinstance(expr, CrossJoin):
            for s in expr.sets:
                result.extend(self._find_drilldownlevel(s))
        return result

    def _axis_has_measures(self, axis: AxisExpression | None) -> bool:
        if axis is None:
            return False
        for item in self._flatten_set(axis.expression):
            if isinstance(item, MeasureRef):
                return True
            if isinstance(item, MemberRef) and item.dimension == "Measures":
                return True
            if isinstance(item, MembersFunction) and item.member_ref.dimension == "Measures":
                return True
        return False

    def _linearize_crossjoin_sets(self, expr):
        """Flatten nested CrossJoin(CrossJoin(A, B), C) into [A, B, C].

        Unwraps Hierarchize wrappers and recursively flattens CrossJoin nodes.
        Returns the leaf sets in left-to-right order (outer-to-inner loop).
        """
        while isinstance(expr, Hierarchize):
            expr = expr.inner_set
        if isinstance(expr, CrossJoin):
            result = []
            for s in expr.sets:
                result.extend(self._linearize_crossjoin_sets(s))
            return result
        return [expr]

    def _is_measures_set(self, s) -> bool:
        """Check if a set expression represents measures."""
        for item in self._flatten_set(s):
            if isinstance(item, MeasureRef):
                return True
            if isinstance(item, MemberRef) and item.dimension == "Measures":
                return True
            if isinstance(item, MembersFunction) and item.member_ref.dimension == "Measures":
                return True
        return False

    def _get_crossjoin_components(self, axis, cube):
        """Determine the order of dim/measures components in a CrossJoin axis.

        Returns list of components in crossjoin order. Each component is either:
        - ("measures",) for the measures position
        - ("dim", display_dim_name, level_name, sql_alias) for a dimension
        """
        if axis is None:
            return []
        expr = axis.expression
        linear_sets = self._linearize_crossjoin_sets(expr)
        all_dims = self._resolve_axis_dimensions(axis, cube)

        components = []
        dim_idx = 0
        for s in linear_sets:
            if self._is_measures_set(s):
                components.append(("measures",))
            else:
                # A single non-measure set can encode multiple dimensions
                # (e.g. Hierarchize(DrilldownMember(CrossJoin(...)))).
                set_axis = AxisExpression(axis="COLUMNS", expression=s, non_empty=False)
                set_dims = self._resolve_axis_dimensions(set_axis, cube)
                if set_dims:
                    for dn, ln, alias in set_dims:
                        components.append(("dim", dn, ln, alias))
                    dim_idx += len(set_dims)
                elif dim_idx < len(all_dims):
                    dn, ln, alias = all_dims[dim_idx]
                    components.append(("dim", dn, ln, alias))
                    dim_idx += 1
        return components

    def _resolve_axis_dimensions(
        self, axis: AxisExpression | None, cube: CubeConfig
    ) -> list[tuple[str, str, str]]:
        """Return [(dim_name, level_name, sql_alias)] for one axis.

        dim_name is the config dimension name (e.g. "Geography"),
        level_name is the hierarchy/level name (e.g. "City"),
        sql_alias is used for SQL column matching (e.g. "Geography_City").
        """
        if axis is None:
            return []

        out: list[tuple[str, str, str]] = []
        seen: set[tuple[str, str]] = set()

        def _append(orig_dim_name: str, level_name: str) -> None:
            key = (orig_dim_name, level_name)
            if key in seen:
                return
            seen.add(key)
            alias = f"{orig_dim_name}_{level_name}".replace(" ", "_")
            out.append((orig_dim_name, level_name, alias))

        for item in self._flatten_set(axis.expression):
            if isinstance(item, MembersFunction):
                ref = item.member_ref
                result = cube.find_level(ref.dimension, ref.level)
                if not result and ref.hierarchy:
                    result = cube.find_level(ref.dimension, ref.hierarchy)
                if result:
                    dim, level = result
                    _append(dim.name, level.name)
                    continue
                dim = cube.find_dimension(ref.dimension)
                if not dim:
                    continue
                for candidate in (ref.level, ref.hierarchy):
                    if not candidate:
                        continue
                    for lev in dim.hierarchy:
                        if lev.name == candidate:
                            _append(dim.name, lev.name)
                            break
                    else:
                        continue
                    break
            elif isinstance(item, ChildrenFunction):
                ref = item.member_ref
                result = cube.find_level(ref.dimension, ref.level)
                if not result and ref.hierarchy:
                    result = cube.find_level(ref.dimension, ref.hierarchy)
                if result:
                    dim, level = result
                    _append(dim.name, level.name)
                    continue
                dim = cube.find_dimension(ref.dimension)
                if not dim:
                    continue
                for candidate in (ref.level, ref.hierarchy):
                    if not candidate:
                        continue
                    for lev in dim.hierarchy:
                        if lev.name == candidate:
                            _append(dim.name, lev.name)
                            break
                    else:
                        continue
                    break
            elif isinstance(item, MemberRef):
                if item.dimension == "Measures":
                    continue
                dim = cube.find_dimension(item.dimension)
                if not dim:
                    continue
                candidates = []
                if item.level and item.level not in {"All", "(All)"}:
                    candidates.append(item.level)
                if item.hierarchy:
                    candidates.append(item.hierarchy)
                for candidate in candidates:
                    for lev in dim.hierarchy:
                        if lev.name == candidate:
                            _append(dim.name, lev.name)
                            break
                    else:
                        continue
                    break
        return out

    # â”€â”€ MDDataSet XSD schema â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

