"""
XMLA Discover Handler — Responds to Excel's metadata requests.

Builds the field list Excel shows in the PivotTable Fields pane.
Most metadata rows are generated from cube config; member rows query backend domains.
"""
import logging
import os
from lxml import etree
from piv_server.models.cube_config import CatalogConfig
from piv_server.sql.backend import create_backend, SqlBackend
from piv_server.xmla.discover_csdl import build_csdl_response
from piv_server.xmla.discover_dimensions import (
    build_mdschema_dimensions,
    build_mdschema_hierarchies,
    build_mdschema_levels,
)
from piv_server.xmla.discover_members import build_mdschema_members, build_mdschema_properties
from piv_server.xmla.discover_properties import build_discover_properties
from piv_server.xmla.namespaces import SOAP_NS, XMLA_NS, ROWSET_NS, XSD_NS, NSMAP, ROWSET_NSMAP
from piv_server.xmla.discover_static import (
    _POWERBI_RESTRICTION_MASKS,
    _POWERBI_SCHEMA_RESTRICTIONS,
    _EMPTY_ROWSET_COLUMNS,
    _ROWSET_COLUMN_TYPES,
    _SCHEMA_DEFS,
)

logger = logging.getLogger(__name__)
_CACHEABLE_DISCOVER_TYPES = {
    "DISCOVER_DATASOURCES",
    "DISCOVER_PROPERTIES",
    "DBSCHEMA_CATALOGS",
    "MDSCHEMA_CUBES",
    "MDSCHEMA_DIMENSIONS",
    "MDSCHEMA_HIERARCHIES",
    "MDSCHEMA_LEVELS",
    "MDSCHEMA_MEASURES",
    "MDSCHEMA_PROPERTIES",
    "MDSCHEMA_MEASUREGROUPS",
    "MDSCHEMA_MEASUREGROUP_DIMENSIONS",
    "MDSCHEMA_SETS",
    "MDSCHEMA_KPIS",
    "MDSCHEMA_ACTIONS",
    "MDSCHEMA_FUNCTIONS",
    "MDSCHEMA_INPUT_DATASOURCES",
    "DBSCHEMA_COLUMNS",
    "DBSCHEMA_PROVIDER_TYPES",
    "DISCOVER_INSTANCES",
    "DISCOVER_XML_METADATA",
}


class DiscoverHandler:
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
        self._conn = conn
        self._backend: SqlBackend | None = None
        self._table_types_cache: dict[tuple[str, str], dict[str, str]] = {}
        self._distinct_values_cache: dict[tuple[str, str, str, str, int], list[str]] = (
            distinct_values_cache if distinct_values_cache is not None else {}
        )
        self._cardinality_cache: dict[tuple[str, str, str], int] = (
            cardinality_cache if cardinality_cache is not None else {}
        )
        self._schema_rowsets_response_bytes: bytes | None = None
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
        self._member_search_limit = self._env_int(
            "PIV_MEMBER_SEARCH_LIMIT",
            default=200,
            min_value=1,
        )
        self._stable_schema_timestamp = os.getenv("PIV_LAST_SCHEMA_UPDATE", "2025-01-01T00:00:00").strip() or "2025-01-01T00:00:00"
        self._discover_response_cache: dict[tuple[str, tuple], bytes] = {}
        self.handlers = {
            "DISCOVER_DATASOURCES": self._discover_datasources,
            "DISCOVER_PROPERTIES": self._discover_properties,
            "DISCOVER_SCHEMA_ROWSETS": self._discover_schema_rowsets,
            "DISCOVER_ENUMERATORS": self._empty,
            "DISCOVER_KEYWORDS": self._empty,
            "DISCOVER_LITERALS": self._empty,
            "DBSCHEMA_CATALOGS": self._dbschema_catalogs,
            "DBSCHEMA_TABLES": self._empty,
            "MDSCHEMA_CUBES": self._mdschema_cubes,
            "MDSCHEMA_DIMENSIONS": self._mdschema_dimensions,
            "MDSCHEMA_HIERARCHIES": self._mdschema_hierarchies,
            "MDSCHEMA_LEVELS": self._mdschema_levels,
            "MDSCHEMA_MEASURES": self._mdschema_measures,
            "MDSCHEMA_MEMBERS": self._mdschema_members,
            "MDSCHEMA_PROPERTIES": self._mdschema_properties,
            "MDSCHEMA_SETS": self._empty,
            "MDSCHEMA_KPIS": self._empty,
            "MDSCHEMA_ACTIONS": self._empty,
            "MDSCHEMA_MEASUREGROUPS": self._mdschema_measuregroups,
            "MDSCHEMA_MEASUREGROUP_DIMENSIONS": self._mdschema_measuregroup_dimensions,
            "MDSCHEMA_FUNCTIONS": self._empty,
            "MDSCHEMA_INPUT_DATASOURCES": self._empty,
            "DBSCHEMA_COLUMNS": self._empty,
            "DBSCHEMA_PROVIDER_TYPES": self._empty,
            "DISCOVER_INSTANCES": self._empty,
            "DISCOVER_XML_METADATA": self._empty,
        }

    def _get_backend(self) -> SqlBackend:
        if self._backend is None:
            self._backend = create_backend(self.backend_type, conn=self._conn)
        return self._backend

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

    def get_level_cardinality(
        self,
        *,
        cube_name: str,
        table: str,
        level_column: str,
    ) -> int:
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

    def classify_level_cardinality(self, cardinality: int) -> str:
        if cardinality <= self._member_low_cardinality_max:
            return "low"
        if cardinality <= self._member_high_cardinality_max:
            return "mid"
        return "high"

    def get_level_member_values(
        self,
        *,
        cube_name: str,
        table: str,
        level_column: str,
        search_text: str | None = None,
        exact_value: str | None = None,
        limit: int | None = None,
    ) -> list[str]:
        backend = self._get_backend()
        cardinality = self.get_level_cardinality(
            cube_name=cube_name,
            table=table,
            level_column=level_column,
        )
        tier = self.classify_level_cardinality(cardinality)
        row_limit = int(limit) if limit is not None and int(limit) > 0 else None
        search_term = str(search_text or "").strip()

        if exact_value is not None:
            try:
                return backend.search_distinct_values(
                    table,
                    level_column,
                    str(exact_value),
                    limit=1 if row_limit is None else max(1, row_limit),
                    mode="exact",
                )
            except Exception:
                return []

        if search_term:
            try:
                return backend.search_distinct_values(
                    table,
                    level_column,
                    search_term,
                    limit=self._member_search_limit if row_limit is None else max(1, row_limit),
                    mode="prefix",
                )
            except Exception:
                return []

        if tier == "low":
            cache_key = (cube_name, table, level_column, "full", -1)
            cached_values = self._distinct_values_cache.get(cache_key)
            if cached_values is not None:
                return cached_values
            try:
                values = backend.get_distinct_values(table, level_column, limit=None)
            except Exception:
                values = []
            self._distinct_values_cache[cache_key] = values
            return values

        if tier == "mid":
            top_limit = self._member_mid_top_limit if row_limit is None else max(1, row_limit)
            cache_key = (cube_name, table, level_column, "top", int(top_limit))
            cached_values = self._distinct_values_cache.get(cache_key)
            if cached_values is not None:
                return cached_values
            try:
                values = backend.get_top_distinct_values(table, level_column, limit=top_limit)
            except Exception:
                values = []
            self._distinct_values_cache[cache_key] = values
            return values

        return []

    def get_cached_distinct_values(
        self,
        *,
        cube_name: str,
        table: str,
        level_column: str,
        limit: int | None = None,
    ) -> list[str]:
        # Callers migrated to tiered behavior through this compatibility method.
        return self.get_level_member_values(
            cube_name=cube_name,
            table=table,
            level_column=level_column,
            limit=limit,
        )

    def preload_distinct_values(self) -> None:
        """Warm only low-cardinality level members at startup."""
        warmed = 0
        for cube in self.config.cubes:
            table = cube.get_table(self.backend_type)
            for dim in cube.dimensions:
                for level in dim.hierarchy:
                    cardinality = self.get_level_cardinality(
                        cube_name=cube.name,
                        table=table,
                        level_column=level.column,
                    )
                    if self.classify_level_cardinality(cardinality) != "low":
                        continue
                    self.get_level_member_values(
                        cube_name=cube.name,
                        table=table,
                        level_column=level.column,
                    )
                    warmed += 1
        logger.debug("Prewarmed low-cardinality member domains: %d", warmed)

    def member_search_limit(self) -> int:
        return self._member_search_limit

    def handle(self, discover_element: etree._Element, request_type: str) -> etree._Element:
        restrictions = self._parse_restrictions(discover_element)
        logger.debug(f"Discover {request_type} restrictions={restrictions}")

        if request_type == "DISCOVER_SCHEMA_ROWSETS":
            return self._build_schema_rowsets_response()

        if request_type == "DISCOVER_CSDL_METADATA":
            def _lookup_sql_type(cube_name: str, _dim_name: str, column_name: str) -> str | None:
                cube = self.config.find_cube(cube_name)
                if cube is None:
                    return None
                table = cube.get_table(self.backend_type)
                return self._get_table_column_types(table).get(column_name)

            return build_csdl_response(self.config, restrictions, column_type_lookup=_lookup_sql_type)

        handler = self.handlers.get(request_type)
        if handler is None:
            logger.warning(f"Unhandled discover type: {request_type}")
            return self._build_rowset_response([], request_type=request_type)

        cache_key: tuple[str, tuple] | None = None
        if request_type in _CACHEABLE_DISCOVER_TYPES:
            cache_key = (request_type, self._restriction_cache_key(restrictions))
            cached = self._discover_response_cache.get(cache_key)
            if cached is not None:
                return etree.fromstring(cached)

        rows = handler(restrictions)
        response = self._build_rowset_response(rows, request_type=request_type)
        if cache_key is not None:
            self._discover_response_cache[cache_key] = etree.tostring(response)
        return response

    @staticmethod
    def _restriction_cache_key(restrictions: dict) -> tuple:
        out: list[tuple[str, tuple | str | None]] = []
        for key in sorted(restrictions):
            value = restrictions[key]
            if isinstance(value, list):
                out.append((str(key), tuple("" if v is None else str(v) for v in value)))
            else:
                out.append((str(key), None if value is None else str(value)))
        return tuple(out)

    def _parse_restrictions(self, el: etree._Element) -> dict:
        restrictions = {}
        rl = el.find(f".//{{{XMLA_NS}}}RestrictionList")
        if rl is not None:
            for child in rl:
                key = etree.QName(child).localname
                # MSOLAP may send multiple <Value> sub-elements
                values = child.findall("Value")
                if not values:
                    values = child.findall(f"{{{XMLA_NS}}}Value")
                if values:
                    restrictions[key] = [v.text for v in values]
                else:
                    restrictions[key] = child.text
        return restrictions

    def _empty(self, r: dict) -> list[dict]:
        return []

    @staticmethod
    def _norm_identifier(value: object | None) -> str:
        if value is None:
            return ""
        s = str(value).strip()
        if not s:
            return ""
        s = s.replace("].[", ".")
        s = s.replace("[", "").replace("]", "")
        return s.casefold()

    def _matches_identifier(self, filter_value: object | None, *candidates: object | None) -> bool:
        if filter_value in (None, ""):
            return True
        wanted = self._norm_identifier(filter_value)
        return any(self._norm_identifier(c) == wanted for c in candidates)

    def _get_table_column_types(self, table: str) -> dict[str, str]:
        cache_key = (self.backend_type, table)
        cached = self._table_types_cache.get(cache_key)
        if cached is not None:
            return cached

        out: dict[str, str] = {}
        try:
            if self.backend_type == "duckdb":
                table_lit = table.replace("'", "''")
                rows = self._get_backend().execute(f"PRAGMA table_info('{table_lit}')")
                for row in rows:
                    name = str(row.get("name") or "").strip()
                    col_type = str(row.get("type") or "").strip()
                    if name:
                        out[name] = col_type
        except Exception:
            out = {}

        self._table_types_cache[cache_key] = out
        return out

    @staticmethod
    def _ole_dbtype_for_sql_type(sql_type: str | None) -> str:
        t = (sql_type or "").strip().upper()
        if not t:
            return "130"  # DBTYPE_WSTR
        if any(x in t for x in ("DATE", "TIME", "TIMESTAMP")):
            return "7"  # DBTYPE_DATE
        if any(
            x in t
            for x in (
                "INT",
                "BIGINT",
                "SMALLINT",
                "TINYINT",
                "HUGEINT",
                "UBIGINT",
                "UINTEGER",
                "USMALLINT",
                "UTINYINT",
            )
        ):
            return "20"  # DBTYPE_I8
        if any(x in t for x in ("DECIMAL", "NUMERIC", "DOUBLE", "FLOAT", "REAL")):
            return "5"  # DBTYPE_R8
        if "BOOL" in t:
            return "11"  # DBTYPE_BOOL
        return "130"  # DBTYPE_WSTR

    def _level_dbtype(self, cube, column: str) -> str:
        table = cube.get_table(self.backend_type)
        col_types = self._get_table_column_types(table)
        return self._ole_dbtype_for_sql_type(col_types.get(column))

    @staticmethod
    def _measure_group_name(cube) -> str:
        if cube.dimensions:
            return cube.dimensions[0].name
        return "default"

    def _iter_filtered_cubes(self, restrictions: dict):
        cube_filter = restrictions.get("CUBE_NAME")
        for cube in self.config.cubes:
            if self._matches_identifier(cube_filter, cube.name, f"[{cube.name}]"):
                yield cube

    @staticmethod
    def _visible_measures(cube) -> list:
        return [m for m in cube.measures if getattr(m, "visible", True)]

    # ── DISCOVER ──────────────────────────────────────────────

    def _discover_datasources(self, r: dict) -> list[dict]:
        return [{"DataSourceName": "piv-server", "DataSourceDescription": "piv XMLA proxy",
                 "URL": "", "DataSourceInfo": self.config.catalog, "ProviderName": "piv",
                 "ProviderType": "MDP", "AuthenticationMode": "Unauthenticated"}]

    def _discover_properties(self, r: dict) -> list[dict]:
        return build_discover_properties(self.config.catalog, r)
    def _discover_schema_rowsets(self, r: dict) -> list[dict]:
        # Not used directly — _build_schema_rowsets_response handles this
        return []

    # ── DB SCHEMA ─────────────────────────────────────────────

    def _dbschema_catalogs(self, r: dict) -> list[dict]:
        return [{"CATALOG_NAME": self.config.catalog}]

    # ── MD SCHEMA ─────────────────────────────────────────────

    def _mdschema_cubes(self, r: dict) -> list[dict]:
        rows: list[dict] = []
        for c in self._iter_filtered_cubes(r):
            rows.append({
                "CATALOG_NAME": self.config.catalog,
                "SCHEMA_NAME": None,
                "CUBE_NAME": c.name,
                "CUBE_TYPE": "CUBE",
                "CUBE_GUID": None,
                "CREATED_ON": None,
                "LAST_SCHEMA_UPDATE": self._stable_schema_timestamp,
                "SCHEMA_UPDATED_BY": None,
                "LAST_DATA_UPDATE": self._stable_schema_timestamp,
                "DATA_UPDATED_BY": None,
                "DESCRIPTION": "",
                "IS_DRILLTHROUGH_ENABLED": "True",
                "IS_LINKABLE": "False",
                "IS_WRITE_ENABLED": "False",
                "IS_SQL_ENABLED": "False",
                "CUBE_CAPTION": c.name,
                "BASE_CUBE_NAME": None,
                "CUBE_SOURCE": "1",
                "PREFERRED_QUERY_PATTERNS": "3",
            })
        return rows

    def _mdschema_dimensions(self, r: dict) -> list[dict]:
        return build_mdschema_dimensions(self, r)

    def _mdschema_hierarchies(self, r: dict) -> list[dict]:
        return build_mdschema_hierarchies(self, r)

    def _mdschema_levels(self, r: dict) -> list[dict]:
        return build_mdschema_levels(self, r)

    def _mdschema_measures(self, r: dict) -> list[dict]:
        rows = []
        measure_filter = r.get("MEASURE_UNIQUE_NAME")
        mg_filter = r.get("MEASUREGROUP_NAME")
        agg_map = {
            "sum": "1",
            "count": "2",
            "min": "3",
            "max": "4",
            "avg": "5",
            "distinctcount": "11",
            "product": "127",
        }
        for cube in self._iter_filtered_cubes(r):
            group_name = self._measure_group_name(cube)
            if not self._matches_identifier(mg_filter, group_name):
                continue
            for m in cube.measures:
                uname = f"[Measures].[{m.name}]"
                if not self._matches_identifier(measure_filter, uname, m.name):
                    continue
                is_default = m.name.strip().lower() == "__default measure"
                is_visible = bool(getattr(m, "visible", True))
                if not is_visible and measure_filter in (None, ""):
                    continue
                agg = "127" if is_default else agg_map.get(m.aggregation.lower(), "0")
                data_type = "12" if is_default else self._level_dbtype(cube, m.column)
                rows.append({
                    "CATALOG_NAME": self.config.catalog,
                    "SCHEMA_NAME": None,
                    "CUBE_NAME": cube.name,
                    "MEASURE_NAME": m.name,
                    "MEASURE_UNIQUE_NAME": uname,
                    "MEASURE_CAPTION": m.name,
                    "MEASURE_GUID": None,
                    "MEASURE_AGGREGATOR": agg,
                    "DATA_TYPE": data_type,
                    "NUMERIC_PRECISION": "16",
                    "NUMERIC_SCALE": "-1",
                    "MEASURE_UNITS": None,
                    "DESCRIPTION": "",
                    "EXPRESSION": None,
                    "MEASURE_IS_VISIBLE": "True" if is_visible else "False",
                    "LEVELS_LIST": None,
                    "MEASURE_NAME_SQL_COLUMN_NAME": m.column,
                    "MEASURE_UNQUALIFIED_CAPTION": m.name,
                    "MEASUREGROUP_NAME": group_name,
                    "MEASURE_DISPLAY_FOLDER": None,
                    "DEFAULT_FORMAT_STRING": m.format_string or None,
                })
        return rows

    def _mdschema_members(self, r: dict) -> list[dict]:
        return build_mdschema_members(self, r)

    def _mdschema_properties(self, r: dict) -> list[dict]:
        return build_mdschema_properties(self, r)

    def _mdschema_measuregroups(self, r: dict) -> list[dict]:
        rows = []
        mg_filter = r.get("MEASUREGROUP_NAME")
        for cube in self._iter_filtered_cubes(r):
            visible_measures = self._visible_measures(cube)
            if not visible_measures:
                continue
            group_name = self._measure_group_name(cube)
            if not self._matches_identifier(mg_filter, group_name):
                continue
            rows.append({
                "CATALOG_NAME": self.config.catalog,
                "SCHEMA_NAME": None,
                "CUBE_NAME": cube.name,
                "MEASUREGROUP_NAME": group_name,
                "MEASUREGROUP_CAPTION": group_name,
                "IS_WRITE_ENABLED": "false",
                "DESCRIPTION": "",
            })
        return rows

    def _mdschema_measuregroup_dimensions(self, r: dict) -> list[dict]:
        rows = []
        mg_filter = r.get("MEASUREGROUP_NAME")
        for cube in self._iter_filtered_cubes(r):
            visible_measures = self._visible_measures(cube)
            if not visible_measures:
                continue
            group_name = self._measure_group_name(cube)
            if not self._matches_identifier(mg_filter, group_name):
                continue
            rows.append({
                "CATALOG_NAME": self.config.catalog,
                "SCHEMA_NAME": None,
                "CUBE_NAME": cube.name,
                "MEASUREGROUP_NAME": group_name,
                "MEASUREGROUP_CARDINALITY": "ONE",
                "DIMENSION_UNIQUE_NAME": "[Measures]",
                "DIMENSION_CARDINALITY": "MANY",
                "DIMENSION_IS_VISIBLE": "true" if visible_measures else "false",
                "DIMENSION_GRANULARITY": "[Measures]",
                "DIMENSION_IS_FACT_DIMENSION": "true",
                "DIMENSION_PATH": None,
            })
            for dim in cube.dimensions:
                first_hier = f"[{dim.name}].[{dim.hierarchy[0].name}]" if dim.hierarchy else f"[{dim.name}]"
                rows.append({
                    "CATALOG_NAME": self.config.catalog,
                    "SCHEMA_NAME": None,
                    "CUBE_NAME": cube.name,
                    "MEASUREGROUP_NAME": group_name,
                    "MEASUREGROUP_CARDINALITY": "ONE",
                    "DIMENSION_UNIQUE_NAME": f"[{dim.name}]",
                    "DIMENSION_CARDINALITY": "MANY",
                    "DIMENSION_IS_VISIBLE": "true",
                    "DIMENSION_GRANULARITY": first_hier,
                    "DIMENSION_IS_FACT_DIMENSION": "false",
                    "DIMENSION_PATH": None,
                })
        return rows

    # ── CSDL METADATA ────────────────────────────────────────

    # ── Response builders ─────────────────────────────────────

    def _build_schema_rowsets_response(self) -> etree._Element:
        """Build DISCOVER_SCHEMA_ROWSETS with nested Restrictions elements and XSD schema."""
        if self._schema_rowsets_response_bytes is not None:
            return etree.fromstring(self._schema_rowsets_response_bytes)

        envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
        body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
        dr = etree.SubElement(body, f"{{{XMLA_NS}}}DiscoverResponse")
        ret = etree.SubElement(dr, f"{{{XMLA_NS}}}return")
        root = etree.SubElement(ret, f"{{{ROWSET_NS}}}root", nsmap=ROWSET_NSMAP)

        # XSD schema for DISCOVER_SCHEMA_ROWSETS (required by MSOLAP)
        SQL_NS = "urn:schemas-microsoft-com:xml-sql"
        schema = etree.SubElement(root, f"{{{XSD_NS}}}schema", nsmap={"sql": SQL_NS})
        schema.set("targetNamespace", ROWSET_NS)
        schema.set("elementFormDefault", "qualified")

        # root element
        root_el = etree.SubElement(schema, f"{{{XSD_NS}}}element")
        root_el.set("name", "root")
        root_ct = etree.SubElement(root_el, f"{{{XSD_NS}}}complexType")
        root_seq = etree.SubElement(root_ct, f"{{{XSD_NS}}}sequence")
        root_seq.set("minOccurs", "0")
        root_seq.set("maxOccurs", "unbounded")
        row_ref = etree.SubElement(root_seq, f"{{{XSD_NS}}}element")
        row_ref.set("name", "row")
        row_ref.set("type", "row")

        # row complex type
        row_ct = etree.SubElement(schema, f"{{{XSD_NS}}}complexType")
        row_ct.set("name", "row")
        row_seq = etree.SubElement(row_ct, f"{{{XSD_NS}}}sequence")
        for col_name, col_type, extra in [
            ("SchemaName", "xsd:string", {}),
            ("SchemaGuid", "xsd:string", {}),
            ("Restrictions", None, {"maxOccurs": "unbounded"}),  # complex
            ("Description", "xsd:string", {}),
            ("RestrictionsMask", "xsd:long", {}),
        ]:
            col_el = etree.SubElement(row_seq, f"{{{XSD_NS}}}element")
            col_el.set("name", col_name)
            col_el.set("minOccurs", "0")
            if col_type:
                col_el.set("type", col_type)
            for k, v in extra.items():
                col_el.set(k, v)
            if col_name == "Restrictions":
                # Inline complex type for nested Restrictions
                r_ct = etree.SubElement(col_el, f"{{{XSD_NS}}}complexType")
                r_seq = etree.SubElement(r_ct, f"{{{XSD_NS}}}sequence")
                for sub_name in ("Name", "Type"):
                    sub_el = etree.SubElement(r_seq, f"{{{XSD_NS}}}element")
                    sub_el.set("name", sub_name)
                    sub_el.set("type", "xsd:string")

        # Data rows — advertise all schemas from _SCHEMA_DEFS
        for name, schema_def in _SCHEMA_DEFS.items():
            guid, restrictions, description = schema_def
            restrictions = _POWERBI_SCHEMA_RESTRICTIONS.get(name, restrictions)

            row = etree.SubElement(root, f"{{{ROWSET_NS}}}row")

            sn = etree.SubElement(row, f"{{{ROWSET_NS}}}SchemaName")
            sn.text = name

            sg = etree.SubElement(row, f"{{{ROWSET_NS}}}SchemaGuid")
            sg.text = guid

            # Nested Restrictions: each restriction is a repeated <Restrictions> element
            for rname, rtype in restrictions:
                r_el = etree.SubElement(row, f"{{{ROWSET_NS}}}Restrictions")
                r_name = etree.SubElement(r_el, f"{{{ROWSET_NS}}}Name")
                r_name.text = rname
                r_type = etree.SubElement(r_el, f"{{{ROWSET_NS}}}Type")
                r_type.text = rtype

            desc = etree.SubElement(row, f"{{{ROWSET_NS}}}Description")
            desc.text = description

            # Prefer captured Power BI mask when available.
            mask = _POWERBI_RESTRICTION_MASKS.get(name)
            if mask is None:
                mask = (1 << len(restrictions)) - 1 if restrictions else 0
            rm = etree.SubElement(row, f"{{{ROWSET_NS}}}RestrictionsMask")
            rm.text = str(mask)

        self._schema_rowsets_response_bytes = etree.tostring(envelope)
        return etree.fromstring(self._schema_rowsets_response_bytes)

    def _build_rowset_response(self, rows: list[dict], request_type: str | None = None) -> etree._Element:
        envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
        body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
        dr = etree.SubElement(body, f"{{{XMLA_NS}}}DiscoverResponse")
        ret = etree.SubElement(dr, f"{{{XMLA_NS}}}return")
        root = etree.SubElement(ret, f"{{{ROWSET_NS}}}root", nsmap=ROWSET_NSMAP)

        # XSD schema — MSOLAP requires this even for empty responses
        SQL_NS = "urn:schemas-microsoft-com:xml-sql"
        schema = etree.SubElement(root, f"{{{XSD_NS}}}schema", nsmap={"sql": SQL_NS})
        schema.set("targetNamespace", ROWSET_NS)
        schema.set("elementFormDefault", "qualified")

        root_el = etree.SubElement(schema, f"{{{XSD_NS}}}element")
        root_el.set("name", "root")
        root_ct = etree.SubElement(root_el, f"{{{XSD_NS}}}complexType")
        root_seq = etree.SubElement(root_ct, f"{{{XSD_NS}}}sequence")
        root_seq.set("minOccurs", "0")
        root_seq.set("maxOccurs", "unbounded")
        row_ref = etree.SubElement(root_seq, f"{{{XSD_NS}}}element")
        row_ref.set("name", "row")
        row_ref.set("type", "row")

        row_ct = etree.SubElement(schema, f"{{{XSD_NS}}}complexType")
        row_ct.set("name", "row")
        row_seq = etree.SubElement(row_ct, f"{{{XSD_NS}}}sequence")
        ordered_keys: list[str] = []
        seen: set[str] = set()
        for row_data in rows:
            for key in row_data.keys():
                if key in seen:
                    continue
                seen.add(key)
                ordered_keys.append(key)

        if not ordered_keys and request_type:
            explicit = _EMPTY_ROWSET_COLUMNS.get(request_type, [])
            if explicit:
                ordered_keys = list(explicit)
            else:
                # Broad fallback: derive a reasonable column schema from the
                # mirrored Power BI restriction definitions for this rowset.
                inferred = [name for name, _ in _POWERBI_SCHEMA_RESTRICTIONS.get(request_type, [])]
                if inferred:
                    ordered_keys = inferred
                else:
                    # Never emit a column-less rowset; MSOLAP rejects it.
                    ordered_keys = ["Name"]

        for key in ordered_keys:
            col_el = etree.SubElement(row_seq, f"{{{XSD_NS}}}element")
            col_el.set("name", key)
            col_type = _ROWSET_COLUMN_TYPES.get(request_type or "", {}).get(key, "xsd:string")
            col_el.set("type", col_type)
            col_el.set("minOccurs", "0")

        for row_data in rows:
            row = etree.SubElement(root, f"{{{ROWSET_NS}}}row")
            for key in ordered_keys:
                if key not in row_data:
                    continue
                value = row_data[key]
                if value is None:
                    continue
                col = etree.SubElement(row, f"{{{ROWSET_NS}}}{key}")
                col_type = _ROWSET_COLUMN_TYPES.get(request_type or "", {}).get(key, "xsd:string")
                if col_type == "xsd:boolean":
                    if isinstance(value, str):
                        col.text = "true" if value.strip().lower() in {"true", "1"} else "false"
                    else:
                        col.text = "true" if bool(value) else "false"
                elif col_type in {"xsd:int", "xsd:long", "xsd:short"}:
                    try:
                        col.text = str(int(float(value)))
                    except Exception:
                        col.text = "0"
                elif col_type in {"xsd:unsignedInt", "xsd:unsignedLong", "xsd:unsignedShort"}:
                    try:
                        parsed = int(float(value))
                    except Exception:
                        parsed = 0
                    col.text = str(parsed if parsed >= 0 else 0)
                elif col_type == "xsd:double":
                    try:
                        col.text = str(float(value))
                    except Exception:
                        col.text = "0.0"
                else:
                    col.text = str(value)
        return envelope


