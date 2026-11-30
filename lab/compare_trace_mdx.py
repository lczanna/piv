"""
Compare MDX queries extracted from a Power BI FlightRecorder trace against:
1) Power BI local AS (MSOLAP TCP)
2) Our XMLA server (MSOLAP over HTTP)

This avoids low-level TCP/DIME decoding when traffic is opaque after auth.
"""

from __future__ import annotations

import argparse
from collections import Counter
import datetime as dt
import hashlib
import json
import math
import re
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any


DEFAULT_MAX_RUNTIME_SECONDS = 300.0
DEFAULT_QUERY_TIMEOUT_SECONDS = 20
DEFAULT_MAX_ROWS_PER_QUERY = 10000
DEFAULT_FIELD_FLOAT_SIG_DIGITS = 14

_MEMBER_KEY_RE = re.compile(r"&\[([^\]]+)\]")
_NUMERIC_KEY_RE = re.compile(r"[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?")


def _dedupe_by_last_occurrence(queries: list[str]) -> list[str]:
    last_index = {query: idx for idx, query in enumerate(queries)}
    return [query for idx, query in enumerate(queries) if last_index.get(query) == idx]


def _is_plausible_mdx(query: str) -> bool:
    q = query.strip()
    if not q.upper().startswith("SELECT "):
        return False
    # Trace noise often concatenates server error text into pseudo-query blobs.
    noise_markers = [
        " Query (",
        " was not found in the cube when the string",
        "\\",
    ]
    for marker in noise_markers:
        if marker in q:
            return False
    # GUID-like activity/session ids are another strong noise signal.
    if re.search(r"\b[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}\b", q, re.IGNORECASE):
        return False
    # Valid Excel MDX from this workflow is short; very large blobs are usually merged noise.
    if len(q) > 2000:
        return False
    if q.count("[") != q.count("]"):
        return False
    return True


def _latest_trace_path() -> Path:
    root = Path.home() / "AppData/Local/Microsoft/Power BI Desktop/AnalysisServicesWorkspaces"
    traces = sorted(
        root.glob("AnalysisServicesWorkspace_*/Data/FlightRecorderCurrent.trc"),
        key=lambda p: p.stat().st_mtime,
        reverse=True,
    )
    if not traces:
        raise SystemExit(f"No FlightRecorderCurrent.trc found under: {root}")
    return traces[0]


def _trace_path_for_port(port: int, workspace_root: Path | None = None) -> Path | None:
    root = workspace_root or (
        Path.home() / "AppData/Local/Microsoft/Power BI Desktop/AnalysisServicesWorkspaces"
    )
    if not root.exists():
        return None
    for ws in root.glob("AnalysisServicesWorkspace_*"):
        port_file = ws / "Data" / "msmdsrv.port.txt"
        trace_file = ws / "Data" / "FlightRecorderCurrent.trc"
        if not port_file.exists() or not trace_file.exists():
            continue
        try:
            raw = port_file.read_bytes()
            decoded = (
                raw.decode("utf-8", errors="ignore")
                .replace("\x00", "")
                .strip()
            )
            if decoded.isdigit() and int(decoded) == int(port):
                return trace_file
        except Exception:
            continue
    return None


def _extract_mdx_occurrences(trace_path: Path) -> list[str]:
    raw = trace_path.read_bytes()
    text = raw.decode("utf-16le", errors="ignore")
    # Excel Pivot MDX signatures from trace payload.
    pat = re.compile(
        r"(SELECT\s+(?:NON\s+EMPTY|\{).*?FROM\s+\[Model\](?:\s+WHERE\s*\(.*?\))?\s+CELL\s+PROPERTIES\s+VALUE)",
        flags=re.IGNORECASE | re.DOTALL,
    )
    out: list[str] = []
    for m in pat.finditer(text):
        s = " ".join(m.group(1).split())
        s = "".join(ch if 32 <= ord(ch) < 127 else " " for ch in s)
        s = " ".join(s.split())
        if not s:
            continue
        if not _is_plausible_mdx(s):
            continue
        out.append(s)
    return out


def _extract_mdx_queries(trace_path: Path, include_duplicates: bool = False) -> list[str]:
    occurrences = _extract_mdx_occurrences(trace_path)
    if include_duplicates:
        return occurrences
    return _dedupe_by_last_occurrence(occurrences)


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


def _select_queries(mdx_queries: list[str], max_queries: int, from_start: bool) -> list[str]:
    if max_queries <= 0:
        return []
    if from_start:
        return mdx_queries[:max_queries]
    # Default: recent queries are more relevant when validating latest interactions.
    return mdx_queries[-max_queries:]


def _weighted_occurrence_count(
    queries: list[str],
    occurrence_counts: dict[str, int],
    include_duplicates: bool,
) -> int:
    if include_duplicates:
        return len(queries)
    return sum(int(occurrence_counts.get(query, 1)) for query in queries)


def _normalize_cell(v: Any) -> Any:
    if v is None:
        return None
    def _norm_float(x: float) -> Any:
        if math.isnan(x):
            return "nan"
        if math.isinf(x):
            return "inf" if x > 0 else "-inf"
        # Compare at a stable significant-digit precision to absorb tiny
        # backend/provider floating-point representation drift.
        return float(f"{x:.11g}")
    if isinstance(v, float):
        return _norm_float(v)
    if isinstance(v, (int, str, bool)):
        if isinstance(v, str):
            s = v.strip()
            s_low = s.lower()
            if s_low in {"inf", "+inf", "infinity", "+infinity"}:
                return "inf"
            if s_low in {"-inf", "-infinity"}:
                return "-inf"
            if s_low in {"nan", "+nan", "-nan"}:
                return "nan"
            if re.fullmatch(r"[+-]?\d+", s):
                try:
                    return int(s)
                except Exception:
                    return s
            if re.fullmatch(r"[+-]?(?:\d+\.\d*|\d*\.\d+)(?:[eE][+-]?\d+)?", s):
                try:
                    return _norm_float(float(s))
                except Exception:
                    return s
            return s
        return v
    return str(v)


def _normalize_field_name(field: str, sig_digits: int = DEFAULT_FIELD_FLOAT_SIG_DIGITS) -> str:
    """Normalize numeric member-key literals in field names for tolerant matching."""
    if sig_digits <= 0:
        return field

    def _repl(match: re.Match[str]) -> str:
        token = (match.group(1) or "").strip()
        if not _NUMERIC_KEY_RE.fullmatch(token):
            return match.group(0)
        try:
            value = float(token)
        except Exception:
            return match.group(0)
        normalized = f"{value:.{sig_digits}g}"
        if "e" in normalized or "E" in normalized:
            parts = re.split(r"[eE]", normalized, maxsplit=1)
            if len(parts) == 2:
                mantissa, exponent = parts
                try:
                    normalized = f"{mantissa}E{int(exponent)}"
                except Exception:
                    normalized = f"{mantissa}E{exponent}"
        return f"&[{normalized}]"

    return _MEMBER_KEY_RE.sub(_repl, field or "")


@dataclass
class QueryResult:
    ok: bool
    error: str | None
    fields: list[str]
    rows_read: int
    truncated: bool
    digest: str
    sample_rows: list[list[Any]]


def _execute_mdx(connection_string: str, mdx: str, timeout_seconds: int, max_rows: int) -> QueryResult:
    import win32com.client  # type: ignore[import-not-found]

    conn = win32com.client.Dispatch("ADODB.Connection")
    conn.CommandTimeout = int(timeout_seconds)
    conn.ConnectionString = connection_string
    rs = None
    try:
        conn.Open()
        rs, _ = conn.Execute(mdx)
        fields = [rs.Fields(i).Name for i in range(rs.Fields.Count)]
        hasher = hashlib.sha256()
        rows_read = 0
        sample_rows: list[list[Any]] = []
        truncated = False
        while not rs.EOF:
            row = [_normalize_cell(rs.Fields(i).Value) for i in range(rs.Fields.Count)]
            if len(sample_rows) < 3:
                sample_rows.append(row)
            hasher.update(json.dumps(row, ensure_ascii=True, separators=(",", ":")).encode("utf-8"))
            hasher.update(b"\n")
            rows_read += 1
            if rows_read >= max_rows:
                truncated = True
                break
            rs.MoveNext()
        return QueryResult(
            ok=True,
            error=None,
            fields=fields,
            rows_read=rows_read,
            truncated=truncated,
            digest=hasher.hexdigest(),
            sample_rows=sample_rows,
        )
    except Exception as exc:  # COM exceptions
        return QueryResult(
            ok=False,
            error=str(exc),
            fields=[],
            rows_read=0,
            truncated=False,
            digest="",
            sample_rows=[],
        )
    finally:
        try:
            if rs is not None:
                rs.Close()
        except Exception:
            pass
        try:
            conn.Close()
        except Exception:
            pass


def _resolve_pbi_port(user_port: int | None) -> int:
    if user_port:
        return user_port
    try:
        from find_pbi_port import find_latest_powerbi_port
    except Exception:
        import sys

        sys.path.insert(0, str(Path(__file__).resolve().parent))
        from find_pbi_port import find_latest_powerbi_port  # type: ignore[no-redef]
    return int(find_latest_powerbi_port())


def main() -> None:
    parser = argparse.ArgumentParser(description="Compare trace-extracted MDX between Power BI and our server.")
    parser.add_argument("--trace-path", help="Path to FlightRecorderCurrent.trc (default: latest workspace)")
    parser.add_argument("--pbi-port", type=int, help="Power BI AS local port")
    parser.add_argument("--our-xmla-url", default="http://127.0.0.1:8080/xmla", help="Our XMLA endpoint")
    parser.add_argument("--our-catalog", default="auto", help="Initial Catalog for our server")
    parser.add_argument("--max-queries", type=int, default=30, help="Max extracted queries to compare")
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
    parser.add_argument("--max-runtime-seconds", type=float, default=DEFAULT_MAX_RUNTIME_SECONDS)
    parser.add_argument(
        "--skip-pbi-errors",
        action="store_true",
        help="Skip diffing queries that fail on Power BI (keeps focus on valid baseline requests)",
    )
    parser.add_argument("--out-json", help="Optional output JSON path")
    args = parser.parse_args()

    pbi_port = _resolve_pbi_port(args.pbi_port)
    if args.trace_path:
        trace_path = Path(args.trace_path)
    else:
        trace_path = _trace_path_for_port(pbi_port) or _latest_trace_path()
    if not trace_path.exists():
        raise SystemExit(f"Trace not found: {trace_path}")

    mdx_occurrences = _extract_mdx_queries(trace_path, include_duplicates=True)
    mdx_unique = _dedupe_by_last_occurrence(mdx_occurrences)
    mdx_queries = mdx_occurrences if args.include_duplicates else mdx_unique
    if not mdx_queries:
        raise SystemExit("No pivot MDX queries extracted from trace.")

    occurrence_counts = Counter(mdx_occurrences)

    baseline_path = Path(args.baseline_json) if args.baseline_json else None
    baseline_queries = _load_baseline_queries(baseline_path)
    if baseline_queries:
        mdx_queries = [q for q in mdx_queries if q not in baseline_queries]
        if not mdx_queries:
            raise SystemExit("No new queries after baseline filtering.")

    max_queries = max(1, int(args.max_queries))
    timeout_seconds = max(1, int(args.query_timeout_seconds))
    max_rows = max(1, int(args.max_rows_per_query))
    field_float_sig_digits = max(0, int(args.field_float_sig_digits))
    max_runtime = max(0.0, float(args.max_runtime_seconds))

    selected = _select_queries(mdx_queries, max_queries=max_queries, from_start=bool(args.from_start))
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
        "trace_path": str(trace_path),
        "pbi_port": pbi_port,
        "our_xmla_url": args.our_xmla_url,
        "field_float_sig_digits": field_float_sig_digits,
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
            [r["mdx"] for r in results],
            occurrence_counts,
            bool(args.include_duplicates),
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
        out_path = Path(__file__).resolve().parent / f"trace_parity_{stamp}.json"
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
