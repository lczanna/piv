"""Summarize one or more Excel COM benchmark JSON files.

Example:
    uv run --python 3.11 python tools/summarize_excel_baseline.py \
        --output docs/benchmarks/excel_baseline_2026-04-25.json \
        lab/excel_baseline_small.json \
        lab/excel_baseline_medium.json
"""
from __future__ import annotations

import argparse
import json
import statistics
from datetime import datetime, timezone
from os import PathLike
from pathlib import Path
from typing import Any


def _percentile(values: list[float], pct: float) -> float | None:
    clean = sorted(float(value) for value in values if value is not None)
    if not clean:
        return None
    if len(clean) == 1:
        return clean[0]
    rank = (len(clean) - 1) * pct
    lower = int(rank)
    upper = min(lower + 1, len(clean) - 1)
    weight = rank - lower
    return clean[lower] * (1.0 - weight) + clean[upper] * weight


def _stats(records: list[dict[str, Any]], key: str) -> dict[str, float | None]:
    values = [record.get(key) for record in records if record.get(key) is not None]
    if not values:
        return {"median": None, "p95": None}
    floats = [float(value) for value in values]
    return {
        "median": float(statistics.median(floats)),
        "p95": _percentile(floats, 0.95),
    }


def _window_stats(records: list[dict[str, Any]], key: str) -> dict[str, float | None]:
    values = []
    for record in records:
        window = record.get("window") or {}
        value = window.get(key)
        if value is not None:
            values.append(float(value))
    return {
        "median": float(statistics.median(values)) if values else None,
        "p95": _percentile(values, 0.95),
    }


def _primary_values(records: list[dict[str, Any]], key: str) -> list[Any]:
    out = []
    for record in records:
        primary = (record.get("window") or {}).get("primary_native_request") or {}
        value = primary.get(key)
        if value is not None:
            out.append(value)
    return out


def _display_path(value: str | PathLike[str], repo_root: Path) -> str:
    path = Path(value)
    try:
        return path.resolve().relative_to(repo_root).as_posix()
    except (OSError, ValueError):
        return path.name or str(value)


def _summarize_payload(path: Path) -> dict[str, Any]:
    repo_root = Path(__file__).resolve().parents[1]
    payload = json.loads(path.read_text(encoding="utf-8"))
    records = list(payload.get("records") or [])
    primary_transports = sorted({str(value) for value in _primary_values(records, "response_transport") if value})
    primary_content_types = sorted(
        {str(value) for value in _primary_values(records, "response_content_type") if value}
    )
    working_sets = [
        int(record["server_working_set_bytes"])
        for record in records
        if record.get("server_working_set_bytes") is not None
    ]
    return {
        "label": Path(str(payload.get("csv") or path.stem)).stem,
        "source_json": _display_path(path, repo_root),
        "csv": _display_path(str(payload.get("csv", "")), repo_root) if payload.get("csv") else "",
        "cube": payload.get("cube", ""),
        "row_fields": payload.get("row_fields", []),
        "passes": len(records),
        "requested_transport": {
            "enable_response_sx": bool(payload.get("enable_response_sx")),
            "enable_response_xpress": bool(payload.get("enable_response_xpress")),
            "protocol_format": payload.get("protocol_format", ""),
            "transport_compression": payload.get("transport_compression", ""),
        },
        "observed_primary_response": {
            "content_types": primary_content_types,
            "transports": primary_transports,
            "response_bytes": {
                "median": float(statistics.median([float(v) for v in _primary_values(records, "response_bytes")]))
                if _primary_values(records, "response_bytes")
                else None,
                "p95": _percentile([float(v) for v in _primary_values(records, "response_bytes")], 0.95),
            },
        },
        "timings_ms": {
            "excel_total": _stats(records, "excel_total_ms"),
            "excel_only": _stats(records, "excel_only_ms"),
            "server_http_total": _window_stats(records, "server_http_total_ms"),
            "server_execute_total": _window_stats(records, "server_execute_total_ms"),
            "server_execute_sql": _window_stats(records, "server_execute_sql_ms"),
            "server_execute_fetch": _window_stats(records, "server_execute_fetch_ms"),
            "server_execute_render": _window_stats(records, "server_execute_render_ms"),
        },
        "server_working_set_bytes": {
            "max": max(working_sets) if working_sets else None,
            "median": float(statistics.median(working_sets)) if working_sets else None,
        },
        "execute_cache": {
            "size": int(payload.get("execute_cache_size", 0)),
            "hit_rate": 0.0 if int(payload.get("execute_cache_size", 0)) == 0 else None,
        },
    }


def main() -> None:
    parser = argparse.ArgumentParser(description="Summarize Excel COM benchmark JSON outputs.")
    parser.add_argument("inputs", nargs="+", type=Path)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--note", default="")
    args = parser.parse_args()

    payload = {
        "generated_at": datetime.now(timezone.utc).isoformat(),
        "note": args.note,
        "datasets": [_summarize_payload(path) for path in args.inputs],
    }
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(payload, indent=2), encoding="utf-8")


if __name__ == "__main__":
    main()
