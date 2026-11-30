"""
Concurrent XMLA load test focused on session + cache behavior.

Each worker optionally opens a session (BeginSession fixture) and then replays
request fixtures in a loop, rewriting SessionId on session-bound requests.

Usage:
  uv run --python 3.11 python tools/loadtest_xmla_sessions.py --url http://127.0.0.1:8080/xmla
  uv run --python 3.11 python tools/loadtest_xmla_sessions.py --url http://127.0.0.1:8080/xmla --exclude-fixture req_008_execute_unknown_cube.xml
  uv run --python 3.11 python tools/loadtest_xmla_sessions.py --url http://127.0.0.1:8080/xmla --workers 16 --duration-seconds 30
  uv run --python 3.11 python tools/loadtest_xmla_sessions.py --url http://127.0.0.1:8080/xmla --include-fault-fixtures
"""
from __future__ import annotations

import argparse
import concurrent.futures
import re
import statistics
import time
import urllib.request
from pathlib import Path


SESSION_ID_RE = re.compile(r'SessionId="([^"]+)"')
SESSION_ATTR_RE = re.compile(rb'SessionId="[^"]*"')
DEFAULT_FAULT_FIXTURE_NAMES = {"req_008_execute_unknown_cube.xml"}


def _post(url: str, payload: bytes, timeout_seconds: float) -> tuple[int, bytes]:
    req = urllib.request.Request(
        url=url,
        data=payload,
        method="POST",
        headers={"Content-Type": "text/xml", "x-transport-caps-negotiation-flags": "0,1,0,1,1"},
    )
    started = time.perf_counter()
    try:
        with urllib.request.urlopen(req, timeout=timeout_seconds) as resp:
            body = resp.read()
            _ = (time.perf_counter() - started) * 1000.0
            return resp.status, body
    except Exception as exc:
        return 0, str(exc).encode("utf-8", errors="replace")


def _load_fixtures(
    fixture_dir: Path,
    *,
    exclude_names: set[str] | None = None,
    include_fault_fixtures: bool = False,
) -> tuple[list[tuple[str, bytes]], bytes | None]:
    files = sorted(fixture_dir.glob("*.xml"))
    if not files:
        raise RuntimeError(f"no fixtures found in {fixture_dir}")
    excluded = {name.strip() for name in (exclude_names or set()) if name.strip()}
    begin = None
    requests: list[tuple[str, bytes]] = []
    for path in files:
        if path.name in excluded:
            continue
        if not include_fault_fixtures:
            if path.name in DEFAULT_FAULT_FIXTURE_NAMES or "_fault_" in path.name:
                continue
        raw = path.read_bytes()
        if b"<xmla:BeginSession" in raw:
            begin = raw
            continue
        requests.append((path.name, raw))
    return requests, begin


def _extract_session_id(response_body: bytes) -> str | None:
    m = SESSION_ID_RE.search(response_body.decode("utf-8", errors="ignore"))
    if not m:
        return None
    return m.group(1)


def _rewrite_session_id(payload: bytes, session_id: str | None) -> bytes:
    if not session_id or b'SessionId="' not in payload:
        return payload
    return SESSION_ATTR_RE.sub(f'SessionId="{session_id}"'.encode("utf-8"), payload)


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


def _worker(
    worker_id: int,
    *,
    url: str,
    fixtures: list[tuple[str, bytes]],
    begin_fixture: bytes | None,
    requests_per_worker: int,
    duration_seconds: float,
    timeout_seconds: float,
) -> dict[str, object]:
    latencies_ms: list[float] = []
    faults = 0
    failures = 0
    session_id: str | None = None
    requests_done = 0

    if begin_fixture is not None:
        status, body = _post(url, begin_fixture, timeout_seconds)
        if status == 200:
            session_id = _extract_session_id(body)
        else:
            failures += 1

    deadline = time.perf_counter() + max(0.0, float(duration_seconds))
    i = 0
    while True:
        if duration_seconds > 0:
            if time.perf_counter() >= deadline:
                break
        else:
            if i >= requests_per_worker:
                break

        _fixture_name, raw = fixtures[i % len(fixtures)]
        req = _rewrite_session_id(raw, session_id)
        started = time.perf_counter()
        status, body = _post(url, req, timeout_seconds)
        latencies_ms.append((time.perf_counter() - started) * 1000.0)
        requests_done += 1
        i += 1
        if status != 200:
            failures += 1
            continue
        if b"<soap:Fault>" in body:
            faults += 1
        sid = _extract_session_id(body)
        if sid:
            session_id = sid

    return {
        "worker_id": worker_id,
        "requests": requests_done,
        "latencies_ms": latencies_ms,
        "failures": failures,
        "faults": faults,
        "session_id_observed": bool(session_id),
    }


def main() -> None:
    parser = argparse.ArgumentParser(description="Concurrent XMLA load-test for session/cache paths.")
    parser.add_argument("--url", default="http://127.0.0.1:8080/xmla")
    parser.add_argument("--fixture-dir", default="testdata/replay_fixtures")
    parser.add_argument("--workers", type=int, default=16)
    parser.add_argument("--requests-per-worker", type=int, default=100)
    parser.add_argument(
        "--duration-seconds",
        type=float,
        default=0.0,
        help="If >0, run each worker for this duration instead of fixed requests-per-worker.",
    )
    parser.add_argument("--timeout-seconds", type=float, default=30.0)
    parser.add_argument(
        "--exclude-fixture",
        action="append",
        default=[],
        help="Fixture filename to exclude (can be provided multiple times).",
    )
    parser.add_argument(
        "--include-fault-fixtures",
        action="store_true",
        help="Include known fault fixtures in the replay loop (disabled by default).",
    )
    args = parser.parse_args()

    fixture_dir = Path(args.fixture_dir)
    fixtures, begin_fixture = _load_fixtures(
        fixture_dir,
        exclude_names=set(args.exclude_fixture or []),
        include_fault_fixtures=bool(args.include_fault_fixtures),
    )
    if not fixtures:
        raise SystemExit("no non-BeginSession fixtures available")

    workers = max(1, int(args.workers))
    per_worker = max(1, int(args.requests_per_worker))
    duration_seconds = max(0.0, float(args.duration_seconds))
    timeout_seconds = max(0.1, float(args.timeout_seconds))

    started = time.perf_counter()
    results: list[dict[str, object]] = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as ex:
        futs = [
            ex.submit(
                _worker,
                worker_id=i,
                url=args.url,
                fixtures=fixtures,
                begin_fixture=begin_fixture,
                requests_per_worker=per_worker,
                duration_seconds=duration_seconds,
                timeout_seconds=timeout_seconds,
            )
            for i in range(workers)
        ]
        for fut in concurrent.futures.as_completed(futs):
            results.append(fut.result())

    total_ms = (time.perf_counter() - started) * 1000.0
    all_latencies = sorted(
        latency
        for result in results
        for latency in result.get("latencies_ms", [])
    )
    total_requests = sum(int(result.get("requests", 0)) for result in results)
    total_failures = sum(int(result.get("failures", 0)) for result in results)
    total_faults = sum(int(result.get("faults", 0)) for result in results)

    print("XMLA load test summary")
    if duration_seconds > 0:
        print(f"mode: duration ({duration_seconds:.2f}s per worker)")
    else:
        print(f"mode: fixed ({per_worker} requests per worker)")
    print(f"workers: {workers}")
    print(f"fixtures: {len(fixtures)}")
    print(f"requests: {total_requests}")
    print(f"duration_ms: {total_ms:.2f}")
    print(f"rps: {(total_requests / (total_ms / 1000.0)):.2f}")
    print(f"failures: {total_failures}")
    print(f"soap_faults: {total_faults}")
    if all_latencies:
        print(f"latency_mean_ms: {statistics.mean(all_latencies):.2f}")
        print(f"latency_p50_ms: {_percentile(all_latencies, 0.50):.2f}")
        print(f"latency_p95_ms: {_percentile(all_latencies, 0.95):.2f}")
        print(f"latency_p99_ms: {_percentile(all_latencies, 0.99):.2f}")
        print(f"latency_max_ms: {all_latencies[-1]:.2f}")


if __name__ == "__main__":
    main()
