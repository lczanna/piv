"""Discover rowset builders for dimensions, hierarchies, and levels."""

from __future__ import annotations


def build_mdschema_dimensions(handler, restrictions: dict) -> list[dict]:
    rows = []
    dim_filter = restrictions.get("DIMENSION_UNIQUE_NAME")
    dim_name_filter = restrictions.get("DIMENSION_NAME")
    for cube in handler._iter_filtered_cubes(restrictions):
        visible_measures = handler._visible_measures(cube)
        if (
            handler._matches_identifier(dim_filter, "[Measures]", "Measures")
            and handler._matches_identifier(dim_name_filter, "Measures")
            and visible_measures
        ):
            rows.append({
                "CATALOG_NAME": handler.config.catalog,
                "SCHEMA_NAME": None,
                "CUBE_NAME": cube.name,
                "DIMENSION_NAME": "Measures",
                "DIMENSION_UNIQUE_NAME": "[Measures]",
                "DIMENSION_GUID": None,
                "DIMENSION_CAPTION": "Measures",
                "DIMENSION_ORDINAL": "1.0",
                "DIMENSION_TYPE": "2",
                "DIMENSION_CARDINALITY": f"{float(len(visible_measures)):.1f}",
                "DEFAULT_HIERARCHY": "[Measures]",
                "DESCRIPTION": None,
                "IS_VIRTUAL": "False",
                "IS_READWRITE": "False",
                "DIMENSION_UNIQUE_SETTINGS": "1",
                "DIMENSION_MASTER_NAME": "Measures",
                "DIMENSION_IS_VISIBLE": "True" if visible_measures else "False",
            })
        ordinal = 2
        for dim in cube.dimensions:
            dt = "1" if dim.type == "time" else "3"
            dim_uname = f"[{dim.name}]"
            if not handler._matches_identifier(dim_filter, dim_uname, dim.name):
                continue
            if not handler._matches_identifier(dim_name_filter, dim.name, dim_uname):
                continue
            default_hier = f"[{dim.name}].[{dim.hierarchy[0].name}]" if dim.hierarchy else dim_uname
            rows.append({
                "CATALOG_NAME": handler.config.catalog,
                "SCHEMA_NAME": None,
                "CUBE_NAME": cube.name,
                "DIMENSION_NAME": dim.name,
                "DIMENSION_UNIQUE_NAME": dim_uname,
                "DIMENSION_GUID": None,
                "DIMENSION_CAPTION": dim.name,
                "DIMENSION_ORDINAL": f"{float(ordinal):.1f}",
                "DIMENSION_TYPE": dt,
                "DIMENSION_CARDINALITY": "0.0",
                "DEFAULT_HIERARCHY": default_hier,
                "DESCRIPTION": "",
                "IS_VIRTUAL": "False",
                "IS_READWRITE": "False",
                "DIMENSION_UNIQUE_SETTINGS": "1",
                "DIMENSION_MASTER_NAME": dim.name,
                "DIMENSION_IS_VISIBLE": "True",
            })
            ordinal += 1
    return rows


def build_mdschema_hierarchies(handler, restrictions: dict) -> list[dict]:
    rows = []
    dim_filter = restrictions.get("DIMENSION_UNIQUE_NAME")
    hier_filter = restrictions.get("HIERARCHY_UNIQUE_NAME")
    for cube in handler._iter_filtered_cubes(restrictions):
        visible_measures = handler._visible_measures(cube)
        if (
            handler._matches_identifier(dim_filter, "[Measures]", "Measures")
            and handler._matches_identifier(hier_filter, "[Measures]", "Measures")
            and visible_measures
        ):
            default_measure = next((m for m in visible_measures), None)
            rows.append({
                "CATALOG_NAME": handler.config.catalog,
                "SCHEMA_NAME": None,
                "CUBE_NAME": cube.name,
                "DIMENSION_UNIQUE_NAME": "[Measures]",
                "HIERARCHY_NAME": "Measures",
                "HIERARCHY_UNIQUE_NAME": "[Measures]",
                "HIERARCHY_GUID": None,
                "HIERARCHY_CAPTION": "Measures",
                "DIMENSION_TYPE": "2",
                "HIERARCHY_CARDINALITY": f"{float(len(visible_measures)):.1f}",
                "DEFAULT_MEMBER": f"[Measures].[{default_measure.name}]" if default_measure else "",
                "ALL_MEMBER": None,
                "DESCRIPTION": "",
                "STRUCTURE": "0",
                "IS_VIRTUAL": "False",
                "IS_READWRITE": "False",
                "DIMENSION_UNIQUE_SETTINGS": "1",
                "DIMENSION_MASTER_UNIQUE_NAME": None,
                "DIMENSION_IS_VISIBLE": "True" if visible_measures else "False",
                "HIERARCHY_ORDINAL": "0.0",
                "DIMENSION_IS_SHARED": "True",
                "HIERARCHY_IS_VISIBLE": "True" if visible_measures else "False",
                "HIERARCHY_ORIGIN": "1",
                "HIERARCHY_DISPLAY_FOLDER": "",
                "INSTANCE_SELECTION": "0",
                "GROUPING_BEHAVIOR": "1",
                "STRUCTURE_TYPE": "Natural",
            })
        hier_ordinal = 1
        for dim in cube.dimensions:
            for level in dim.hierarchy:
                level_visible = bool(getattr(level, "visible", True))
                uname = f"[{dim.name}].[{level.name}]"
                if not handler._matches_identifier(dim_filter, f"[{dim.name}]", dim.name, uname):
                    continue
                if not handler._matches_identifier(hier_filter, uname, level.name):
                    continue
                if not level_visible and hier_filter in (None, ""):
                    continue
                rows.append({
                    "CATALOG_NAME": handler.config.catalog,
                    "SCHEMA_NAME": None,
                    "CUBE_NAME": cube.name,
                    "DIMENSION_UNIQUE_NAME": f"[{dim.name}]",
                    "HIERARCHY_NAME": level.name,
                    "HIERARCHY_UNIQUE_NAME": uname,
                    "HIERARCHY_GUID": None,
                    "HIERARCHY_CAPTION": level.name,
                    "DIMENSION_TYPE": "1" if dim.type == "time" else "3",
                    "HIERARCHY_CARDINALITY": "0.0",
                    "DEFAULT_MEMBER": f"{uname}.[All]",
                    "ALL_MEMBER": f"{uname}.[All]",
                    "DESCRIPTION": "",
                    "STRUCTURE": "2",
                    "IS_VIRTUAL": "False",
                    "IS_READWRITE": "False",
                    "DIMENSION_UNIQUE_SETTINGS": "1",
                    "DIMENSION_MASTER_UNIQUE_NAME": None,
                    "DIMENSION_IS_VISIBLE": "True",
                    "HIERARCHY_ORDINAL": f"{float(hier_ordinal):.1f}",
                    "DIMENSION_IS_SHARED": "True",
                    "HIERARCHY_IS_VISIBLE": "True" if level_visible else "False",
                    "HIERARCHY_ORIGIN": "2",
                    "HIERARCHY_DISPLAY_FOLDER": "",
                    "INSTANCE_SELECTION": "2",
                    "GROUPING_BEHAVIOR": "1",
                    "STRUCTURE_TYPE": "Natural",
                })
                hier_ordinal += 1
    return rows


def build_mdschema_levels(handler, restrictions: dict) -> list[dict]:
    rows = []
    dim_filter = restrictions.get("DIMENSION_UNIQUE_NAME")
    hier_filter = restrictions.get("HIERARCHY_UNIQUE_NAME")
    level_filter = restrictions.get("LEVEL_UNIQUE_NAME")
    for cube in handler._iter_filtered_cubes(restrictions):
        visible_measures = handler._visible_measures(cube)
        if (
            handler._matches_identifier(dim_filter, "[Measures]", "Measures")
            and handler._matches_identifier(hier_filter, "[Measures]", "Measures")
            and visible_measures
        ):
            level_uname = "[Measures].[MeasuresLevel]"
            if handler._matches_identifier(level_filter, level_uname, "MeasuresLevel"):
                rows.append({
                    "CATALOG_NAME": handler.config.catalog,
                    "SCHEMA_NAME": None,
                    "CUBE_NAME": cube.name,
                    "DIMENSION_UNIQUE_NAME": "[Measures]",
                    "HIERARCHY_UNIQUE_NAME": "[Measures]",
                    "LEVEL_NAME": "MeasuresLevel",
                    "LEVEL_UNIQUE_NAME": level_uname,
                    "LEVEL_GUID": None,
                    "LEVEL_CAPTION": "MeasuresLevel",
                    "LEVEL_NUMBER": "0",
                    "LEVEL_TYPE": "2",
                    "LEVEL_CARDINALITY": f"{float(len(visible_measures)):.1f}",
                    "DESCRIPTION": "",
                    "CUSTOM_ROLLUP_SETTINGS": "0",
                    "LEVEL_UNIQUE_SETTINGS": "0",
                    "LEVEL_IS_VISIBLE": "True" if visible_measures else "False",
                    "LEVEL_ORDERING_PROPERTY": "MeasuresLevel",
                    "LEVEL_DBTYPE": "3",
                    "LEVEL_MASTER_UNIQUE_NAME": None,
                    "LEVEL_NAME_SQL_COLUMN_NAME": None,
                    "LEVEL_KEY_SQL_COLUMN_NAME": None,
                    "LEVEL_UNIQUE_NAME_SQL_COLUMN_NAME": None,
                    "LEVEL_ATTRIBUTE_HIERARCHY_NAME": None,
                    "LEVEL_KEY_CARDINALITY": "1",
                    "LEVEL_ORIGIN": "1",
                })
        for dim in cube.dimensions:
            for level in dim.hierarchy:
                level_visible = bool(getattr(level, "visible", True))
                uname = f"[{dim.name}].[{level.name}]"
                if not handler._matches_identifier(dim_filter, f"[{dim.name}]", dim.name, uname):
                    continue
                if not handler._matches_identifier(hier_filter, uname, level.name):
                    continue
                if not level_visible and level_filter in (None, ""):
                    continue
                all_level_uname = f"{uname}.[(All)]"
                data_level_uname = f"{uname}.[{level.name}]"
                if handler._matches_identifier(level_filter, all_level_uname, "(All)"):
                    rows.append({
                        "CATALOG_NAME": handler.config.catalog,
                        "SCHEMA_NAME": None,
                        "CUBE_NAME": cube.name,
                        "DIMENSION_UNIQUE_NAME": f"[{dim.name}]",
                        "HIERARCHY_UNIQUE_NAME": uname,
                        "LEVEL_NAME": "(All)",
                        "LEVEL_UNIQUE_NAME": all_level_uname,
                        "LEVEL_GUID": None,
                        "LEVEL_CAPTION": "(All)",
                        "LEVEL_NUMBER": "0",
                        "LEVEL_CARDINALITY": "1.0",
                        "LEVEL_TYPE": "1",
                        "DESCRIPTION": "",
                        "CUSTOM_ROLLUP_SETTINGS": "0",
                        "LEVEL_UNIQUE_SETTINGS": "0",
                        "LEVEL_IS_VISIBLE": "True" if level_visible else "False",
                        "LEVEL_ORDERING_PROPERTY": "(All)",
                        "LEVEL_DBTYPE": "3",
                        "LEVEL_MASTER_UNIQUE_NAME": None,
                        "LEVEL_NAME_SQL_COLUMN_NAME": None,
                        "LEVEL_KEY_SQL_COLUMN_NAME": None,
                        "LEVEL_UNIQUE_NAME_SQL_COLUMN_NAME": None,
                        "LEVEL_ATTRIBUTE_HIERARCHY_NAME": None,
                        "LEVEL_KEY_CARDINALITY": "1",
                        "LEVEL_ORIGIN": "2",
                    })
                if handler._matches_identifier(level_filter, data_level_uname, level.name):
                    rows.append({
                        "CATALOG_NAME": handler.config.catalog,
                        "SCHEMA_NAME": None,
                        "CUBE_NAME": cube.name,
                        "DIMENSION_UNIQUE_NAME": f"[{dim.name}]",
                        "HIERARCHY_UNIQUE_NAME": uname,
                        "LEVEL_NAME": level.name,
                        "LEVEL_UNIQUE_NAME": data_level_uname,
                        "LEVEL_GUID": None,
                        "LEVEL_CAPTION": level.name,
                        "LEVEL_NUMBER": "1",
                        "LEVEL_CARDINALITY": "0.0",
                        "LEVEL_TYPE": "0",
                        "DESCRIPTION": "",
                        "CUSTOM_ROLLUP_SETTINGS": "0",
                        "LEVEL_UNIQUE_SETTINGS": "0",
                        "LEVEL_IS_VISIBLE": "True" if level_visible else "False",
                        "LEVEL_ORDERING_PROPERTY": level.name,
                        "LEVEL_DBTYPE": handler._level_dbtype(cube, level.column),
                        "LEVEL_MASTER_UNIQUE_NAME": None,
                        "LEVEL_NAME_SQL_COLUMN_NAME": f"NAME( [${dim.name}].[{level.name}] )",
                        "LEVEL_KEY_SQL_COLUMN_NAME": f"KEY( [${dim.name}].[{level.name}] )",
                        "LEVEL_UNIQUE_NAME_SQL_COLUMN_NAME": f"UNIQUENAME( [${dim.name}].[{level.name}] )",
                        "LEVEL_ATTRIBUTE_HIERARCHY_NAME": level.name,
                        "LEVEL_KEY_CARDINALITY": "1",
                        "LEVEL_ORIGIN": "2",
                    })
    return rows
