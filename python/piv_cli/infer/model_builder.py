"""
Model Builder  Auto-infer a cube model from any data source.

This is the core of `piv serve`'s zero-config experience.
Given a DuckDB connection and table name, it:
1. Reads the schema (column names, types)
2. Computes cardinality stats
3. Applies heuristics to classify columns as measures, dimensions, or skip
4. Detects potential hierarchies (e.g., country  region  city)
5. Auto-generates time dimension hierarchies from date columns
6. Returns a CatalogConfig ready to serve

DESIGN PRINCIPLES:
- Better to show a field that's useless than hide one the user needs
- Measures default to SUM (most common aggregation)
- Every string column with reasonable cardinality becomes a dimension
- Date columns always get Year  Quarter  Month  Date hierarchy
- Column name heuristics override type-based rules
"""
from __future__ import annotations
import re
import logging
from dataclasses import dataclass

import duckdb

from piv_server.models.cube_config import (
    CatalogConfig, CubeConfig, SourceConfig,
    MeasureConfig, DimensionConfig, LevelConfig,
)

logger = logging.getLogger(__name__)


#  Column Classification Rules 

# Column name patterns that strongly signal measures
MEASURE_NAME_PATTERNS = [
    r'(?:^|_)(?:revenue|sales|amount|total|cost|price|profit|margin|fee|tax|discount)(?:$|_)',
    r'(?:^|_)(?:count|cnt|qty|quantity|num|number)(?:$|_)',
    r'(?:^|_)(?:avg|average|mean|median|sum|min|max)(?:$|_)',
    r'(?:^|_)(?:rate|ratio|percent|pct|score|weight|balance|budget)(?:$|_)',
    r'(?:^|_)(?:duration|elapsed|latency|size|bytes|mb|gb)(?:$|_)',
]

# Column name patterns that strongly signal dimensions
DIMENSION_NAME_PATTERNS = [
    r'(?:^|_)(?:name|category|type|status|group|class|tier|level|kind|mode)(?:$|_)',
    r'(?:^|_)(?:country|region|city|state|province|area|zone|district|location)(?:$|_)',
    r'(?:^|_)(?:department|team|division|unit|org|segment|channel|source|medium)(?:$|_)',
    r'(?:^|_)(?:brand|vendor|supplier|manufacturer|publisher|provider)(?:$|_)',
    r'(?:^|_)(?:gender|age_group|cohort|bucket|range)(?:$|_)',
    r'(?:^|_)(?:year|quarter|month|week|day|hour)(?:$|_)',
]

# Column name patterns that signal "skip this"
SKIP_NAME_PATTERNS = [
    r'(?:^|_)(?:id|uuid|guid|key|pk|fk|hash|token|secret|password)$',
    r'(?:^|_)(?:created_at|updated_at|deleted_at|modified_at|inserted_at)$',
    r'(?:^|_)(?:row_num|row_number|index|seq|sequence)$',
    r'(?:^|_)(?:description|comment|note|remarks|text|body|content|url|path|email)$',
]

# Geo hierarchy detection: if these columns coexist, create a hierarchy
GEO_HIERARCHY_GROUPS = [
    ["country", "region", "city"],
    ["country", "state", "city"],
    ["country", "province", "city"],
    ["continent", "country", "city"],
]

# Product hierarchy detection
PRODUCT_HIERARCHY_GROUPS = [
    ["category", "subcategory", "product"],
    ["category", "subcategory", "product_name"],
    ["product_category", "product_subcategory", "product_name"],
    ["product_group", "product_line", "product_name"],
    ["department", "category", "subcategory"],
]

# Org hierarchy detection
ORG_HIERARCHY_GROUPS = [
    ["division", "department", "team"],
    ["business_unit", "department", "team"],
    ["segment", "division", "department"],
]


@dataclass
class ColumnProfile:
    """Profile of a single column after analysis."""
    name: str
    dtype: str                # DuckDB type string
    cardinality: int          # distinct value count
    row_count: int            # total rows
    null_pct: float           # percentage of nulls
    role: str = "unknown"     # measure, dimension, time, skip
    aggregation: str = "sum"  # default agg for measures
    format_string: str = ""


class ModelBuilder:
    """
    Analyze a data source and produce a CubeConfig automatically.
    """

    def __init__(self, conn: duckdb.DuckDBPyConnection):
        self.conn = conn

    def build(self, table: str, catalog_name: str = "auto") -> CatalogConfig:
        """
        Main entry point: analyze table and return a complete CatalogConfig.
        """
        logger.info(f"Auto-inferring model for table: {table}")

        # Step 1: Profile all columns
        profiles = self._profile_columns(table)
        logger.info(f"Profiled {len(profiles)} columns")

        # Step 2: Classify each column
        for p in profiles:
            self._classify_column(p)

        # Log classification results
        for p in profiles:
            logger.info(f"  {p.name}: {p.dtype} (cardinality={p.cardinality})  {p.role}")

        # Step 3: Build measures
        measures = self._build_measures(profiles)

        # Step 4: Build dimensions (with hierarchy detection)
        dimensions = self._build_dimensions(profiles, table)

        # Step 5: Assemble cube
        cube = CubeConfig(
            name=self._table_to_cube_name(table),
            source=SourceConfig(duckdb={"path": ":memory:", "table": table}),
            measures=measures,
            dimensions=dimensions,
        )

        config = CatalogConfig(catalog=catalog_name, cubes=[cube])

        # Summary
        logger.info(
            f"Model: {len(measures)} measures, {len(dimensions)} dimensions "
            f"({sum(len(d.hierarchy) for d in dimensions)} levels)"
        )

        return config

    def build_flat(self, table: str, catalog_name: str = "auto") -> CatalogConfig:
        """
        Build a flat model: one logical table and one field per source column.
        """
        logger.info(f"Building flat model for table: {table}")

        columns = self._list_columns(table)
        if not columns:
            raise ValueError(f"No columns found for table: {table}")

        cube_name = self._table_to_cube_name(table)
        levels = [LevelConfig(name=col_name, column=col_name) for col_name, _ in columns]

        cube = CubeConfig(
            name=cube_name,
            source=SourceConfig(duckdb={"path": ":memory:", "table": table}),
            measures=[
                MeasureConfig(
                    name="Row Count",
                    column="*",
                    aggregation="count",
                    format_string="#,##0",
                )
            ],
            dimensions=[
                DimensionConfig(
                    name=cube_name,
                    type="regular",
                    hierarchy=levels,
                )
            ],
        )

        config = CatalogConfig(catalog=catalog_name, cubes=[cube])
        logger.info(f"Flat model: 1 measure, 1 dimension ({len(levels)} levels)")
        return config

    # Column Profiling

    def _list_columns(self, table: str) -> list[tuple[str, str]]:
        """Return table columns as (name, data_type) in source order."""
        columns = self.conn.execute(
            f"SELECT column_name, data_type FROM information_schema.columns "
            f"WHERE table_name = '{table}' ORDER BY ordinal_position"
        ).fetchall()

        if not columns:
            columns = self.conn.execute(f"DESCRIBE {table}").fetchall()
            columns = [(row[0], row[1]) for row in columns]

        return columns

    def _profile_columns(self, table: str) -> list[ColumnProfile]:
        """Get schema + cardinality stats for all columns."""
        columns = self._list_columns(table)

        # Get row count
        row_count = self.conn.execute(f"SELECT COUNT(*) FROM {table}").fetchone()[0]

        # Get cardinality + null stats for each column
        profiles = []
        for col_name, col_type in columns:
            try:
                stats = self.conn.execute(f"""
                    SELECT 
                        COUNT(DISTINCT "{col_name}") as cardinality,
                        (SUM(CASE WHEN "{col_name}" IS NULL THEN 1 ELSE 0 END) * 100.0 / COUNT(*)) as null_pct
                    FROM {table}
                """).fetchone()

                profiles.append(ColumnProfile(
                    name=col_name,
                    dtype=col_type.upper(),
                    cardinality=stats[0],
                    row_count=row_count,
                    null_pct=round(stats[1], 1),
                ))
            except Exception as e:
                logger.warning(f"Could not profile column {col_name}: {e}")

        return profiles

    #  Column Classification 

    def _classify_column(self, col: ColumnProfile):
        """Classify a column as measure, dimension, time, or skip."""
        name_lower = col.name.lower()
        cardinality_ratio = col.cardinality / max(col.row_count, 1)

        # Rule 1: Name-based skip patterns (strongest signal)
        if self._matches_any(name_lower, SKIP_NAME_PATTERNS):
            # Exception: low-cardinality ID columns might be useful dimensions
            # But only if the cardinality ratio is low (not nearly-unique)
            if name_lower.endswith('_id') and col.cardinality < 50 and cardinality_ratio < 0.5:
                col.role = "dimension"
                return
            col.role = "skip"
            return

        # Rule 2: Date/timestamp types  time dimension
        if self._is_date_type(col.dtype):
            col.role = "time"
            return

        # Rule 3: Name-based measure patterns
        if self._matches_any(name_lower, MEASURE_NAME_PATTERNS):
            col.role = "measure"
            col.aggregation = self._infer_aggregation(name_lower)
            col.format_string = self._infer_format(name_lower)
            return

        # Rule 4: Name-based dimension patterns
        if self._matches_any(name_lower, DIMENSION_NAME_PATTERNS):
            # But if it's numeric with high cardinality, it's probably a measure
            if self._is_numeric_type(col.dtype) and cardinality_ratio > 0.5:
                col.role = "measure"
                col.aggregation = "sum"
                return
            col.role = "dimension"
            return

        # Rule 5: Numeric type heuristics
        if self._is_numeric_type(col.dtype):
            if col.cardinality <= 2:
                # Boolean-like: flag/indicator  dimension
                col.role = "dimension"
            elif cardinality_ratio > 0.1:
                # High cardinality numeric  measure
                col.role = "measure"
                col.aggregation = "sum"
            else:
                # Low cardinality numeric  dimension (e.g., year, rating)
                col.role = "dimension"
            return

        # Rule 6: String type heuristics
        if self._is_string_type(col.dtype):
            if col.cardinality > 10000 or cardinality_ratio > 0.8:
                # Very high cardinality string  probably a name/description, skip
                col.role = "skip"
            elif col.cardinality > 200:
                # Moderate cardinality  dimension but might be noisy
                col.role = "dimension"
            else:
                col.role = "dimension"
            return

        # Default: skip unknown types
        col.role = "skip"

    def _infer_aggregation(self, name: str) -> str:
        """Infer the best default aggregation from column name."""
        if re.search(r'(?:count|cnt|qty|quantity|num|number)', name):
            return "sum"  # counts should be summed
        if re.search(r'(?:avg|average|mean|rate|ratio|percent|pct)', name):
            return "avg"
        if re.search(r'(?:min)', name):
            return "min"
        if re.search(r'(?:max)', name):
            return "max"
        return "sum"

    def _infer_format(self, name: str) -> str:
        """Infer display format from column name."""
        if re.search(r'(?:revenue|sales|cost|price|amount|total|profit|fee|tax|budget|balance)', name):
            return "#,##0.00"
        if re.search(r'(?:percent|pct|rate|ratio)', name):
            return "0.0%"
        if re.search(r'(?:count|cnt|qty|quantity|num|number)', name):
            return "#,##0"
        return ""

    #  Build Measures 

    def _build_measures(self, profiles: list[ColumnProfile]) -> list[MeasureConfig]:
        """Convert measure-classified columns to MeasureConfig objects."""
        measures = []
        for col in profiles:
            if col.role == "measure":
                measures.append(MeasureConfig(
                    name=self._column_to_display_name(col.name),
                    column=col.name,
                    aggregation=col.aggregation,
                    format_string=col.format_string,
                ))
        
        # If no measures found, create a Row Count measure as fallback
        if not measures:
            measures.append(MeasureConfig(
                name="Row Count",
                column="*",
                aggregation="count",
                format_string="#,##0",
            ))
            logger.warning("No measures auto-detected  added 'Row Count' as fallback")

        return measures

    #  Build Dimensions 

    def _build_dimensions(self, profiles: list[ColumnProfile], table: str) -> list[DimensionConfig]:
        """
        Convert dimension-classified columns to DimensionConfig objects.
        Detects hierarchies by matching column name patterns.
        """
        dim_cols = [p for p in profiles if p.role == "dimension"]
        time_cols = [p for p in profiles if p.role == "time"]

        # Track which columns are consumed by hierarchies
        consumed = set()
        dimensions = []

        # Step 1: Detect multi-level hierarchies from column names
        all_dim_names = {p.name.lower(): p for p in dim_cols}

        for hierarchy_group in GEO_HIERARCHY_GROUPS + PRODUCT_HIERARCHY_GROUPS + ORG_HIERARCHY_GROUPS:
            matched_levels = []
            used_in_this_group = set()
            for pattern_name in hierarchy_group:
                # Find columns that contain this pattern
                for col_name, col_profile in all_dim_names.items():
                    if col_name not in consumed and col_name not in used_in_this_group and (
                        col_name == pattern_name or
                        col_name.endswith(f"_{pattern_name}") or
                        col_name.startswith(f"{pattern_name}_")
                    ):
                        matched_levels.append((pattern_name, col_profile))
                        used_in_this_group.add(col_name)
                        break

            if len(matched_levels) >= 2:
                # Found a hierarchy
                hier_name = self._infer_hierarchy_name(matched_levels)
                levels = [
                    LevelConfig(
                        name=self._column_to_display_name(col.name),
                        column=col.name,
                    )
                    for _, col in matched_levels
                ]
                dimensions.append(DimensionConfig(
                    name=hier_name,
                    type="regular",
                    hierarchy=levels,
                ))
                for _, col in matched_levels:
                    consumed.add(col.name.lower())

        # Step 2: Add time dimensions
        for col in time_cols:
            if col.name.lower() not in consumed:
                time_dim = self._build_time_dimension(col, table)
                dimensions.append(time_dim)
                consumed.add(col.name.lower())

        # Step 3: Remaining dimension columns become flat (single-level) dimensions
        for col in dim_cols:
            if col.name.lower() not in consumed:
                display_name = self._column_to_display_name(col.name)
                dimensions.append(DimensionConfig(
                    name=display_name,
                    type="regular",
                    hierarchy=[
                        LevelConfig(name=display_name, column=col.name),
                    ],
                ))

        return dimensions

    def _build_time_dimension(self, col: ColumnProfile, table: str) -> DimensionConfig:
        """
        Build a time dimension with auto-generated Year  Quarter  Month hierarchy.
        
        Creates virtual columns using SQL expressions that the translator
        will need to handle.
        """
        base_name = self._column_to_display_name(col.name)
        col_name = col.name

        # For date columns, we generate hierarchy levels as SQL expressions
        # These get stored as column references that the SQL translator expands
        levels = [
            LevelConfig(
                name="Year",
                column=f"EXTRACT(YEAR FROM \"{col_name}\")::INTEGER",
            ),
            LevelConfig(
                name="Quarter",
                column=f"'Q' || EXTRACT(QUARTER FROM \"{col_name}\")::VARCHAR",
            ),
            LevelConfig(
                name="Month",
                column=f"STRFTIME(\"{col_name}\", '%Y-%m')",
            ),
        ]

        return DimensionConfig(
            name=base_name,
            type="time",
            hierarchy=levels,
        )

    def _infer_hierarchy_name(self, matched_levels: list[tuple[str, ColumnProfile]]) -> str:
        """Infer a good name for a detected hierarchy."""
        patterns = [name for name, _ in matched_levels]
        
        # Geography
        if any(p in patterns for p in ["country", "region", "city", "state", "province"]):
            return "Geography"
        # Product
        if any(p in patterns for p in ["category", "subcategory", "product"]):
            return "Product"
        # Organization
        if any(p in patterns for p in ["division", "department", "team"]):
            return "Organization"

        # Default: use first level name
        return self._column_to_display_name(matched_levels[0][1].name)

    #  Helpers 

    def _matches_any(self, name: str, patterns: list[str]) -> bool:
        return any(re.search(p, name) for p in patterns)

    def _is_numeric_type(self, dtype: str) -> bool:
        return any(t in dtype for t in [
            'INT', 'FLOAT', 'DOUBLE', 'DECIMAL', 'NUMERIC',
            'REAL', 'BIGINT', 'SMALLINT', 'TINYINT', 'HUGEINT',
        ])

    def _is_date_type(self, dtype: str) -> bool:
        return any(t in dtype for t in ['DATE', 'TIMESTAMP', 'DATETIME'])

    def _is_string_type(self, dtype: str) -> bool:
        return any(t in dtype for t in ['VARCHAR', 'TEXT', 'STRING', 'CHAR', 'BLOB'])

    def _column_to_display_name(self, col_name: str) -> str:
        """Convert column_name to 'Column Name'."""
        # Replace underscores and camelCase with spaces
        name = re.sub(r'_', ' ', col_name)
        name = re.sub(r'([a-z])([A-Z])', r'\1 \2', name)
        return name.title().strip()

    def _table_to_cube_name(self, table: str) -> str:
        """Convert table name to a clean cube name."""
        # Remove common suffixes
        name = re.sub(r'[_-]?(fact|dim|table|data|raw|staging)$', '', table, flags=re.IGNORECASE)
        return self._column_to_display_name(name)

