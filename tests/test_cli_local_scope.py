from __future__ import annotations

from pathlib import Path

import yaml
from click.testing import CliRunner

from piv_cli.main import cli


def test_cli_help_shows_local_commands_only():
    runner = CliRunner()
    result = runner.invoke(cli, ["--help"])

    assert result.exit_code == 0
    assert "serve" in result.output
    assert "init" in result.output
    assert "deploy" not in result.output
    assert "connect" not in result.output


def test_init_help_has_no_bigquery_options():
    runner = CliRunner()
    result = runner.invoke(cli, ["init", "--help"])

    assert result.exit_code == 0
    assert "--bigquery" not in result.output
    assert "--project" not in result.output
    assert "--dataset" not in result.output
    assert "--table" in result.output
    assert "--output" in result.output


def test_init_generates_duckdb_model(tmp_path: Path):
    runner = CliRunner()
    out_path = tmp_path / "cubes.yaml"
    input_path = Path("tests/fixtures/sample_sales.csv")

    result = runner.invoke(cli, ["init", str(input_path), "-o", str(out_path)])

    assert result.exit_code == 0
    assert out_path.exists()

    data = yaml.safe_load(out_path.read_text(encoding="utf-8"))
    cube = data["cubes"][0]
    assert "duckdb" in cube["source"]
    assert "bigquery" not in cube["source"]

    # Default model shape is flat: one logical table, one field per source column.
    assert len(cube["dimensions"]) == 1
    dim = cube["dimensions"][0]
    level_names = [level["name"] for level in dim["hierarchy"]]
    assert level_names == [
        "product_category",
        "product_subcategory",
        "product_name",
        "country",
        "region",
        "city",
        "revenue",
        "order_id",
        "quantity",
        "order_date",
        "cost",
        "discount_pct",
    ]


def test_init_handles_literal_null_in_timestamp_columns(tmp_path: Path):
    runner = CliRunner()
    input_path = tmp_path / "with_null_timestamp.csv"
    out_path = tmp_path / "cubes.yaml"
    input_path.write_text(
        "id,insert_date\n"
        "1,2024-01-01 00:00:00\n"
        "2,NULL\n",
        encoding="utf-8",
    )

    result = runner.invoke(cli, ["init", str(input_path), "-o", str(out_path)])

    assert result.exit_code == 0
    assert out_path.exists()
