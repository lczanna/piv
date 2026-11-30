"""
Compare MDX queries extracted from a SQL Server Profiler XML trace against:
1) Power BI local AS (MSOLAP TCP)
2) Our XMLA server (MSOLAP over HTTP)

Designed for large profiler XML files via streaming parse.
"""

from __future__ import annotations

import argparse
from collections import Counter
import datetime as dt
import json
import re
import time
from pathlib import Path
from typing import Any

from lxml import etree

try:
    from compare_trace_mdx import (
        DEFAULT_FIELD_FLOAT_SIG_DIGITS,
        DEFAULT_MAX_ROWS_PER_QUERY,
        DEFAULT_MAX_RUNTIME_SECONDS,
        DEFAULT_QUERY_TIMEOUT_SECONDS,
        _normalize_field_name,
        _execute_mdx,
        _resolve_pbi_port,
    )
except Exception:
    import sys

    sys.path.insert(0, str(Path(__file__).resolve().parent))
    from compare_trace_mdx import (  # type: ignore[no-redef]
        DEFAULT_FIELD_FLOAT_SIG_DIGITS,
        DEFAULT_MAX_ROWS_PER_QUERY,
        DEFAULT_MAX_RUNTIME_SECONDS,
        DEFAULT_QUERY_TIMEOUT_SECONDS,
        _normalize_field_name,
        _execute_mdx,
        _resolve_pbi_port,
    )


TRACE_NS = "http://tempuri.org/TracePersistence.xsd"


def _load_baseline_queries(path: Path | None) -> set[str]:
    if path is None:
        return set()
    if not path.exists():
        raise SystemExit(f"Baseline JSON not found: {path}")
    payload = json.loads(path.read_text(encoding="utf-8"))
    out: set[str] = set()
    for item in payload.get("results", []):
        mdx = item.get("mdx")
        if isinstance(mdx, str) and mdx:
            out.add(mdx)
    return out


def _load_queries_from_json(path: Path) -> list[str]:
    if not path.exists():
        raise SystemExit(f"Queries JSON not found: {path}")
    payload = json.loads(path.read_text(encoding="utf-8"))
    out: list[str] = []

    queries = payload.get("queries")
    if isinstance(queries, list):
        for item in queries:
            if not isinstance(item, dict):
                continue
            mdx = item.get("mdx")
            if not isinstance(mdx, str) or not mdx:
                continue
            raw_occ = item.get("occurrences_total", 1)
            try:
                occurrences = int(raw_occ)
            except Exception:
                occurrences = 1
            occurrences = max(1, occurrences)
            out.extend([mdx] * occurrences)
        return out

    for item in payload.get("results", []):
        if not isinstance(item, dict):
            continue
        mdx = item.get("mdx")
        if isinstance(mdx, str) and mdx:
            out.append(mdx)
    return out


def _dedupe_by_last_occurrence(queries: list[str]) -> list[str]:
    last_index = {query: idx for idx, query in enumerate(queries)}
    return [query for idx, query in enumerate(queries) if last_index.get(query) == idx]


def _select_queries(mdx_queries: list[str], max_queries: int, from_start: bool) -> list[str]:
    if max_queries <= 0:
        return []
    if from_start:
        return mdx_queries[:max_queries]
    return mdx_queries[-max_queries:]


def _weighted_occurrence_count(
    queries: list[str],
    occurrence_counts: dict[str, int],
    include_duplicates: bool,
) -> int:
    if include_duplicates:
        return len(queries)
    return sum(int(occurrence_counts.get(query, 1)) for query in queries)


def _looks_like_mdx(query: str) -> bool:
    q = " ".join(query.split())
    uq = q.upper()
    if "SELECT " not in uq:
        return False
    if " FROM [MODEL]" not in uq:
        return False
    if " Query (" in q:
        return False
    return True


def _extract_profiler_queries(
    trace_xml_path: Path,
    *,
    text_column_id: str = "42",
    app_column_id: str | None = "37",
    app_name: str | None = "Excel",
    event_ids: set[str] | None = None,
    max_runtime_seconds: float = DEFAULT_MAX_RUNTIME_SECONDS,
) -> list[str]:
    started = time.monotonic()
    out: list[str] = []
    context = etree.iterparse(str(trace_xml_path), events=("end",), recover=True)
    for _event, elem in context:
        if max_runtime_seconds > 0 and (time.monotonic() - started) >= max_runtime_seconds:
            break
        if elem.tag != f"{{{TRACE_NS}}}Event":
            continue
        eid = elem.attrib.get("id")
        if event_ids and eid not in event_ids:
            elem.clear()
            continue
        cols: dict[str, str] = {}
        for child in elem:
            if child.tag != f"{{{TRACE_NS}}}Column":
                continue
            cid = child.attrib.get("id", "")
            txt = (child.text or "").strip()
            if txt:
                cols[cid] = txt

        if app_column_id and app_name:
            app_val = cols.get(app_column_id, "")
            if app_val.lower() != app_name.lower():
                elem.clear()
                continue

        txt = cols.get(text_column_id, "")
        if txt and _looks_like_mdx(txt):
            normalized = " ".join(txt.split())
            out.append(normalized)
        elem.clear()
    return out


def _parse_event_ids(raw: str | None) -> set[str] | None:
    if not raw:
        return None
    ids = {part.strip() for part in raw.split(",") if part.strip()}
    return ids or None


def main() -> None:
    parser = argparse.ArgumentParser(description="Compare SQL Profiler trace MDX between Power BI and our server.")
    parser.add_argument(
        "--trace-xml",
        help="Path to SQL Server Profiler XML trace (e.g. trace.xml).",
    )
    parser.add_argument(
        "--queries-json",
        help="Optional consolidated queries JSON (e.g. profiler_queries_consolidated.json).",
    )
    parser.add_argument("--pbi-port", type=int, help="Power BI AS local port")
    parser.add_argument("--our-xmla-url", default="http://127.0.0.1:8080/xmla", help="Our XMLA endpoint")
    parser.add_argument("--our-catalog", default="auto", help="Initial Catalog for our server")
    parser.add_argument("--max-queries", type=int, default=50, help="Max extracted queries to compare")
    parser.add_argument(
        "--include-duplicates",
        action="store_true",
        help="Replay extracted query occurrences (including repeats) instead of unique query shapes.",
    )
    parser.add_argument(
        "--from-start",
        action="store_true",
        help="Compare from oldest extracted queries first (default compares most recent queries).",
    )
    parser.add_argument(
        "--baseline-json",
        help="Optional prior parity JSON; when set, only queries not present in that run are compared.",
    )
    parser.add_argument(
        "--event-ids",
        default="9",
        help="Comma-separated event ids to include (default: 9, typically Query Begin).",
    )
    parser.add_argument("--text-column-id", default="42", help="Profiler column id containing query text.")
    parser.add_argument(
        "--app-column-id",
        default="37",
        help="Profiler column id for application name filter.",
    )
    parser.add_argument(
        "--app-name",
        default="Excel",
        help="Application name to include (case-insensitive exact match). Empty disables filter.",
    )
    parser.add_argument("--query-timeout-seconds", type=int, default=DEFAULT_QUERY_TIMEOUT_SECONDS)
    parser.add_argument("--max-rows-per-query", type=int, default=DEFAULT_MAX_ROWS_PER_QUERY)
    parser.add_argument(
        "--field-float-sig-digits",
        type=int,
        default=DEFAULT_FIELD_FLOAT_SIG_DIGITS,
        help=(
            "Significant digits used to normalize numeric member keys in field names "
            "before parity comparison; 0 disables normalization."
        ),
    )
    parser.add_argument(
        "--max-runtime-seconds",
        type=float,
        default=DEFAULT_MAX_RUNTIME_SECONDS,
        help=f"Auto-stop extraction/replay after this many seconds; 0 disables (default: {DEFAULT_MAX_RUNTIME_SECONDS:.0f})",
    )
    parser.add_argument(
        "--skip-pbi-errors",
        action="store_true",
        help="Skip diffing queries that fail on Power BI.",
    )
    parser.add_argument("--out-json", help="Optional output JSON path")
    args = parser.parse_args()

    has_trace_xml = bool((args.trace_xml or "").strip())
    has_queries_json = bool((args.queries_json or "").strip())
    if has_trace_xml == has_queries_json:
        raise SystemExit("Provide exactly one of --trace-xml or --queries-json.")

    max_runtime = max(0.0, float(args.max_runtime_seconds))
    trace_xml: Path | None = None
    queries_json_path: Path | None = None
    event_ids: set[str] | None = None
    app_name: str | None = None
    app_column_id: str | None = None
    text_column_id: str | None = None

    if has_trace_xml:
        trace_xml = Path(args.trace_xml)
        if not trace_xml.exists():
            raise SystemExit(f"Trace XML not found: {trace_xml}")
        event_ids = _parse_event_ids(args.event_ids)
        app_name = (args.app_name or "").strip() or None
        app_column_id = (args.app_column_id or "").strip() or None
        text_column_id = (args.text_column_id or "").strip() or "42"
        mdx_occurrences = _extract_profiler_queries(
            trace_xml,
            text_column_id=text_column_id,
            app_column_id=app_column_id,
            app_name=app_name,
            event_ids=event_ids,
            max_runtime_seconds=max_runtime,
        )
    else:
        queries_json_path = Path(args.queries_json)
        mdx_occurrences = _load_queries_from_json(queries_json_path)
        event_ids = None
        app_name = None
        app_column_id = None
        text_column_id = None

    mdx_unique = _dedupe_by_last_occurrence(mdx_occurrences)
    mdx_queries = mdx_occurrences if args.include_duplicates else mdx_unique
    if not mdx_queries:
        if trace_xml:
            raise SystemExit("No MDX queries extracted from profiler trace with current filters.")
        raise SystemExit("No MDX queries loaded from --queries-json.")

    baseline_path = Path(args.baseline_json) if args.baseline_json else None
    baseline_queries = _load_baseline_queries(baseline_path)
    if baseline_queries:
        mdx_queries = [q for q in mdx_queries if q not in baseline_queries]
        if not mdx_queries:
            raise SystemExit("No new queries after baseline filtering.")

    pbi_port = _resolve_pbi_port(args.pbi_port)
    max_queries = max(1, int(args.max_queries))
    timeout_seconds = max(1, int(args.query_timeout_seconds))
    max_rows = max(1, int(args.max_rows_per_query))
    field_float_sig_digits = max(0, int(args.field_float_sig_digits))
    selected = _select_queries(mdx_queries, max_queries=max_queries, from_start=bool(args.from_start))
    occurrence_counts = Counter(mdx_occurrences)

    pbi_conn = f"Provider=MSOLAP;Data Source=localhost:{pbi_port};"
    our_conn = (
        f"Provider=MSOLAP;"
        f"Data Source={args.our_xmla_url};"
        f"Initial Catalog={args.our_catalog};"
        f"MDX Compatibility=1;"
        f"Safety Options=2;"
        f"MDX Missing Member Mode=Error;"
    )

    started = time.monotonic()
    results: list[dict[str, Any]] = []
    stopped_early = False
    for idx, mdx in enumerate(selected):
        if max_runtime > 0 and (time.monotonic() - started) >= max_runtime:
            stopped_early = True
            break

        pbi_res = _execute_mdx(pbi_conn, mdx, timeout_seconds, max_rows)
        if args.skip_pbi_errors and not pbi_res.ok:
            results.append(
                {
                    "index": idx,
                    "mdx": mdx,
                    "matched": None,
                    "skipped": True,
                    "skip_reason": "pbi_error",
                    "pbi": pbi_res.__dict__,
                    "our": None,
                }
            )
            print(f"[{idx:03d}] SKIP pbi_ok=False")
            continue

        our_res = _execute_mdx(our_conn, mdx, timeout_seconds, max_rows)
        matched = False
        if pbi_res.ok and our_res.ok:
            pbi_fields_cmp = [
                _normalize_field_name(field, field_float_sig_digits) for field in pbi_res.fields
            ]
            our_fields_cmp = [
                _normalize_field_name(field, field_float_sig_digits) for field in our_res.fields
            ]
            matched = (
                pbi_fields_cmp == our_fields_cmp
                and pbi_res.rows_read == our_res.rows_read
                and pbi_res.digest == our_res.digest
                and pbi_res.truncated == our_res.truncated
            )
        results.append(
            {
                "index": idx,
                "mdx": mdx,
                "matched": matched,
                "skipped": False,
                "pbi": pbi_res.__dict__,
                "our": our_res.__dict__,
            }
        )
        status = "MATCH" if matched else "DIFF"
        print(f"[{idx:03d}] {status} pbi_ok={pbi_res.ok} our_ok={our_res.ok} rows={pbi_res.rows_read}/{our_res.rows_read}")

    summary = {
        "trace_xml": str(trace_xml) if trace_xml else None,
        "queries_json": str(queries_json_path) if queries_json_path else None,
        "pbi_port": pbi_port,
        "our_xmla_url": args.our_xmla_url,
        "field_float_sig_digits": field_float_sig_digits,
        "event_ids": sorted(event_ids) if event_ids else None,
        "text_column_id": text_column_id,
        "app_column_id": app_column_id,
        "app_name": app_name,
        "queries_extracted_total": len(mdx_occurrences),
        "queries_extracted_unique": len(mdx_unique),
        "queries_extracted": len(mdx_queries),
        "include_duplicates": bool(args.include_duplicates),
        "selection_mode": "start" if args.from_start else "end",
        "baseline_json": str(baseline_path) if baseline_path else None,
        "baseline_queries": len(baseline_queries),
        "queries_attempted": len(results),
        "stopped_early": stopped_early,
        "matched": sum(1 for r in results if r["matched"] is True),
        "diff": sum(1 for r in results if r["matched"] is False),
        "skipped": sum(1 for r in results if r.get("skipped") is True),
        "pbi_ok": sum(1 for r in results if ((r.get("pbi") or {}).get("ok") is True)),
        "pbi_error": sum(1 for r in results if ((r.get("pbi") or {}).get("ok") is False)),
        "our_ok": sum(1 for r in results if ((r.get("our") or {}).get("ok") is True)),
        "our_error": sum(1 for r in results if ((r.get("our") or {}).get("ok") is False)),
        "selected_occurrences": _weighted_occurrence_count(
            [r["mdx"] for r in results], occurrence_counts, bool(args.include_duplicates)
        ),
        "pbi_ok_occurrences": _weighted_occurrence_count(
            [r["mdx"] for r in results if ((r.get("pbi") or {}).get("ok") is True)],
            occurrence_counts,
            bool(args.include_duplicates),
        ),
        "pbi_error_occurrences": _weighted_occurrence_count(
            [r["mdx"] for r in results if ((r.get("pbi") or {}).get("ok") is False)],
            occurrence_counts,
            bool(args.include_duplicates),
        ),
        "matched_occurrences": _weighted_occurrence_count(
            [r["mdx"] for r in results if r.get("matched") is True],
            occurrence_counts,
            bool(args.include_duplicates),
        ),
        "results": results,
    }

    if args.out_json:
        out_path = Path(args.out_json)
    else:
        stamp = dt.datetime.now().strftime("%Y%m%d_%H%M%S")
        out_path = Path(__file__).resolve().parent / f"profiler_parity_{stamp}.json"
    out_path.write_text(json.dumps(summary, indent=2), encoding="utf-8")

    print("\nSummary")
    print(f"  extracted(total):  {summary['queries_extracted_total']}")
    print(f"  extracted(unique): {summary['queries_extracted_unique']}")
    print(f"  extracted(active): {summary['queries_extracted']}")
    print(f"  attempted: {summary['queries_attempted']}")
    print(f"  selected_occurrences: {summary['selected_occurrences']}")
    print(f"  pbi_ok:    {summary['pbi_ok']}")
    print(f"  pbi_error: {summary['pbi_error']}")
    print(f"  pbi_ok_occurrences:    {summary['pbi_ok_occurrences']}")
    print(f"  pbi_error_occurrences: {summary['pbi_error_occurrences']}")
    print(f"  our_ok:    {summary['our_ok']}")
    print(f"  our_error: {summary['our_error']}")
    print(f"  matched:   {summary['matched']}")
    print(f"  matched_occurrences: {summary['matched_occurrences']}")
    print(f"  diff:      {summary['diff']}")
    print(f"  skipped:   {summary['skipped']}")
    print(f"  out:       {out_path}")


if __name__ == "__main__":
    main()
