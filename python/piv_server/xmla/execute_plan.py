"""Shared execute layout planning for XMLA response builders."""

from __future__ import annotations

from dataclasses import dataclass

from piv_server.mdx.parser import AxisExpression


@dataclass(frozen=True)
class ExecuteLayoutPlan:
    col_axis: object | None
    row_axis: object | None
    col_dims: list[tuple[str, str, str]]
    row_dims: list[tuple[str, str, str]]
    col_has_measures: bool
    row_has_measures: bool
    axis0_is_dimension: bool
    axis0_is_crossjoin: bool
    axis1_is_measures_only: bool
    axis1_is_crossjoin: bool
    row_drilldowns: list
    row_drilldownlevels: list
    has_row_drill_structure: bool
    row_has_all_only: bool
    col_drilldowns: list
    col_drilldownlevels: list
    has_col_drilldown: bool
    col_has_all_only: bool
    crossjoin_components: list
    row_crossjoin_components: list
    row_dim_groups: list[tuple[list[tuple[str, str, str]], list, bool]]
    axis_hierarchies: list[tuple[str, list[tuple[str, str]]]]
    slicer_hiers: list[tuple[str, str]]
    measure_cols: list[str]
    measure_names: list[str]


def _axis_hierarchy_entries(
    *,
    is_crossjoin: bool,
    is_dimension_only: bool,
    is_measures_only: bool,
    components: list,
    dims: list[tuple[str, str, str]],
) -> list[tuple[str, str]]:
    entries: list[tuple[str, str]] = []
    if is_crossjoin:
        for comp in components:
            if comp[0] == "measures":
                entries.append(("[Measures]", "[Measures]"))
            else:
                _, dim_name, level_name, _ = comp
                entries.append((level_name, f"[{dim_name}].[{level_name}]"))
        return entries
    if is_dimension_only:
        for dim_name, level_name, _ in dims:
            entries.append((level_name, f"[{dim_name}].[{level_name}]"))
        return entries
    if is_measures_only:
        return [("[Measures]", "[Measures]")]
    return []


def _append_fallback_row_dims(
    *,
    translated,
    row_dims: list[tuple[str, str, str]],
    axis0_is_dimension: bool,
    axis0_is_crossjoin: bool,
    row_has_measures: bool,
) -> None:
    if row_dims or axis0_is_dimension or axis0_is_crossjoin or row_has_measures:
        return
    for dim_name, level_name in translated.dimension_levels:
        alias = f"{dim_name}_{level_name}".replace(" ", "_")
        row_dims.append((dim_name, level_name, alias))


def _build_slicer_hierarchies(
    *,
    handler,
    cube,
    col_dims: list[tuple[str, str, str]],
    row_dims: list[tuple[str, str, str]],
    measures_on_axis: bool,
) -> list[tuple[str, str]]:
    used_levels = {(dim_name, level_name) for dim_name, level_name, _ in (col_dims + row_dims)}
    slicer_hiers: list[tuple[str, str]] = []
    if not measures_on_axis:
        slicer_hiers.append(("[Measures]", "[Measures]"))
    get_all = getattr(handler, "_all_slicer_hierarchy_candidates", None)
    if callable(get_all):
        all_entries = get_all(cube)
    else:
        all_entries = [
            (dim.name, level.name, f"[{dim.name}].[{level.name}]")
            for dim in cube.dimensions
            for level in dim.hierarchy
        ]
    for dim_name, level_name, hier_uname in all_entries:
        if (dim_name, level_name) in used_levels:
            continue
        slicer_hiers.append((level_name, hier_uname))
    return slicer_hiers


def _resolve_measure_columns(translated, cube) -> list[str]:
    measure_cols = list(translated.measures) if translated.measures else []
    if not measure_cols and cube.measures:
        measure_cols = [cube.measures[0].name.replace(" ", "_")]
    return measure_cols


def _resolve_measure_names(cube, translated, measure_cols: list[str]) -> list[str]:
    measure_names: list[str] = []
    display_map = getattr(translated, "measure_display_names", {}) or {}
    for measure_col in measure_cols:
        if measure_col in display_map:
            measure_names.append(display_map[measure_col])
            continue
        mc = cube.find_measure(measure_col.replace("_", " ")) or cube.find_measure(measure_col)
        measure_names.append(mc.name if mc else measure_col.replace("_", " "))
    if not measure_names and cube.measures:
        measure_names = [cube.measures[0].name]
    return measure_names


def build_execute_layout(handler, translated, cube, mdx_ast) -> ExecuteLayoutPlan:
    """Compute axis/measure layout once and share across renderers."""
    col_axis = getattr(mdx_ast, "columns", None)
    row_axis = getattr(mdx_ast, "rows", None)

    analyze_axis = getattr(handler, "_analyze_axis", None)
    if callable(analyze_axis):
        col_analysis = analyze_axis(col_axis, cube)
        row_analysis = analyze_axis(row_axis, cube)
        col_dims = list(col_analysis.dims)
        row_dims = list(row_analysis.dims)
        col_has_measures = bool(col_analysis.has_measures)
        row_has_measures = bool(row_analysis.has_measures)
        col_drilldowns = list(col_analysis.drilldowns)
        col_drilldownlevels = list(col_analysis.drilldownlevels)
        row_drilldowns = list(row_analysis.drilldowns)
        row_drilldownlevels = list(row_analysis.drilldownlevels)
        col_has_all_only = bool(getattr(col_analysis, "has_all_only", False))
        row_has_all_only = bool(getattr(row_analysis, "has_all_only", False))
    else:
        col_dims = handler._resolve_axis_dimensions(col_axis, cube)
        row_dims = handler._resolve_axis_dimensions(row_axis, cube)
        col_has_measures = handler._axis_has_measures(col_axis)
        row_has_measures = handler._axis_has_measures(row_axis)
        row_drilldowns = handler._find_drilldown(row_axis.expression) if row_axis else []
        row_drilldownlevels = handler._find_drilldownlevel(row_axis.expression) if row_axis else []
        row_has_all_only = handler._axis_has_all_only(row_axis)
        col_drilldowns = handler._find_drilldown(col_axis.expression) if col_axis else []
        col_drilldownlevels = handler._find_drilldownlevel(col_axis.expression) if col_axis else []
        col_has_all_only = handler._axis_has_all_only(col_axis)

    axis0_is_dimension = bool(col_dims) and not col_has_measures
    axis0_is_crossjoin = bool(col_dims) and col_has_measures
    axis1_is_measures_only = row_has_measures and not bool(row_dims)
    axis1_is_crossjoin = bool(row_dims) and row_has_measures

    has_row_drill_structure = bool(row_drilldowns) or bool(row_drilldownlevels)

    has_col_drilldown = bool(col_drilldowns)

    _append_fallback_row_dims(
        translated=translated,
        row_dims=row_dims,
        axis0_is_dimension=axis0_is_dimension,
        axis0_is_crossjoin=axis0_is_crossjoin,
        row_has_measures=row_has_measures,
    )

    crossjoin_components = (
        handler._get_crossjoin_components(col_axis, cube) if axis0_is_crossjoin else []
    )
    row_crossjoin_components = (
        handler._get_crossjoin_components(row_axis, cube) if axis1_is_crossjoin else []
    )
    row_dim_groups: list[tuple[list[tuple[str, str, str]], list, bool]] = []
    if axis1_is_crossjoin and row_axis:
        linearize = getattr(handler, "_linearize_crossjoin_sets", None)
        is_measures = getattr(handler, "_is_measures_set", None)
        resolve_dims = getattr(handler, "_resolve_axis_dimensions", None)
        find_drilldown = getattr(handler, "_find_drilldown", None)
        find_drilldownlevel = getattr(handler, "_find_drilldownlevel", None)
        if all(
            callable(func)
            for func in [linearize, is_measures, resolve_dims, find_drilldown, find_drilldownlevel]
        ):
            for set_expr in linearize(row_axis.expression):
                if is_measures(set_expr):
                    continue
                set_axis = AxisExpression(axis="ROWS", expression=set_expr, non_empty=False)
                set_dims = resolve_dims(set_axis, cube)
                if not set_dims:
                    continue
                set_drilldowns = find_drilldown(set_expr)
                set_has_drill = bool(set_drilldowns) or bool(find_drilldownlevel(set_expr))
                row_dim_groups.append((set_dims, set_drilldowns, set_has_drill))

    axis0_hiers = _axis_hierarchy_entries(
        is_crossjoin=axis0_is_crossjoin,
        is_dimension_only=axis0_is_dimension,
        is_measures_only=not axis0_is_dimension and not axis0_is_crossjoin,
        components=crossjoin_components,
        dims=col_dims,
    )
    axis1_hiers = _axis_hierarchy_entries(
        is_crossjoin=axis1_is_crossjoin,
        is_dimension_only=not axis1_is_crossjoin and not axis1_is_measures_only,
        is_measures_only=axis1_is_measures_only,
        components=row_crossjoin_components,
        dims=row_dims,
    )

    measures_on_axis = col_has_measures or row_has_measures
    slicer_hiers = _build_slicer_hierarchies(
        handler=handler,
        cube=cube,
        col_dims=col_dims,
        row_dims=row_dims,
        measures_on_axis=measures_on_axis,
    )

    axis_hierarchies: list[tuple[str, list[tuple[str, str]]]] = [("Axis0", axis0_hiers)]
    if axis1_hiers:
        axis_hierarchies.append(("Axis1", axis1_hiers))
    axis_hierarchies.append(("SlicerAxis", slicer_hiers))

    measure_cols = _resolve_measure_columns(translated, cube)
    measure_names = _resolve_measure_names(cube, translated, measure_cols)

    return ExecuteLayoutPlan(
        col_axis=col_axis,
        row_axis=row_axis,
        col_dims=col_dims,
        row_dims=row_dims,
        col_has_measures=col_has_measures,
        row_has_measures=row_has_measures,
        axis0_is_dimension=axis0_is_dimension,
        axis0_is_crossjoin=axis0_is_crossjoin,
        axis1_is_measures_only=axis1_is_measures_only,
        axis1_is_crossjoin=axis1_is_crossjoin,
        row_drilldowns=row_drilldowns,
        row_drilldownlevels=row_drilldownlevels,
        has_row_drill_structure=has_row_drill_structure,
        row_has_all_only=row_has_all_only,
        col_drilldowns=col_drilldowns,
        col_drilldownlevels=col_drilldownlevels,
        has_col_drilldown=has_col_drilldown,
        col_has_all_only=col_has_all_only,
        crossjoin_components=crossjoin_components,
        row_crossjoin_components=row_crossjoin_components,
        row_dim_groups=row_dim_groups,
        axis_hierarchies=axis_hierarchies,
        slicer_hiers=slicer_hiers,
        measure_cols=measure_cols,
        measure_names=measure_names,
    )
