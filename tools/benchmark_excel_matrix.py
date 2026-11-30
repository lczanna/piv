r"""
Run an Excel PivotTable speed matrix across transports, datasets, and layouts.

The suite is intentionally built on top of tools/benchmark_excel_refresh.py so
every case measures the same end-to-end Excel COM refresh window and the same
server-side XMLA stage logs.

Example:
    uv run --python 3.11 --extra dev python tools\benchmark_excel_matrix.py --profile smoke
"""
from __future__ import annotations

import argparse
import csv
import json
import os
import re
import statistics
import subprocess
import sys
import time
from dataclasses import asdict, dataclass
from datetime import datetime, timezone
from pathlib import Path
from typing import Any


REPO_ROOT = Path(__file__).resolve().parents[1]
BENCHMARK_REFRESH = REPO_ROOT / "tools" / "benchmark_excel_refresh.py"

DIMENSION_FIELDS = (
    "region",
    "product_category",
    "product",
    "channel",
    "month",
    "city",
    "customer_segment",
    "customer_id",
    "order_id",
    "sales_rep",
)
MEASURE_COLUMNS = ("revenue", "quantity", "margin")


@dataclass(frozen=True)
class DatasetSpec:
    name: str
    cube: str
    rows: int
    regions: int
    categories: int
    products: int
    channels: int
    months: int
    cities: int
    customers: int
    reps: int
    segments: int = 6

    @property
    def table(self) -> str:
        return self.name


@dataclass(frozen=True)
class PivotScenario:
    name: str
    row_fields: tuple[str, ...]
    column_fields: tuple[str, ...]
    measures: tuple[str, ...]
    measure_axis: str = "default"
    description: str = ""


@dataclass(frozen=True)
class TransportCase:
    name: str
    enable_response_sx: int = 0
    enable_response_xpress: int = 0
    binary_all: int = 0
    protocol_format: str = ""
    transport_compression: str = ""
    description: str = ""


@dataclass
class CaseResult:
    case_id: str
    dataset: str
    transport: str
    scenario: str
    status: str
    duration_seconds: float
    output_json: str
    stdout_log: str
    stderr_log: str
    error: str = ""
    metrics: dict[str, Any] | None = None
    bottlenecks: list[str] | None = None


DATASETS: dict[str, DatasetSpec] = {
    "smoke_5k": DatasetSpec(
        name="bench_smoke_5k",
        cube="Bench Smoke 5k",
        rows=5_000,
        regions=4,
        categories=6,
        products=80,
        channels=3,
        months=12,
        cities=60,
        customers=1_200,
        reps=16,
    ),
    "low_20k": DatasetSpec(
        name="bench_low_20k",
        cube="Bench Low 20k",
        rows=20_000,
        regions=4,
        categories=8,
        products=160,
        channels=4,
        months=12,
        cities=120,
        customers=4_000,
        reps=32,
    ),
    "mixed_80k": DatasetSpec(
        name="bench_mixed_80k",
        cube="Bench Mixed 80k",
        rows=80_000,
        regions=6,
        categories=16,
        products=800,
        channels=5,
        months=24,
        cities=480,
        customers=20_000,
        reps=80,
    ),
    "high_card_80k": DatasetSpec(
        name="bench_high_card_80k",
        cube="Bench High Card 80k",
        rows=80_000,
        regions=8,
        categories=20,
        products=2_000,
        channels=5,
        months=24,
        cities=2_000,
        customers=60_000,
        reps=120,
    ),
}

TRANSPORTS: dict[str, TransportCase] = {
    "text_xml": TransportCase(
        name="text_xml",
        description="Plain XMLA responses; baseline compatibility path.",
    ),
    "text_xml_compression_none": TransportCase(
        name="text_xml_compression_none",
        transport_compression="None",
        description="Plain XMLA with explicit MSOLAP Transport Compression=None.",
    ),
    "binary_xml": TransportCase(
        name="binary_xml",
        enable_response_sx=1,
        description="Native Execute BINXML responses without XPRESS.",
    ),
    "binary_xpress": TransportCase(
        name="binary_xpress",
        enable_response_sx=1,
        enable_response_xpress=1,
        binary_all=1,
        description="Atoti-style negotiated BINXML+XPRESS for all post-negotiation responses.",
    ),
}

SCENARIOS: dict[str, PivotScenario] = {
    "rows_region_category": PivotScenario(
        name="rows_region_category",
        row_fields=("region", "product_category"),
        column_fields=(),
        measures=("Row Count",),
        description="Low-cardinality rows; useful sanity baseline.",
    ),
    "rows_product": PivotScenario(
        name="rows_product",
        row_fields=("product",),
        column_fields=(),
        measures=("Revenue",),
        description="Single high-cardinality row axis.",
    ),
    "rows_city_product": PivotScenario(
        name="rows_city_product",
        row_fields=("city", "product"),
        column_fields=(),
        measures=("Row Count",),
        description="Large non-empty row-axis expansion.",
    ),
    "visible_tall_orders": PivotScenario(
        name="visible_tall_orders",
        row_fields=("order_id",),
        column_fields=(),
        measures=("Revenue",),
        description="Visible-output stress case with many PivotTable body rows.",
    ),
    "columns_month_region": PivotScenario(
        name="columns_month_region",
        row_fields=("region",),
        column_fields=("month",),
        measures=("Revenue",),
        description="Classic rows by columns grid.",
    ),
    "visible_wide_city": PivotScenario(
        name="visible_wide_city",
        row_fields=("region",),
        column_fields=("city",),
        measures=("Revenue",),
        description="Visible-output stress case with many PivotTable body columns.",
    ),
    "multi_measures_columns": PivotScenario(
        name="multi_measures_columns",
        row_fields=("region",),
        column_fields=("product_category",),
        measures=("Revenue", "Quantity", "Margin"),
        measure_axis="columns",
        description="Multiple measures on the column/value axis.",
    ),
    "multi_measures_rows": PivotScenario(
        name="multi_measures_rows",
        row_fields=("product_category",),
        column_fields=("month",),
        measures=("Revenue", "Quantity", "Row Count"),
        measure_axis="rows",
        description="Multiple measures moved to rows.",
    ),
}

PROFILES: dict[str, dict[str, list[str]]] = {
    "smoke": {
        "datasets": ["smoke_5k"],
        "transports": ["text_xml", "binary_xpress"],
        "scenarios": ["rows_region_category", "multi_measures_columns"],
    },
    "quick": {
        "datasets": ["low_20k", "mixed_80k"],
        "transports": ["text_xml", "binary_xml", "binary_xpress"],
        "scenarios": [
            "rows_region_category",
            "rows_product",
            "columns_month_region",
            "multi_measures_rows",
        ],
    },
    "full": {
        "datasets": ["low_20k", "mixed_80k", "high_card_80k"],
        "transports": ["text_xml", "text_xml_compression_none", "binary_xml", "binary_xpress"],
        "scenarios": list(SCENARIOS),
    },
}


def _sanitize(value: str) -> str:
    return re.sub(r"[^a-zA-Z0-9_.-]+", "_", value).strip("_")


def _median(values: list[float | int | None]) -> float | None:
    clean = [float(value) for value in values if value is not None]
    if not clean:
        return None
    return float(statistics.median(clean))


def _percentile(values: list[float | int | None], pct: float) -> float | None:
    clean = sorted(float(value) for value in values if value is not None)
    if not clean:
        return None
    if len(clean) == 1:
        return clean[0]
    rank = (len(clean) - 1) * pct
    lo = int(rank)
    hi = min(lo + 1, len(clean) - 1)
    frac = rank - lo
    return clean[lo] * (1.0 - frac) + clean[hi] * frac


def _rate(values: list[Any]) -> float | None:
    clean = [value for value in values if value is not None]
    if not clean:
        return None
    return sum(1 for value in clean if bool(value)) / float(len(clean))


def _field_value(prefix: str, idx: int, cardinality: int) -> str:
    return f"{prefix} {idx % max(1, cardinality):04d}"


def _dataset_paths(root: Path, spec: DatasetSpec) -> tuple[Path, Path]:
    data_dir = root / "datasets"
    return data_dir / f"{spec.name}.csv", data_dir / f"{spec.name}.cubes.yaml"


def generate_dataset(root: Path, spec: DatasetSpec, *, force: bool = False) -> tuple[Path, Path]:
    csv_path, model_path = _dataset_paths(root, spec)
    if csv_path.exists() and model_path.exists() and not force:
        return csv_path, model_path

    csv_path.parent.mkdir(parents=True, exist_ok=True)
    with csv_path.open("w", newline="", encoding="utf-8") as handle:
        writer = csv.writer(handle)
        writer.writerow([*DIMENSION_FIELDS, *MEASURE_COLUMNS])
        for i in range(spec.rows):
            category_idx = (i * 11 + i // 13) % max(1, spec.categories)
            product_idx = (i * 17 + category_idx * 7) % max(1, spec.products)
            city_idx = (i * 23 + i // 29) % max(1, spec.cities)
            customer_idx = (i * 31 + i // 7) % max(1, spec.customers)
            month_idx = i % max(1, spec.months)
            revenue = 25 + ((i * 37 + product_idx * 3 + city_idx) % 5_000) / 3.0
            quantity = 1 + ((i * 19 + product_idx) % 12)
            margin = revenue * (0.12 + ((i * 7) % 28) / 100.0)
            writer.writerow(
                [
                    _field_value("Region", i * 3, spec.regions),
                    _field_value("Category", category_idx, spec.categories),
                    _field_value("Product", product_idx, spec.products),
                    _field_value("Channel", i * 5, spec.channels),
                    f"{2025 + month_idx // 12}-{month_idx % 12 + 1:02d}",
                    _field_value("City", city_idx, spec.cities),
                    _field_value("Segment", i * 7, spec.segments),
                    _field_value("Customer", customer_idx, spec.customers),
                    f"Order {i:09d}",
                    _field_value("Rep", i * 13, spec.reps),
                    f"{revenue:.2f}",
                    quantity,
                    f"{margin:.2f}",
                ]
            )

    model_path.write_text(_model_yaml(spec), encoding="utf-8")
    return csv_path, model_path


def _model_yaml(spec: DatasetSpec) -> str:
    lines = [
        'catalog: "auto"',
        "cubes:",
        f'  - name: "{spec.cube}"',
        "    source:",
        "      duckdb:",
        f'        table: "{spec.table}"',
        "    measures:",
        '      - name: "Row Count"',
        '        column: "*"',
        '        aggregation: "count"',
        '        format_string: "#,##0"',
        "        visible: true",
        '      - name: "Revenue"',
        '        column: "revenue"',
        '        aggregation: "sum"',
        '        format_string: "#,##0.00"',
        "        visible: true",
        '      - name: "Quantity"',
        '        column: "quantity"',
        '        aggregation: "sum"',
        '        format_string: "#,##0"',
        "        visible: true",
        '      - name: "Margin"',
        '        column: "margin"',
        '        aggregation: "sum"',
        '        format_string: "#,##0.00"',
        "        visible: true",
        "    dimensions:",
        f'      - name: "{spec.cube}"',
        '        type: "regular"',
        "        hierarchy:",
    ]
    for field in DIMENSION_FIELDS:
        lines.extend(
            [
                f'          - name: "{field}"',
                f'            column: "{field}"',
                "            visible: true",
            ]
        )
    return "\n".join(lines) + "\n"


def _build_go_server(output_dir: Path) -> Path:
    exe = output_dir / "bin" / ("piv_bench.exe" if os.name == "nt" else "piv_bench")
    exe.parent.mkdir(parents=True, exist_ok=True)
    env = os.environ.copy()
    cache_dir = output_dir / "go-cache"
    tmp_dir = output_dir / "go-tmp"
    cache_dir.mkdir(parents=True, exist_ok=True)
    tmp_dir.mkdir(parents=True, exist_ok=True)
    env.update(
        {
            "GOCACHE": str(cache_dir),
            "GOTMPDIR": str(tmp_dir),
            "TEMP": str(tmp_dir),
            "TMP": str(tmp_dir),
        }
    )
    subprocess.run(
        ["go", "build", "-buildvcs=false", "-tags", "duckdb", "-o", str(exe), "./cmd/piv"],
        cwd=REPO_ROOT,
        env=env,
        check=True,
    )
    return exe


def _selected(args: argparse.Namespace, key: str, available: dict[str, Any]) -> list[str]:
    raw = str(getattr(args, key) or "").strip()
    if raw:
        names = [part.strip() for part in raw.split(",") if part.strip()]
    else:
        names = PROFILES[str(args.profile)][key]
    unknown = [name for name in names if name not in available]
    if unknown:
        raise SystemExit(f"unknown {key}: {', '.join(unknown)}")
    return names


def _case_id(dataset: str, transport: str, scenario: str) -> str:
    return _sanitize(f"{dataset}__{transport}__{scenario}")


def _run_case(
    args: argparse.Namespace,
    output_dir: Path,
    server_exe: Path | None,
    dataset_key: str,
    transport_key: str,
    scenario_key: str,
) -> CaseResult:
    spec = DATASETS[dataset_key]
    transport = TRANSPORTS[transport_key]
    scenario = SCENARIOS[scenario_key]
    csv_path, model_path = generate_dataset(output_dir, spec, force=bool(args.force_data))
    case_id = _case_id(dataset_key, transport_key, scenario_key)
    case_dir = output_dir / "cases" / case_id
    case_dir.mkdir(parents=True, exist_ok=True)
    output_json = case_dir / "result.json"
    stdout_log = case_dir / "stdout.log"
    stderr_log = case_dir / "stderr.log"
    server_log = case_dir / "server.err.log"
    server_out_log = case_dir / "server.out.log"

    cmd = [
        sys.executable,
        str(BENCHMARK_REFRESH),
        "--server-kind",
        str(args.server_kind),
        "--csv",
        str(csv_path),
        "--model",
        str(model_path),
        "--cube",
        spec.cube,
        "--row-fields",
        ",".join(scenario.row_fields),
        "--column-fields",
        ",".join(scenario.column_fields),
        "--measures",
        ",".join(scenario.measures),
        "--measure-axis",
        scenario.measure_axis,
        "--excel-render-mode",
        str(args.excel_render_mode),
        "--refresh-method",
        str(args.refresh_method),
        "--warmups",
        str(int(args.warmups)),
        "--passes",
        str(int(args.passes)),
        "--timeout-seconds",
        str(float(args.case_timeout_seconds)),
        "--server-start-timeout-seconds",
        str(float(args.server_start_timeout_seconds)),
        "--log-transport-headers",
        "1",
        "--enable-response-sx",
        str(transport.enable_response_sx),
        "--enable-response-xpress",
        str(transport.enable_response_xpress),
        "--binary-all",
        str(transport.binary_all),
        "--protocol-format",
        transport.protocol_format,
        "--transport-compression",
        transport.transport_compression,
        "--execute-cache-size",
        str(int(args.execute_cache_size)),
        "--execute-stream-cache",
        str(int(args.execute_stream_cache)),
        "--execute-cache-pin-base",
        str(int(args.execute_cache_pin_base)),
        "--execute-prewarm-enabled",
        str(int(args.execute_prewarm_enabled)),
        "--execute-initial-prewarm-enabled",
        str(int(args.execute_initial_prewarm_enabled)),
        "--server-log",
        str(server_log),
        "--server-out-log",
        str(server_out_log),
        "--output-json",
        str(output_json),
    ]
    if server_exe is not None:
        cmd.extend(["--server-exe", str(server_exe)])

    started = time.perf_counter()
    if args.dry_run:
        stdout_log.write_text("DRY RUN\n" + " ".join(cmd) + "\n", encoding="utf-8")
        return CaseResult(
            case_id=case_id,
            dataset=dataset_key,
            transport=transport_key,
            scenario=scenario_key,
            status="dry_run",
            duration_seconds=0.0,
            output_json=str(output_json),
            stdout_log=str(stdout_log),
            stderr_log=str(stderr_log),
        )

    try:
        proc = subprocess.run(
            cmd,
            cwd=REPO_ROOT,
            capture_output=True,
            text=True,
            timeout=float(args.case_timeout_seconds) + 30.0,
            check=False,
        )
    except subprocess.TimeoutExpired as exc:
        duration = time.perf_counter() - started
        stdout_log.write_text(exc.stdout or "", encoding="utf-8")
        stderr_log.write_text(exc.stderr or "", encoding="utf-8")
        return CaseResult(
            case_id=case_id,
            dataset=dataset_key,
            transport=transport_key,
            scenario=scenario_key,
            status="timeout",
            duration_seconds=duration,
            output_json=str(output_json),
            stdout_log=str(stdout_log),
            stderr_log=str(stderr_log),
            error=f"timed out after {args.case_timeout_seconds}s",
        )

    duration = time.perf_counter() - started
    stdout_log.write_text(proc.stdout, encoding="utf-8")
    stderr_log.write_text(proc.stderr, encoding="utf-8")
    if proc.returncode != 0:
        return CaseResult(
            case_id=case_id,
            dataset=dataset_key,
            transport=transport_key,
            scenario=scenario_key,
            status="failed",
            duration_seconds=duration,
            output_json=str(output_json),
            stdout_log=str(stdout_log),
            stderr_log=str(stderr_log),
            error=(proc.stdout + "\n" + proc.stderr).strip()[-4000:],
        )

    payload = json.loads(output_json.read_text(encoding="utf-8"))
    metrics = summarize_single_result(payload)
    return CaseResult(
        case_id=case_id,
        dataset=dataset_key,
        transport=transport_key,
        scenario=scenario_key,
        status="passed",
        duration_seconds=duration,
        output_json=str(output_json),
        stdout_log=str(stdout_log),
        stderr_log=str(stderr_log),
        metrics=metrics,
        bottlenecks=classify_bottlenecks(metrics),
    )


def summarize_single_result(payload: dict[str, Any]) -> dict[str, Any]:
    records = list(payload.get("records") or [])
    primary = [((record.get("window") or {}).get("primary_native_request") or {}) for record in records]
    metrics = {
        "passes": len(records),
        "excel_total_ms_median": _median([record.get("excel_total_ms") for record in records]),
        "excel_total_ms_p95": _percentile([record.get("excel_total_ms") for record in records], 0.95),
        "excel_only_ms_median": _median([record.get("excel_only_ms") for record in records]),
        "server_http_total_ms_median": _median(
            [((record.get("window") or {}).get("server_http_total_ms")) for record in records]
        ),
        "server_execute_http_total_ms_median": _median(
            [((record.get("window") or {}).get("server_execute_http_total_ms")) for record in records]
        ),
        "server_non_execute_http_total_ms_median": _median(
            [((record.get("window") or {}).get("server_non_execute_http_total_ms")) for record in records]
        ),
        "primary_http_total_ms_median": _median([item.get("http_total_ms") for item in primary]),
        "primary_sql_ms_median": _median([item.get("sql_ms") for item in primary]),
        "primary_fetch_ms_median": _median([item.get("fetch_ms") for item in primary]),
        "primary_render_ms_median": _median([item.get("render_ms") for item in primary]),
        "primary_layout_ms_median": _median([item.get("layout_ms") for item in primary]),
        "primary_axis_tuples_ms_median": _median([item.get("axis_tuples_ms") for item in primary]),
        "primary_data_limit_ms_median": _median([item.get("data_limit_ms") for item in primary]),
        "primary_cell_eval_ms_median": _median([item.get("cell_eval_ms") for item in primary]),
        "primary_visible_cell_eval_ms_median": _median([item.get("visible_cell_eval_ms") for item in primary]),
        "primary_others_aggregate_ms_median": _median([item.get("others_aggregate_ms") for item in primary]),
        "primary_render_write_ms_median": _median([item.get("render_write_ms") for item in primary]),
        "primary_encode_or_buffer_ms_median": _median([item.get("encode_or_buffer_ms") for item in primary]),
        "primary_xpress_compress_ms_median": _median([item.get("xpress_compress_ms") for item in primary]),
        "primary_socket_write_ms_median": _median([item.get("socket_write_ms") for item in primary]),
        "primary_xpress_input_bytes_median": _median([item.get("xpress_input_bytes") for item in primary]),
        "primary_xpress_output_bytes_median": _median([item.get("xpress_output_bytes") for item in primary]),
        "primary_xpress_chunks_median": _median([item.get("xpress_chunks") for item in primary]),
        "primary_hidden_tuples_median": _median([item.get("hidden_tuples") for item in primary]),
        "primary_data_limit_fast_rate": _rate([item.get("data_limit_fast") for item in primary]),
        "primary_http_write_ms_median": _median([item.get("http_write_ms") for item in primary]),
        "primary_response_bytes_median": _median([item.get("response_bytes") for item in primary]),
        "body_rows_median": _median([record.get("body_rows") for record in records]),
        "body_cols_median": _median([record.get("body_cols") for record in records]),
        "table_rows_median": _median([record.get("table_rows") for record in records]),
        "table_cols_median": _median([record.get("table_cols") for record in records]),
        "server_working_set_bytes_median": _median([record.get("server_working_set_bytes") for record in records]),
    }
    transports = sorted(
        {
            str(item.get("response_transport"))
            for item in primary
            if item.get("response_transport")
        }
    )
    content_types = sorted(
        {
            str(item.get("response_content_type"))
            for item in primary
            if item.get("response_content_type")
        }
    )
    metrics["primary_response_transports"] = transports
    metrics["primary_response_content_types"] = content_types
    return metrics


def classify_bottlenecks(metrics: dict[str, Any]) -> list[str]:
    bottlenecks: list[str] = []
    excel_total = float(metrics.get("excel_total_ms_median") or 0)
    excel_only = float(metrics.get("excel_only_ms_median") or 0)
    excel_over_floor = float(metrics.get("excel_total_over_floor_ms") or 0)
    primary_http = float(metrics.get("primary_http_total_ms_median") or 0)
    render = float(metrics.get("primary_render_ms_median") or 0)
    sql = float(metrics.get("primary_sql_ms_median") or 0)
    write = float(metrics.get("primary_http_write_ms_median") or 0)
    layout = float(metrics.get("primary_layout_ms_median") or 0)
    cell_eval = float(metrics.get("primary_cell_eval_ms_median") or 0)
    encode_or_buffer = float(metrics.get("primary_encode_or_buffer_ms_median") or 0)
    xpress = float(metrics.get("primary_xpress_compress_ms_median") or 0)
    socket = float(metrics.get("primary_socket_write_ms_median") or 0)
    non_execute = float(metrics.get("server_non_execute_http_total_ms_median") or 0)
    execute_http = float(metrics.get("server_execute_http_total_ms_median") or 0)
    response_bytes = float(metrics.get("primary_response_bytes_median") or 0)

    if excel_total and excel_over_floor >= 75 and excel_over_floor / excel_total >= 0.25:
        bottlenecks.append("excel_render_growth")
    elif excel_total and excel_only / excel_total >= 0.55:
        bottlenecks.append("excel_floor")
    if primary_http and render / primary_http >= 0.45:
        bottlenecks.append("server_render")
    if render and layout / render >= 0.30:
        bottlenecks.append("layout")
    if render and cell_eval / render >= 0.25:
        bottlenecks.append("cell_eval")
    if primary_http and encode_or_buffer / primary_http >= 0.15:
        bottlenecks.append("binxml_encode")
    if primary_http and xpress / primary_http >= 0.15:
        bottlenecks.append("xpress")
    if primary_http and socket / primary_http >= 0.25:
        bottlenecks.append("socket_excel_consumption")
    if primary_http and sql / primary_http >= 0.35:
        bottlenecks.append("sql")
    if primary_http and write / primary_http >= 0.25:
        bottlenecks.append("transport_write")
    if execute_http and non_execute / max(1.0, execute_http) >= 0.5:
        bottlenecks.append("metadata_chatter")
    if response_bytes >= 5_000_000:
        bottlenecks.append("large_response")
    if not bottlenecks:
        bottlenecks.append("balanced")
    return bottlenecks


def _fmt(value: Any, suffix: str = "") -> str:
    if value is None:
        return "-"
    if isinstance(value, float):
        if value >= 1000:
            return f"{value:,.0f}{suffix}"
        return f"{value:,.1f}{suffix}"
    return f"{value}{suffix}"


def build_summary(results: list[CaseResult], args: argparse.Namespace) -> dict[str, Any]:
    passed = [result for result in results if result.status == "passed" and result.metrics]
    failed = [result for result in results if result.status not in ("passed", "dry_run")]
    floor_override = float(getattr(args, "excel_floor_ms", 150.0))
    floors = apply_floor_metrics(passed, total_floor_override=floor_override if floor_override > 0 else None)
    for result in passed:
        if result.metrics is not None:
            result.bottlenecks = classify_bottlenecks(result.metrics)
    return {
        "generated_at": datetime.now(timezone.utc).isoformat(),
        "profile": str(args.profile),
        "passes": int(args.passes),
        "warmups": int(args.warmups),
        "excel_render_mode": str(args.excel_render_mode),
        "refresh_method": str(args.refresh_method),
        "floors": floors,
        "case_count": len(results),
        "passed_count": len(passed),
        "failed_count": len(failed),
        "results": [asdict(result) for result in results],
        "transport_comparisons": transport_comparisons(passed),
        "scale_sensitivity": scale_sensitivity(passed),
        "bottleneck_counts": bottleneck_counts(passed),
    }


def apply_floor_metrics(
    results: list[CaseResult],
    *,
    total_floor_override: float | None = None,
) -> dict[str, float | str | None]:
    total_floor = (
        float(total_floor_override)
        if total_floor_override is not None
        else _median_low([((result.metrics or {}).get("excel_total_ms_median")) for result in results])
    )
    excel_only_floor = _median_low([((result.metrics or {}).get("excel_only_ms_median")) for result in results])
    for result in results:
        metrics = result.metrics or {}
        total = metrics.get("excel_total_ms_median")
        excel_only = metrics.get("excel_only_ms_median")
        body_rows = metrics.get("body_rows_median")
        body_cols = metrics.get("body_cols_median")
        response_bytes = metrics.get("primary_response_bytes_median")
        visible_cells = None
        if body_rows is not None and body_cols is not None:
            visible_cells = float(body_rows) * float(body_cols)
        metrics["visible_cells_median"] = visible_cells
        metrics["excel_total_floor_ms"] = total_floor
        metrics["excel_only_floor_ms"] = excel_only_floor
        metrics["excel_total_over_floor_ms"] = (
            max(0.0, float(total) - float(total_floor)) if total is not None and total_floor is not None else None
        )
        metrics["excel_only_over_floor_ms"] = (
            max(0.0, float(excel_only) - float(excel_only_floor))
            if excel_only is not None and excel_only_floor is not None
            else None
        )
        over_floor = metrics.get("excel_total_over_floor_ms")
        metrics["excel_total_over_floor_ms_per_1k_cells"] = (
            float(over_floor) / (float(visible_cells) / 1000.0)
            if over_floor is not None and visible_cells and visible_cells > 0
            else None
        )
        metrics["excel_total_over_floor_ms_per_response_mb"] = (
            float(over_floor) / (float(response_bytes) / (1024.0 * 1024.0))
            if over_floor is not None and response_bytes and float(response_bytes) > 0
            else None
        )
    return {
        "excel_total_floor_ms": total_floor,
        "excel_only_floor_ms": excel_only_floor,
        "excel_total_floor_source": "configured" if total_floor_override is not None else "observed_min",
    }


def _median_low(values: list[float | int | None]) -> float | None:
    clean = sorted(float(value) for value in values if value is not None)
    if not clean:
        return None
    # Use the fastest observed case as the run-specific perception floor. This
    # avoids treating Excel's fixed PivotTable overhead as size-dependent growth.
    return clean[0]


def bottleneck_counts(results: list[CaseResult]) -> dict[str, int]:
    counts: dict[str, int] = {}
    for result in results:
        for name in result.bottlenecks or []:
            counts[name] = counts.get(name, 0) + 1
    return dict(sorted(counts.items(), key=lambda item: (-item[1], item[0])))


def transport_comparisons(results: list[CaseResult]) -> list[dict[str, Any]]:
    by_shape: dict[tuple[str, str], dict[str, CaseResult]] = {}
    for result in results:
        by_shape.setdefault((result.dataset, result.scenario), {})[result.transport] = result

    comparisons: list[dict[str, Any]] = []
    for (dataset, scenario), cases in sorted(by_shape.items()):
        baseline = cases.get("text_xml")
        if baseline is None or not baseline.metrics:
            continue
        base_ms = baseline.metrics.get("excel_total_ms_median")
        if not base_ms:
            continue
        for transport, result in sorted(cases.items()):
            if transport == "text_xml" or not result.metrics:
                continue
            current_ms = result.metrics.get("excel_total_ms_median")
            if not current_ms:
                continue
            comparisons.append(
                {
                    "dataset": dataset,
                    "scenario": scenario,
                    "transport": transport,
                    "text_xml_ms": base_ms,
                    "transport_ms": current_ms,
                    "delta_ms": current_ms - base_ms,
                    "speedup": base_ms / current_ms if current_ms else None,
                }
            )
    comparisons.sort(key=lambda item: item["delta_ms"])
    return comparisons


def scale_sensitivity(results: list[CaseResult]) -> list[dict[str, Any]]:
    by_shape: dict[tuple[str, str], list[CaseResult]] = {}
    for result in results:
        by_shape.setdefault((result.transport, result.scenario), []).append(result)

    out: list[dict[str, Any]] = []
    for (transport, scenario), cases in sorted(by_shape.items()):
        ordered = sorted(cases, key=lambda result: DATASETS[result.dataset].rows)
        if len(ordered) < 2:
            continue
        base = ordered[0]
        largest = ordered[-1]
        if not base.metrics or not largest.metrics:
            continue
        base_rows = DATASETS[base.dataset].rows
        largest_rows = DATASETS[largest.dataset].rows
        base_total = base.metrics.get("excel_total_ms_median")
        largest_total = largest.metrics.get("excel_total_ms_median")
        base_over_floor = base.metrics.get("excel_total_over_floor_ms")
        largest_over_floor = largest.metrics.get("excel_total_over_floor_ms")
        out.append(
            {
                "transport": transport,
                "scenario": scenario,
                "base_dataset": base.dataset,
                "largest_dataset": largest.dataset,
                "source_row_multiplier": largest_rows / base_rows if base_rows else None,
                "excel_total_delta_ms": (
                    float(largest_total) - float(base_total)
                    if largest_total is not None and base_total is not None
                    else None
                ),
                "excel_over_floor_delta_ms": (
                    float(largest_over_floor) - float(base_over_floor)
                    if largest_over_floor is not None and base_over_floor is not None
                    else None
                ),
                "visible_cells_delta": _delta(
                    base.metrics.get("visible_cells_median"),
                    largest.metrics.get("visible_cells_median"),
                ),
                "response_bytes_delta": _delta(
                    base.metrics.get("primary_response_bytes_median"),
                    largest.metrics.get("primary_response_bytes_median"),
                ),
            }
        )
    out.sort(key=lambda item: abs(float(item.get("excel_over_floor_delta_ms") or 0)), reverse=True)
    return out


def _delta(base: Any, current: Any) -> float | None:
    if base is None or current is None:
        return None
    return float(current) - float(base)


def write_markdown_report(path: Path, summary: dict[str, Any]) -> None:
    results = [CaseResult(**item) for item in summary["results"]]
    passed = [result for result in results if result.status == "passed" and result.metrics]
    failed = [result for result in results if result.status not in ("passed", "dry_run")]
    slowest = sorted(
        passed,
        key=lambda result: float((result.metrics or {}).get("excel_total_ms_median") or 0),
        reverse=True,
    )[:12]

    lines = [
        "# Excel Speed Matrix",
        "",
        f"- Generated: `{summary['generated_at']}`",
        f"- Profile: `{summary['profile']}`",
        f"- Cases: {summary['passed_count']} passed, {summary['failed_count']} failed, {summary['case_count']} total",
        f"- Passes per case: {summary['passes']} timed, {summary['warmups']} warmup",
        f"- Excel render mode: `{summary.get('excel_render_mode', '-')}`",
        f"- Refresh method: `{summary.get('refresh_method', '-')}`",
        "",
        "## Slowest Cases",
        "",
        "| dataset | scenario | transport | excel ms | over floor ms | cells | server ms | render ms | sql ms | write ms | bytes | bottlenecks |",
        "|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---|",
    ]
    for result in slowest:
        metrics = result.metrics or {}
        lines.append(
            "| "
            + " | ".join(
                [
                    result.dataset,
                    result.scenario,
                    result.transport,
                    _fmt(metrics.get("excel_total_ms_median")),
                    _fmt(metrics.get("excel_total_over_floor_ms")),
                    _fmt(metrics.get("visible_cells_median")),
                    _fmt(metrics.get("server_http_total_ms_median")),
                    _fmt(metrics.get("primary_render_ms_median")),
                    _fmt(metrics.get("primary_sql_ms_median")),
                    _fmt(metrics.get("primary_http_write_ms_median")),
                    _fmt(metrics.get("primary_response_bytes_median")),
                    ", ".join(result.bottlenecks or []),
                ]
            )
            + " |"
        )

    lines.extend(
        [
            "",
            "## Primary Native Breakdown",
            "",
            "| dataset | scenario | transport | SQL | fetch | layout | cell eval | BINXML/buffer | XPRESS | socket/Excel | hidden tuples | Data Limit fast |",
            "|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|",
        ]
    )
    for result in slowest:
        metrics = result.metrics or {}
        lines.append(
            "| "
            + " | ".join(
                [
                    result.dataset,
                    result.scenario,
                    result.transport,
                    _fmt(metrics.get("primary_sql_ms_median")),
                    _fmt(metrics.get("primary_fetch_ms_median")),
                    _fmt(metrics.get("primary_layout_ms_median")),
                    _fmt(metrics.get("primary_cell_eval_ms_median")),
                    _fmt(metrics.get("primary_encode_or_buffer_ms_median")),
                    _fmt(metrics.get("primary_xpress_compress_ms_median")),
                    _fmt(metrics.get("primary_socket_write_ms_median")),
                    _fmt(metrics.get("primary_hidden_tuples_median")),
                    _fmt(metrics.get("primary_data_limit_fast_rate")),
                ]
            )
            + " |"
        )

    lines.extend(
        [
            "",
            "## Excel Floor",
            "",
            f"- Total-time floor: `{_fmt((summary.get('floors') or {}).get('excel_total_floor_ms'))} ms` ({(summary.get('floors') or {}).get('excel_total_floor_source', '-')})",
            f"- Excel-only floor: `{_fmt((summary.get('floors') or {}).get('excel_only_floor_ms'))} ms`",
            "",
            "Cases close to this floor are acceptable for user perception; focus on growth above the floor as source rows, visible cells, or response bytes increase.",
            "",
            "## Scale Sensitivity",
            "",
            "| scenario | transport | source rows x | excel delta ms | over-floor delta ms | visible cells delta | response bytes delta |",
            "|---|---|---:|---:|---:|---:|---:|",
        ]
    )
    for item in summary.get("scale_sensitivity", [])[:20]:
        lines.append(
            "| "
            + " | ".join(
                [
                    item["scenario"],
                    item["transport"],
                    _fmt(item.get("source_row_multiplier")),
                    _fmt(item.get("excel_total_delta_ms")),
                    _fmt(item.get("excel_over_floor_delta_ms")),
                    _fmt(item.get("visible_cells_delta")),
                    _fmt(item.get("response_bytes_delta")),
                ]
            )
            + " |"
        )

    lines.extend(
        [
            "",
            "## Transport Comparisons",
            "",
            "| dataset | scenario | transport | text XML ms | transport ms | delta ms | speedup |",
            "|---|---|---|---:|---:|---:|---:|",
        ]
    )
    for item in summary.get("transport_comparisons", [])[:20]:
        lines.append(
            "| "
            + " | ".join(
                [
                    item["dataset"],
                    item["scenario"],
                    item["transport"],
                    _fmt(item["text_xml_ms"]),
                    _fmt(item["transport_ms"]),
                    _fmt(item["delta_ms"]),
                    _fmt(item["speedup"]),
                ]
            )
            + " |"
        )

    lines.extend(["", "## Bottleneck Counts", ""])
    for name, count in summary.get("bottleneck_counts", {}).items():
        lines.append(f"- `{name}`: {count}")

    if failed:
        lines.extend(
            [
                "",
                "## Failed Cases",
                "",
                "| dataset | scenario | transport | status | error |",
                "|---|---|---|---|---|",
            ]
        )
        for result in failed:
            error = " ".join((result.error or "").split())[:240]
            lines.append(f"| {result.dataset} | {result.scenario} | {result.transport} | {result.status} | {error} |")

    lines.extend(["", "## Suggested Next Actions", ""])
    lines.extend(f"- {line}" for line in suggest_next_actions(summary))
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


def suggest_next_actions(summary: dict[str, Any]) -> list[str]:
    counts = dict(summary.get("bottleneck_counts") or {})
    actions: list[str] = []
    if counts.get("excel_floor", 0):
        actions.append(
            "Treat `excel_floor` as acceptable fixed overhead unless product requirements need sub-150ms interaction; optimize the slope above the floor first."
        )
    if counts.get("excel_render_growth", 0):
        actions.append(
            "When `excel_render_growth` appears, reduce visible cellset growth first: avoid eager expansion, prefer member windows, and move high-cardinality fields off visible axes."
        )
    if counts.get("server_render", 0):
        actions.append(
            "When `server_render` dominates, continue pushing streaming below `axisRenderLayout`: chunk Axis1 tuples and CellData instead of holding the full rendered layout."
        )
    if counts.get("layout", 0):
        actions.append(
            "When `layout` dominates, reduce axis tuple construction: preserve grouped SQL order, avoid repeated tuple normalization, and push visible-window/Others logic closer to DuckDB."
        )
    if counts.get("cell_eval", 0):
        actions.append(
            "When `cell_eval` dominates, extend direct grouped-result cell lookup and push non-additive Others calculations into SQL."
        )
    if counts.get("binxml_encode", 0):
        actions.append(
            "When `binxml_encode` dominates, use direct BINXML hot-loop writers and keep requested member/cell properties to the minimum Excel actually consumes."
        )
    if counts.get("xpress", 0):
        actions.append(
            "When `xpress` dominates, tune chunk sizes and reuse compression buffers before changing SQL or layout code."
        )
    if counts.get("socket_excel_consumption", 0):
        actions.append(
            "When `socket_excel_consumption` dominates, reduce visible rows/columns or response bytes; this bucket is mostly Excel reading/rendering the streamed response."
        )
    if counts.get("sql", 0):
        actions.append(
            "When `sql` dominates, focus on DuckDB planning: grouping sets for totals, projection pruning, Parquet row-group pruning, and prepared statement reuse."
        )
    if counts.get("transport_write", 0) or counts.get("large_response", 0):
        actions.append(
            "When `transport_write` or `large_response` appears, compare `binary_xpress` against `text_xml`; if compression wins, keep optimizing XPRESS chunking and BINXML dictionary reuse."
        )
    if counts.get("metadata_chatter", 0):
        actions.append(
            "When metadata chatter is significant, cache and trim `MDSCHEMA_*` rowsets and separate first-connect cost from steady-state refresh cost."
        )
    if not actions:
        actions.append("No dominant bottleneck was detected; increase the profile size or add a more stressful scenario before optimizing.")
    return actions


def main() -> None:
    parser = argparse.ArgumentParser(description="Run Excel PivotTable benchmark matrix.")
    parser.add_argument("--profile", choices=tuple(PROFILES), default="quick")
    parser.add_argument("--datasets", default="", help="Comma-separated dataset keys; defaults to profile.")
    parser.add_argument("--transports", default="", help="Comma-separated transport keys; defaults to profile.")
    parser.add_argument("--scenarios", default="", help="Comma-separated scenario keys; defaults to profile.")
    parser.add_argument("--output-dir", type=Path)
    parser.add_argument("--server-kind", choices=("go", "python"), default="go")
    parser.add_argument("--server-exe", type=Path)
    parser.add_argument("--build-server", type=int, default=1)
    parser.add_argument("--force-data", action="store_true")
    parser.add_argument("--warmups", type=int, default=0)
    parser.add_argument("--passes", type=int, default=1)
    parser.add_argument("--excel-render-mode", choices=("full", "fast", "minimal"), default="fast")
    parser.add_argument("--refresh-method", choices=("pivot-table", "pivot-cache", "workbook"), default="pivot-table")
    parser.add_argument(
        "--excel-floor-ms",
        type=float,
        default=150.0,
        help="Perception floor used for floor-adjusted reporting. Use 0 for observed minimum.",
    )
    parser.add_argument("--case-timeout-seconds", type=float, default=240.0)
    parser.add_argument("--server-start-timeout-seconds", type=float, default=120.0)
    parser.add_argument("--execute-cache-size", type=int, default=0)
    parser.add_argument("--execute-stream-cache", type=int, default=0)
    parser.add_argument("--execute-cache-pin-base", type=int, default=0)
    parser.add_argument("--execute-prewarm-enabled", type=int, default=0)
    parser.add_argument("--execute-initial-prewarm-enabled", type=int, default=0)
    parser.add_argument("--fail-fast", action="store_true")
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--list", action="store_true", help="List built-in datasets, transports, and scenarios.")
    args = parser.parse_args()

    if args.list:
        print(json.dumps({"datasets": list(DATASETS), "transports": list(TRANSPORTS), "scenarios": list(SCENARIOS), "profiles": PROFILES}, indent=2))
        return

    timestamp = datetime.now().strftime("%Y%m%d_%H%M%S")
    output_dir = args.output_dir or (REPO_ROOT / "var" / "benchmarks" / f"excel_speed_{timestamp}")
    if not output_dir.is_absolute():
        output_dir = REPO_ROOT / output_dir
    output_dir = output_dir.absolute()
    output_dir.mkdir(parents=True, exist_ok=True)

    dataset_keys = _selected(args, "datasets", DATASETS)
    transport_keys = _selected(args, "transports", TRANSPORTS)
    scenario_keys = _selected(args, "scenarios", SCENARIOS)

    server_exe = args.server_exe
    if args.server_kind == "go" and server_exe is None and int(args.build_server) != 0 and not args.dry_run:
        server_exe = _build_go_server(output_dir)
    if args.server_kind == "go" and server_exe is None and not args.dry_run:
        raise SystemExit("--server-exe is required when --build-server=0")

    results: list[CaseResult] = []
    total = len(dataset_keys) * len(transport_keys) * len(scenario_keys)
    index = 0
    for dataset_key in dataset_keys:
        generate_dataset(output_dir, DATASETS[dataset_key], force=bool(args.force_data))
        for scenario_key in scenario_keys:
            for transport_key in transport_keys:
                index += 1
                print(f"[{index}/{total}] {dataset_key} {scenario_key} {transport_key}", flush=True)
                result = _run_case(args, output_dir, server_exe, dataset_key, transport_key, scenario_key)
                results.append(result)
                metrics = result.metrics or {}
                if result.status == "passed":
                    print(
                        "  ok "
                        f"excel_ms={_fmt(metrics.get('excel_total_ms_median'))} "
                        f"server_ms={_fmt(metrics.get('server_http_total_ms_median'))} "
                        f"bottlenecks={','.join(result.bottlenecks or [])}",
                        flush=True,
                    )
                else:
                    print(f"  {result.status}: {(result.error or '').splitlines()[:1]}", flush=True)
                    if args.fail_fast:
                        break
            if args.fail_fast and results and results[-1].status != "passed":
                break
        if args.fail_fast and results and results[-1].status != "passed":
            break

    summary = build_summary(results, args)
    summary_path = output_dir / "summary.json"
    report_path = output_dir / "summary.md"
    summary_path.write_text(json.dumps(summary, indent=2), encoding="utf-8")
    write_markdown_report(report_path, summary)
    print(f"wrote {summary_path}", flush=True)
    print(f"wrote {report_path}", flush=True)
    if summary["failed_count"]:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
