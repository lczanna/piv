"""Tabular XMLA execute response builders."""

from __future__ import annotations

import itertools
from typing import Iterator, Protocol
from lxml import etree

from piv_server.mdx.parser import AxisExpression, ChildrenFunction, MemberRef, MembersFunction
from piv_server.xmla.execute_helpers import ordered_sorted_unique
from piv_server.xmla.execute_plan import build_execute_layout
from piv_server.xmla.mddataset_builder import BuilderDeps, MdDatasetResponseBuilder
from piv_server.xmla.namespaces import SOAP_NS, XMLA_NS, ROWSET_NS, XSD_NS, NSMAP

# SQL namespace used in XSD schema blocks
_SQL_NS = "urn:schemas-microsoft-com:xml-sql"


class _RowLike(Protocol):
    def get(self, key: str, default=None): ...

    def keys(self): ...


class _RowCollection(Protocol):
    def __len__(self) -> int: ...

    def __iter__(self) -> Iterator[_RowLike]: ...


class _ArrowRowView:
    __slots__ = ("_source", "_idx")

    def __init__(self, source: "_ArrowRows", idx: int) -> None:
        self._source = source
        self._idx = idx

    def get(self, key: str, default=None):
        return self._source.value_at(self._idx, key, default)

    def keys(self):
        return self._source.column_names


class _ArrowRows:
    def __init__(self, table) -> None:
        self._table = table
        self.column_names = tuple(table.column_names)
        self._column_name_set = set(self.column_names)
        self._column_cache: dict[str, list] = {}
        self._row_count = int(table.num_rows)

    def __len__(self) -> int:
        return self._row_count

    def __iter__(self) -> Iterator[_ArrowRowView]:
        for idx in range(self._row_count):
            yield _ArrowRowView(self, idx)

    def _column_values(self, name: str) -> list | None:
        if name not in self._column_name_set:
            return None
        values = self._column_cache.get(name)
        if values is not None:
            return values
        values = self._table.column(name).to_pylist()
        self._column_cache[name] = values
        return values

    def value_at(self, idx: int, name: str, default=None):
        values = self._column_values(name)
        if values is None:
            return default
        return values[idx]


class TabularExecuteMixin:
    def _build_tabular_rowset_response(self, translated, cube, mdx_ast, arrow_table):
        """
        Build XMLA rowset Execute response for Format=Tabular requests.
        This avoids MSOLAP internal flattening of MDDataSet.
        """
        source_rows = _ArrowRows(arrow_table)

        plan = build_execute_layout(self, translated, cube, mdx_ast)
        col_axis = plan.col_axis
        row_axis = plan.row_axis
        col_dims = plan.col_dims
        row_dims = plan.row_dims
        col_has_measures = plan.col_has_measures
        row_has_measures = plan.row_has_measures

        # SSAS returns an empty tabular rowset when both axes are NON EMPTY and
        # the translated query has no fact rows.
        if (
            not source_rows
            and (col_has_measures or row_has_measures)
            and col_axis is not None
            and row_axis is not None
            and bool(col_axis.non_empty)
            and bool(row_axis.non_empty)
        ):
            return self._build_empty_tabular_rowset_response()

        # For measure-bearing layouts, build the canonical MDDataSet first and
        # flatten it to a tabular rowset so Axis0/Axis1 semantics match SSAS.
        if col_has_measures or row_has_measures:
            return self._build_tabular_from_mddataset(
                translated,
                cube,
                mdx_ast,
                arrow_table=arrow_table,
                plan=plan,
            )

        rowset_rows: _RowCollection = source_rows
        columns: list[str] = []
        force_empty_columns = False

        single_dim = self._build_single_dim_probe_rowset(
            translated=translated,
            source_rows=source_rows,
            cube=cube,
            col_dims=col_dims,
            row_dims=row_dims,
            col_has_measures=col_has_measures,
            col_axis=col_axis,
        )
        multi_dim_presence = self._build_presence_multidim_probe_rowset(
            translated=translated,
            source_rows=source_rows,
            cube=cube,
            col_dims=col_dims,
            row_dims=row_dims,
            col_has_measures=col_has_measures,
        )
        pivot_matrix = self._build_pivot_matrix_no_measure_rowset(
            translated=translated,
            source_rows=source_rows,
            cube=cube,
            col_dims=col_dims,
            row_dims=row_dims,
            col_has_measures=col_has_measures,
            row_has_measures=row_has_measures,
            row_axis=row_axis,
        )
        if single_dim is not None:
            columns, rowset_rows = single_dim
        elif multi_dim_presence is not None:
            columns, rowset_rows = multi_dim_presence
        elif pivot_matrix is not None:
            columns, rowset_rows = pivot_matrix
        elif (col_axis is None) and (not row_dims):
            force_empty_columns = True
            columns = []
            rowset_rows = [{}] if source_rows else []

        columns = self._finalize_tabular_columns(
            translated=translated,
            rowset_rows=rowset_rows,
            columns=columns,
            force_empty_columns=force_empty_columns,
        )
        return self._render_tabular_rowset(columns, rowset_rows)

    @staticmethod
    def _ordered_unique(values) -> list[str]:
        out: list[str] = []
        seen: set[str] = set()
        for value in values:
            text = "" if value is None else str(value)
            if text in seen:
                continue
            seen.add(text)
            out.append(text)
        return out

    @staticmethod
    def _tuple_matches(
        template: tuple[str, ...],
        actual: tuple[str, ...],
        *,
        ignore_prefix_dims: int = 0,
    ) -> bool:
        for idx, (template_value, actual_value) in enumerate(zip(template, actual)):
            if idx < ignore_prefix_dims:
                continue
            if template_value in {"", None}:
                continue
            if template_value != actual_value:
                return False
        return True

    def _level_domain_values(self, cube, dim_name: str, level_name: str) -> list[str]:
        cached_getter = getattr(self, "_get_cached_level_domain_values", None)
        if callable(cached_getter):
            try:
                cached = cached_getter(cube, dim_name, level_name, limit=None)
                return self._ordered_unique(cached)
            except Exception:
                pass
        found = cube.find_level(dim_name, level_name)
        if not found:
            return []
        _dim, lvl = found
        table = cube.get_table(self.backend_type)
        sql = f"SELECT DISTINCT {lvl.column} AS __v FROM {table} ORDER BY 1"
        try:
            domain_rows = self._get_backend().execute(sql)
        except Exception:
            return []
        return self._ordered_unique(row.get("__v") for row in domain_rows)

    def _single_dim_probe_mode(self, axis: AxisExpression | None) -> str:
        if axis is None:
            return "all_plus_members"
        if self._find_drilldown(axis.expression) or self._find_drilldownlevel(axis.expression):
            return "all_plus_members"
        flat = self._flatten_set(axis.expression)
        if len(flat) != 1:
            return "all_plus_members"
        item = flat[0]
        if isinstance(item, MembersFunction):
            lvl = (item.member_ref.level or "").strip()
            return "all_only" if lvl in {"All", "(All)"} else "members_only"
        if isinstance(item, ChildrenFunction):
            return "members_only"
        if isinstance(item, MemberRef) and (item.level or "").strip() in {"All", "(All)"}:
            return "all_only"
        return "all_plus_members"

    def _build_single_dim_probe_rowset(
        self,
        *,
        translated,
        source_rows: _RowCollection,
        cube,
        col_dims: list[tuple[str, str, str]],
        row_dims: list[tuple[str, str, str]],
        col_has_measures: bool,
        col_axis: AxisExpression | None,
    ) -> tuple[list[str], list[dict]] | None:
        if not (col_dims and len(col_dims) == 1 and not col_has_measures and not row_dims):
            return None
        dim_name, level_name, alias = col_dims[0]
        hier = f"[{dim_name}].[{level_name}]"
        all_col = f"{hier}.[All]"
        probe_mode = self._single_dim_probe_mode(col_axis)
        include_all = probe_mode in {"all_plus_members", "all_only"}
        include_members = probe_mode in {"all_plus_members", "members_only"}
        member_values = ordered_sorted_unique(row.get(alias) for row in source_rows)
        if include_members and not member_values:
            member_values = self._level_domain_values(cube, dim_name, level_name)
        member_cols = [f"{hier}.&[{self._member_literal(v)}]" for v in member_values]
        columns: list[str] = []
        if include_all:
            columns.append(all_col)
        if include_members:
            columns.extend(member_cols)
        wide_row: dict[str, object | None] = {}
        if getattr(translated, "presence_mode", False):
            present_value = 1 if (source_rows and probe_mode == "all_plus_members") else None
            if include_all:
                wide_row[all_col] = present_value
            for member_col in member_cols:
                wide_row[member_col] = present_value
            return columns, [wide_row]
        measure_col = translated.measures[0] if translated.measures else None
        if measure_col is None:
            return columns, [wide_row]
        totals_by_member: dict[str, float] = {}
        grand_total = 0.0
        for row in source_rows:
            member_txt = "" if row.get(alias) is None else str(row.get(alias))
            val_raw = row.get(measure_col)
            if val_raw is None:
                continue
            try:
                val_num = float(val_raw)
            except Exception:
                continue
            totals_by_member[member_txt] = totals_by_member.get(member_txt, 0.0) + val_num
            grand_total += val_num
        if include_all:
            wide_row[all_col] = grand_total
        for member_txt, member_col in zip(member_values, member_cols):
            wide_row[member_col] = totals_by_member.get(member_txt)
        return columns, [wide_row]

    @staticmethod
    def _collect_rest_rows(source_rows: _RowCollection, rest_aliases: list[str]) -> list[tuple[str, ...]]:
        rest_rows: list[tuple[str, ...]] = []
        seen: set[tuple[str, ...]] = set()
        for row in source_rows:
            key = tuple("" if row.get(alias) is None else str(row.get(alias)) for alias in rest_aliases)
            if key in seen:
                continue
            seen.add(key)
            rest_rows.append(key)
        return rest_rows

    @staticmethod
    def _append_unique_column(columns: list[str], seen_cols: set[str], col_name: str) -> None:
        if col_name in seen_cols:
            return
        seen_cols.add(col_name)
        columns.append(col_name)

    def _presence_probe_rest_values(
        self,
        *,
        cube,
        rest_dims: list[tuple[str, str, str]],
        rest_rows: list[tuple[str, ...]],
        depth: int,
        prefix: tuple[str, ...],
    ) -> list[str]:
        if depth == 0:
            dim_name, level_name, _ = rest_dims[0]
            return self._level_domain_values(cube, dim_name, level_name) or self._ordered_unique(
                row[0] for row in rest_rows if row
            )
        filtered = [row[depth] for row in rest_rows if row[:depth] == prefix]
        return self._ordered_unique(filtered)

    def _emit_presence_deep_columns(
        self,
        *,
        cube,
        rest_dims: list[tuple[str, str, str]],
        rest_hiers: list[str],
        rest_rows: list[tuple[str, ...]],
        prefix_members: list[str],
        depth: int,
        prefix_vals: tuple[str, ...],
        columns: list[str],
        seen_cols: set[str],
    ) -> None:
        values = self._presence_probe_rest_values(
            cube=cube,
            rest_dims=rest_dims,
            rest_rows=rest_rows,
            depth=depth,
            prefix=prefix_vals,
        )
        if not values:
            return
        remaining_hiers = rest_hiers[depth + 1 :]
        dim_name, level_name, _ = rest_dims[depth]
        for value in values:
            member = f"[{dim_name}].[{level_name}].&[{self._member_literal(value)}]"
            current_members = prefix_members + [member]
            subtotal = ".".join(current_members + [f"{hier}.[All]" for hier in remaining_hiers])
            self._append_unique_column(columns, seen_cols, subtotal)
            if depth + 1 < len(rest_dims):
                self._emit_presence_deep_columns(
                    cube=cube,
                    rest_dims=rest_dims,
                    rest_hiers=rest_hiers,
                    rest_rows=rest_rows,
                    prefix_members=current_members,
                    depth=depth + 1,
                    prefix_vals=prefix_vals + (value,),
                    columns=columns,
                    seen_cols=seen_cols,
                )

    def _build_presence_multidim_probe_rowset(
        self,
        *,
        translated,
        source_rows: _RowCollection,
        cube,
        col_dims: list[tuple[str, str, str]],
        row_dims: list[tuple[str, str, str]],
        col_has_measures: bool,
    ) -> tuple[list[str], list[dict]] | None:
        if not (
            getattr(translated, "presence_mode", False)
            and col_dims
            and len(col_dims) > 1
            and not col_has_measures
            and not row_dims
        ):
            return None
        first_dim, first_level, first_alias = col_dims[0]
        first_hier = f"[{first_dim}].[{first_level}]"
        rest_dims = col_dims[1:]
        rest_hiers = [f"[{d}].[{l}]" for d, l, _ in rest_dims]
        rest_aliases = [alias for _, _, alias in rest_dims]
        first_values = self._level_domain_values(cube, first_dim, first_level) or self._ordered_unique(
            row.get(first_alias) for row in source_rows
        )
        rest_rows = self._collect_rest_rows(source_rows, rest_aliases)
        all_col = ".".join([f"{first_hier}.[All]"] + [f"{hier}.[All]" for hier in rest_hiers])
        columns: list[str] = []
        seen_cols: set[str] = set()
        self._append_unique_column(columns, seen_cols, all_col)
        for first_value in first_values:
            first_member = f"{first_hier}.&[{self._member_literal(first_value)}]"
            subtotal_col = ".".join([first_member] + [f"{hier}.[All]" for hier in rest_hiers])
            self._append_unique_column(columns, seen_cols, subtotal_col)
            self._emit_presence_deep_columns(
                cube=cube,
                rest_dims=rest_dims,
                rest_hiers=rest_hiers,
                rest_rows=rest_rows,
                prefix_members=[first_member],
                depth=0,
                prefix_vals=(),
                columns=columns,
                seen_cols=seen_cols,
            )
        wide_row = {col: (1 if source_rows else None) for col in columns}
        return columns, [wide_row]

    @staticmethod
    def _pivot_matrix_ignore_prefix_dims(
        *,
        row_dims: list[tuple[str, str, str]],
        row_axis: AxisExpression | None,
        is_presence_mode: bool,
        find_drilldown,
    ) -> int:
        if not is_presence_mode:
            return 0
        row_drilldowns = find_drilldown(row_axis.expression) if row_axis else []
        if row_drilldowns:
            return len(row_dims) - 1 if len(row_dims) > 1 else 0
        return len(row_dims)

    @staticmethod
    def _pivot_matrix_columns(
        *,
        row_dims: list[tuple[str, str, str]],
        all_col: str,
        member_cols: list[str],
    ) -> tuple[list[str], list[str]]:
        row_prop_cols: list[str] = []
        for row_dim, row_level, _ in row_dims:
            row_prop_cols.append(f"[{row_dim}].[{row_level}].[{row_level}].[PARENT_UNIQUE_NAME]")
            row_prop_cols.append(f"[{row_dim}].[{row_level}].[{row_level}].[HIERARCHY_UNIQUE_NAME]")
        return row_prop_cols + [all_col] + member_cols, row_prop_cols

    @staticmethod
    def _pivot_matrix_base_maps(
        source_rows: _RowCollection,
        *,
        row_aliases: list[str],
        col_alias: str,
        measure_col: str | None,
    ) -> tuple[dict[str, list[tuple[str, ...]]], dict[tuple[tuple[str, ...], str], object]]:
        exists_by_col: dict[str, list[tuple[str, ...]]] = {}
        values_by_row_col: dict[tuple[tuple[str, ...], str], object] = {}
        for row in source_rows:
            row_key = tuple("" if row.get(alias) is None else str(row.get(alias)) for alias in row_aliases)
            col_key = "" if row.get(col_alias) is None else str(row.get(col_alias))
            exists_by_col.setdefault(col_key, []).append(row_key)
            if measure_col is not None:
                values_by_row_col[(row_key, col_key)] = row.get(measure_col)
        return exists_by_col, values_by_row_col

    def _pivot_matrix_row_value_lists(
        self,
        *,
        cube,
        source_rows: _RowCollection,
        row_dims: list[tuple[str, str, str]],
    ) -> list[list[str]]:
        row_value_lists: list[list[str]] = []
        for idx, (row_dim, row_level, alias) in enumerate(row_dims):
            values = self._level_domain_values(cube, row_dim, row_level) or self._ordered_unique(
                row.get(alias) for row in source_rows
            )
            if idx > 0:
                values = [""] + values
            row_value_lists.append(values)
        return row_value_lists

    @staticmethod
    def _pivot_matrix_total_row(
        *,
        columns: list[str],
        source_rows: _RowCollection,
        is_presence_mode: bool,
        all_col: str,
        col_values: list[str],
        member_cols: list[str],
        exists_by_col: dict[str, list[tuple[str, ...]]],
        values_by_row_col: dict[tuple[tuple[str, ...], str], object],
    ) -> dict[str, object | None]:
        total_row: dict[str, object | None] = {col: None for col in columns}
        if is_presence_mode:
            total_row[all_col] = 1 if source_rows else None
            for member_col in member_cols:
                total_row[member_col] = 1 if source_rows else None
            return total_row
        grand_total = 0.0
        any_total = False
        for col_value, member_col in zip(col_values, member_cols):
            values: list[float] = []
            for actual_row_key in exists_by_col.get(col_value, []):
                raw_value = values_by_row_col.get((actual_row_key, col_value))
                if raw_value is None:
                    continue
                try:
                    values.append(float(raw_value))
                except Exception:
                    continue
            if not values:
                continue
            subtotal = sum(values)
            total_row[member_col] = subtotal
            grand_total += subtotal
            any_total = True
        total_row[all_col] = grand_total if any_total else None
        return total_row

    def _build_pivot_matrix_no_measure_rowset(
        self,
        *,
        translated,
        source_rows: _RowCollection,
        cube,
        col_dims: list[tuple[str, str, str]],
        row_dims: list[tuple[str, str, str]],
        col_has_measures: bool,
        row_has_measures: bool,
        row_axis: AxisExpression | None,
    ) -> tuple[list[str], list[dict]] | None:
        if not (col_dims and row_dims and len(col_dims) == 1 and not col_has_measures and not row_has_measures):
            return None
        col_dim, col_level, col_alias = col_dims[0]
        col_hierarchy = f"[{col_dim}].[{col_level}]"
        all_col = f"{col_hierarchy}.[All]"
        is_presence_mode = bool(getattr(translated, "presence_mode", False))
        ignore_prefix_dims = self._pivot_matrix_ignore_prefix_dims(
            row_dims=row_dims,
            row_axis=row_axis,
            is_presence_mode=is_presence_mode,
            find_drilldown=self._find_drilldown,
        )
        row_aliases = [alias for _, _, alias in row_dims]
        if is_presence_mode:
            col_values = self._level_domain_values(cube, col_dim, col_level) or self._ordered_unique(
                row.get(col_alias) for row in source_rows
            )
        else:
            col_values = ordered_sorted_unique(row.get(col_alias) for row in source_rows)
        member_cols = [f"{col_hierarchy}.&[{self._member_literal(v)}]" for v in col_values]
        columns, row_prop_cols = self._pivot_matrix_columns(row_dims=row_dims, all_col=all_col, member_cols=member_cols)
        measure_col = translated.measures[0] if translated.measures else None
        exists_by_col, values_by_row_col = self._pivot_matrix_base_maps(
            source_rows,
            row_aliases=row_aliases,
            col_alias=col_alias,
            measure_col=measure_col,
        )
        if (not source_rows) and (not is_presence_mode):
            return columns, []
        logical_rows: list[dict[str, object | None]] = []
        logical_rows.append(
            self._pivot_matrix_total_row(
                columns=columns,
                source_rows=source_rows,
                is_presence_mode=is_presence_mode,
                all_col=all_col,
                col_values=col_values,
                member_cols=member_cols,
                exists_by_col=exists_by_col,
                values_by_row_col=values_by_row_col,
            )
        )
        row_value_lists = self._pivot_matrix_row_value_lists(
            cube=cube,
            source_rows=source_rows,
            row_dims=row_dims,
        )
        for row_key in itertools.product(*row_value_lists) if row_value_lists else []:
            out: dict[str, object | None] = {col: None for col in columns}
            for idx, (row_dim, row_level, _) in enumerate(row_dims):
                value = row_key[idx]
                if not value:
                    continue
                out[row_prop_cols[2 * idx]] = f"[{row_dim}].[{row_level}].[All]"
                out[row_prop_cols[2 * idx + 1]] = f"[{row_dim}].[{row_level}]"
            has_any = False
            for col_value, member_col in zip(col_values, member_cols):
                matching_rows = [
                    actual_row
                    for actual_row in exists_by_col.get(col_value, [])
                    if self._tuple_matches(row_key, actual_row, ignore_prefix_dims=ignore_prefix_dims)
                ]
                if is_presence_mode:
                    hit = bool(matching_rows)
                    out[member_col] = 1 if hit else None
                    has_any = has_any or hit
                    continue
                values: list[float] = []
                for actual_row in matching_rows:
                    raw_value = values_by_row_col.get((actual_row, col_value))
                    if raw_value is None:
                        continue
                    try:
                        values.append(float(raw_value))
                    except Exception:
                        continue
                if values:
                    out[member_col] = sum(values)
                    has_any = True
            if is_presence_mode:
                out[all_col] = 1 if has_any else None
            else:
                row_values = [out.get(member_col) for member_col in member_cols if out.get(member_col) is not None]
                out[all_col] = sum(float(v) for v in row_values) if row_values else None
            logical_rows.append(out)
        return columns, logical_rows

    @staticmethod
    def _finalize_tabular_columns(
        *,
        translated,
        rowset_rows: _RowCollection,
        columns: list[str],
        force_empty_columns: bool,
    ) -> list[str]:
        if columns or force_empty_columns:
            return columns
        preferred: list[str] = []
        for dim_name, level_name in translated.dimension_levels:
            preferred.append(f"{dim_name}_{level_name}".replace(" ", "_"))
        preferred.extend(translated.measures)
        seen: set[str] = set()
        finalized: list[str] = []
        for col in preferred:
            if col and col not in seen:
                seen.add(col)
                finalized.append(col)
        for row in rowset_rows:
            for key in row.keys():
                if key and key not in seen:
                    seen.add(key)
                    finalized.append(key)
        if not finalized:
            finalized = list(translated.measures)
        return finalized

    def _build_tabular_from_mddataset(self, translated, cube, mdx_ast, arrow_table, plan):
        deps = BuilderDeps(
            backend_type=self.backend_type,
            get_backend=self._get_backend,
            axis1_cache=getattr(self, "_axis1_fragment_cache", None),
            axis1_cache_size=int(getattr(self, "_axis1_fragment_cache_size", 0) or 0),
            axis1_cache_max_bytes=int(getattr(self, "_axis1_fragment_cache_max_bytes", 0) or 0),
        )
        builder = MdDatasetResponseBuilder(
            deps=deps,
            plan=plan,
            translated=translated,
            arrow_table=arrow_table,
            cube=cube,
            mdx_ast=mdx_ast,
            dimension_properties=["PARENT_UNIQUE_NAME", "HIERARCHY_UNIQUE_NAME"],
            dim_prop_axes={"Axis0", "Axis1"},
            cell_props=["VALUE"],
        )
        columns, rowset_rows = builder.build_tabular_projection()
        return self._render_tabular_rowset(columns, rowset_rows)

    def _render_tabular_rowset(self, columns: list[str], rowset_rows: _RowCollection):
        """Render a tabular rowset envelope from logical columns/rows."""
        envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
        body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
        exec_resp = etree.SubElement(body, f"{{{XMLA_NS}}}ExecuteResponse")
        return_el = etree.SubElement(exec_resp, f"{{{XMLA_NS}}}return")
        root = etree.SubElement(return_el, f"{{{ROWSET_NS}}}root")

        field_map: dict[str, str] = {}
        used_xml: set[str] = set()
        for idx, col in enumerate(columns):
            xml_name = self._xml_row_field_name(col, idx)
            base = xml_name
            n = 1
            while xml_name in used_xml:
                n += 1
                xml_name = f"{base}_{n}"
            used_xml.add(xml_name)
            field_map[col] = xml_name

        schema = etree.SubElement(root, f"{{{XSD_NS}}}schema", nsmap={"sql": _SQL_NS})
        schema.set("targetNamespace", ROWSET_NS)
        schema.set("elementFormDefault", "qualified")
        schema.set("xmlns", ROWSET_NS)

        root_el = etree.SubElement(schema, f"{{{XSD_NS}}}element", name="root")
        root_ct = etree.SubElement(root_el, f"{{{XSD_NS}}}complexType")
        root_seq = etree.SubElement(root_ct, f"{{{XSD_NS}}}sequence", minOccurs="0", maxOccurs="unbounded")
        etree.SubElement(root_seq, f"{{{XSD_NS}}}element", name="row", type="row")

        row_type = etree.SubElement(schema, f"{{{XSD_NS}}}complexType", name="row")
        row_seq = etree.SubElement(row_type, f"{{{XSD_NS}}}sequence")
        for col in columns:
            field_el = etree.SubElement(
                row_seq,
                f"{{{XSD_NS}}}element",
                name=field_map[col],
                type="xsd:string",
                minOccurs="0",
            )
            field_el.set(f"{{{_SQL_NS}}}field", col)

        for row in rowset_rows:
            row_el = etree.SubElement(root, f"{{{ROWSET_NS}}}row")
            for col in columns:
                value = row.get(col)
                if value is None:
                    continue
                etree.SubElement(row_el, f"{{{ROWSET_NS}}}{field_map[col]}").text = str(value)

        return envelope
