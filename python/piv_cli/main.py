"""
piv CLI entry point.

Current product focus: local Excel connectivity via XMLA.
"""

import logging

import click


@click.group()
@click.option("--verbose", "-v", is_flag=True, help="Enable debug logging")
def cli(verbose: bool) -> None:
    """Excel PivotTables on local data via a lightweight XMLA server."""
    level = logging.DEBUG if verbose else logging.INFO
    logging.basicConfig(
        level=level,
        format="%(asctime)s %(name)s %(levelname)s %(message)s",
        datefmt="%H:%M:%S",
    )


@cli.command()
@click.argument("file_path", type=click.Path(exists=True))
@click.option("--table", "-t", default=None, help="Table name (for DuckDB files)")
@click.option("--port", "-p", default=8080, help="Server port")
@click.option("--no-open", is_flag=True, help="Don't auto-open Excel")
@click.option(
    "--model",
    "-m",
    type=click.Path(),
    default=None,
    help="Use custom cubes.yaml instead of auto-infer",
)
def serve(file_path: str, table: str | None, port: int, no_open: bool, model: str | None) -> None:
    """Start a local PivotTable server for a data file.

    Supports: CSV, Parquet, JSON, DuckDB, Excel (.xlsx)
    """
    from piv_cli.commands.serve import run_serve

    run_serve(file_path, table=table, port=port, auto_open=not no_open, model_path=model)


@cli.command("init")
@click.argument("file_path", type=click.Path(exists=True))
@click.option("--table", "-t", default=None, help="Table name")
@click.option("--output", "-o", default="cubes.yaml", help="Output YAML file path")
def init_cmd(
    file_path: str,
    table: str | None,
    output: str,
) -> None:
    """Generate a YAML model file that can be edited before running serve."""
    from piv_cli.commands.init_cmd import run_init

    run_init(
        file_path=file_path,
        table=table,
        output=output,
    )


if __name__ == "__main__":
    cli()
