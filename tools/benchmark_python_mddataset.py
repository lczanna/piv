"""
Benchmark Python MDDataSet Execute path on synthetic 40K/127K datasets.

This is the Python baseline companion for Go's BenchmarkMDDataSet targets.
It exercises ExecuteHandler.handle() with Native format and records wall time.

Usage:
    uv run --python 3.11 python tools/benchmark_python_mddataset.py
    uv run --python 3.11 python tools/benchmark_python_mddataset.py --iterations 5 --warmup 1
"""
from __future__ import annotations

import argparse
import json
import statistics
import time
from datetime import datetime, timezone
from pathlib import Path

import duckdb
from lxml import etree

from piv_cli.infer.model_builder import ModelBuilder
from piv_server.xmla.execute import ExecuteHandler


def _parse_row_counts(raw: str) -> list[int]:
    out: list[int] = []
    for token in (raw or "").split(","):
        token = token.strip()
        if not token:
            continue
        out.append(max(1, int(token)))
    if not out:
        raise ValueError("at least one row count is required")
    return out


def _build_table(conn: duckdb.DuckDBPyConnection, row_count: int) -> None:
    conn.execute(
        f"""
        CREATE OR REPLACE TABLE benchmark_fact AS
        SELECT
            ('region_' || CAST(i % 200 AS VARCHAR)) AS region_name,
            ('city_' || CAST(i AS VARCHAR)) AS city_name,
            CAST(i AS DOUBLE) AS amount,
            CAST(i % 100 AS BIGINT) AS qty
        FROM range({int(row_count)}) AS t(i)
        """
    )


def _select_measure_and_level(config):
    cube = config.cubes[0]
    measures = [m for m in cube.measures if not m.name.strip().lower().startswith("__default")]
    if not measures:
        measures = list(cube.measures)
    if not measures:
        raise RuntimeError("model inference produced no measures")

    for dim in cube.dimensions:
        visible_levels = [
            level
            for level in dim.hierarchy
            if level.visible or all(not c.visible for c in dim.hierarchy)
        ]
        if visible_levels:
            # Use the deepest visible level to maximize tuple cardinality.
            return cube.name, measures[0].name, dim.name, visible_levels[-1].name
    raise RuntimeError("model inference produced no usable levels")


def _execute_xml(mdx: str) -> etree._Element:
    xml = f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>{mdx.replace("&", "&amp;")}</xmla:Statement>
      </xmla:Command>
      <xmla:Properties>
        <xmla:PropertyList>
          <xmla:Format>Native</xmla:Format>
        </xmla:PropertyList>
      </xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>"""
    root = etree.fromstring(xml.encode("utf-8"))
    executes = root.xpath(".//*[local-name()='Execute']")
    if not executes:
        raise RuntimeError("failed to build Execute payload")
    return executes[0]


def _percentile(sorted_values: list[float], q: float) -> float:
    if not sorted_values:
        return 0.0
    if len(sorted_values) == 1:
        return sorted_values[0]
    pos = (len(sorted_values) - 1) * q
    lo = int(pos)
    hi = min(len(sorted_values) - 1, lo + 1)
    frac = pos - lo
    return sorted_values[lo] * (1.0 - frac) + sorted_values[hi] * frac


def _benchmark_one(row_count: int, warmup: int, iterations: int) -> dict[str, object]:
    conn = duckdb.connect(":memory:")
    try:
        _build_table(conn, row_count)
        config = ModelBuilder(conn).build("benchmark_fact")
        handler = ExecuteHandler(config, backend_type="duckdb", conn=conn)
        cube_name, measure_name, dim_name, level_name = _select_measure_and_level(config)
        mdx = (
            f"SELECT NON EMPTY {{[Measures].[{measure_name}]}} ON COLUMNS, "
            f"NON EMPTY {{[{dim_name}].[{level_name}].Members}} ON ROWS "
            f"FROM [{cube_name}] CELL PROPERTIES VALUE, FORMATTED_VALUE, FORMAT_STRING"
        )
        execute = _execute_xml(mdx)

        # Warmup
        for _ in range(max(0, warmup)):
            _ = handler.handle(execute, mdx)

        latencies_ms: list[float] = []
        response_sizes: list[int] = []
        for _ in range(max(1, iterations)):
            started = time.perf_counter()
            payload = handler.handle(execute, mdx)
            elapsed_ms = (time.perf_counter() - started) * 1000.0
            latencies_ms.append(elapsed_ms)

            if isinstance(payload, (bytes, bytearray)):
                response_sizes.append(len(payload))
            else:
                response_sizes.append(len(etree.tostring(payload, encoding="utf-8")))

        ordered = sorted(latencies_ms)
        return {
            "row_count": row_count,
            "iterations": len(latencies_ms),
            "measure_name": measure_name,
            "dimension_name": dim_name,
            "level_name": level_name,
            "mean_ms": round(statistics.mean(latencies_ms), 3),
            "p50_ms": round(_percentile(ordered, 0.50), 3),
            "p95_ms": round(_percentile(ordered, 0.95), 3),
            "max_ms": round(ordered[-1], 3),
            "response_bytes_mean": int(statistics.mean(response_sizes)),
            "response_bytes_max": int(max(response_sizes)),
        }
    finally:
        conn.close()


def main() -> None:
    parser = argparse.ArgumentParser(description="Benchmark Python MDDataSet baseline on synthetic datasets.")
    parser.add_argument("--row-counts", default="40000,127000", help="Comma-separated row counts.")
    parser.add_argument("--warmup", type=int, default=1)
    parser.add_argument("--iterations", type=int, default=3)
    parser.add_argument(
        "--output",
        default="lab/python_mddataset_baseline.json",
        help="Output JSON path.",
    )
    args = parser.parse_args()

    row_counts = _parse_row_counts(args.row_counts)
    results = [_benchmark_one(n, warmup=args.warmup, iterations=args.iterations) for n in row_counts]
    payload = {
        "captured_at_utc": datetime.now(timezone.utc).isoformat(),
        "row_counts": row_counts,
        "warmup": max(0, int(args.warmup)),
        "iterations": max(1, int(args.iterations)),
        "results": results,
    }

    out_path = Path(args.output)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(payload, indent=2), encoding="utf-8")

    print(f"Python MDDataSet baseline written: {out_path}")
    for result in results:
        print(
            f"  rows={result['row_count']} mean={result['mean_ms']}ms "
            f"p50={result['p50_ms']}ms p95={result['p95_ms']}ms max={result['max_ms']}ms"
        )


if __name__ == "__main__":
    main()
