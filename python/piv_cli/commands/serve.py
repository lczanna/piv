"""
piv serve - Load file, build model, start XMLA server, open Excel.

This is the zero-config entry point. The entire flow:
1. Load file into DuckDB (auto-detects format)
2. Build flat model (one table, one field per source column)
3. Print model summary for user
4. Start FastAPI XMLA server
5. Generate ODC file and open Excel (optional)
"""
import os
import sys
import logging
import tempfile
import threading
import webbrowser
from pathlib import Path

import duckdb
import yaml
from rich.console import Console
from rich.table import Table
from rich.panel import Panel

from piv_cli.infer.model_builder import ModelBuilder
from piv_server.models.cube_config import load_cube_config, CatalogConfig

logger = logging.getLogger(__name__)
console = Console()


def run_serve(file_path: str, table: str = None, port: int = 8080,
              auto_open: bool = True, model_path: str = None):
    """Main serve flow."""

    console.print(f"\n[bold]piv serve[/bold] {file_path}\n")

    # Step 1: Load file into DuckDB
    conn, table_name = _load_file(file_path, table)
    row_count = conn.execute(f"SELECT COUNT(*) FROM {table_name}").fetchone()[0]
    console.print(f"  Loaded [bold]{table_name}[/bold]: {row_count:,} rows\n")

    # Step 2: Get or build model
    if model_path:
        config = load_cube_config(model_path)
        console.print(f"  Using model from [bold]{model_path}[/bold]\n")
    else:
        config = _infer_model(conn, table_name)
        _print_model_summary(config)
        # Save generated model for reference
        _save_model(config, file_path)

    # Step 3: Generate ODC file
    odc_path = _generate_odc(config, port)

    # Step 4: Start server
    console.print(f"  XMLA endpoint: [bold green]http://localhost:{port}/xmla[/bold green]")
    console.print(f"  ODC file:      [bold]{odc_path}[/bold]")
    console.print()

    if auto_open:
        console.print("  Opening Excel... (Ctrl+C to stop server)\n")
        # Open ODC file in a separate thread to not block server
        threading.Timer(1.5, lambda: _open_odc(odc_path)).start()
    else:
        console.print("  Open the ODC file in Excel to connect. (Ctrl+C to stop)\n")

    _start_server(config, conn, table_name, port)


def _load_file(file_path: str, table: str = None) -> tuple[duckdb.DuckDBPyConnection, str]:
    """Load any supported file format into DuckDB."""
    conn = duckdb.connect(":memory:")
    path = Path(file_path)
    ext = path.suffix.lower()
    auto_parquet_min_bytes_raw = os.getenv("PIV_AUTO_PARQUET_MIN_BYTES", str(100 * 1024 * 1024)).strip()
    try:
        auto_parquet_min_bytes = max(0, int(auto_parquet_min_bytes_raw))
    except ValueError:
        auto_parquet_min_bytes = 100 * 1024 * 1024

    if ext == ".duckdb":
        # Connect to existing DuckDB file
        conn.close()
        conn = duckdb.connect(file_path, read_only=True)
        if table:
            return conn, table
        # Find first table
        tables = conn.execute("SHOW TABLES").fetchall()
        if not tables:
            console.print("[red]Error: DuckDB file has no tables[/red]")
            sys.exit(1)
        return conn, tables[0][0]

    # For file formats, create a table from the file
    table_name = table or path.stem.replace("-", "_").replace(" ", "_")

    if ext == ".csv":
        parquet_path = path.with_suffix(".piv.parquet")
        csv_is_large = False
        try:
            csv_is_large = path.stat().st_size >= auto_parquet_min_bytes
        except OSError:
            csv_is_large = False
        parquet_is_fresh = False
        if csv_is_large and parquet_path.exists():
            try:
                parquet_is_fresh = parquet_path.stat().st_mtime >= path.stat().st_mtime
            except OSError:
                parquet_is_fresh = False
        if parquet_is_fresh:
            escaped_parquet = str(parquet_path).replace("'", "''")
            conn.execute(f"CREATE TABLE {table_name} AS SELECT * FROM read_parquet('{escaped_parquet}')")
            console.print(f"  Using cached Parquet [bold]{parquet_path.name}[/bold]\n")
            return conn, table_name

        escaped_path = file_path.replace("'", "''")
        try:
            conn.execute(f"CREATE TABLE {table_name} AS SELECT * FROM read_csv_auto('{escaped_path}')")
        except duckdb.ConversionException as e:
            # Common real-world CSV shape: the literal string "NULL" in timestamp/date columns.
            # Retry with explicit null handling and full-file sampling for stable types.
            if 'Could not convert string "NULL"' not in str(e):
                raise
            conn.execute(
                f"CREATE TABLE {table_name} AS "
                f"SELECT * FROM read_csv_auto('{escaped_path}', nullstr='NULL', sample_size=-1)"
            )
        if csv_is_large:
            try:
                escaped_parquet = str(parquet_path).replace("'", "''")
                conn.execute(f"COPY {table_name} TO '{escaped_parquet}' (FORMAT PARQUET, COMPRESSION ZSTD)")
                console.print(f"  Cached large CSV as [bold]{parquet_path.name}[/bold]\n")
            except Exception as parquet_error:
                logger.debug("Auto-Parquet conversion failed: %s", parquet_error, exc_info=True)
    elif ext in (".parquet", ".pq"):
        conn.execute(f"CREATE TABLE {table_name} AS SELECT * FROM read_parquet('{file_path}')")
    elif ext == ".json":
        conn.execute(f"CREATE TABLE {table_name} AS SELECT * FROM read_json_auto('{file_path}')")
    elif ext in (".xlsx", ".xls"):
        conn.execute("INSTALL spatial; LOAD spatial;")
        conn.execute(f"CREATE TABLE {table_name} AS SELECT * FROM st_read('{file_path}')")
    else:
        # Try DuckDB's auto-detection
        try:
            conn.execute(f"CREATE TABLE {table_name} AS SELECT * FROM '{file_path}'")
        except Exception:
            console.print(f"[red]Error: Unsupported file format '{ext}'[/red]")
            console.print("Supported: .csv, .parquet, .json, .xlsx, .duckdb")
            sys.exit(1)

    return conn, table_name


def _infer_model(conn: duckdb.DuckDBPyConnection, table_name: str) -> CatalogConfig:
    """Build default flat model from the data."""
    console.print("  Building flat model (one table, one field per column)...\n")
    builder = ModelBuilder(conn)
    return builder.build_flat(table_name)


def _print_model_summary(config: CatalogConfig):
    """Pretty-print the inferred model so user can verify."""
    cube = config.cubes[0]

    # Measures table
    m_table = Table(title="Measures (values you can aggregate)", show_lines=False)
    m_table.add_column("Name", style="cyan")
    m_table.add_column("Column")
    m_table.add_column("Aggregation", style="green")
    m_table.add_column("Format")
    for m in cube.measures:
        m_table.add_row(m.name, m.column, m.aggregation.upper(), m.format_string or "")
    console.print(m_table)
    console.print()

    # Dimensions table
    d_table = Table(title="Dimensions (fields you can drag to rows/columns/filters)", show_lines=False)
    d_table.add_column("Dimension", style="cyan")
    d_table.add_column("Type", style="yellow")
    d_table.add_column("Levels")
    for d in cube.dimensions:
        levels = " > ".join(l.name for l in d.hierarchy)
        d_table.add_row(d.name, d.type, levels)
    console.print(d_table)
    console.print()


def _save_model(config: CatalogConfig, source_path: str):
    """Save generated model as YAML next to the source file."""
    out_path = Path(source_path).with_suffix(".cubes.yaml")

    data = {
        "catalog": config.catalog,
        "cubes": [
            {
                "name": cube.name,
                "source": {
                    "duckdb": cube.source.duckdb,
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
                        "hierarchy": [
                            {"name": l.name, "column": l.column}
                            for l in d.hierarchy
                        ],
                    }
                    for d in cube.dimensions
                ],
            }
            for cube in config.cubes
        ],
    }

    with open(out_path, "w") as f:
        yaml.dump(data, f, default_flow_style=False, sort_keys=False)

    console.print(f"  Model saved to [bold]{out_path}[/bold] (edit to customize)\n")


def _generate_odc(config: CatalogConfig, port: int) -> str:
    """Generate an ODC file Excel can open."""
    cube_name = config.cubes[0].name
    url = f"http://localhost:{port}/xmla"

    odc_content = f"""<html xmlns:o="urn:schemas-microsoft-com:office:office"
xmlns="http://www.w3.org/TR/REC-html40">
<head>
<meta http-equiv=Content-Type content="text/x-ms-odc; charset=utf-8">
<meta name=ProgId content=ODC.Cube>
<meta name=SourceType content=OLEDB>
<meta name=Catalog content={config.catalog}>
<meta name=Table content={cube_name}>
<o:DocumentProperties>
  <o:Name>{cube_name} PivotTable</o:Name>
</o:DocumentProperties>
<xml id=docprops></xml>
<xml id=msoaborede>
 <odc:OfficeDataConnection
  xmlns:odc="urn:schemas-microsoft-com:office:odc"
  xmlns="http://www.w3.org/TR/REC-html40">
  <odc:Connection odc:Type="OLEDB">
   <odc:ConnectionString>
    Provider=MSOLAP;
    Data Source={url};
    Initial Catalog={config.catalog};
    MDX Compatibility=1;
    Safety Options=2;
    MDX Missing Member Mode=Error;
   </odc:ConnectionString>
   <odc:CommandType>Cube</odc:CommandType>
   <odc:CommandText>{cube_name}</odc:CommandText>
  </odc:Connection>
 </odc:OfficeDataConnection>
</xml>
</head>
</html>"""

    odc_dir = Path(tempfile.gettempdir()) / "piv"
    odc_dir.mkdir(exist_ok=True)
    odc_path = odc_dir / f"{cube_name.replace(' ', '_')}.odc"

    with open(odc_path, "w") as f:
        f.write(odc_content)

    return str(odc_path)


def _open_odc(odc_path: str):
    """Open ODC file  Excel should handle it."""
    try:
        if sys.platform == "win32":
            os.startfile(odc_path)
        elif sys.platform == "darwin":
            os.system(f'open "{odc_path}"')
        else:
            # Linux  might not work without Excel installed
            webbrowser.open(f"file://{odc_path}")
    except Exception as e:
        logger.warning(f"Could not auto-open ODC file: {e}")


def _start_server(config: CatalogConfig, conn: duckdb.DuckDBPyConnection,
                   table_name: str, port: int):
    """Start the XMLA FastAPI server."""
    import uvicorn
    from piv_server.app import create_app

    app = create_app(config=config, conn=conn, backend_type="duckdb")

    try:
        uvicorn.run(app, host="0.0.0.0", port=port, log_level="warning")
    except KeyboardInterrupt:
        console.print("\n  Server stopped.")

