"""
Replay MDX queries against a running /xmla endpoint and report latency percentiles.

Example:
    uv run --python 3.11 python tools/benchmark_execute_latency.py --url http://127.0.0.1:8080/xmla
"""
from __future__ import annotations

import argparse
import json
import statistics
import time
import urllib.request
from pathlib import Path


def _load_queries(path: Path, *, include_duplicates: bool) -> list[str]:
    payload = json.loads(path.read_text(encoding="utf-8"))
    raw: list[str] = []
    for item in payload.get("queries", []):
        if not isinstance(item, dict):
            continue
        mdx = item.get("mdx")
        if not isinstance(mdx, str) or not mdx.strip():
            continue
        count = 1
        if include_duplicates:
            try:
                count = max(1, int(item.get("occurrences_total", 1)))
            except Exception:
                count = 1
        raw.extend([mdx] * count)
    if include_duplicates:
        return raw
    # Keep last occurrence ordering while deduping.
    last_idx = {q: i for i, q in enumerate(raw)}
    return [q for i, q in enumerate(raw) if last_idx.get(q) == i]


def _soap_execute(mdx: str, fmt: str) -> bytes:
    mdx_escaped = mdx.replace("&", "&amp;")
    props = f"<xmla:Format>{fmt}</xmla:Format>" if fmt else ""
    xml = f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>{mdx_escaped}</xmla:Statement>
      </xmla:Command>
      <xmla:Properties>
        <xmla:PropertyList>{props}</xmla:PropertyList>
      </xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>"""
    return xml.encode("utf-8")


def _percentile(values: list[float], q: float) -> float:
    if not values:
        return 0.0
    if len(values) == 1:
        return values[0]
    pos = (len(values) - 1) * q
    lo = int(pos)
    hi = min(len(values) - 1, lo + 1)
    frac = pos - lo
    return values[lo] * (1.0 - frac) + values[hi] * frac


def main() -> None:
    parser = argparse.ArgumentParser(description="Benchmark XMLA Execute latency.")
    parser.add_argument("--url", default="http://127.0.0.1:8080/xmla")
    parser.add_argument(
        "--queries-json",
        default="lab/profiler_queries_consolidated.json",
        help="Path to consolidated query corpus JSON.",
    )
    parser.add_argument("--max-queries", type=int, default=100)
    parser.add_argument("--format", default="", help="Optional XMLA Format property (e.g. Tabular).")
    parser.add_argument("--include-duplicates", action="store_true")
    parser.add_argument("--from-start", action="store_true")
    parser.add_argument("--timeout-seconds", type=float, default=30.0)
    args = parser.parse_args()

    path = Path(args.queries_json)
    if not path.exists():
        raise SystemExit(f"Queries JSON not found: {path}")

    queries = _load_queries(path, include_duplicates=bool(args.include_duplicates))
    if not queries:
        raise SystemExit("No queries loaded.")
    max_queries = max(1, int(args.max_queries))
    selected = queries[:max_queries] if args.from_start else queries[-max_queries:]

    latencies_ms: list[float] = []
    failures = 0
    for idx, mdx in enumerate(selected):
        req = urllib.request.Request(
            args.url,
            data=_soap_execute(mdx, args.format),
            headers={"Content-Type": "text/xml"},
            method="POST",
        )
        started = time.perf_counter()
        try:
            with urllib.request.urlopen(req, timeout=float(args.timeout_seconds)) as resp:
                _ = resp.read()
        except Exception:
            failures += 1
            continue
        latencies_ms.append((time.perf_counter() - started) * 1000.0)
        if (idx + 1) % 25 == 0:
            print(f"completed {idx + 1}/{len(selected)}")

    if not latencies_ms:
        raise SystemExit(f"All requests failed ({failures}/{len(selected)}).")

    ordered = sorted(latencies_ms)
    p50 = _percentile(ordered, 0.50)
    p95 = _percentile(ordered, 0.95)
    p99 = _percentile(ordered, 0.99)
    print("Latency Summary (ms)")
    print(f"count: {len(latencies_ms)}")
    print(f"failures: {failures}")
    print(f"mean: {statistics.mean(latencies_ms):.2f}")
    print(f"p50: {p50:.2f}")
    print(f"p95: {p95:.2f}")
    print(f"p99: {p99:.2f}")
    print(f"max: {ordered[-1]:.2f}")


if __name__ == "__main__":
    main()
