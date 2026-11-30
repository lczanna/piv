"""
Build a compact, reusable MDX query corpus from one or more SQL Server Profiler XML traces.

The output is intended to replace large raw trace files for day-to-day parity testing.
"""

from __future__ import annotations

import argparse
from collections import Counter
import datetime as dt
import json
from pathlib import Path
import time
from typing import Any

try:
    from compare_profiler_trace_mdx import (
        DEFAULT_MAX_RUNTIME_SECONDS,
        _extract_profiler_queries,
        _parse_event_ids,
    )
except Exception:
    import sys

    sys.path.insert(0, str(Path(__file__).resolve().parent))
    from compare_profiler_trace_mdx import (  # type: ignore[no-redef]
        DEFAULT_MAX_RUNTIME_SECONDS,
        _extract_profiler_queries,
        _parse_event_ids,
    )


def _ordered_unique(values: list[str]) -> list[str]:
    seen: set[str] = set()
    out: list[str] = []
    for value in values:
        if value in seen:
            continue
        seen.add(value)
        out.append(value)
    return out


def build_consolidated_corpus(
    trace_xml_paths: list[Path],
    *,
    text_column_id: str = "42",
    app_column_id: str | None = "37",
    app_name: str | None = "Excel",
    event_ids: set[str] | None = None,
    max_runtime_seconds: float = DEFAULT_MAX_RUNTIME_SECONDS,
) -> dict[str, Any]:
    if not trace_xml_paths:
        raise ValueError("At least one trace XML path is required.")

    started = time.monotonic()
    traces: list[dict[str, Any]] = []
    per_trace_counts: dict[str, Counter[str]] = {}
    all_occurrences: list[str] = []
    stopped_early = False

    for trace_path in trace_xml_paths:
        if not trace_path.exists():
            raise FileNotFoundError(f"Trace XML not found: {trace_path}")

        remaining = 0.0
        if max_runtime_seconds > 0:
            elapsed = time.monotonic() - started
            remaining = max(0.0, max_runtime_seconds - elapsed)
            if remaining <= 0:
                stopped_early = True
                break

        occurrences = _extract_profiler_queries(
            trace_path,
            text_column_id=text_column_id,
            app_column_id=app_column_id,
            app_name=app_name,
            event_ids=event_ids,
            max_runtime_seconds=remaining if max_runtime_seconds > 0 else 0,
        )

        counts = Counter(occurrences)
        per_trace_counts[str(trace_path)] = counts
        all_occurrences.extend(occurrences)
        traces.append(
            {
                "trace_xml": str(trace_path),
                "queries_extracted_total": len(occurrences),
                "queries_extracted_unique": len(counts),
            }
        )

    global_counts = Counter(all_occurrences)
    unique_queries = _ordered_unique(all_occurrences)
    queries: list[dict[str, Any]] = []
    for index, mdx in enumerate(unique_queries):
        by_trace: dict[str, int] = {}
        for trace_xml, counts in per_trace_counts.items():
            count = int(counts.get(mdx, 0))
            if count > 0:
                by_trace[trace_xml] = count
        queries.append(
            {
                "index": index,
                "mdx": mdx,
                "occurrences_total": int(global_counts.get(mdx, 0)),
                "occurrences_by_trace": by_trace,
            }
        )

    return {
        "generated_at_utc": dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "filters": {
            "event_ids": sorted(event_ids) if event_ids else None,
            "text_column_id": text_column_id,
            "app_column_id": app_column_id,
            "app_name": app_name,
        },
        "max_runtime_seconds": max_runtime_seconds,
        "stopped_early": stopped_early,
        "traces": traces,
        "queries_extracted_total": len(all_occurrences),
        "queries_extracted_unique": len(unique_queries),
        "queries": queries,
    }


def write_consolidated_corpus(
    payload: dict[str, Any], out_json: Path, out_mdx: Path | None = None
) -> None:
    out_json.parent.mkdir(parents=True, exist_ok=True)
    out_json.write_text(json.dumps(payload, indent=2), encoding="utf-8")

    if out_mdx is None:
        return

    lines: list[str] = []
    for item in payload.get("queries", []):
        index = item.get("index")
        occurrences = item.get("occurrences_total")
        mdx = item.get("mdx", "")
        lines.append(f"-- query_index={index} occurrences_total={occurrences}")
        lines.append(mdx)
        lines.append("")

    out_mdx.parent.mkdir(parents=True, exist_ok=True)
    out_mdx.write_text("\n".join(lines), encoding="utf-8")


def main() -> None:
    parser = argparse.ArgumentParser(
        description="Consolidate one or more SQL Profiler XML traces into a reusable MDX corpus JSON."
    )
    parser.add_argument(
        "--trace-xml",
        action="append",
        required=True,
        help="Path to SQL Profiler XML trace. Repeat for multiple files.",
    )
    parser.add_argument(
        "--event-ids",
        default="9",
        help="Comma-separated event ids to include (default: 9, query begin).",
    )
    parser.add_argument("--text-column-id", default="42", help="Profiler column id containing query text.")
    parser.add_argument("--app-column-id", default="37", help="Profiler column id for application name filter.")
    parser.add_argument(
        "--app-name",
        default="Excel",
        help="Application name to include (case-insensitive exact match). Empty disables filter.",
    )
    parser.add_argument(
        "--max-runtime-seconds",
        type=float,
        default=DEFAULT_MAX_RUNTIME_SECONDS,
        help=f"Total runtime cap for all traces (default: {DEFAULT_MAX_RUNTIME_SECONDS:.0f}).",
    )
    parser.add_argument(
        "--out-json",
        default=str(Path(__file__).resolve().parent / "profiler_queries_consolidated.json"),
        help="Output JSON path.",
    )
    parser.add_argument(
        "--out-mdx",
        default=str(Path(__file__).resolve().parent / "profiler_queries_consolidated.mdx"),
        help="Optional plain-text MDX dump path.",
    )
    args = parser.parse_args()

    trace_paths: list[Path] = []
    seen_paths: set[str] = set()
    for raw_path in args.trace_xml:
        trace_path = Path(raw_path)
        canonical = str(trace_path.resolve())
        if canonical in seen_paths:
            continue
        seen_paths.add(canonical)
        trace_paths.append(trace_path)

    event_ids = _parse_event_ids(args.event_ids)
    app_name = (args.app_name or "").strip() or None
    app_column_id = (args.app_column_id or "").strip() or None
    text_column_id = (args.text_column_id or "").strip() or "42"
    max_runtime_seconds = max(0.0, float(args.max_runtime_seconds))

    payload = build_consolidated_corpus(
        trace_paths,
        text_column_id=text_column_id,
        app_column_id=app_column_id,
        app_name=app_name,
        event_ids=event_ids,
        max_runtime_seconds=max_runtime_seconds,
    )
    out_json = Path(args.out_json)
    out_mdx = Path(args.out_mdx) if (args.out_mdx or "").strip() else None
    write_consolidated_corpus(payload, out_json, out_mdx)

    print("Summary")
    print(f"  traces:            {len(payload['traces'])}")
    print(f"  extracted(total):  {payload['queries_extracted_total']}")
    print(f"  extracted(unique): {payload['queries_extracted_unique']}")
    print(f"  stopped_early:     {payload['stopped_early']}")
    print(f"  out_json:          {out_json}")
    if out_mdx:
        print(f"  out_mdx:           {out_mdx}")


if __name__ == "__main__":
    main()
