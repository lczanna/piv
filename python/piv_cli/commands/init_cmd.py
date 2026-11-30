"""
piv init: generate a cubes.yaml from a local data source.
"""

from __future__ import annotations

import logging
import sys

import yaml
from rich.console import Console

from piv_cli.infer.model_builder import ModelBuilder

logger = logging.getLogger(__name__)
console = Console()


def run_init(file_path: str | None = None, table: str | None = None, output: str = "cubes.yaml") -> None:
    """Generate cubes.yaml from a local file."""
    if not file_path:
        console.print("[red]Error: provide a file path[/red]")
        sys.exit(1)

    config = _init_from_file(file_path, table)

    data = _config_to_dict(config)
    with open(output, "w", encoding="utf-8") as f:
        yaml.dump(data, f, default_flow_style=False, sort_keys=False)

    console.print(f"\n[bold green]Created {output}[/bold green]")
    console.print(f"Edit this file to customize, then run: [bold]piv serve yourfile --model {output}[/bold]\n")


def _init_from_file(file_path: str, table: str | None = None):
    """Infer model from a local file."""
    from piv_cli.commands.serve import _load_file

    conn, table_name = _load_file(file_path, table)
    builder = ModelBuilder(conn)
    return builder.build_flat(table_name)


def _config_to_dict(config) -> dict:
    """Convert CatalogConfig to a clean dict for YAML serialization."""
    return {
        "catalog": config.catalog,
        "cubes": [
            {
                "name": cube.name,
                "source": {
                    **({"duckdb": cube.source.duckdb} if cube.source.duckdb else {}),
                },
                "measures": [
                    {
                        "name": m.name,
                        "column": m.column,
                        "aggregation": m.aggregation,
                        **({"format_string": m.format_string} if m.format_string else {}),
                    }
                    for m in cube.measures
                ],
                "dimensions": [
                    {
                        "name": d.name,
                        "type": d.type,
                        "hierarchy": [{"name": l.name, "column": l.column} for l in d.hierarchy],
                    }
                    for d in cube.dimensions
                ],
            }
            for cube in config.cubes
        ],
    }
