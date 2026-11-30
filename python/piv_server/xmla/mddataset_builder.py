"""MDDataSet response builder split into small, agent-friendly helpers."""
from __future__ import annotations
import copy
import itertools
import logging
import numbers
import os
import time
from collections import defaultdict
from dataclasses import dataclass
from typing import Iterable
from xml.sax.saxutils import escape as xml_escape
from lxml import etree
from piv_server.xmla.execute_aggregation import (
    MeasureContextEvaluator,
    measure_agg_by_col,
)
from piv_server.xmla.execute_helpers import (
    build_column_drill_tuples,
    build_drilldown_row_tuples,
    member_literal,
    sort_dim_tuples,
)
from piv_server.xmla.execute_schema import add_mddataset_xsd, add_olap_info
from piv_server.xmla.namespaces import (
    MDDATASET_NSMAP,
    MDDATASET_NS,
    NSMAP,
    SOAP_NS,
    XMLA_NS,
    XSD_NS,
    XSI_NS,
)
# Exception namespace (MSOLAP checks for it)
_EX_NS = "urn:schemas-microsoft-com:xml-analysis:exception"
_MISSING = object()
_AXES_BYTES_PLACEHOLDER = b"<!--AXES_BYTES_PLACEHOLDER-->"
_CELLDATA_BYTES_PLACEHOLDER = b"<!--CELLDATA_BYTES_PLACEHOLDER-->"
_CELL_XML_VALUE_CACHE_MAX = 4096
logger = logging.getLogger(__name__)


def _build_envelope_template() -> etree._Element:
    envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
    body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
    exec_resp = etree.SubElement(body, f"{{{XMLA_NS}}}ExecuteResponse")
    etree.SubElement(exec_resp, f"{{{XMLA_NS}}}return")
    return envelope


_EXECUTE_ENVELOPE_TEMPLATE = _build_envelope_template()


@dataclass
class BuilderDeps:
    """Explicit dependencies for MdDatasetResponseBuilder."""

    backend_type: str
    get_backend: object
    axis1_cache: object | None = None
    axis1_cache_size: int = 0
    axis1_cache_max_bytes: int = 0


@dataclass
class _MeasureLookup:
    index_by_key: dict[tuple[tuple[str, ...], tuple[str, ...]], int]
    index_by_col_key_no_row: dict[tuple[str, ...], int]
    measure_lists: dict[str, object]
    fmt_lists: dict[str, object]

    def get_value(self, key: tuple[tuple[str, ...], tuple[str, ...]], measure_alias: str):
        idx = self.index_by_key.get(key)
        if idx is None:
            return None
        values = self.measure_lists.get(measure_alias)
        if values is None:
            return None
        return values[idx]

    def get_fmt_value(self, key: tuple[tuple[str, ...], tuple[str, ...]], measure_alias: str):
        idx = self.index_by_key.get(key)
        if idx is None:
            return None
        values = self.fmt_lists.get(measure_alias)
        if values is None:
            return None
        return values[idx]


def _e(parent, tag_ns, tag_name, text=None, **attribs):
    """Helper: append a sub-element, optionally set text and attributes."""
    el = etree.SubElement(parent, f"{{{tag_ns}}}{tag_name}")
    if text is not None:
        el.text = str(text)
    for key, value in attribs.items():
        el.set(key, str(value))
    return el


class _BackendAccessor:
    __slots__ = ("deps", "backend_type")

    def __init__(self, deps: BuilderDeps) -> None:
        self.deps = deps
        self.backend_type = deps.backend_type

    def _get_backend(self):
        return self.deps.get_backend()


class MdDatasetResponseBuilder:
    """Build MDDataSet responses with decomposed, testable sub-steps."""
    __slots__ = (
        "deps",
        "translated",
        "arrow_table",
        "cube",
        "mdx_ast",
        "dimension_properties",
        "dim_prop_axes",
        "cell_props",
        "ns",
        "_tag_member",
        "_tag_cell",
        "_tag_value",
        "_tag_fmt_value",
        "_tag_format_string",
        "_xsi_type_attr",
        "plan",
        "col_axis",
        "row_axis",
        "col_dims",
        "row_dims",
        "col_has_measures",
        "row_has_measures",
        "axis0_is_dimension",
        "axis0_is_crossjoin",
        "axis1_is_measures_only",
        "axis1_is_crossjoin",
        "row_drilldowns",
        "row_drilldownlevels",
        "has_row_drill_structure",
        "row_has_all_only",
        "col_drilldowns",
        "col_drilldownlevels",
        "has_col_drilldown",
        "col_has_all_only",
        "crossjoin_components",
        "row_crossjoin_components",
        "row_dim_groups",
        "axis_hierarchies",
        "slicer_hiers",
        "measure_cols",
        "measure_names",
        "has_explicit_measure_slicer",
        "drilldown_row_tuples_std",
        "unique_col_keys",
        "unique_row_keys",
        "row_lookup",
        "_crossjoin_order_aligned_enabled",
        "axis0_tuples",
        "axis1_row_tuples",
        "dim_comp_indices",
        "measures_comp_idx",
        "col_aliases_std",
        "row_aliases_std",
        "unique_col_keys_std",
        "col_keys_for_cells_std",
        "axis1_tuples_cj",
        "row_dim_comp_indices_cj",
        "row_measures_comp_idx_cj",
        "_column_values_cache",
        "_measure_column_values_cache",
        "_measure_fmt_column_values_cache",
        "_column_str_cache",
        "_tuple_cache",
        "_norm_ctx_cache",
        "_batch_cache_lookup_fallbacks",
        "_cell_xml_parts",
        "_cell_fragment_renderer",
        "_captured_cell_values",
        "_emit_cell_fn",
        "_ordinal_text_cache",
        "_ordinal_bytes_cache",
        "_cell_xml_value_bytes_cache",
        "_none_suffixes",
        "_dim_props_signature",
    )

    def __init__(
        self,
        *,
        deps: BuilderDeps,
        plan,
        translated,
        arrow_table,
        cube,
        mdx_ast,
        dimension_properties: list[str] | None,
        dim_prop_axes: set[str] | None,
        cell_props: list[str] | None,
    ) -> None:
        self.deps = deps
        self.translated = translated
        self.arrow_table = arrow_table
        self.cube = cube
        self.mdx_ast = mdx_ast
        self.dimension_properties = [str(p).upper() for p in (dimension_properties or [])]
        self.dim_prop_axes = dim_prop_axes or set()
        self.cell_props = cell_props or ["VALUE", "FORMATTED_VALUE", "FORMAT_STRING"]
        self._dim_props_signature = tuple(self.dimension_properties)
        self.ns = MDDATASET_NS
        self._tag_member = f"{{{self.ns}}}Member"
        self._tag_cell = f"{{{self.ns}}}Cell"
        self._tag_value = f"{{{self.ns}}}Value"
        self._tag_fmt_value = f"{{{self.ns}}}FmtValue"
        self._tag_format_string = f"{{{self.ns}}}FormatString"
        self._xsi_type_attr = f"{{{XSI_NS}}}type"

        self.plan = plan
        self.col_axis = self.plan.col_axis
        self.row_axis = self.plan.row_axis
        self.col_dims = self.plan.col_dims
        self.row_dims = self.plan.row_dims
        self.col_has_measures = self.plan.col_has_measures
        self.row_has_measures = self.plan.row_has_measures
        self.axis0_is_dimension = self.plan.axis0_is_dimension
        self.axis0_is_crossjoin = self.plan.axis0_is_crossjoin
        self.axis1_is_measures_only = self.plan.axis1_is_measures_only
        self.axis1_is_crossjoin = self.plan.axis1_is_crossjoin
        self.row_drilldowns = self.plan.row_drilldowns
        self.row_drilldownlevels = self.plan.row_drilldownlevels
        self.has_row_drill_structure = self.plan.has_row_drill_structure
        self.row_has_all_only = self.plan.row_has_all_only
        self.col_drilldowns = self.plan.col_drilldowns
        self.col_drilldownlevels = self.plan.col_drilldownlevels
        self.has_col_drilldown = self.plan.has_col_drilldown
        self.col_has_all_only = self.plan.col_has_all_only
        self.crossjoin_components = self.plan.crossjoin_components
        self.row_crossjoin_components = self.plan.row_crossjoin_components
        self.row_dim_groups = self.plan.row_dim_groups
        self.axis_hierarchies = self.plan.axis_hierarchies
        self.slicer_hiers = self.plan.slicer_hiers
        self.measure_cols = self.plan.measure_cols
        self.measure_names = self.plan.measure_names
        self.has_explicit_measure_slicer = any(
            getattr(member_ref, "is_measures", False)
            for member_ref in getattr(self.mdx_ast, "slicer", [])
        )

        self.drilldown_row_tuples_std: list[tuple] = []
        self.unique_col_keys: list[tuple[str, ...]] = []
        self.unique_row_keys: list[tuple[str, ...]] = []
        self.row_lookup = _MeasureLookup(
            index_by_key={},
            index_by_col_key_no_row={},
            measure_lists={},
            fmt_lists={},
        )
        self._crossjoin_order_aligned_enabled = False
        self.axis0_tuples: list[tuple] = []
        self.axis1_row_tuples: list[tuple] = []
        self.dim_comp_indices: list[int] = []
        self.measures_comp_idx = 0

        self.col_aliases_std: list[str] = []
        self.row_aliases_std: list[str] = []
        self.unique_col_keys_std: list[tuple[str, ...]] = []
        self.col_keys_for_cells_std: list[tuple | None] = []
        self.axis1_tuples_cj: list[tuple] = []
        self.row_dim_comp_indices_cj: list[int] = []
        self.row_measures_comp_idx_cj = 0
        self._column_values_cache: dict[str, list] = {}
        self._measure_column_values_cache: dict[str, object] = {}
        self._measure_fmt_column_values_cache: dict[str, object] = {}
        self._column_str_cache: dict[str, list[str]] = {}
        self._tuple_cache: dict[tuple[str, ...], list[tuple[str, ...]]] = {}
        self._norm_ctx_cache: dict[tuple[str, int], list[tuple]] = {}
        self._batch_cache_lookup_fallbacks = 0
        self._cell_xml_parts: list[bytes] | None = None
        self._cell_fragment_renderer = None
        self._captured_cell_values: dict[int, object] | None = None
        self._emit_cell_fn = None
        self._ordinal_text_cache: list[str] = []
        self._ordinal_bytes_cache: list[bytes] = []
        self._cell_xml_value_bytes_cache: dict[tuple[type, object], bytes] = {}
        self._none_suffixes: dict[int, tuple[None, ...]] = {}

    @staticmethod
    def _member_text(value: object) -> str:
        if value is None:
            # Keep null members distinct from empty-string members.
            return "None"
        return str(value)

    @property
    def _source_row_count(self) -> int:
        return int(self.arrow_table.num_rows)

    def _column_values(self, alias: str) -> list:
        values = self._column_values_cache.get(alias)
        if values is not None:
            return values
        if alias in self.arrow_table.column_names:
            values = self.arrow_table.column(alias).to_pylist()
        else:
            values = [None] * int(self.arrow_table.num_rows)
        self._column_values_cache[alias] = values
        return values

    def _column_values_text(self, alias: str) -> list[str]:
        values = self._column_str_cache.get(alias)
        if values is not None:
            return values
        raw_values = self._column_values(alias)
        values = [self._member_text(v) for v in raw_values]
        self._column_str_cache[alias] = values
        return values

    def _measure_column_values(self, alias: str):
        cached = self._measure_column_values_cache.get(alias)
        if cached is not None:
            return cached
        if alias not in self.arrow_table.column_names:
            values: object = [None] * int(self.arrow_table.num_rows)
            self._measure_column_values_cache[alias] = values
            return values
        column = self.arrow_table.column(alias)
        values = None
        try:
            import pyarrow.types as patypes

            col_type = column.type
            if (
                patypes.is_integer(col_type)
                or patypes.is_floating(col_type)
                or patypes.is_decimal(col_type)
            ):
                values = column.to_numpy(zero_copy_only=False)
        except Exception:
            values = None
        if values is None:
            values = column.to_pylist()
        self._measure_column_values_cache[alias] = values
        return values

    def _measure_fmt_column_values(self, alias: str):
        if alias in self._measure_fmt_column_values_cache:
            cached = self._measure_fmt_column_values_cache[alias]
            return None if cached is _MISSING else cached
        fmt_alias = (getattr(self.translated, "measure_format_columns", {}) or {}).get(alias)
        if not fmt_alias or fmt_alias not in self.arrow_table.column_names:
            self._measure_fmt_column_values_cache[alias] = _MISSING
            return None
        values = self.arrow_table.column(fmt_alias).to_pylist()
        self._measure_fmt_column_values_cache[alias] = values
        return values

    def _ordered_unique_keys_from_source(self, aliases: list[str]) -> list[tuple[str, ...]]:
        if not aliases:
            return [()]
        if self._source_row_count == 0:
            return []
        col_values = [self._column_values_text(alias) for alias in aliases]
        return self._ordered_unique(tuple(parts) for parts in zip(*col_values))

    @staticmethod
    def _ordered_unique(items: Iterable):
        out = []
        seen = set()
        for item in items:
            if item in seen:
                continue
            seen.add(item)
            out.append(item)
        return out

    def _none_suffix(self, length: int) -> tuple[None, ...]:
        cached = self._none_suffixes.get(length)
        if cached is not None:
            return cached
        suffix = (None,) * length
        self._none_suffixes[length] = suffix
        return suffix

    def _normalized_unique_contexts(self, values: Iterable[tuple], expected_len: int, cache_key: str) -> list[tuple]:
        key = (cache_key, expected_len)
        cached = self._norm_ctx_cache.get(key)
        if cached is not None:
            return cached
        out: list[tuple] = []
        seen: set[tuple] = set()
        for raw in values:
            norm = self._normalize_context_tuple(tuple(raw), expected_len)
            if norm in seen:
                continue
            seen.add(norm)
            out.append(norm)
        self._norm_ctx_cache[key] = out
        return out

    def _distinct_keys(self, aliases: list[str], *, sort_fallback: bool) -> list[tuple[str, ...]]:
        if not aliases:
            return [()]
        cache_key = tuple([*aliases, "__SORT__" if sort_fallback else "__NOSORT__"])
        cached = self._tuple_cache.get(cache_key)
        if cached is not None:
            return list(cached)

        keys = self._ordered_unique_keys_from_source(aliases)
        if sort_fallback:
            keys = sort_dim_tuples(keys)
        self._tuple_cache[cache_key] = keys
        return list(keys)

    def _build_measure_lookup(
        self,
        *,
        col_aliases: list[str],
        row_aliases: list[str],
        row_key_first: bool,
    ) -> _MeasureLookup:
        lookup: dict[tuple[tuple[str, ...], tuple[str, ...]], int] = {}
        no_row_lookup: dict[tuple[str, ...], int] = {}
        measure_aliases = self._ordered_unique(self.measure_cols)
        measure_lists = {
            measure_alias: self._measure_column_values(measure_alias)
            for measure_alias in measure_aliases
        }
        fmt_lists = {
            measure_alias: self._measure_fmt_column_values(measure_alias)
            for measure_alias in measure_aliases
        }
        if self._source_row_count == 0:
            return _MeasureLookup(
                index_by_key=lookup,
                index_by_col_key_no_row=no_row_lookup,
                measure_lists=measure_lists,
                fmt_lists=fmt_lists,
            )

        col_lists = [self._column_values_text(alias) for alias in col_aliases]
        row_lists = [self._column_values_text(alias) for alias in row_aliases] if row_aliases else []
        if col_lists:
            col_keys_iter = zip(*col_lists)
        else:
            col_keys_iter = itertools.repeat(tuple(), self._source_row_count)
        if row_lists:
            row_keys_iter = zip(*row_lists)
        else:
            row_keys_iter = itertools.repeat(tuple(), self._source_row_count)

        for row_idx, (col_key, row_key) in enumerate(zip(col_keys_iter, row_keys_iter)):
            if row_key_first:
                lookup[(row_key, col_key)] = row_idx
            else:
                lookup[(col_key, row_key)] = row_idx
            if not row_key:
                no_row_lookup[col_key] = row_idx
        return _MeasureLookup(
            index_by_key=lookup,
            index_by_col_key_no_row=no_row_lookup,
            measure_lists=measure_lists,
            fmt_lists=fmt_lists,
        )

    def _should_use_native_bytes_response(self) -> bool:
        if os.getenv("PIV_NATIVE_BYTES_RESPONSE", "1").strip().lower() not in {"1", "true", "yes", "on"}:
            return False
        if self.axis0_is_crossjoin or self.axis1_is_crossjoin or self.axis1_is_measures_only:
            return False
        if not self.row_dims:
            return False
        estimated_axis_members = max(1, self._source_row_count) * len(self.row_dims)
        if self.measure_names:
            estimated_axis_members += len(self.measure_names)
        return estimated_axis_members >= 5_000

    def _build_standard_axis1_bytes(self) -> bytes:
        if not self.row_dims:
            return b""
        std_row_keys = self._distinct_keys(self.row_aliases_std, sort_fallback=True)
        if self.row_has_all_only:
            row_tuples = [(None,) * len(self.row_dims)]
        elif self.has_row_drill_structure:
            self.drilldown_row_tuples_std = build_drilldown_row_tuples(
                std_row_keys,
                len(self.row_dims),
                dim_defs=self.row_dims,
                drilldowns=self.row_drilldowns,
            )
            row_tuples = self.drilldown_row_tuples_std
        else:
            row_tuples = std_row_keys
        self.axis1_row_tuples = list(row_tuples)
        cache_key = self._axis1_cache_key(std_row_keys, row_tuples)
        cached_axis1 = self._axis1_cache_get(cache_key)
        if cached_axis1 is not None:
            return cached_axis1
        if self._should_use_raw_axis_fragments():
            axis1_bytes = self._build_axis1_raw_bytes(std_row_keys, row_tuples)
            self._axis1_cache_put(cache_key, axis1_bytes)
            return axis1_bytes
        scratch_axes = etree.Element(f"{{{self.ns}}}Axes", nsmap={"m": self.ns})
        self._emit_axis1_row_tuples(scratch_axes, std_row_keys, row_tuples)
        axis1_el = scratch_axes.find(f"{{{self.ns}}}Axis[@name='Axis1']")
        if axis1_el is None:
            return b""
        axis1_bytes = etree.tostring(axis1_el, encoding="UTF-8")
        self._axis1_cache_put(cache_key, axis1_bytes)
        return axis1_bytes

    def _build_axes_bytes(self) -> bytes:
        axes = etree.Element(f"{{{self.ns}}}Axes", nsmap={"m": self.ns})
        if self.axis0_is_crossjoin:
            self._build_axes_crossjoin(axes)
            self._build_slicer_axis(axes)
            return etree.tostring(axes, encoding="UTF-8")

        self._prepare_standard_axes_state()
        self._emit_standard_axis0(axes)
        axis1_placeholder = etree.Comment("AXIS1_BYTES_PLACEHOLDER")
        axes.append(axis1_placeholder)
        self._build_slicer_axis(axes)
        axes_bytes = etree.tostring(axes, encoding="UTF-8")
        axis1_bytes = self._build_standard_axis1_bytes()
        return axes_bytes.replace(b"<!--AXIS1_BYTES_PLACEHOLDER-->", axis1_bytes)

    def _build_cell_data_bytes(self) -> bytes:
        cell_props_upper = {p.upper() for p in self.cell_props}
        emit_value = "VALUE" in cell_props_upper
        emit_fmt = "FORMATTED_VALUE" in cell_props_upper or "FMTVALUE" in cell_props_upper
        # FORMAT_STRING is represented once via CellInfo/Default ("Standard"),
        # so per-cell <FormatString> elements are intentionally omitted.
        emit_fmtstr = False
        context_eval = MeasureContextEvaluator(
            handler=_BackendAccessor(self.deps),
            translated=self.translated,
            cube=self.cube,
            mdx_ast=self.mdx_ast,
            row_dims=self.row_dims,
            col_dims=self.col_dims,
        )
        cell_data = etree.Element(
            f"{{{self.ns}}}CellData",
            nsmap={"m": self.ns, "xsi": XSI_NS, "xsd": XSD_NS},
        )
        capture_mode = self._captured_cell_values is not None
        self._batch_cache_lookup_fallbacks = 0
        self._emit_cell_fn = self._build_lxml_cell_emitter(cell_data, emit_value=emit_value, emit_fmt=emit_fmt)
        self._cell_fragment_renderer = self._build_cell_fragment_renderer(
            emit_value,
            emit_fmt,
        )
        self._cell_xml_parts = None if capture_mode else ([] if self._should_use_raw_cell_fragments() else None)
        try:
            if self.axis0_is_crossjoin:
                self._emit_crossjoin_cell_data(cell_data, context_eval, emit_value, emit_fmt, emit_fmtstr)
            elif self.axis0_is_dimension:
                self._emit_axis0_dimension_cell_data(cell_data, context_eval, emit_value, emit_fmt, emit_fmtstr)
            else:
                self._emit_measures_axis0_cell_data(cell_data, context_eval, emit_value, emit_fmt, emit_fmtstr)
        finally:
            parts = self._cell_xml_parts
            self._cell_xml_parts = None
            self._cell_fragment_renderer = None
            self._emit_cell_fn = None

        if self._batch_cache_lookup_fallbacks:
            logger.debug(
                "Batch cache misses in _lookup_std_value triggered %d per-context fallback lookups",
                self._batch_cache_lookup_fallbacks,
            )
        if (not capture_mode) and parts:
            ns_bytes = self.ns.encode("utf-8")
            return b"".join(
                (
                    b'<m:CellData xmlns:m="',
                    ns_bytes,
                    b'" xmlns:xsi="',
                    XSI_NS.encode("utf-8"),
                    b'" xmlns:xsd="',
                    XSD_NS.encode("utf-8"),
                    b'">',
                    b"".join(parts),
                    b"</m:CellData>",
                )
            )
        return etree.tostring(cell_data, encoding="UTF-8")

    def build(self) -> etree._Element | bytes:
        started = time.perf_counter()
        schema_ms = 0.0
        axes_ms = 0.0
        cells_ms = 0.0
        if self._should_use_native_bytes_response():
            schema_started = time.perf_counter()
            # Included inside _build_native_bytes_response; keep split timing for parity logging.
            # We time each major step internally by executing in the same order.
            envelope, root = self._build_envelope_root()
            add_mddataset_xsd(root)
            add_olap_info(
                root,
                cube_name=self.cube.name,
                axis_hierarchies=self.axis_hierarchies,
                dimension_properties=self.dimension_properties,
                dim_prop_axes=self.dim_prop_axes,
                cell_props=self.cell_props,
            )
            schema_ms = (time.perf_counter() - schema_started) * 1000.0

            axes_started = time.perf_counter()
            axes_bytes = self._build_axes_bytes()
            axes_ms = (time.perf_counter() - axes_started) * 1000.0

            cells_started = time.perf_counter()
            cells_bytes = self._build_cell_data_bytes()
            cells_ms = (time.perf_counter() - cells_started) * 1000.0

            root.append(etree.Comment("AXES_BYTES_PLACEHOLDER"))
            root.append(etree.Comment("CELLDATA_BYTES_PLACEHOLDER"))
            envelope_bytes = etree.tostring(envelope, xml_declaration=True, encoding="UTF-8")
            axes_pos = envelope_bytes.find(_AXES_BYTES_PLACEHOLDER)
            cells_pos = envelope_bytes.find(_CELLDATA_BYTES_PLACEHOLDER)
            if axes_pos >= 0 and cells_pos >= 0 and axes_pos < cells_pos:
                axes_end = axes_pos + len(_AXES_BYTES_PLACEHOLDER)
                cells_end = cells_pos + len(_CELLDATA_BYTES_PLACEHOLDER)
                out = b"".join(
                    (
                        envelope_bytes[:axes_pos],
                        axes_bytes,
                        envelope_bytes[axes_end:cells_pos],
                        cells_bytes,
                        envelope_bytes[cells_end:],
                    )
                )
            else:
                out = (
                    envelope_bytes
                    .replace(_AXES_BYTES_PLACEHOLDER, axes_bytes)
                    .replace(_CELLDATA_BYTES_PLACEHOLDER, cells_bytes)
                )
            logger.info(
                "MDDATASET build perf schema_ms=%.2f axes_ms=%.2f cells_ms=%.2f total_ms=%.2f",
                schema_ms,
                axes_ms,
                cells_ms,
                (time.perf_counter() - started) * 1000.0,
            )
            return out

        envelope, root = self._build_envelope_root()
        schema_started = time.perf_counter()
        add_mddataset_xsd(root)
        add_olap_info(
            root,
            cube_name=self.cube.name,
            axis_hierarchies=self.axis_hierarchies,
            dimension_properties=self.dimension_properties,
            dim_prop_axes=self.dim_prop_axes,
            cell_props=self.cell_props,
        )
        schema_ms = (time.perf_counter() - schema_started) * 1000.0
        axes_started = time.perf_counter()
        axes = _e(root, self.ns, "Axes")
        if self.axis0_is_crossjoin:
            self._build_axes_crossjoin(axes)
        else:
            self._build_axes_standard(axes)
        self._build_slicer_axis(axes)
        axes_ms = (time.perf_counter() - axes_started) * 1000.0
        cells_started = time.perf_counter()
        self._build_cell_data(root)
        cells_ms = (time.perf_counter() - cells_started) * 1000.0
        logger.info(
            "MDDATASET build perf schema_ms=%.2f axes_ms=%.2f cells_ms=%.2f total_ms=%.2f",
            schema_ms,
            axes_ms,
            cells_ms,
            (time.perf_counter() - started) * 1000.0,
        )
        return envelope

    def build_tabular_projection(self) -> tuple[list[str], list[dict[str, object | None]]]:
        """Build flattened tabular columns/rows directly from builder state."""
        scratch_axes = etree.Element("axes")
        if self.axis0_is_crossjoin:
            self._build_axes_crossjoin(scratch_axes)
        else:
            self._build_axes_standard(scratch_axes)

        self._captured_cell_values = {}
        try:
            self._build_cell_data(etree.Element("root"))
            cell_values = dict(self._captured_cell_values)
        finally:
            self._captured_cell_values = None

        axis0_fields = self._tabular_axis0_fields()
        axis1_member_tuples = self._tabular_axis1_member_tuples()
        axis1_prefixes: list[str] = []
        if axis1_member_tuples:
            for hierarchy, level_name, _value, _lnum in axis1_member_tuples[0]:
                if hierarchy == "[Measures]":
                    axis1_prefixes.append("[Measures].[MeasuresLevel]")
                else:
                    axis1_prefixes.append(f"{hierarchy}.[{level_name}]")
        columns: list[str] = []
        for prefix in axis1_prefixes:
            columns.append(f"{prefix}.[PARENT_UNIQUE_NAME]")
            columns.append(f"{prefix}.[HIERARCHY_UNIQUE_NAME]")
        columns.extend(axis0_fields)

        if not axis1_member_tuples:
            row: dict[str, object | None] = {col: None for col in columns}
            for col_idx, field in enumerate(axis0_fields):
                row[field] = cell_values.get(col_idx)
            return columns, [row]

        n_axis0 = len(axis0_fields)
        rows: list[dict[str, object | None]] = []
        for row_idx, members in enumerate(axis1_member_tuples):
            row: dict[str, object | None] = {col: None for col in columns}
            for idx, (hierarchy, _level_name, _value, lnum) in enumerate(members):
                if idx >= len(axis1_prefixes):
                    break
                prefix = axis1_prefixes[idx]
                if hierarchy != "[Measures]" and lnum <= 0:
                    parent_uname = None
                    hierarchy_uname = None
                else:
                    parent_uname = None if lnum <= 0 else f"{hierarchy}.[All]"
                    hierarchy_uname = hierarchy
                row[f"{prefix}.[PARENT_UNIQUE_NAME]"] = parent_uname
                row[f"{prefix}.[HIERARCHY_UNIQUE_NAME]"] = hierarchy_uname
            for col_idx, field in enumerate(axis0_fields):
                ordinal = row_idx * n_axis0 + col_idx
                row[field] = cell_values.get(ordinal)
            rows.append(row)
        return columns, rows

    def _tabular_axis0_fields(self) -> list[str]:
        fields: list[str] = []
        if self.axis0_is_crossjoin:
            for axis_tuple in self.axis0_tuples:
                uname_parts: list[str] = []
                for idx, comp in enumerate(self.crossjoin_components):
                    if comp[0] == "measures":
                        uname_parts.append(f"[Measures].[{axis_tuple[idx]}]")
                    else:
                        _, dim_name, level_name, _alias = comp
                        value = axis_tuple[idx]
                        hierarchy = f"[{dim_name}].[{level_name}]"
                        if value is None:
                            uname_parts.append(f"{hierarchy}.[All]")
                        else:
                            uname_parts.append(f"{hierarchy}.&[{member_literal(value)}]")
                if uname_parts:
                    fields.append(".".join(uname_parts))
            return fields

        if self.axis0_is_dimension:
            for col_key in self.col_keys_for_cells_std:
                uname_parts: list[str] = []
                for idx, (dim_name, level_name, _alias) in enumerate(self.col_dims):
                    hierarchy = f"[{dim_name}].[{level_name}]"
                    if col_key is None:
                        value = None
                    else:
                        value = col_key[idx]
                    if value is None:
                        uname_parts.append(f"{hierarchy}.[All]")
                    else:
                        uname_parts.append(f"{hierarchy}.&[{member_literal(value)}]")
                if uname_parts:
                    fields.append(".".join(uname_parts))
            return fields

        return [f"[Measures].[{measure_name}]" for measure_name in self.measure_names]

    def _tabular_axis1_member_tuples(self) -> list[list[tuple[str, str, str | None, int]]]:
        tuples: list[list[tuple[str, str, str | None, int]]] = []
        if self.axis1_is_crossjoin:
            for axis_tuple in self.axis1_tuples_cj:
                members: list[tuple[str, str, str | None, int]] = []
                for idx, comp in enumerate(self.row_crossjoin_components):
                    if comp[0] == "measures":
                        members.append(("[Measures]", "MeasuresLevel", axis_tuple[idx], 0))
                    else:
                        _, dim_name, level_name, _alias = comp
                        value = axis_tuple[idx]
                        hierarchy = f"[{dim_name}].[{level_name}]"
                        members.append((hierarchy, level_name, value, 0 if value is None else 1))
                tuples.append(members)
            return tuples

        if self.axis1_is_measures_only:
            for measure_name in self.measure_names:
                tuples.append([("[Measures]", "MeasuresLevel", measure_name, 0)])
            return tuples

        if not self.row_dims:
            return tuples
        for row_tuple in self.axis1_row_tuples:
            members: list[tuple[str, str, str | None, int]] = []
            for idx, (dim_name, level_name, _alias) in enumerate(self.row_dims):
                value = row_tuple[idx]
                hierarchy = f"[{dim_name}].[{level_name}]"
                members.append((hierarchy, level_name, value, 0 if value is None else 1))
            tuples.append(members)
        return tuples

    def _build_envelope_root(self) -> tuple[etree._Element, etree._Element]:
        nsmap = dict(MDDATASET_NSMAP)
        nsmap["EX"] = _EX_NS
        envelope = copy.deepcopy(_EXECUTE_ENVELOPE_TEMPLATE)
        return_el = envelope.find(f".//{{{XMLA_NS}}}return")
        if return_el is None:
            body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
            exec_resp = etree.SubElement(body, f"{{{XMLA_NS}}}ExecuteResponse")
            return_el = etree.SubElement(exec_resp, f"{{{XMLA_NS}}}return")
        root = etree.SubElement(return_el, f"{{{self.ns}}}root", nsmap=nsmap)
        return envelope, root

    def _emit_dim_props(self, member_el, prop_hier: str, member_uname: str, parent_uname: str | None) -> None:
        if self._dim_props_signature == ("PARENT_UNIQUE_NAME", "HIERARCHY_UNIQUE_NAME"):
            if parent_uname:
                _e(member_el, self.ns, "PARENT_UNIQUE_NAME", parent_uname)
            if prop_hier:
                _e(member_el, self.ns, "HIERARCHY_UNIQUE_NAME", prop_hier)
            return
        if self._dim_props_signature == ("HIERARCHY_UNIQUE_NAME", "PARENT_UNIQUE_NAME"):
            if prop_hier:
                _e(member_el, self.ns, "HIERARCHY_UNIQUE_NAME", prop_hier)
            if parent_uname:
                _e(member_el, self.ns, "PARENT_UNIQUE_NAME", parent_uname)
            return
        if self._dim_props_signature == ("PARENT_UNIQUE_NAME",):
            if parent_uname:
                _e(member_el, self.ns, "PARENT_UNIQUE_NAME", parent_uname)
            return
        if self._dim_props_signature == ("HIERARCHY_UNIQUE_NAME",):
            if prop_hier:
                _e(member_el, self.ns, "HIERARCHY_UNIQUE_NAME", prop_hier)
            return
        for prop in self._dim_props_signature:
            if prop == "PARENT_UNIQUE_NAME":
                if parent_uname:
                    _e(member_el, self.ns, "PARENT_UNIQUE_NAME", parent_uname)
            elif prop == "HIERARCHY_UNIQUE_NAME":
                if prop_hier:
                    _e(member_el, self.ns, "HIERARCHY_UNIQUE_NAME", prop_hier)
            elif prop == "MEMBER_UNIQUE_NAME":
                if member_uname:
                    _e(member_el, self.ns, "MEMBER_UNIQUE_NAME", member_uname)
            elif prop == "MEMBER_CAPTION":
                cap = member_el.findtext(f"{{{self.ns}}}Caption")
                if cap:
                    _e(member_el, self.ns, "MEMBER_CAPTION", cap)
            elif prop == "MEMBER_TYPE":
                lnum = member_el.findtext(f"{{{self.ns}}}LNum")
                _e(member_el, self.ns, "MEMBER_TYPE", "2" if lnum == "0" else "1")

    def _supports_raw_dim_props(self) -> bool:
        if not self._dim_props_signature:
            return True
        supported = {
            "PARENT_UNIQUE_NAME",
            "HIERARCHY_UNIQUE_NAME",
            "MEMBER_UNIQUE_NAME",
            "MEMBER_CAPTION",
            "MEMBER_TYPE",
        }
        return all(prop in supported for prop in self._dim_props_signature)

    def _raw_dim_props_fragment(
        self,
        *,
        prop_hier_escaped: str,
        member_uname_escaped: str,
        parent_uname_escaped: str | None,
        caption_escaped: str,
        is_all_member: bool,
    ) -> str:
        if not self._dim_props_signature:
            return ""
        if self._dim_props_signature == ("PARENT_UNIQUE_NAME", "HIERARCHY_UNIQUE_NAME"):
            if parent_uname_escaped:
                return (
                    f"<m:PARENT_UNIQUE_NAME>{parent_uname_escaped}</m:PARENT_UNIQUE_NAME>"
                    f"<m:HIERARCHY_UNIQUE_NAME>{prop_hier_escaped}</m:HIERARCHY_UNIQUE_NAME>"
                )
            return f"<m:HIERARCHY_UNIQUE_NAME>{prop_hier_escaped}</m:HIERARCHY_UNIQUE_NAME>"
        if self._dim_props_signature == ("HIERARCHY_UNIQUE_NAME", "PARENT_UNIQUE_NAME"):
            if parent_uname_escaped:
                return (
                    f"<m:HIERARCHY_UNIQUE_NAME>{prop_hier_escaped}</m:HIERARCHY_UNIQUE_NAME>"
                    f"<m:PARENT_UNIQUE_NAME>{parent_uname_escaped}</m:PARENT_UNIQUE_NAME>"
                )
            return f"<m:HIERARCHY_UNIQUE_NAME>{prop_hier_escaped}</m:HIERARCHY_UNIQUE_NAME>"
        if self._dim_props_signature == ("PARENT_UNIQUE_NAME",):
            if parent_uname_escaped:
                return f"<m:PARENT_UNIQUE_NAME>{parent_uname_escaped}</m:PARENT_UNIQUE_NAME>"
            return ""
        if self._dim_props_signature == ("HIERARCHY_UNIQUE_NAME",):
            return f"<m:HIERARCHY_UNIQUE_NAME>{prop_hier_escaped}</m:HIERARCHY_UNIQUE_NAME>"

        parts: list[str] = []
        member_type = "2" if is_all_member else "1"
        for prop in self._dim_props_signature:
            if prop == "PARENT_UNIQUE_NAME":
                if parent_uname_escaped:
                    parts.append(f"<m:PARENT_UNIQUE_NAME>{parent_uname_escaped}</m:PARENT_UNIQUE_NAME>")
            elif prop == "HIERARCHY_UNIQUE_NAME":
                parts.append(f"<m:HIERARCHY_UNIQUE_NAME>{prop_hier_escaped}</m:HIERARCHY_UNIQUE_NAME>")
            elif prop == "MEMBER_UNIQUE_NAME":
                parts.append(f"<m:MEMBER_UNIQUE_NAME>{member_uname_escaped}</m:MEMBER_UNIQUE_NAME>")
            elif prop == "MEMBER_CAPTION":
                if caption_escaped:
                    parts.append(f"<m:MEMBER_CAPTION>{caption_escaped}</m:MEMBER_CAPTION>")
            elif prop == "MEMBER_TYPE":
                parts.append(f"<m:MEMBER_TYPE>{member_type}</m:MEMBER_TYPE>")
        return "".join(parts)

    @staticmethod
    def _build_row_prefix_tree(leaf_row_keys: list[tuple[str, ...]]) -> dict[str, tuple[str, dict]]:
        """Build value-prefix -> leaf-count tree for DisplayInfo lookups."""
        if not leaf_row_keys:
            return {}
        mutable_tree: dict[str, list] = {}
        for row_key in leaf_row_keys:
            node = mutable_tree
            for raw_value in row_key:
                value = str(raw_value)
                entry = node.get(value)
                if entry is None:
                    child: dict[str, list] = {}
                    node[value] = [1, child]
                    node = child
                else:
                    entry[0] += 1
                    node = entry[1]

        def _freeze_tree(node: dict[str, list]) -> dict[str, tuple[str, dict]]:
            frozen: dict[str, tuple[str, dict]] = {}
            for key, entry in node.items():
                frozen[key] = (str(entry[0]), _freeze_tree(entry[1]))
            return frozen

        return _freeze_tree(mutable_tree)

    def _build_axis1_raw_bytes(
        self,
        leaf_row_keys: list[tuple[str, ...]],
        row_tuples: list[tuple],
    ) -> bytes:
        dim_count = len(self.row_dims)
        last_i = dim_count - 1
        zero_display_info = "0"
        zero_display_info_bytes = b"0"
        all_display_info = str(len(leaf_row_keys))
        all_display_info_bytes = all_display_info.encode("ascii")
        ns_bytes = self.ns.encode("utf-8")
        tuple_open = b"<m:Tuple>"
        tuple_close = b"</m:Tuple>"

        # Collect distinct member values for all row dimensions in one pass.
        # Leaf keys already contain the full domain without subtotal None members.
        per_dim_values: list[set[str]] = [set() for _ in range(dim_count)]
        value_rows = leaf_row_keys if leaf_row_keys else row_tuples
        for row_tuple in value_rows:
            for idx, member_val in enumerate(row_tuple):
                if member_val is not None:
                    per_dim_values[idx].add(member_val if isinstance(member_val, str) else str(member_val))

        # Build prefix->leaf-count trie once so DisplayInfo can be resolved
        # without tuple slicing/hash lookups for every emitted member.
        prefix_tree: dict[str, tuple[str, dict]] = {}
        if dim_count > 1 and leaf_row_keys:
            prefix_tree = self._build_row_prefix_tree(leaf_row_keys)

        dim_all_fragments: list[tuple[bytes, bytes, bytes]] = []
        dim_value_fragments: list[dict[str, tuple[bytes, bytes, bytes]]] = []
        dim_display_fragment_cache: list[dict[tuple[str, str], bytes]] = [dict() for _ in range(dim_count)]
        for idx, (dim_name, level_name, _alias) in enumerate(self.row_dims):
            hier = f"[{dim_name}].[{level_name}]"
            level_uname = f"{hier}.[{level_name}]"
            all_level_uname = f"{hier}.[(All)]"
            all_uname = f"{hier}.[All]"
            hier_escaped = xml_escape(hier)
            level_uname_escaped = xml_escape(level_uname)
            all_level_uname_escaped = xml_escape(all_level_uname)
            all_uname_escaped = xml_escape(all_uname)
            hier_escaped_bytes = hier_escaped.encode("utf-8")
            level_uname_escaped_bytes = level_uname_escaped.encode("utf-8")
            all_level_uname_escaped_bytes = all_level_uname_escaped.encode("utf-8")
            all_uname_escaped_bytes = all_uname_escaped.encode("utf-8")
            all_props = self._raw_dim_props_fragment(
                prop_hier_escaped=hier_escaped,
                member_uname_escaped=all_uname_escaped,
                parent_uname_escaped=None,
                caption_escaped="All",
                is_all_member=True,
            )
            all_props_bytes = all_props.encode("utf-8")
            all_prefix = b"".join(
                (
                    b'<m:Member Hierarchy="',
                    hier_escaped_bytes,
                    b'"><m:UName>',
                    all_uname_escaped_bytes,
                    b"</m:UName><m:Caption>All</m:Caption><m:LName>",
                    all_level_uname_escaped_bytes,
                    b"</m:LName><m:LNum>0</m:LNum><m:DisplayInfo>",
                )
            )
            all_suffix = b"".join((b"</m:DisplayInfo>", all_props_bytes, b"</m:Member>"))
            all_zero_fragment = b"".join((all_prefix, zero_display_info_bytes, all_suffix))
            dim_all_fragments.append((all_zero_fragment, all_prefix, all_suffix))

            col_value_fragments: dict[str, tuple[bytes, bytes, bytes]] = {}
            for value in per_dim_values[idx]:
                member_uname = f"{hier}.&[{member_literal(value)}]"
                member_uname_escaped = xml_escape(member_uname)
                value_escaped = xml_escape(value)
                member_uname_escaped_bytes = member_uname_escaped.encode("utf-8")
                value_escaped_bytes = value_escaped.encode("utf-8")
                props = self._raw_dim_props_fragment(
                    prop_hier_escaped=hier_escaped,
                    member_uname_escaped=member_uname_escaped,
                    parent_uname_escaped=all_uname_escaped,
                    caption_escaped=value_escaped,
                    is_all_member=False,
                )
                props_bytes = props.encode("utf-8")
                value_prefix = b"".join(
                    (
                        b'<m:Member Hierarchy="',
                        hier_escaped_bytes,
                        b'"><m:UName>',
                        member_uname_escaped_bytes,
                        b"</m:UName><m:Caption>",
                        value_escaped_bytes,
                        b"</m:Caption><m:LName>",
                        level_uname_escaped_bytes,
                        b"</m:LName><m:LNum>1</m:LNum><m:DisplayInfo>",
                    )
                )
                value_suffix = b"".join((b"</m:DisplayInfo>", props_bytes, b"</m:Member>"))
                value_zero_fragment = b"".join((value_prefix, zero_display_info_bytes, value_suffix))
                col_value_fragments[value] = (value_zero_fragment, value_prefix, value_suffix)
            dim_value_fragments.append(col_value_fragments)

        row_count = len(row_tuples)
        expected_parts = 2 + row_count * (dim_count + 2)
        parts: list[bytes] = [b""] * expected_parts
        part_idx = 0
        parts[part_idx] = b"".join((b'<m:Axis xmlns:m="', ns_bytes, b'" name="Axis1"><m:Tuples>'))
        part_idx += 1
        for row_tuple in row_tuples:
            parts[part_idx] = tuple_open
            part_idx += 1
            node = prefix_tree
            for idx in range(dim_count):
                member_val = row_tuple[idx]
                if member_val is None:
                    display_info = all_display_info if idx == 0 and row_tuple[0] is None else zero_display_info
                    all_zero_fragment, all_prefix, all_suffix = dim_all_fragments[idx]
                    if display_info == zero_display_info:
                        parts[part_idx] = all_zero_fragment
                    else:
                        parts[part_idx] = b"".join((all_prefix, all_display_info_bytes, all_suffix))
                    part_idx += 1
                    node = {}
                    continue
                value = str(member_val)
                value_zero_fragment, value_prefix, value_suffix = dim_value_fragments[idx][value]
                if idx < last_i and node:
                    node_entry = node.get(value)
                    if node_entry is None:
                        display_info = zero_display_info
                        node = {}
                    else:
                        display_info, node = node_entry
                else:
                    display_info = zero_display_info
                    if node:
                        node_entry = node.get(value)
                        node = node_entry[1] if node_entry is not None else {}
                if display_info == zero_display_info:
                    parts[part_idx] = value_zero_fragment
                else:
                    fragment_key = (value, display_info)
                    fragment = dim_display_fragment_cache[idx].get(fragment_key)
                    if fragment is None:
                        fragment = b"".join((value_prefix, display_info.encode("ascii"), value_suffix))
                        dim_display_fragment_cache[idx][fragment_key] = fragment
                    parts[part_idx] = fragment
                part_idx += 1
            parts[part_idx] = tuple_close
            part_idx += 1
        parts[part_idx] = b"</m:Tuples></m:Axis>"
        part_idx += 1
        if part_idx != len(parts):
            parts = parts[:part_idx]
        return b"".join(parts)

    @staticmethod
    def _axis1_layout_signature(row_tuples: list[tuple]) -> tuple[int, int, tuple, tuple, int]:
        if not row_tuples:
            return (0, 0, tuple(), tuple(), 0)
        acc = 1469598103934665603
        for row_tuple in row_tuples:
            acc ^= hash(row_tuple)
            acc = (acc * 1099511628211) & ((1 << 64) - 1)
        first = tuple(row_tuples[0])
        last = tuple(row_tuples[-1])
        width = len(row_tuples[0]) if row_tuples else 0
        return (len(row_tuples), width, first, last, acc)

    def _axis1_cache_key(
        self,
        leaf_row_keys: list[tuple[str, ...]],
        row_tuples: list[tuple],
    ) -> tuple | None:
        cache_size = int(self.deps.axis1_cache_size or 0)
        if cache_size <= 0 or not row_tuples or not self.row_dims:
            return None
        row_dims_key = tuple((dim_name, level_name) for dim_name, level_name, _alias in self.row_dims)
        return (
            row_dims_key,
            self._dim_props_signature,
            len(leaf_row_keys),
            self._axis1_layout_signature(row_tuples),
        )

    def _axis1_cache_get(self, cache_key: tuple | None) -> bytes | None:
        if cache_key is None:
            return None
        cache = self.deps.axis1_cache
        if cache is None:
            return None
        cached = cache.get(cache_key)
        if cached is not None:
            cache.move_to_end(cache_key)
        return cached

    def _axis1_cache_put(self, cache_key: tuple | None, axis_bytes: bytes) -> None:
        if cache_key is None:
            return
        cache = self.deps.axis1_cache
        cache_size = int(self.deps.axis1_cache_size or 0)
        if cache is None or cache_size <= 0:
            return
        max_bytes = int(self.deps.axis1_cache_max_bytes or 0)
        if max_bytes > 0 and len(axis_bytes) > max_bytes:
            return
        cache[cache_key] = axis_bytes
        cache.move_to_end(cache_key)
        while len(cache) > cache_size:
            cache.popitem(last=False)

    def _emit_dim_member(
        self,
        parent: etree._Element,
        dim_name: str,
        level_name: str,
        value: str,
        *,
        with_props: bool = True,
        display_info: int = 0,
        lnum: int = 1,
    ) -> None:
        hier = f"[{dim_name}].[{level_name}]"
        level_uname = f"{hier}.[{level_name}]"
        member = etree.SubElement(parent, self._tag_member)
        member.set("Hierarchy", hier)
        member_uname = f"{hier}.&[{member_literal(value)}]"
        parent_uname = f"{hier}.[All]"
        etree.SubElement(member, f"{{{self.ns}}}UName").text = member_uname
        etree.SubElement(member, f"{{{self.ns}}}Caption").text = value
        etree.SubElement(member, f"{{{self.ns}}}LName").text = level_uname
        etree.SubElement(member, f"{{{self.ns}}}LNum").text = str(lnum)
        etree.SubElement(member, f"{{{self.ns}}}DisplayInfo").text = str(display_info)
        if with_props:
            self._emit_dim_props(member, hier, member_uname, parent_uname)

    def _emit_all_member(
        self,
        parent: etree._Element,
        dim_name: str,
        level_name: str,
        *,
        display_info: int = 0,
    ) -> None:
        hier = f"[{dim_name}].[{level_name}]"
        all_level_uname = f"{hier}.[(All)]"
        all_member_uname = f"{hier}.[All]"
        member = etree.SubElement(parent, self._tag_member)
        member.set("Hierarchy", hier)
        etree.SubElement(member, f"{{{self.ns}}}UName").text = all_member_uname
        etree.SubElement(member, f"{{{self.ns}}}Caption").text = "All"
        etree.SubElement(member, f"{{{self.ns}}}LName").text = all_level_uname
        etree.SubElement(member, f"{{{self.ns}}}LNum").text = "0"
        etree.SubElement(member, f"{{{self.ns}}}DisplayInfo").text = str(display_info)
        self._emit_dim_props(member, hier, all_member_uname, None)

    def _emit_measure_member(self, parent: etree._Element, measure_name: str) -> None:
        member = etree.SubElement(parent, self._tag_member)
        member.set("Hierarchy", "[Measures]")
        etree.SubElement(member, f"{{{self.ns}}}UName").text = f"[Measures].[{measure_name}]"
        etree.SubElement(member, f"{{{self.ns}}}Caption").text = measure_name
        etree.SubElement(member, f"{{{self.ns}}}LName").text = "[Measures].[MeasuresLevel]"
        etree.SubElement(member, f"{{{self.ns}}}LNum").text = "0"
        etree.SubElement(member, f"{{{self.ns}}}DisplayInfo").text = "0"

    def _build_axes_crossjoin(self, axes: etree._Element) -> None:
        self._prepare_crossjoin_keys()
        self.dim_comp_indices = [i for i, comp in enumerate(self.crossjoin_components) if comp[0] == "dim"]
        self.measures_comp_idx = next(
            (i for i, comp in enumerate(self.crossjoin_components) if comp[0] == "measures"),
            0,
        )
        dim_tuples = build_column_drill_tuples(
            self.unique_col_keys,
            col_dims=self.col_dims,
            col_drilldowns=self.col_drilldowns,
            col_drilldownlevels=self.col_drilldownlevels,
        )
        self.axis0_tuples = self._build_axis0_crossjoin_tuples(dim_tuples)
        self._emit_crossjoin_axis0(axes)
        if self.row_dims:
            leaf_row_keys = list(self.unique_row_keys)
            if self.row_has_all_only:
                self.axis1_row_tuples = [(None,) * len(self.row_dims)]
            elif self.has_row_drill_structure:
                self.axis1_row_tuples = build_drilldown_row_tuples(
                    leaf_row_keys,
                    len(self.row_dims),
                    dim_defs=self.row_dims,
                    drilldowns=self.row_drilldowns,
                )
            else:
                self.axis1_row_tuples = leaf_row_keys
            self._emit_axis1_row_tuples(axes, leaf_row_keys, self.axis1_row_tuples)

    def _prepare_crossjoin_keys(self) -> None:
        col_aliases = [alias for _, _, alias in self.col_dims]
        row_aliases = [alias for _, _, alias in self.row_dims]
        self.unique_col_keys = self._distinct_keys(col_aliases, sort_fallback=True)
        self.unique_row_keys = (
            self._distinct_keys(row_aliases, sort_fallback=False) if row_aliases else [()]
        )
        self._crossjoin_order_aligned_enabled = self._can_use_order_aligned_crossjoin_lookup()
        if self._crossjoin_order_aligned_enabled:
            measure_aliases = self._ordered_unique(self.measure_cols)
            measure_lists = {
                measure_alias: self._measure_column_values(measure_alias)
                for measure_alias in measure_aliases
            }
            fmt_lists = {
                measure_alias: self._measure_fmt_column_values(measure_alias)
                for measure_alias in measure_aliases
            }
            self.row_lookup = _MeasureLookup(
                index_by_key={},
                index_by_col_key_no_row={},
                measure_lists=measure_lists,
                fmt_lists=fmt_lists,
            )
        else:
            self.row_lookup = self._build_measure_lookup(
                col_aliases=col_aliases,
                row_aliases=row_aliases,
                row_key_first=True,
            )
        self.axis1_row_tuples = list(self.unique_row_keys)

    def _can_use_order_aligned_crossjoin_lookup(self) -> bool:
        if os.getenv("PIV_ORDER_ALIGNED_LOOKUP", "1").strip().lower() not in {"1", "true", "yes", "on"}:
            return False
        if self.col_drilldowns or self.col_drilldownlevels or self.row_drilldowns or self.row_drilldownlevels:
            return False
        if bool(getattr(self.translated, "presence_mode", False)):
            return False
        # SQL ordering and Python lexical ordering are only guaranteed to match for text columns.
        try:
            import pyarrow.types as patypes
        except Exception:
            return False

        aliases = [alias for _, _, alias in self.col_dims] + [alias for _, _, alias in self.row_dims]
        for alias in aliases:
            if alias not in self.arrow_table.column_names:
                return False
            col_type = self.arrow_table.column(alias).type
            if not (patypes.is_string(col_type) or patypes.is_large_string(col_type)):
                return False
        return True

    def _compose_axis0_tuple(self, dim_vals: tuple, measure_name: str) -> tuple:
        result = []
        dim_index = 0
        for comp in self.crossjoin_components:
            if comp[0] == "measures":
                result.append(measure_name)
            else:
                result.append(dim_vals[dim_index])
                dim_index += 1
        return tuple(result)

    def _build_axis0_crossjoin_tuples(self, dim_tuples: list[tuple]) -> list[tuple]:
        axis0_tuples: list[tuple] = []
        if len(self.dim_comp_indices) == 2:
            parent_pos, child_pos = self.dim_comp_indices
            measure_pos = self.measures_comp_idx
            if measure_pos < parent_pos:
                for measure_name in self.measure_names:
                    for dim_vals in dim_tuples:
                        axis0_tuples.append(self._compose_axis0_tuple(dim_vals, measure_name))
                return axis0_tuples
            if measure_pos > child_pos:
                for dim_vals in dim_tuples:
                    for measure_name in self.measure_names:
                        axis0_tuples.append(self._compose_axis0_tuple(dim_vals, measure_name))
                return axis0_tuples
            grouped_children: dict[str | None, list[str | None]] = defaultdict(list)
            parent_order: list[str | None] = []
            for parent_val, child_val in dim_tuples:
                if parent_val not in grouped_children:
                    parent_order.append(parent_val)
                grouped_children[parent_val].append(child_val)
            for parent_val in parent_order:
                for measure_name in self.measure_names:
                    for child_val in grouped_children[parent_val]:
                        axis0_tuples.append(self._compose_axis0_tuple((parent_val, child_val), measure_name))
            return axis0_tuples

        if len(self.dim_comp_indices) > 1 and (self.col_drilldowns or self.col_drilldownlevels):
            if self.measures_comp_idx < min(self.dim_comp_indices):
                for measure_name in self.measure_names:
                    for dim_vals in dim_tuples:
                        axis0_tuples.append(self._compose_axis0_tuple(dim_vals, measure_name))
            else:
                for dim_vals in dim_tuples:
                    for measure_name in self.measure_names:
                        axis0_tuples.append(self._compose_axis0_tuple(dim_vals, measure_name))
            return axis0_tuples

        value_lists: list[list[str | None]] = []
        dim_j = 0
        for comp in self.crossjoin_components:
            if comp[0] == "measures":
                value_lists.append(list(self.measure_names))
            else:
                vals = self._ordered_unique(col_key[dim_j] for col_key in self.unique_col_keys)
                if len(self.dim_comp_indices) == 1 and (self.col_drilldowns or self.col_drilldownlevels):
                    vals = [None] + vals
                value_lists.append(vals)
                dim_j += 1
        col_key_set = set(self.unique_col_keys)
        for item in itertools.product(*value_lists):
            dim_vals = tuple(item[i] for i in self.dim_comp_indices)
            if dim_vals in col_key_set or any(v is None for v in dim_vals):
                axis0_tuples.append(item)
        return axis0_tuples

    def _emit_crossjoin_axis0(self, axes: etree._Element) -> None:
        axis0 = etree.SubElement(axes, f"{{{self.ns}}}Axis")
        axis0.set("name", "Axis0")
        tuples0 = etree.SubElement(axis0, f"{{{self.ns}}}Tuples")
        for axis_tuple in self.axis0_tuples:
            tup_el = etree.SubElement(tuples0, f"{{{self.ns}}}Tuple")
            for idx, comp in enumerate(self.crossjoin_components):
                if comp[0] == "measures":
                    self._emit_measure_member(tup_el, axis_tuple[idx])
                else:
                    _, dim_name, level_name, _ = comp
                    member_val = axis_tuple[idx]
                    if member_val is None:
                        self._emit_all_member(tup_el, dim_name, level_name)
                    else:
                        self._emit_dim_member(tup_el, dim_name, level_name, member_val)

    def _emit_axis1_row_tuples(
        self,
        axes: etree._Element,
        leaf_row_keys: list[tuple[str, ...]],
        row_tuples: list[tuple],
    ) -> None:
        self.axis1_row_tuples = list(row_tuples)
        cache_key = self._axis1_cache_key(leaf_row_keys, row_tuples)
        cached_axis1 = self._axis1_cache_get(cache_key)
        if cached_axis1 is not None:
            axes.append(etree.fromstring(cached_axis1))
            return
        if self._should_use_raw_axis_fragments():
            axis1_bytes = self._build_axis1_raw_bytes(leaf_row_keys, row_tuples)
            axes.append(etree.fromstring(axis1_bytes))
            self._axis1_cache_put(cache_key, axis1_bytes)
            return
        if len(self.row_dims) == 1:
            axis1 = self._emit_axis1_row_tuples_single_dim(axes, leaf_row_keys, row_tuples)
            if axis1 is not None:
                self._axis1_cache_put(cache_key, etree.tostring(axis1, encoding="UTF-8"))
            return

        axis1 = etree.SubElement(axes, f"{{{self.ns}}}Axis")
        axis1.set("name", "Axis1")
        tuples1 = etree.SubElement(axis1, f"{{{self.ns}}}Tuples")
        prefix_tree: dict[str, tuple[str, dict]] = {}
        if len(self.row_dims) > 1 and leaf_row_keys:
            prefix_tree = self._build_row_prefix_tree(leaf_row_keys)
        last_i = len(self.row_dims) - 1
        emit_props = bool(self.dimension_properties)
        member_uname_cache: list[dict[str, str]] = []
        dim_meta: list[tuple[str, str, str, str, str, str]] = []
        for idx, (dim_name, level_name, _) in enumerate(self.row_dims):
            hier = f"[{dim_name}].[{level_name}]"
            col_unique_values = {
                str(row_tuple[idx])
                for row_tuple in row_tuples
                if row_tuple[idx] is not None
            }
            member_uname_cache.append(
                {
                    value: f"{hier}.&[{member_literal(value)}]"
                    for value in col_unique_values
                }
            )
            dim_meta.append(
                (
                    dim_name,
                    level_name,
                    hier,
                    f"{hier}.[{level_name}]",
                    f"{hier}.[(All)]",
                    f"{hier}.[All]",
                )
            )

        for row_tuple in row_tuples:
            tup_el = etree.SubElement(tuples1, f"{{{self.ns}}}Tuple")
            node = prefix_tree
            for idx, (_dim_name, _level_name, hier, level_uname, all_level_uname, all_uname) in enumerate(dim_meta):
                member_val = row_tuple[idx]
                member = etree.SubElement(tup_el, self._tag_member)
                member.set("Hierarchy", hier)
                if member_val is None:
                    all_di = len(leaf_row_keys) if idx == 0 and row_tuple[0] is None else 0
                    etree.SubElement(member, f"{{{self.ns}}}UName").text = all_uname
                    etree.SubElement(member, f"{{{self.ns}}}Caption").text = "All"
                    etree.SubElement(member, f"{{{self.ns}}}LName").text = all_level_uname
                    etree.SubElement(member, f"{{{self.ns}}}LNum").text = "0"
                    etree.SubElement(member, f"{{{self.ns}}}DisplayInfo").text = str(all_di)
                    if emit_props:
                        self._emit_dim_props(member, hier, all_uname, None)
                    node = {}
                else:
                    value = str(member_val)
                    if idx < last_i and node:
                        node_entry = node.get(value)
                        if node_entry is None:
                            display_info = "0"
                            node = {}
                        else:
                            display_info, node = node_entry
                    else:
                        display_info = "0"
                        if node:
                            node_entry = node.get(value)
                            node = node_entry[1] if node_entry is not None else {}
                    member_uname = member_uname_cache[idx].get(value)
                    if member_uname is None:
                        member_uname = f"{hier}.&[{member_literal(value)}]"
                        member_uname_cache[idx][value] = member_uname
                    etree.SubElement(member, f"{{{self.ns}}}UName").text = member_uname
                    etree.SubElement(member, f"{{{self.ns}}}Caption").text = value
                    etree.SubElement(member, f"{{{self.ns}}}LName").text = level_uname
                    etree.SubElement(member, f"{{{self.ns}}}LNum").text = "1"
                    etree.SubElement(member, f"{{{self.ns}}}DisplayInfo").text = display_info
                    if emit_props:
                        self._emit_dim_props(member, hier, member_uname, all_uname)
        self._axis1_cache_put(cache_key, etree.tostring(axis1, encoding="UTF-8"))

    def _emit_axis1_row_tuples_single_dim(
        self,
        axes: etree._Element,
        leaf_row_keys: list[tuple[str, ...]],
        row_tuples: list[tuple],
    ) -> etree._Element | None:
        axis1 = _e(axes, self.ns, "Axis", name="Axis1")
        tuples1 = _e(axis1, self.ns, "Tuples")
        dim_name, level_name, _alias = self.row_dims[0]
        hier = f"[{dim_name}].[{level_name}]"
        level_uname = f"{hier}.[{level_name}]"
        all_level_uname = f"{hier}.[(All)]"
        member_tag = self._tag_member
        ns = self.ns
        emit_props = bool(self.dimension_properties)
        unique_values = {str(row_tuple[0]) for row_tuple in row_tuples if row_tuple[0] is not None}
        member_uname_cache: dict[str, str] = {
            value: f"{hier}.&[{member_literal(value)}]"
            for value in unique_values
        }
        all_display_info = str(len(leaf_row_keys))
        for row_tuple in row_tuples:
            tup_el = etree.SubElement(tuples1, f"{{{ns}}}Tuple")
            member = etree.SubElement(tup_el, member_tag)
            member.set("Hierarchy", hier)
            member_val = row_tuple[0]
            if member_val is None:
                member_uname = f"{hier}.[All]"
                etree.SubElement(member, f"{{{ns}}}UName").text = member_uname
                etree.SubElement(member, f"{{{ns}}}Caption").text = "All"
                etree.SubElement(member, f"{{{ns}}}LName").text = all_level_uname
                etree.SubElement(member, f"{{{ns}}}LNum").text = "0"
                etree.SubElement(member, f"{{{ns}}}DisplayInfo").text = all_display_info
                if emit_props:
                    self._emit_dim_props(member, hier, member_uname, None)
            else:
                value = str(member_val)
                member_uname = member_uname_cache.get(value)
                if member_uname is None:
                    member_uname = f"{hier}.&[{member_literal(value)}]"
                    member_uname_cache[value] = member_uname
                etree.SubElement(member, f"{{{ns}}}UName").text = member_uname
                etree.SubElement(member, f"{{{ns}}}Caption").text = value
                etree.SubElement(member, f"{{{ns}}}LName").text = level_uname
                etree.SubElement(member, f"{{{ns}}}LNum").text = "1"
                etree.SubElement(member, f"{{{ns}}}DisplayInfo").text = "0"
                if emit_props:
                    self._emit_dim_props(member, hier, member_uname, f"{hier}.[All]")
        return axis1

    def _emit_axis1_row_tuples_single_dim_raw(
        self,
        axes: etree._Element,
        leaf_row_keys: list[tuple[str, ...]],
        row_tuples: list[tuple],
    ) -> None:
        dim_name, level_name, _alias = self.row_dims[0]
        hier = f"[{dim_name}].[{level_name}]"
        level_uname = f"{hier}.[{level_name}]"
        all_level_uname = f"{hier}.[(All)]"
        all_display_info = str(len(leaf_row_keys))
        hier_escaped = xml_escape(hier)
        level_uname_escaped = xml_escape(level_uname)
        all_level_uname_escaped = xml_escape(all_level_uname)
        parts: list[str] = [f'<m:Axis name="Axis1"><m:Tuples>']
        for row_tuple in row_tuples:
            member_val = row_tuple[0]
            parts.append("<m:Tuple>")
            if member_val is None:
                member_uname = f"{hier}.[All]"
                parts.append(
                    f'<m:Member Hierarchy="{hier_escaped}">'
                    f"<m:UName>{xml_escape(member_uname)}</m:UName>"
                    f"<m:Caption>All</m:Caption>"
                    f"<m:LName>{all_level_uname_escaped}</m:LName>"
                    f"<m:LNum>0</m:LNum>"
                    f"<m:DisplayInfo>{all_display_info}</m:DisplayInfo>"
                    f"</m:Member>"
                )
            else:
                value = str(member_val)
                member_uname = f"{hier}.&[{member_literal(value)}]"
                value_escaped = xml_escape(value)
                parts.append(
                    f'<m:Member Hierarchy="{hier_escaped}">'
                    f"<m:UName>{xml_escape(member_uname)}</m:UName>"
                    f"<m:Caption>{value_escaped}</m:Caption>"
                    f"<m:LName>{level_uname_escaped}</m:LName>"
                    f"<m:LNum>1</m:LNum>"
                    f"<m:DisplayInfo>0</m:DisplayInfo>"
                    f"</m:Member>"
                )
            parts.append("</m:Tuple>")
        parts.append("</m:Tuples></m:Axis>")
        wrapper = f'<m:Wrap xmlns:m="{self.ns}">' + "".join(parts) + "</m:Wrap>"
        wrapper_el = etree.fromstring(wrapper.encode("utf-8"))
        for child in wrapper_el:
            axes.append(child)

    def _build_axes_standard(self, axes: etree._Element) -> None:
        self._prepare_standard_axes_state()
        self._emit_standard_axis0(axes)
        self._emit_standard_axis1(axes)

    def _prepare_standard_axes_state(self) -> None:
        self.col_aliases_std = [alias for _, _, alias in self.col_dims]
        self.row_aliases_std = [alias for _, _, alias in self.row_dims]
        if self.axis0_is_dimension:
            self.unique_col_keys_std = self._distinct_keys(self.col_aliases_std, sort_fallback=True)
        else:
            self.unique_col_keys_std = []
        self.col_keys_for_cells_std = list(self.unique_col_keys_std)
        if self.axis1_is_crossjoin:
            self._prepare_axis1_crossjoin_tuples()

    def _prepare_axis1_crossjoin_tuples(self) -> None:
        row_aliases_cj = [alias for _, _, alias in self.row_dims]
        leaf_row_keys_cj = self._distinct_keys(row_aliases_cj, sort_fallback=False)
        if self.has_row_drill_structure and row_aliases_cj:
            unique_row_keys_cj = self._build_crossjoin_drilldown_rows(leaf_row_keys_cj)
        else:
            unique_row_keys_cj = leaf_row_keys_cj

        self.row_dim_comp_indices_cj = [
            i for i, comp in enumerate(self.row_crossjoin_components) if comp[0] == "dim"
        ]
        self.row_measures_comp_idx_cj = next(
            (i for i, comp in enumerate(self.row_crossjoin_components) if comp[0] == "measures"),
            0,
        )
        axis1_tuples_cj: list[tuple] = []
        has_measures_component = any(comp[0] == "measures" for comp in self.row_crossjoin_components)
        if has_measures_component:
            for dim_vals in unique_row_keys_cj:
                for measure_name in self.measure_names:
                    item: list[str | None] = []
                    dim_idx = 0
                    for comp in self.row_crossjoin_components:
                        if comp[0] == "measures":
                            item.append(measure_name)
                        else:
                            item.append(dim_vals[dim_idx])
                            dim_idx += 1
                    axis1_tuples_cj.append(tuple(item))
        else:
            for dim_vals in unique_row_keys_cj:
                item: list[str | None] = []
                dim_idx = 0
                for comp in self.row_crossjoin_components:
                    if comp[0] == "measures":
                        continue
                    item.append(dim_vals[dim_idx])
                    dim_idx += 1
                axis1_tuples_cj.append(tuple(item))
        self.axis1_tuples_cj = axis1_tuples_cj

    def _build_crossjoin_drilldown_rows(self, leaf_row_keys_cj: list[tuple[str, ...]]) -> list[tuple]:
        row_dim_groups = self.row_dim_groups
        if not row_dim_groups:
            return build_drilldown_row_tuples(
                leaf_row_keys_cj,
                len(self.row_dims),
                dim_defs=self.row_dims,
                drilldowns=self.row_drilldowns,
            )

        keep_target_for_group = len(row_dim_groups) > 1
        unique_row_keys: list[tuple] = []
        seen_row_keys: set[tuple] = set()
        for leaf_row_key in leaf_row_keys_cj:
            group_variants: list[list[tuple]] = []
            offset = 0
            for set_dims, set_drilldowns, set_has_drill in row_dim_groups:
                width = len(set_dims)
                group_leaf = leaf_row_key[offset : offset + width]
                offset += width
                if set_has_drill:
                    variants = build_drilldown_row_tuples(
                        [group_leaf],
                        width,
                        dim_defs=set_dims,
                        drilldowns=set_drilldowns,
                        keep_target_depth_for_exclusions=keep_target_for_group,
                    )
                else:
                    variants = [group_leaf]
                group_variants.append(variants)
            for combo in itertools.product(*group_variants):
                flat = tuple(v for part in combo for v in part)
                if flat in seen_row_keys:
                    continue
                seen_row_keys.add(flat)
                unique_row_keys.append(flat)
        return unique_row_keys

    def _emit_standard_axis0(self, axes: etree._Element) -> None:
        axis0 = etree.SubElement(axes, f"{{{self.ns}}}Axis")
        axis0.set("name", "Axis0")
        tuples0 = etree.SubElement(axis0, f"{{{self.ns}}}Tuples")
        if self.axis0_is_dimension:
            if self.col_has_all_only:
                tup_el = etree.SubElement(tuples0, f"{{{self.ns}}}Tuple")
                for dim_name, level_name, _ in self.col_dims:
                    self._emit_all_member(
                        tup_el,
                        dim_name,
                        level_name,
                        display_info=len(self.unique_col_keys_std),
                    )
                self.col_keys_for_cells_std = [None]
                return
            # Single-dimension DrilldownLevel({[All]}) with an explicit
            # measure slicer (WHERE [Measures].*) should include [All] and leaf
            # members so Excel renders Grand Total in single-value mode.
            if (
                len(self.col_dims) == 1
                and bool(self.col_drilldownlevels)
                and self.has_explicit_measure_slicer
            ):
                dim_name, level_name, _ = self.col_dims[0]
                all_tuple = etree.SubElement(tuples0, f"{{{self.ns}}}Tuple")
                self._emit_all_member(
                    all_tuple,
                    dim_name,
                    level_name,
                    display_info=len(self.unique_col_keys_std),
                )
                self.col_keys_for_cells_std = [None]
                for col_key in self.unique_col_keys_std:
                    tup_el = etree.SubElement(tuples0, f"{{{self.ns}}}Tuple")
                    self._emit_dim_member(tup_el, dim_name, level_name, col_key[0], lnum=1)
                    self.col_keys_for_cells_std.append(col_key)
                return
            if self.has_col_drilldown or (bool(self.col_drilldownlevels) and len(self.col_dims) > 1):
                drill_col_keys = build_column_drill_tuples(
                    self.unique_col_keys_std,
                    col_dims=self.col_dims,
                    col_drilldowns=self.col_drilldowns,
                    col_drilldownlevels=self.col_drilldownlevels,
                )
                for col_key in drill_col_keys:
                    tup_el = etree.SubElement(tuples0, f"{{{self.ns}}}Tuple")
                    for idx, (dim_name, level_name, _) in enumerate(self.col_dims):
                        value = col_key[idx]
                        if value is None:
                            self._emit_all_member(
                                tup_el,
                                dim_name,
                                level_name,
                                display_info=len(self.unique_col_keys_std),
                            )
                        else:
                            self._emit_dim_member(tup_el, dim_name, level_name, value, lnum=1)
                self.col_keys_for_cells_std = list(drill_col_keys)
                return
            for col_key in self.unique_col_keys_std:
                tup_el = etree.SubElement(tuples0, f"{{{self.ns}}}Tuple")
                for idx, (dim_name, level_name, _) in enumerate(self.col_dims):
                    self._emit_dim_member(tup_el, dim_name, level_name, col_key[idx], lnum=1)
            return

        for measure_name in self.measure_names:
            tup_el = etree.SubElement(tuples0, f"{{{self.ns}}}Tuple")
            self._emit_measure_member(tup_el, measure_name)

    def _emit_standard_axis1(self, axes: etree._Element) -> None:
        if self.axis1_is_crossjoin:
            axis1 = etree.SubElement(axes, f"{{{self.ns}}}Axis")
            axis1.set("name", "Axis1")
            tuples1 = etree.SubElement(axis1, f"{{{self.ns}}}Tuples")
            for row_tuple in self.axis1_tuples_cj:
                tup_el = etree.SubElement(tuples1, f"{{{self.ns}}}Tuple")
                for idx, comp in enumerate(self.row_crossjoin_components):
                    if comp[0] == "measures":
                        self._emit_measure_member(tup_el, row_tuple[idx])
                    else:
                        _, dim_name, level_name, _ = comp
                        val = row_tuple[idx]
                        if val is None:
                            self._emit_all_member(tup_el, dim_name, level_name)
                        else:
                            self._emit_dim_member(tup_el, dim_name, level_name, val)
            return

        if self.axis1_is_measures_only:
            axis1 = etree.SubElement(axes, f"{{{self.ns}}}Axis")
            axis1.set("name", "Axis1")
            tuples1 = etree.SubElement(axis1, f"{{{self.ns}}}Tuples")
            for measure_name in self.measure_names:
                tup_el = etree.SubElement(tuples1, f"{{{self.ns}}}Tuple")
                self._emit_measure_member(tup_el, measure_name)
            return

        if not self.row_dims:
            return
        std_row_keys = self._distinct_keys(self.row_aliases_std, sort_fallback=True)
        if self.row_has_all_only:
            row_tuples = [(None,) * len(self.row_dims)]
        elif self.has_row_drill_structure:
            self.drilldown_row_tuples_std = build_drilldown_row_tuples(
                std_row_keys,
                len(self.row_dims),
                dim_defs=self.row_dims,
                drilldowns=self.row_drilldowns,
            )
            row_tuples = self.drilldown_row_tuples_std
        else:
            row_tuples = std_row_keys
        self._emit_axis1_row_tuples(axes, std_row_keys, row_tuples)

    def _build_slicer_axis(self, axes: etree._Element) -> None:
        slicer = _e(axes, self.ns, "Axis", name="SlicerAxis")
        slicer_tuples = _e(slicer, self.ns, "Tuples")
        if not self.slicer_hiers:
            return
        slicer_tuple = _e(slicer_tuples, self.ns, "Tuple")
        for _, hier in self.slicer_hiers:
            member = _e(slicer_tuple, self.ns, "Member", Hierarchy=hier)
            if hier == "[Measures]":
                default_measure = self.measure_names[0] if self.measure_names else "Measure"
                _e(member, self.ns, "UName", f"[Measures].[{default_measure}]")
                _e(member, self.ns, "Caption", default_measure)
                _e(member, self.ns, "LName", "[Measures].[MeasuresLevel]")
                _e(member, self.ns, "LNum", "0")
                _e(member, self.ns, "DisplayInfo", "0")
            else:
                _e(member, self.ns, "UName", f"{hier}.[All]")
                _e(member, self.ns, "Caption", "All")
                _e(member, self.ns, "LName", f"{hier}.[(All)]")
                _e(member, self.ns, "LNum", "0")
                _e(member, self.ns, "DisplayInfo", "0")

    def _build_cell_data(self, root: etree._Element) -> None:
        cell_props_upper = {p.upper() for p in self.cell_props}
        emit_value = "VALUE" in cell_props_upper
        emit_fmt = "FORMATTED_VALUE" in cell_props_upper or "FMTVALUE" in cell_props_upper
        # FORMAT_STRING is represented once via CellInfo/Default ("Standard"),
        # so per-cell <FormatString> elements are intentionally omitted.
        emit_fmtstr = False
        context_eval = MeasureContextEvaluator(
            handler=_BackendAccessor(self.deps),
            translated=self.translated,
            cube=self.cube,
            mdx_ast=self.mdx_ast,
            row_dims=self.row_dims,
            col_dims=self.col_dims,
        )
        cell_data = _e(root, self.ns, "CellData")
        capture_mode = self._captured_cell_values is not None
        self._batch_cache_lookup_fallbacks = 0
        self._emit_cell_fn = self._build_lxml_cell_emitter(cell_data, emit_value=emit_value, emit_fmt=emit_fmt)
        self._cell_fragment_renderer = self._build_cell_fragment_renderer(
            emit_value,
            emit_fmt,
        )
        self._cell_xml_parts = None if capture_mode else ([] if self._should_use_raw_cell_fragments() else None)
        try:
            if self.axis0_is_crossjoin:
                self._emit_crossjoin_cell_data(cell_data, context_eval, emit_value, emit_fmt, emit_fmtstr)
            elif self.axis0_is_dimension:
                self._emit_axis0_dimension_cell_data(cell_data, context_eval, emit_value, emit_fmt, emit_fmtstr)
            else:
                self._emit_measures_axis0_cell_data(cell_data, context_eval, emit_value, emit_fmt, emit_fmtstr)
        finally:
            parts = self._cell_xml_parts
            self._cell_xml_parts = None
            self._cell_fragment_renderer = None
            self._emit_cell_fn = None
            if (not capture_mode) and parts:
                ns_bytes = self.ns.encode("utf-8")
                wrapper = b"".join(
                    (
                        b'<m:Wrap xmlns:m="',
                        ns_bytes,
                        b'" xmlns:xsi="',
                        XSI_NS.encode("utf-8"),
                        b'" xmlns:xsd="',
                        XSD_NS.encode("utf-8"),
                        b'">',
                        b"".join(parts),
                        b"</m:Wrap>",
                    )
                )
                wrapper_el = etree.fromstring(wrapper)
                cell_data.extend(wrapper_el)
        if self._batch_cache_lookup_fallbacks:
            logger.debug(
                "Batch cache misses in _lookup_std_value triggered %d per-context fallback lookups",
                self._batch_cache_lookup_fallbacks,
            )

    def _should_use_raw_cell_fragments(self) -> bool:
        # LXML node allocation dominates on very large pivots.
        if self.axis0_is_crossjoin:
            row_count = len(self.axis1_row_tuples) if self.row_dims else 1
            estimated_cells = row_count * len(self.axis0_tuples)
            return estimated_cells >= 10_000
        if self.axis0_is_dimension:
            n_col = len(self.col_keys_for_cells_std)
            if self.axis1_is_measures_only:
                return (len(self.measure_names) * n_col) >= 10_000
            if self.axis1_is_crossjoin:
                return (len(self.axis1_tuples_cj) * n_col) >= 10_000
            if self.row_aliases_std:
                n_rows = len(self._distinct_keys(self.row_aliases_std, sort_fallback=True))
                return (n_rows * n_col) >= 10_000
            return n_col >= 10_000
        return (self._source_row_count * max(1, len(self.measure_cols))) >= 10_000

    def _should_use_raw_axis_fragments(self) -> bool:
        if os.getenv("PIV_RAW_AXIS_XML", "1").strip().lower() not in {"1", "true", "yes", "on"}:
            return False
        if self.dimension_properties and not self._supports_raw_dim_props():
            return False
        axis_members = 0
        if self.axis0_tuples and self.crossjoin_components:
            axis_members += len(self.axis0_tuples) * len(self.crossjoin_components)
        elif self.col_keys_for_cells_std and self.col_dims:
            axis_members += len(self.col_keys_for_cells_std) * len(self.col_dims)
        elif self.measure_names:
            axis_members += len(self.measure_names)

        if self.axis1_row_tuples and self.row_dims:
            axis_members += len(self.axis1_row_tuples) * len(self.row_dims)
        elif self.axis1_tuples_cj and self.row_crossjoin_components:
            axis_members += len(self.axis1_tuples_cj) * len(self.row_crossjoin_components)
        elif self.axis1_is_measures_only:
            axis_members += len(self.measure_names)
        return axis_members >= 5_000

    @staticmethod
    def _cell_xml_text(value: object) -> str:
        if isinstance(value, numbers.Number) and not isinstance(value, bool):
            return str(value)
        return xml_escape(str(value))

    def _cell_xml_bytes(self, value: object) -> bytes:
        cache = self._cell_xml_value_bytes_cache
        try:
            cache_key = (type(value), value)
            cached = cache.get(cache_key)
        except TypeError:
            cached = None
            cache_key = None
        if cached is not None:
            return cached
        if isinstance(value, numbers.Number) and not isinstance(value, bool):
            out = str(value).encode("ascii")
        else:
            out = xml_escape(str(value)).encode("utf-8")
        try:
            if cache_key is not None:
                if len(cache) >= _CELL_XML_VALUE_CACHE_MAX:
                    cache.clear()
                cache[cache_key] = out
        except TypeError:
            # Unhashable values are uncommon for measure cells; skip caching.
            pass
        return out

    def _ordinal_text(self, ordinal: int) -> str:
        cache = self._ordinal_text_cache
        if ordinal < len(cache):
            return cache[ordinal]
        start = len(cache)
        cache.extend(str(i) for i in range(start, ordinal + 1))
        return cache[ordinal]

    def _ordinal_bytes(self, ordinal: int) -> bytes:
        cache = self._ordinal_bytes_cache
        if ordinal < len(cache):
            return cache[ordinal]
        text_cache = self._ordinal_text_cache
        start = len(cache)
        if len(text_cache) <= ordinal:
            text_cache.extend(str(i) for i in range(len(text_cache), ordinal + 1))
        cache.extend(text_cache[i].encode("ascii") for i in range(start, ordinal + 1))
        return cache[ordinal]

    @staticmethod
    def _build_cell_fragment_renderer(emit_value: bool, emit_fmt: bool):
        if emit_value and emit_fmt:
            def render(ordinal_bytes: bytes, value_bytes: bytes, fmt_bytes: bytes) -> bytes:
                return b"".join(
                    (
                        b'<m:Cell CellOrdinal="',
                        ordinal_bytes,
                        b'"><m:Value xsi:type="xsd:double">',
                        value_bytes,
                        b"</m:Value><m:FmtValue>",
                        fmt_bytes,
                        b"</m:FmtValue></m:Cell>",
                    )
                )

            return render
        if emit_value:
            def render(ordinal_bytes: bytes, value_bytes: bytes, _fmt_bytes: bytes) -> bytes:
                return b"".join(
                    (
                        b'<m:Cell CellOrdinal="',
                        ordinal_bytes,
                        b'"><m:Value xsi:type="xsd:double">',
                        value_bytes,
                        b"</m:Value></m:Cell>",
                    )
                )

            return render
        if emit_fmt:
            def render(ordinal_bytes: bytes, _value_bytes: bytes, fmt_bytes: bytes) -> bytes:
                return b"".join(
                    (
                        b'<m:Cell CellOrdinal="',
                        ordinal_bytes,
                        b'"><m:FmtValue>',
                        fmt_bytes,
                        b"</m:FmtValue></m:Cell>",
                    )
                )

            return render

        def render(ordinal_bytes: bytes, _value_bytes: bytes, _fmt_bytes: bytes) -> bytes:
            return b"".join((b'<m:Cell CellOrdinal="', ordinal_bytes, b'"></m:Cell>'))

        return render

    def _build_lxml_cell_emitter(self, cell_data: etree._Element, *, emit_value: bool, emit_fmt: bool):
        if emit_value and emit_fmt:
            def emit(ordinal_text: str, value_text: str, fmt_text: str) -> None:
                cell = etree.SubElement(cell_data, self._tag_cell)
                cell.set("CellOrdinal", ordinal_text)
                value_el = etree.SubElement(cell, self._tag_value)
                value_el.text = value_text
                value_el.set(self._xsi_type_attr, "xsd:double")
                fmt_el = etree.SubElement(cell, self._tag_fmt_value)
                fmt_el.text = fmt_text

            return emit
        if emit_value:
            def emit(ordinal_text: str, value_text: str, _fmt_text: str) -> None:
                cell = etree.SubElement(cell_data, self._tag_cell)
                cell.set("CellOrdinal", ordinal_text)
                value_el = etree.SubElement(cell, self._tag_value)
                value_el.text = value_text
                value_el.set(self._xsi_type_attr, "xsd:double")

            return emit
        if emit_fmt:
            def emit(ordinal_text: str, _value_text: str, fmt_text: str) -> None:
                cell = etree.SubElement(cell_data, self._tag_cell)
                cell.set("CellOrdinal", ordinal_text)
                fmt_el = etree.SubElement(cell, self._tag_fmt_value)
                fmt_el.text = fmt_text

            return emit

        def emit(ordinal_text: str, _value_text: str, _fmt_text: str) -> None:
            cell = etree.SubElement(cell_data, self._tag_cell)
            cell.set("CellOrdinal", ordinal_text)

        return emit

    def _emit_cell(
        self,
        cell_data: etree._Element,
        ordinal: int,
        value: object,
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
        *,
        fmt_value: object | None = None,
    ) -> None:
        if self._captured_cell_values is not None:
            self._captured_cell_values[ordinal] = value
            return
        if self._cell_xml_parts is not None:
            ordinal_bytes = self._ordinal_bytes(ordinal)
            value_bytes = b""
            fmt_bytes = b""
            if emit_value:
                value_bytes = self._cell_xml_bytes(value)
            if emit_fmt:
                if fmt_value is None:
                    fmt_bytes = value_bytes if emit_value else self._cell_xml_bytes(value)
                else:
                    fmt_bytes = self._cell_xml_bytes(fmt_value)
            render = self._cell_fragment_renderer
            if render is None:
                render = self._build_cell_fragment_renderer(emit_value, emit_fmt)
                self._cell_fragment_renderer = render
            self._cell_xml_parts.append(render(ordinal_bytes, value_bytes, fmt_bytes))
            return

        ordinal_text = self._ordinal_text(ordinal)
        value_text = ""
        fmt_text = ""
        if emit_value:
            value_text = self._cell_xml_text(value)
        if emit_fmt:
            if fmt_value is None:
                fmt_text = value_text if emit_value else self._cell_xml_text(value)
            else:
                fmt_text = self._cell_xml_text(fmt_value)
        emit_cell_fn = self._emit_cell_fn
        if emit_cell_fn is None:
            emit_cell_fn = self._build_lxml_cell_emitter(cell_data, emit_value=emit_value, emit_fmt=emit_fmt)
        emit_cell_fn(ordinal_text, value_text, fmt_text)

    def _emit_presence_axis0_dimension_cells(
        self,
        cell_data: etree._Element,
        *,
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
    ) -> None:
        n_col = len(self.col_keys_for_cells_std)
        if self.axis1_is_measures_only:
            row_count = len(self.measure_names)
        elif self.axis1_is_crossjoin:
            row_count = len(self.axis1_tuples_cj)
        elif self.row_aliases_std:
            row_count = len(self._distinct_keys(self.row_aliases_std, sort_fallback=True))
        else:
            row_count = 1

        for row_idx in range(row_count):
            base = row_idx * n_col
            for col_idx in range(n_col):
                self._emit_cell(
                    cell_data,
                    base + col_idx,
                    1,
                    emit_value,
                    emit_fmt,
                    emit_fmtstr,
                )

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

    def _emit_crossjoin_cell_data(
        self,
        cell_data: etree._Element,
        context_eval: MeasureContextEvaluator,
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
    ) -> None:
        measure_name_to_col = dict(zip(self.measure_names, self.measure_cols))
        agg_by_col = measure_agg_by_col(self.cube, self.translated, self.measure_cols)
        axis0_size = len(self.axis0_tuples)
        row_tuples_for_cells = self.axis1_row_tuples if self.row_dims else [()]
        row_contexts = [
            self._normalize_context_tuple(tuple(row_key), len(self.row_dims))
            for row_key in row_tuples_for_cells
        ]
        col_dim_contexts = [
            self._normalize_context_tuple(
                tuple(axis_tuple[i] for i in self.dim_comp_indices),
                len(self.col_dims),
            )
            for axis_tuple in self.axis0_tuples
        ]
        wildcard_row_indices = {idx for idx, rk in enumerate(row_contexts) if any(part is None for part in rk)}
        wildcard_col_indices = {idx for idx, ck in enumerate(col_dim_contexts) if any(part is None for part in ck)}
        wildcard_row_contexts = [row_contexts[idx] for idx in wildcard_row_indices]
        wildcard_col_contexts = [col_dim_contexts[idx] for idx in wildcard_col_indices]
        batch_values: dict[tuple[str, tuple, tuple], object] | None = {}
        if wildcard_row_contexts or wildcard_col_contexts:
            if wildcard_row_contexts and wildcard_col_contexts:
                batch_rows = self._ordered_unique(row_contexts)
                batch_cols = self._ordered_unique(col_dim_contexts)
            elif wildcard_col_contexts:
                batch_rows = self._ordered_unique(row_contexts)
                batch_cols = self._ordered_unique(wildcard_col_contexts)
            else:
                batch_rows = self._ordered_unique(wildcard_row_contexts)
                batch_cols = self._ordered_unique(col_dim_contexts)
            batch_values = context_eval.batch_values_for_matrix(
                measure_aliases=self.measure_cols,
                row_tuples=batch_rows,
                col_tuples=batch_cols,
            )

        if (
            self._crossjoin_order_aligned_enabled
            and (not wildcard_row_indices)
            and (not wildcard_col_indices)
        ):
            aligned_emitted = self._emit_crossjoin_cell_data_order_aligned(
                cell_data=cell_data,
                row_tuples_for_cells=row_tuples_for_cells,
                col_dim_contexts=col_dim_contexts,
                axis0_size=axis0_size,
                measure_name_to_col=measure_name_to_col,
                emit_value=emit_value,
                emit_fmt=emit_fmt,
                emit_fmtstr=emit_fmtstr,
            )
            if aligned_emitted:
                return
            # Fallback to hash lookup if strict order-aligned requirements are not met.
            self._crossjoin_order_aligned_enabled = False
            self.row_lookup = self._build_measure_lookup(
                col_aliases=[alias for _dim, _level, alias in self.col_dims],
                row_aliases=[alias for _dim, _level, alias in self.row_dims],
                row_key_first=True,
            )

        if (not wildcard_row_indices) and (not wildcard_col_indices):
            if self._emit_crossjoin_sparse_from_lookup(
                cell_data=cell_data,
                row_tuples_for_cells=row_tuples_for_cells,
                col_dim_contexts=col_dim_contexts,
                axis0_size=axis0_size,
                measure_name_to_col=measure_name_to_col,
                emit_value=emit_value,
                emit_fmt=emit_fmt,
                emit_fmtstr=emit_fmtstr,
            ):
                return

        for row_idx, row_key in enumerate(row_tuples_for_cells):
            row_context = row_contexts[row_idx]
            for axis_idx, axis_tuple in enumerate(self.axis0_tuples):
                ordinal = row_idx * axis0_size + axis_idx
                measure_name = axis_tuple[self.measures_comp_idx]
                col_context = col_dim_contexts[axis_idx]
                measure_col = measure_name_to_col[measure_name]
                fmt_value = None
                if (axis_idx in wildcard_col_indices) or (row_idx in wildcard_row_indices):
                    if batch_values is not None:
                        value = batch_values.get((measure_col, row_context, col_context), _MISSING)
                        if value is _MISSING:
                            agg_name = agg_by_col.get(measure_col, "sum")
                            value = 0 if agg_name in {"count", "distinctcount"} else None
                    else:
                        value = context_eval.value(measure_col, row_key, col_context)
                else:
                    value = self.row_lookup.get_value((row_key, col_context), measure_col)
                    fmt_value = self.row_lookup.get_fmt_value((row_key, col_context), measure_col)
                if value is not None:
                    self._emit_cell(
                        cell_data,
                        ordinal,
                        value,
                        emit_value,
                        emit_fmt,
                        emit_fmtstr,
                        fmt_value=fmt_value,
                    )

    def _emit_crossjoin_sparse_from_lookup(
        self,
        *,
        cell_data: etree._Element,
        row_tuples_for_cells: list[tuple],
        col_dim_contexts: list[tuple],
        axis0_size: int,
        measure_name_to_col: dict[str, str],
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
    ) -> bool:
        if not self.row_lookup.index_by_key:
            return False

        row_idx_by_key = {row_key: idx for idx, row_key in enumerate(row_tuples_for_cells)}
        axis_specs_by_col: dict[tuple, list[tuple[int, str]]] = defaultdict(list)
        for axis_idx, axis_tuple in enumerate(self.axis0_tuples):
            measure_name = axis_tuple[self.measures_comp_idx]
            measure_col = measure_name_to_col.get(measure_name)
            if not measure_col:
                continue
            axis_specs_by_col[col_dim_contexts[axis_idx]].append((axis_idx, measure_col))

        if not axis_specs_by_col:
            return False

        measure_lists = self.row_lookup.measure_lists
        fmt_lists = self.row_lookup.fmt_lists
        for (row_key, col_key), source_idx in self.row_lookup.index_by_key.items():
            row_idx = row_idx_by_key.get(row_key)
            if row_idx is None:
                continue
            axis_specs = axis_specs_by_col.get(col_key)
            if not axis_specs:
                continue
            base_ordinal = row_idx * axis0_size
            for axis_idx, measure_col in axis_specs:
                values = measure_lists.get(measure_col)
                if values is None:
                    continue
                value = values[source_idx]
                if value is None:
                    continue
                fmt_value = None
                fmt_values = fmt_lists.get(measure_col)
                if fmt_values is not None:
                    fmt_value = fmt_values[source_idx]
                self._emit_cell(
                    cell_data,
                    base_ordinal + axis_idx,
                    value,
                    emit_value,
                    emit_fmt,
                    emit_fmtstr,
                    fmt_value=fmt_value,
                )
        return True

    def _emit_crossjoin_cell_data_order_aligned(
        self,
        *,
        cell_data: etree._Element,
        row_tuples_for_cells: list[tuple],
        col_dim_contexts: list[tuple],
        axis0_size: int,
        measure_name_to_col: dict[str, str],
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
    ) -> bool:
        col_aliases = [alias for _dim, _level, alias in self.col_dims]
        row_aliases = [alias for _dim, _level, alias in self.row_dims]
        source_count = self._source_row_count
        if source_count == 0:
            return True
        col_lists = [self._column_values_text(alias) for alias in col_aliases]
        row_lists = [self._column_values_text(alias) for alias in row_aliases] if row_aliases else []
        source_col_keys = list(zip(*col_lists)) if col_lists else [tuple()] * source_count
        source_row_keys = list(zip(*row_lists)) if row_lists else [tuple()] * source_count
        if len(source_col_keys) != source_count or len(source_row_keys) != source_count:
            return False

        for idx in range(1, source_count):
            prev = (source_row_keys[idx - 1], source_col_keys[idx - 1])
            curr = (source_row_keys[idx], source_col_keys[idx])
            if prev > curr:
                return False

        for idx in range(1, len(col_dim_contexts)):
            if col_dim_contexts[idx - 1] > col_dim_contexts[idx]:
                return False

        measure_lists = self.row_lookup.measure_lists
        source_idx = 0
        for row_idx, row_key in enumerate(row_tuples_for_cells):
            for axis_idx, axis_tuple in enumerate(self.axis0_tuples):
                ordinal = row_idx * axis0_size + axis_idx
                target_col = col_dim_contexts[axis_idx]
                target_pair = (row_key, target_col)
                while source_idx < source_count and (source_row_keys[source_idx], source_col_keys[source_idx]) < target_pair:
                    source_idx += 1
                if source_idx >= source_count:
                    return True
                if (source_row_keys[source_idx], source_col_keys[source_idx]) != target_pair:
                    continue
                measure_name = axis_tuple[self.measures_comp_idx]
                measure_col = measure_name_to_col.get(measure_name)
                if not measure_col:
                    continue
                values = measure_lists.get(measure_col)
                if values is None:
                    continue
                value = values[source_idx]
                if value is None:
                    continue
                fmt_value = None
                fmt_values = self.row_lookup.fmt_lists.get(measure_col)
                if fmt_values is not None:
                    fmt_value = fmt_values[source_idx]
                self._emit_cell(
                    cell_data,
                    ordinal,
                    value,
                    emit_value,
                    emit_fmt,
                    emit_fmtstr,
                    fmt_value=fmt_value,
                )
        return True

    def _emit_axis0_dimension_cell_data(
        self,
        cell_data: etree._Element,
        context_eval: MeasureContextEvaluator,
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
    ) -> None:
        if bool(getattr(self.translated, "presence_mode", False)):
            self._emit_presence_axis0_dimension_cells(
                cell_data, emit_value=emit_value, emit_fmt=emit_fmt, emit_fmtstr=emit_fmtstr
            )
            return

        std_row_lookup = self._build_measure_lookup(
            col_aliases=self.col_aliases_std,
            row_aliases=self.row_aliases_std,
            row_key_first=False,
        )

        n_col = len(self.col_keys_for_cells_std)
        measure_name_to_col = dict(zip(self.measure_names, self.measure_cols))
        agg_by_col = measure_agg_by_col(self.cube, self.translated, self.measure_cols)
        all_col_contexts = self._normalized_unique_contexts(
            (tuple(col_key) for col_key in self.col_keys_for_cells_std if isinstance(col_key, tuple)),
            len(self.col_dims),
            cache_key="axis0_all_col_contexts",
        )
        wildcard_col_contexts = [ck for ck in all_col_contexts if any(part is None for part in ck)]
        wildcard_col_indices = {
            idx
            for idx, col_key in enumerate(self.col_keys_for_cells_std)
            if isinstance(col_key, tuple) and any(part is None for part in col_key)
        }
        col_norm_context_by_key = {
            tuple(col_key): self._normalize_context_tuple(tuple(col_key), len(self.col_dims))
            for col_key in self._ordered_unique(
                col_key for col_key in self.col_keys_for_cells_std if isinstance(col_key, tuple)
            )
        }

        if self.axis1_is_measures_only:
            row_contexts = [()]
            norm_row_context = self._normalize_context_tuple(tuple(), len(self.row_dims))
            batch_cache: dict[tuple[str, tuple, tuple], object] | None = None
            if wildcard_col_contexts:
                batch_cache = context_eval.batch_values_for_matrix(
                    measure_aliases=self.measure_cols,
                    row_tuples=row_contexts,
                    col_tuples=wildcard_col_contexts,
                )
            else:
                if self._emit_axis0_measures_only_sparse_from_lookup(
                    cell_data=cell_data,
                    std_row_lookup=std_row_lookup,
                    n_col=n_col,
                    measure_name_to_col=measure_name_to_col,
                    emit_value=emit_value,
                    emit_fmt=emit_fmt,
                    emit_fmtstr=emit_fmtstr,
                ):
                    return
            for measure_idx, measure_name in enumerate(self.measure_names):
                measure_col = measure_name_to_col.get(measure_name)
                for col_idx, col_key in enumerate(self.col_keys_for_cells_std):
                    ordinal = measure_idx * n_col + col_idx
                    value = self._lookup_std_value(
                        col_key,
                        (),
                        measure_col,
                        col_norm_context_by_key.get(col_key) if isinstance(col_key, tuple) else None,
                        norm_row_context,
                        col_idx in wildcard_col_indices,
                        False,
                        std_row_lookup,
                        agg_by_col,
                        context_eval,
                        None,
                        batch_cache,
                    )
                    if value is not None:
                        self._emit_cell(cell_data, ordinal, value, emit_value, emit_fmt, emit_fmtstr)
            return

        if self.axis1_is_crossjoin:
            row_contexts = self._normalized_unique_contexts(
                (
                    tuple(row_tuple[i] for i in self.row_dim_comp_indices_cj)
                    for row_tuple in self.axis1_tuples_cj
                ),
                len(self.row_dims),
                cache_key="axis0_axis1_cj_row_contexts",
            )
            row_norm_context_by_key = {
                tuple(row_key): self._normalize_context_tuple(tuple(row_key), len(self.row_dims))
                for row_key in self._ordered_unique(
                    tuple(row_tuple[i] for i in self.row_dim_comp_indices_cj)
                    for row_tuple in self.axis1_tuples_cj
                )
            }
            wildcard_row_contexts = [rk for rk in row_contexts if any(part is None for part in rk)]
            wildcard_row_keys = {
                tuple(row_tuple[i] for i in self.row_dim_comp_indices_cj)
                for row_tuple in self.axis1_tuples_cj
                if any(part is None for part in tuple(row_tuple[i] for i in self.row_dim_comp_indices_cj))
            }
            measure_aliases = self._ordered_unique(
                measure_name_to_col.get(row_tuple[self.row_measures_comp_idx_cj])
                for row_tuple in self.axis1_tuples_cj
                if measure_name_to_col.get(row_tuple[self.row_measures_comp_idx_cj])
            )
            batch_cache: dict[tuple[str, tuple, tuple], object] | None = None
            if wildcard_col_contexts or wildcard_row_contexts:
                if wildcard_col_contexts and wildcard_row_contexts:
                    batch_rows = row_contexts
                    batch_cols = all_col_contexts
                elif wildcard_col_contexts:
                    batch_rows = row_contexts
                    batch_cols = wildcard_col_contexts
                else:
                    batch_rows = wildcard_row_contexts
                    batch_cols = all_col_contexts
                batch_cache = context_eval.batch_values_for_matrix(
                    measure_aliases=measure_aliases,
                    row_tuples=batch_rows,
                    col_tuples=batch_cols,
                )
            else:
                if self._emit_axis0_crossjoin_sparse_from_lookup(
                    cell_data=cell_data,
                    std_row_lookup=std_row_lookup,
                    n_col=n_col,
                    measure_name_to_col=measure_name_to_col,
                    emit_value=emit_value,
                    emit_fmt=emit_fmt,
                    emit_fmtstr=emit_fmtstr,
                ):
                    return
            for axis1_idx, row_tuple in enumerate(self.axis1_tuples_cj):
                measure_name = row_tuple[self.row_measures_comp_idx_cj]
                row_dim_vals = tuple(row_tuple[i] for i in self.row_dim_comp_indices_cj)
                measure_col = measure_name_to_col.get(measure_name)
                for col_idx, col_key in enumerate(self.col_keys_for_cells_std):
                    ordinal = axis1_idx * n_col + col_idx
                    value = self._lookup_std_value(
                        col_key,
                        row_dim_vals,
                        measure_col,
                        col_norm_context_by_key.get(col_key) if isinstance(col_key, tuple) else None,
                        row_norm_context_by_key.get(row_dim_vals),
                        col_idx in wildcard_col_indices,
                        row_dim_vals in wildcard_row_keys,
                        std_row_lookup,
                        agg_by_col,
                        context_eval,
                        None,
                        batch_cache,
                    )
                    if value is not None:
                        self._emit_cell(cell_data, ordinal, value, emit_value, emit_fmt, emit_fmtstr)
            return

        unique_row_keys = (
            self._distinct_keys(self.row_aliases_std, sort_fallback=True)
            if self.row_aliases_std
            else [()]
        )
        measure_col = self.measure_cols[0] if self.measure_cols else None
        prefix_cache = self._build_prefix_measure_cache(
            std_row_lookup=std_row_lookup,
            measure_col=measure_col,
            agg_by_col=agg_by_col,
        )
        row_contexts = self._normalized_unique_contexts(
            (tuple(row_key) for row_key in unique_row_keys),
            len(self.row_dims),
            cache_key="axis0_unique_row_contexts",
        )
        row_norm_context_by_key = {
            tuple(row_key): self._normalize_context_tuple(tuple(row_key), len(self.row_dims))
            for row_key in unique_row_keys
        }
        wildcard_row_contexts = [rk for rk in row_contexts if any(part is None for part in rk)]
        wildcard_row_keys = {
            tuple(row_key)
            for row_key in unique_row_keys
            if any(part is None for part in row_key)
        }
        wildcard_col_keys = {
            tuple(col_key)
            for col_key in self.col_keys_for_cells_std
            if isinstance(col_key, tuple) and any(part is None for part in col_key)
        }
        if logger.isEnabledFor(logging.DEBUG):
            logger.debug(
                "Axis0 standard sparse decision: rows=%d cols=%d wildcard_rows=%d wildcard_cols=%d",
                len(unique_row_keys),
                n_col,
                len(wildcard_row_keys),
                len(wildcard_col_indices),
            )
        batch_cache: dict[tuple[str, tuple, tuple], object] | None = None
        sparse_emitted_non_wildcards = False
        if measure_col and (wildcard_col_contexts or wildcard_row_contexts):
            if wildcard_col_contexts and wildcard_row_contexts:
                batch_rows = row_contexts
                batch_cols = all_col_contexts
            elif wildcard_col_contexts:
                batch_rows = row_contexts
                batch_cols = wildcard_col_contexts
            else:
                batch_rows = wildcard_row_contexts
                batch_cols = all_col_contexts
            batch_cache = context_eval.batch_values_for_matrix(
                measure_aliases=[measure_col],
                row_tuples=batch_rows,
                col_tuples=batch_cols,
            )
            sparse_emitted_non_wildcards = self._emit_axis0_standard_sparse_from_lookup(
                cell_data=cell_data,
                std_row_lookup=std_row_lookup,
                n_col=n_col,
                unique_row_keys=unique_row_keys,
                measure_col=measure_col,
                emit_value=emit_value,
                emit_fmt=emit_fmt,
                emit_fmtstr=emit_fmtstr,
                skip_row_keys=wildcard_row_keys or None,
                skip_col_keys=wildcard_col_keys or None,
            )
            if logger.isEnabledFor(logging.DEBUG):
                logger.debug(
                    "Axis0 standard sparse hybrid status: %s",
                    "used" if sparse_emitted_non_wildcards else "not available",
                )
            if sparse_emitted_non_wildcards:
                wildcard_row_items = [
                    (row_idx, row_key)
                    for row_idx, row_key in enumerate(unique_row_keys)
                    if row_key in wildcard_row_keys
                ]
                wildcard_col_items = [
                    (col_idx, self.col_keys_for_cells_std[col_idx])
                    for col_idx in sorted(wildcard_col_indices)
                ]

                if wildcard_row_items:
                    for row_idx, row_key in wildcard_row_items:
                        norm_row_key = row_norm_context_by_key.get(row_key)
                        for col_idx, col_key in enumerate(self.col_keys_for_cells_std):
                            ordinal = row_idx * n_col + col_idx
                            value = self._lookup_std_value(
                                col_key,
                                row_key,
                                measure_col,
                                col_norm_context_by_key.get(col_key) if isinstance(col_key, tuple) else None,
                                norm_row_key,
                                col_idx in wildcard_col_indices,
                                True,
                                std_row_lookup,
                                agg_by_col,
                                context_eval,
                                prefix_cache,
                                batch_cache,
                            )
                            if value is not None:
                                self._emit_cell(cell_data, ordinal, value, emit_value, emit_fmt, emit_fmtstr)

                if wildcard_col_items:
                    if wildcard_row_items:
                        non_wild_row_items = [
                            (row_idx, row_key)
                            for row_idx, row_key in enumerate(unique_row_keys)
                            if row_key not in wildcard_row_keys
                        ]
                    else:
                        non_wild_row_items = list(enumerate(unique_row_keys))
                    for row_idx, row_key in non_wild_row_items:
                        norm_row_key = row_norm_context_by_key.get(row_key)
                        for col_idx, col_key in wildcard_col_items:
                            ordinal = row_idx * n_col + col_idx
                            value = self._lookup_std_value(
                                col_key,
                                row_key,
                                measure_col,
                                col_norm_context_by_key.get(col_key) if isinstance(col_key, tuple) else None,
                                norm_row_key,
                                True,
                                False,
                                std_row_lookup,
                                agg_by_col,
                                context_eval,
                                prefix_cache,
                                batch_cache,
                            )
                            if value is not None:
                                self._emit_cell(cell_data, ordinal, value, emit_value, emit_fmt, emit_fmtstr)
                return
        elif measure_col:
            if self._emit_axis0_standard_sparse_from_lookup(
                cell_data=cell_data,
                std_row_lookup=std_row_lookup,
                n_col=n_col,
                unique_row_keys=unique_row_keys,
                measure_col=measure_col,
                emit_value=emit_value,
                emit_fmt=emit_fmt,
                emit_fmtstr=emit_fmtstr,
            ):
                if logger.isEnabledFor(logging.DEBUG):
                    logger.debug("Axis0 standard sparse path used for full matrix")
                return
            if logger.isEnabledFor(logging.DEBUG):
                logger.debug("Axis0 standard sparse path unavailable; falling back to full matrix loop")
        elif logger.isEnabledFor(logging.DEBUG):
            logger.debug("Axis0 standard sparse path unavailable: missing measure column")
        for row_idx, row_key in enumerate(unique_row_keys):
            for col_idx, col_key in enumerate(self.col_keys_for_cells_std):
                ordinal = row_idx * n_col + col_idx
                value = self._lookup_std_value(
                    col_key,
                    row_key,
                    measure_col,
                    col_norm_context_by_key.get(col_key) if isinstance(col_key, tuple) else None,
                    row_norm_context_by_key.get(row_key),
                    col_idx in wildcard_col_indices,
                    row_key in wildcard_row_keys,
                    std_row_lookup,
                    agg_by_col,
                    context_eval,
                    prefix_cache,
                    batch_cache,
                )
                if value is not None:
                    self._emit_cell(cell_data, ordinal, value, emit_value, emit_fmt, emit_fmtstr)

    def _emit_axis0_measures_only_sparse_from_lookup(
        self,
        *,
        cell_data: etree._Element,
        std_row_lookup: _MeasureLookup,
        n_col: int,
        measure_name_to_col: dict[str, str],
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
    ) -> bool:
        if not std_row_lookup.index_by_key:
            return False
        if any(not isinstance(col_key, tuple) for col_key in self.col_keys_for_cells_std):
            return False
        col_idx_by_key = {
            col_key: idx
            for idx, col_key in enumerate(self.col_keys_for_cells_std)
            if isinstance(col_key, tuple)
        }
        if not col_idx_by_key:
            return False

        for (col_key, row_key), source_idx in std_row_lookup.index_by_key.items():
            if row_key:
                continue
            col_idx = col_idx_by_key.get(col_key)
            if col_idx is None:
                continue
            for measure_idx, measure_name in enumerate(self.measure_names):
                measure_col = measure_name_to_col.get(measure_name)
                if not measure_col:
                    continue
                values = std_row_lookup.measure_lists.get(measure_col)
                if values is None:
                    continue
                value = values[source_idx]
                if value is None:
                    continue
                fmt_value = None
                fmt_values = std_row_lookup.fmt_lists.get(measure_col)
                if fmt_values is not None:
                    fmt_value = fmt_values[source_idx]
                self._emit_cell(
                    cell_data,
                    measure_idx * n_col + col_idx,
                    value,
                    emit_value,
                    emit_fmt,
                    emit_fmtstr,
                    fmt_value=fmt_value,
                )
        return True

    def _emit_axis0_crossjoin_sparse_from_lookup(
        self,
        *,
        cell_data: etree._Element,
        std_row_lookup: _MeasureLookup,
        n_col: int,
        measure_name_to_col: dict[str, str],
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
    ) -> bool:
        if not std_row_lookup.index_by_key:
            return False
        if any(not isinstance(col_key, tuple) for col_key in self.col_keys_for_cells_std):
            return False
        col_idx_by_key = {
            col_key: idx
            for idx, col_key in enumerate(self.col_keys_for_cells_std)
            if isinstance(col_key, tuple)
        }
        if not col_idx_by_key:
            return False

        row_specs_by_context: dict[tuple, list[tuple[int, str]]] = defaultdict(list)
        for axis1_idx, row_tuple in enumerate(self.axis1_tuples_cj):
            measure_name = row_tuple[self.row_measures_comp_idx_cj]
            measure_col = measure_name_to_col.get(measure_name)
            if not measure_col:
                continue
            row_dim_vals = tuple(row_tuple[i] for i in self.row_dim_comp_indices_cj)
            row_specs_by_context[row_dim_vals].append((axis1_idx, measure_col))
        if not row_specs_by_context:
            return False

        for (col_key, row_key), source_idx in std_row_lookup.index_by_key.items():
            col_idx = col_idx_by_key.get(col_key)
            if col_idx is None:
                continue
            row_specs = row_specs_by_context.get(row_key)
            if not row_specs:
                continue
            for axis1_idx, measure_col in row_specs:
                values = std_row_lookup.measure_lists.get(measure_col)
                if values is None:
                    continue
                value = values[source_idx]
                if value is None:
                    continue
                fmt_value = None
                fmt_values = std_row_lookup.fmt_lists.get(measure_col)
                if fmt_values is not None:
                    fmt_value = fmt_values[source_idx]
                self._emit_cell(
                    cell_data,
                    axis1_idx * n_col + col_idx,
                    value,
                    emit_value,
                    emit_fmt,
                    emit_fmtstr,
                    fmt_value=fmt_value,
                )
        return True

    def _emit_axis0_standard_sparse_from_lookup(
        self,
        *,
        cell_data: etree._Element,
        std_row_lookup: _MeasureLookup,
        n_col: int,
        unique_row_keys: list[tuple],
        measure_col: str,
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
        skip_row_keys: set[tuple] | None = None,
        skip_col_keys: set[tuple] | None = None,
    ) -> bool:
        if not std_row_lookup.index_by_key:
            return False
        if any(not isinstance(col_key, tuple) for col_key in self.col_keys_for_cells_std):
            return False
        row_idx_by_key = {row_key: idx for idx, row_key in enumerate(unique_row_keys)}
        col_idx_by_key = {
            col_key: idx
            for idx, col_key in enumerate(self.col_keys_for_cells_std)
            if isinstance(col_key, tuple)
        }
        if not row_idx_by_key or not col_idx_by_key:
            return False

        values = std_row_lookup.measure_lists.get(measure_col)
        if values is None:
            return False
        fmt_values = std_row_lookup.fmt_lists.get(measure_col)
        inline_raw_fragments = (
            self._cell_xml_parts is not None
            and self._captured_cell_values is None
            and not emit_fmtstr
        )
        for (col_key, row_key), source_idx in std_row_lookup.index_by_key.items():
            if skip_row_keys and row_key in skip_row_keys:
                continue
            if skip_col_keys and col_key in skip_col_keys:
                continue
            row_idx = row_idx_by_key.get(row_key)
            if row_idx is None:
                continue
            col_idx = col_idx_by_key.get(col_key)
            if col_idx is None:
                continue
            value = values[source_idx]
            if value is None:
                continue

            ordinal = row_idx * n_col + col_idx
            if inline_raw_fragments:
                parts = self._cell_xml_parts
                if parts is not None:
                    render = self._cell_fragment_renderer
                    if render is None:
                        render = self._build_cell_fragment_renderer(emit_value, emit_fmt)
                        self._cell_fragment_renderer = render
                    ordinal_bytes = self._ordinal_bytes(ordinal)
                    value_bytes = b""
                    fmt_bytes = b""
                    if emit_value:
                        value_bytes = self._cell_xml_bytes(value)
                    if emit_fmt:
                        if fmt_values is not None:
                            fmt_value = fmt_values[source_idx]
                        else:
                            fmt_value = None
                        if fmt_value is None:
                            fmt_bytes = value_bytes if emit_value else self._cell_xml_bytes(value)
                        else:
                            fmt_bytes = self._cell_xml_bytes(fmt_value)
                    parts.append(render(ordinal_bytes, value_bytes, fmt_bytes))
                    continue

            fmt_value = None
            if fmt_values is not None:
                fmt_value = fmt_values[source_idx]
            self._emit_cell(
                cell_data,
                ordinal,
                value,
                emit_value,
                emit_fmt,
                emit_fmtstr,
                fmt_value=fmt_value,
            )
        return True

    def _build_prefix_measure_cache(
        self,
        *,
        std_row_lookup: _MeasureLookup,
        measure_col: str | None,
        agg_by_col: dict[str, str],
    ) -> dict[tuple, float] | None:
        # Fast path for subtotal tuples like (A, None, None): aggregate once in memory
        # instead of issuing one SQL query per subtotal context.
        if not measure_col or self.row_aliases_std:
            return None
        agg_name = agg_by_col.get(measure_col, "sum")
        if agg_name not in {"sum", "count", "min", "max", "product"}:
            return None
        if not self.col_dims:
            return None

        key_len = len(self.col_dims)
        states: dict[tuple, object] = {}
        measure_values = std_row_lookup.measure_lists.get(measure_col)
        if measure_values is None:
            return None
        for ck_key, row_idx in std_row_lookup.index_by_col_key_no_row.items():
            raw = measure_values[row_idx]
            if raw is None:
                continue
            try:
                num = float(raw)
            except Exception:
                continue
            for depth in range(key_len + 1):
                key = ck_key[:depth] + self._none_suffix(key_len - depth)
                if agg_name in {"sum", "count"}:
                    states[key] = float(states.get(key, 0.0)) + num
                elif agg_name == "min":
                    prev = states.get(key)
                    states[key] = num if prev is None else min(float(prev), num)
                elif agg_name == "max":
                    prev = states.get(key)
                    states[key] = num if prev is None else max(float(prev), num)
                elif agg_name == "product":
                    states[key] = float(states.get(key, 1.0)) * num

        return {k: float(v) for k, v in states.items()}

    def _lookup_std_value(
        self,
        ck,
        rk: tuple,
        mcol: str | None,
        norm_ck: tuple | None,
        norm_rk: tuple | None,
        ck_has_wildcards: bool,
        rk_has_wildcards: bool,
        std_row_lookup: _MeasureLookup,
        agg_by_col: dict[str, str],
        context_eval: MeasureContextEvaluator,
        prefix_cache: dict[tuple, float] | None = None,
        batch_cache: dict[tuple[str, tuple, tuple], object] | None = None,
    ):
        if not mcol:
            return None
        agg_name = agg_by_col.get(mcol, "sum")
        if ck is not None and (not ck_has_wildcards) and (not rk_has_wildcards):
            return std_row_lookup.get_value((ck, rk), mcol)
        if (
            prefix_cache is not None
            and ck is not None
            and isinstance(ck, tuple)
            and (not rk_has_wildcards)
            and (not rk or all(v is None for v in rk))
        ):
            cached = prefix_cache.get(ck, _MISSING)
            if cached is not _MISSING:
                return cached

        if batch_cache is not None and isinstance(ck, tuple):
            resolved_norm_rk = norm_rk
            if resolved_norm_rk is None:
                resolved_norm_rk = self._normalize_context_tuple(tuple(rk), len(self.row_dims))
            resolved_norm_ck = norm_ck
            if resolved_norm_ck is None:
                resolved_norm_ck = self._normalize_context_tuple(tuple(ck), len(self.col_dims))
            cached = batch_cache.get((mcol, resolved_norm_rk, resolved_norm_ck), _MISSING)
            if cached is not _MISSING:
                return cached
            if ck_has_wildcards or rk_has_wildcards:
                if agg_name in {"count", "distinctcount"}:
                    return 0
                self._batch_cache_lookup_fallbacks += 1
                context_val = context_eval.value(mcol, rk, tuple(ck))
                if context_val is not None:
                    return context_val
                return None

        context_col_tuple = None
        if ck is None:
            context_col_tuple = tuple(None for _ in self.col_dims)
        elif isinstance(ck, tuple):
            context_col_tuple = tuple(ck)
        if batch_cache is None and context_col_tuple is not None:
            context_val = context_eval.value(mcol, rk, context_col_tuple)
            if context_val is not None:
                return context_val
        if batch_cache is not None:
            return 0 if agg_name in {"count", "distinctcount"} else None
        return 0 if agg_name in {"count", "distinctcount"} else None

    def _emit_measures_axis0_cell_data(
        self,
        cell_data: etree._Element,
        context_eval: MeasureContextEvaluator,
        emit_value: bool,
        emit_fmt: bool,
        emit_fmtstr: bool,
    ) -> None:
        agg_by_col = measure_agg_by_col(self.cube, self.translated, self.measure_cols)

        def _default_missing(measure_col: str):
            agg_name = agg_by_col.get(measure_col, "sum")
            return 0 if agg_name in {"count", "distinctcount"} else None

        ordinal = 0
        if self.row_has_all_only:
            row_context = tuple(None for _ in self.row_aliases_std)
            norm_col_context = context_eval._normalize_context_tuple(tuple(), len(self.col_dims))
            batch_values = context_eval.batch_values_for_matrix(
                measure_aliases=self.measure_cols,
                row_tuples=[row_context],
                col_tuples=[()],
            )
            if batch_values is None:
                for measure_col in self.measure_cols:
                    value = context_eval.value(measure_col, row_context, ())
                    if value is not None:
                        self._emit_cell(cell_data, ordinal, value, emit_value, emit_fmt, emit_fmtstr)
                    ordinal += 1
            else:
                for measure_col in self.measure_cols:
                    value = batch_values.get((measure_col, row_context, norm_col_context), _MISSING)
                    if value is _MISSING:
                        value = _default_missing(measure_col)
                    if value is not None:
                        self._emit_cell(cell_data, ordinal, value, emit_value, emit_fmt, emit_fmtstr)
                    ordinal += 1
            return

        if self.has_row_drill_structure:
            row_keys_for_cells = self._distinct_keys(self.row_aliases_std, sort_fallback=True)
            if not self.drilldown_row_tuples_std:
                self.drilldown_row_tuples_std = build_drilldown_row_tuples(
                    row_keys_for_cells,
                    len(self.row_aliases_std),
                    dim_defs=self.row_dims,
                    drilldowns=self.row_drilldowns,
                )
            row_contexts = [
                tuple(None if part is None else str(part) for part in row_tuple)
                for row_tuple in self.drilldown_row_tuples_std
            ]
            norm_col_context = context_eval._normalize_context_tuple(tuple(), len(self.col_dims))
            batch_values = context_eval.batch_values_for_matrix(
                measure_aliases=self.measure_cols,
                row_tuples=row_contexts,
                col_tuples=[()],
            )
            if batch_values is None:
                for row_context in row_contexts:
                    for measure_col in self.measure_cols:
                        value = context_eval.value(measure_col, row_context, ())
                        if value is not None:
                            self._emit_cell(cell_data, ordinal, value, emit_value, emit_fmt, emit_fmtstr)
                        ordinal += 1
            else:
                for row_context in row_contexts:
                    for measure_col in self.measure_cols:
                        value = batch_values.get((measure_col, row_context, norm_col_context), _MISSING)
                        if value is _MISSING:
                            value = _default_missing(measure_col)
                        if value is not None:
                            self._emit_cell(cell_data, ordinal, value, emit_value, emit_fmt, emit_fmtstr)
                        ordinal += 1
            return

        measure_lists = {measure_col: self._measure_column_values(measure_col) for measure_col in self.measure_cols}
        fmt_lists = {measure_col: self._measure_fmt_column_values(measure_col) for measure_col in self.measure_cols}
        for row_idx in range(self._source_row_count):
            for measure_col in self.measure_cols:
                value = measure_lists[measure_col][row_idx]
                if value is not None:
                    fmt_values = fmt_lists.get(measure_col)
                    fmt_value = fmt_values[row_idx] if fmt_values is not None else None
                    self._emit_cell(
                        cell_data,
                        ordinal,
                        value,
                        emit_value,
                        emit_fmt,
                        emit_fmtstr,
                        fmt_value=fmt_value,
                    )
                ordinal += 1
