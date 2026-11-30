"""
Cube configuration — maps YAML definitions to OLAP metadata.
"""
from __future__ import annotations
from typing import Optional
from pydantic import BaseModel, PrivateAttr
import yaml


class LevelConfig(BaseModel):
    name: str
    column: str
    name_column: str = ""
    visible: bool = True


class DimensionConfig(BaseModel):
    name: str
    type: str = "regular"  # "regular" or "time"
    hierarchy: list[LevelConfig]


class MeasureConfig(BaseModel):
    name: str
    column: str
    aggregation: str  # sum, count, distinctcount, min, max, avg
    format_string: str = ""
    visible: bool = True


class SourceConfig(BaseModel):
    duckdb: Optional[dict] = None


class CubeConfig(BaseModel):
    name: str
    source: SourceConfig
    measures: list[MeasureConfig]
    dimensions: list[DimensionConfig]
    _measure_by_name: dict[str, MeasureConfig] = PrivateAttr(default_factory=dict)
    _dimension_by_name: dict[str, DimensionConfig] = PrivateAttr(default_factory=dict)
    _level_by_dimension_name: dict[str, dict[str, LevelConfig]] = PrivateAttr(default_factory=dict)

    def model_post_init(self, __context: object) -> None:
        # First pass: exact-name lookups preserve existing exact-match behavior.
        measure_by_name: dict[str, MeasureConfig] = {measure.name: measure for measure in self.measures}
        for measure in self.measures:
            # Secondary alias path for space/underscore measure references.
            measure_by_name.setdefault(measure.name.replace(" ", "_"), measure)
        self._measure_by_name = measure_by_name

        dimension_by_name: dict[str, DimensionConfig] = {dimension.name: dimension for dimension in self.dimensions}
        level_by_dimension_name: dict[str, dict[str, LevelConfig]] = {}
        for dimension in self.dimensions:
            level_lookup: dict[str, LevelConfig] = {}
            for level in dimension.hierarchy:
                level_lookup[level.name] = level
                # Preserve first-level match order for flat-metadata lookups.
                dimension_by_name.setdefault(level.name, dimension)
            level_by_dimension_name[dimension.name] = level_lookup
        self._dimension_by_name = dimension_by_name
        self._level_by_dimension_name = level_by_dimension_name

    def get_table(self, backend: str) -> str:
        if self.source.duckdb:
            return self.source.duckdb["table"]
        raise ValueError(f"No source configured for backend={backend}")

    def find_dimension(self, name: str) -> DimensionConfig | None:
        return self._dimension_by_name.get(name)

    def find_measure(self, name: str) -> MeasureConfig | None:
        measure = self._measure_by_name.get(name)
        if measure is not None:
            return measure
        alt = name.replace("_", " ")
        if alt != name:
            return self._measure_by_name.get(alt)
        return None

    def find_level(self, dim_name: str, level_name: str) -> tuple[DimensionConfig, LevelConfig] | None:
        dim = self.find_dimension(dim_name)
        if dim:
            level = self._level_by_dimension_name.get(dim.name, {}).get(level_name)
            if level:
                return dim, level
        return None


class CatalogConfig(BaseModel):
    catalog: str
    cubes: list[CubeConfig]

    def find_cube(self, name: str) -> CubeConfig | None:
        for c in self.cubes:
            if c.name == name:
                return c
        return None


def load_cube_config(path: str) -> CatalogConfig:
    with open(path) as f:
        raw = yaml.safe_load(f)
    return CatalogConfig(**raw)
