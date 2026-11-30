"""
Benchmark XMLA Execute requests end-to-end and decompose server/client timings.

Example:
    uv run --python 3.11 python tools/benchmark_execute_breakdown.py \
        --url http://127.0.0.1:8108/xmla \
        --server-log lab/go_server_chicago_crimes_phase8.err.log \
        --query-set chicago-phase8 \
        --passes 2
"""
from __future__ import annotations

import argparse
import json
import re
import time
import urllib.request
from dataclasses import asdict, dataclass
from pathlib import Path

CHICAGO_PHASE8_QUERIES: list[tuple[str, str]] = [
    ("row_count", "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Chicago Crimes]"),
    (
        "row_count_by_arrest",
        "SELECT {[Measures].[Row Count]} ON COLUMNS, {[Chicago Crimes].[Arrest].[Arrest].MEMBERS} ON ROWS FROM [Chicago Crimes]",
    ),
    (
        "row_count_by_arrest_x_beat",
        "SELECT {[Measures].[Row Count]} ON COLUMNS, NON EMPTY CrossJoin({[Chicago Crimes].[Arrest].[Arrest].MEMBERS}, {[Chicago Crimes].[Beat].[Beat].MEMBERS}) ON ROWS FROM [Chicago Crimes]",
    ),
    (
        "row_count_by_arrest_x_beat_x_block",
        "SELECT {[Measures].[Row Count]} ON COLUMNS, NON EMPTY CrossJoin(CrossJoin({[Chicago Crimes].[Arrest].[Arrest].MEMBERS}, {[Chicago Crimes].[Beat].[Beat].MEMBERS}), {[Chicago Crimes].[Block].[Block].MEMBERS}) ON ROWS FROM [Chicago Crimes]",
    ),
]

_DURATION_RE = re.compile(r"(?P<value>\d+(?:\.\d+)?)(?P<unit>ns|us|ms|s|m|h)")
_LOG_ENTRY_RE = re.compile(r"^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} ")
_EXECUTE_RE = re.compile(
    r"XMLA execute format=(?P<format>\S+) total=(?P<total>\S+) parse=(?P<parse>\S+) prep=(?P<prep>\S+) "
    r"translate=(?P<translate>\S+) sql=(?P<sql>\S+) fetch=(?P<fetch>\S+) render=(?P<render>\S+)"
    r"(?: err=(?P<err>.*?))? mdx=(?P<mdx>.*)$"
)
_HTTP_RE = re.compile(
    r"XMLA http action=(?P<action>\S+)(?: format=(?P<format>\S+))?(?: request_type=(?P<request_type>\S+))? "
    r"status=(?P<status>\d+) request_bytes=(?P<request_bytes>\d+) response_bytes=(?P<response_bytes>\d+) "
    r"written_bytes=(?P<written_bytes>\d+) streamed=(?P<streamed>[01]) read=(?P<read>\S+) dispatch=(?P<dispatch>\S+) "
    r"write=(?P<write>\S+) total=(?P<total>\S+)(?: write_err=(?P<write_err>.*?))?(?: mdx=(?P<mdx>.*))?$"
)


@dataclass
class QuerySpec:
    label: str
    mdx: str
    fmt: str
    pass_index: int


@dataclass
class ClientTiming:
    label: str
    mdx: str
    fmt: str
    pass_index: int
    status: int
    response_bytes: int
    headers_ms: float
    body_ms: float
    total_ms: float


@dataclass
class ExecuteStage:
    fmt: str
    mdx: str
    total_ms: float
    sql_ms: float
    fetch_ms: float
    render_ms: float


@dataclass
class HTTPStage:
    action: str
    fmt: str
    mdx: str
    status: int
    request_bytes: int
    response_bytes: int
    written_bytes: int
    streamed: bool
    read_ms: float
    dispatch_ms: float
    write_ms: float
    total_ms: float


@dataclass
class BenchmarkRecord:
    label: str
    fmt: str
    pass_index: int
    status: int
    response_bytes: int
    server_sql_ms: float | None
    server_fetch_ms: float | None
    server_render_ms: float | None
    server_http_read_ms: float | None
    server_http_dispatch_ms: float | None
    server_http_write_ms: float | None
    server_http_total_ms: float | None
    client_headers_ms: float
    client_body_ms: float
    client_total_ms: float
    client_minus_server_ms: float | None


def _compact_text(value: str) -> str:
    compact = " ".join(value.strip().split())
    if len(compact) > 1000:
        return compact[:1000] + "...<truncated>"
    return compact


def _coalesce_log_entries(text: str) -> list[str]:
    entries: list[str] = []
    current: list[str] = []
    for raw_line in text.splitlines():
        line = raw_line.rstrip()
        if not line:
            continue
        if _LOG_ENTRY_RE.match(line):
            if current:
                entries.append(" ".join(current))
            current = [line]
            continue
        if current:
            current.append(line.strip())
    if current:
        entries.append(" ".join(current))
    return entries


def _soap_execute(mdx: str, fmt: str) -> bytes:
    mdx_escaped = mdx.replace("&", "&amp;")
    fmt_escaped = fmt.replace("&", "&amp;")
    xml = f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>{mdx_escaped}</xmla:Statement>
      </xmla:Command>
      <xmla:Properties>
        <xmla:PropertyList><xmla:Format>{fmt_escaped}</xmla:Format></xmla:PropertyList>
      </xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>"""
    return xml.encode("utf-8")


def _parse_go_duration_ms(text: str) -> float:
    text = text.strip()
    if not text:
        return 0.0
    factors = {
        "ns": 1e-6,
        "us": 1e-3,
        "µs": 1e-3,
        "ms": 1.0,
        "s": 1000.0,
        "m": 60_000.0,
        "h": 3_600_000.0,
    }
    total_ms = 0.0
    pos = 0
    for match in _DURATION_RE.finditer(text):
        if match.start() != pos:
            raise ValueError(f"unsupported Go duration: {text}")
        total_ms += float(match.group("value")) * factors[match.group("unit")]
        pos = match.end()
    if pos != len(text):
        raise ValueError(f"unsupported Go duration: {text}")
    return total_ms


def _build_query_specs(query_set: str, formats: list[str], passes: int) -> list[QuerySpec]:
    if query_set != "chicago-phase8":
        raise ValueError(f"unsupported query set: {query_set}")
    specs: list[QuerySpec] = []
    for pass_index in range(1, passes + 1):
        for label, mdx in CHICAGO_PHASE8_QUERIES:
            for fmt in formats:
                specs.append(QuerySpec(label=label, mdx=mdx, fmt=fmt, pass_index=pass_index))
    return specs


_NO_PROXY_OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def _run_request(url: str, spec: QuerySpec, timeout_seconds: float, chunk_size: int) -> ClientTiming:
    req = urllib.request.Request(
        url,
        data=_soap_execute(spec.mdx, spec.fmt),
        headers={"Content-Type": "text/xml; charset=utf-8", "Connection": "close"},
        method="POST",
    )
    started = time.perf_counter()
    with _NO_PROXY_OPENER.open(req, timeout=timeout_seconds) as resp:
        headers_elapsed = (time.perf_counter() - started) * 1000.0
        response_bytes = 0
        while True:
            chunk = resp.read(chunk_size)
            if not chunk:
                break
            response_bytes += len(chunk)
        total_elapsed = (time.perf_counter() - started) * 1000.0
        return ClientTiming(
            label=spec.label,
            mdx=_compact_text(spec.mdx),
            fmt=spec.fmt.lower(),
            pass_index=spec.pass_index,
            status=resp.status,
            response_bytes=response_bytes,
            headers_ms=headers_elapsed,
            body_ms=max(0.0, total_elapsed - headers_elapsed),
            total_ms=total_elapsed,
        )


def _parse_execute_line(line: str) -> ExecuteStage | None:
    match = _EXECUTE_RE.search(line)
    if not match or match.group("err"):
        return None
    return ExecuteStage(
        fmt=match.group("format").lower(),
        mdx=_compact_text(match.group("mdx")),
        total_ms=_parse_go_duration_ms(match.group("total")),
        sql_ms=_parse_go_duration_ms(match.group("sql")),
        fetch_ms=_parse_go_duration_ms(match.group("fetch")),
        render_ms=_parse_go_duration_ms(match.group("render")),
    )



def _parse_http_line(line: str) -> HTTPStage | None:
    match = _HTTP_RE.search(line)
    if not match:
        return None
    return HTTPStage(
        action=match.group("action"),
        fmt=(match.group("format") or "").lower(),
        mdx=_compact_text(match.group("mdx") or ""),
        status=int(match.group("status")),
        request_bytes=int(match.group("request_bytes")),
        response_bytes=int(match.group("response_bytes")),
        written_bytes=int(match.group("written_bytes")),
        streamed=match.group("streamed") == "1",
        read_ms=_parse_go_duration_ms(match.group("read")),
        dispatch_ms=_parse_go_duration_ms(match.group("dispatch")),
        write_ms=_parse_go_duration_ms(match.group("write")),
        total_ms=_parse_go_duration_ms(match.group("total")),
    )


def _parse_server_log(path: Path) -> tuple[list[ExecuteStage], list[HTTPStage]]:
    execute_stages: list[ExecuteStage] = []
    http_stages: list[HTTPStage] = []
    for line in _coalesce_log_entries(path.read_text(encoding="utf-8", errors="replace")):
        stage = _parse_execute_line(line)
        if stage is not None:
            execute_stages.append(stage)
            continue
        http_stage = _parse_http_line(line)
        if http_stage is not None:
            http_stages.append(http_stage)
    return execute_stages, http_stages


def _consume_matching_execute(stages: list[ExecuteStage], start: int, client: ClientTiming) -> tuple[ExecuteStage | None, int]:
    for idx in range(start, len(stages)):
        stage = stages[idx]
        if stage.fmt == client.fmt and stage.mdx == client.mdx:
            return stage, idx + 1
    return None, len(stages)


def _consume_matching_http(stages: list[HTTPStage], start: int, client: ClientTiming) -> tuple[HTTPStage | None, int]:
    for idx in range(start, len(stages)):
        stage = stages[idx]
        if stage.action != "execute":
            continue
        if stage.fmt == client.fmt and stage.mdx == client.mdx:
            return stage, idx + 1
    return None, len(stages)


def _combine_records(client_timings: list[ClientTiming], execute_stages: list[ExecuteStage], http_stages: list[HTTPStage]) -> list[BenchmarkRecord]:
    combined: list[BenchmarkRecord] = []
    exec_idx = 0
    http_idx = 0
    for client in client_timings:
        execute_stage, exec_idx = _consume_matching_execute(execute_stages, exec_idx, client)
        http_stage, http_idx = _consume_matching_http(http_stages, http_idx, client)
        server_total = http_stage.total_ms if http_stage is not None else None
        combined.append(
            BenchmarkRecord(
                label=client.label,
                fmt=client.fmt,
                pass_index=client.pass_index,
                status=client.status,
                response_bytes=client.response_bytes,
                server_sql_ms=execute_stage.sql_ms if execute_stage else None,
                server_fetch_ms=execute_stage.fetch_ms if execute_stage else None,
                server_render_ms=execute_stage.render_ms if execute_stage else None,
                server_http_read_ms=http_stage.read_ms if http_stage else None,
                server_http_dispatch_ms=http_stage.dispatch_ms if http_stage else None,
                server_http_write_ms=http_stage.write_ms if http_stage else None,
                server_http_total_ms=server_total,
                client_headers_ms=client.headers_ms,
                client_body_ms=client.body_ms,
                client_total_ms=client.total_ms,
                client_minus_server_ms=(client.total_ms - server_total) if server_total is not None else None,
            )
        )
    return combined


def _print_records(records: list[BenchmarkRecord]) -> None:
    header = (
        f"{'pass':>4} {'fmt':>7} {'query':<36} {'sql':>8} {'fetch':>8} {'render':>8} {'http_w':>8} "
        f"{'srv_tot':>8} {'cli_hdr':>8} {'cli_body':>9} {'cli_tot':>8} {'gap':>8} {'bytes':>10}"
    )
    print(header)
    for record in records:
        print(
            f"{record.pass_index:>4} {record.fmt:>7} {record.label:<36} "
            f"{_fmt_ms(record.server_sql_ms):>8} {_fmt_ms(record.server_fetch_ms):>8} {_fmt_ms(record.server_render_ms):>8} "
            f"{_fmt_ms(record.server_http_write_ms):>8} {_fmt_ms(record.server_http_total_ms):>8} "
            f"{record.client_headers_ms:>8.1f} {record.client_body_ms:>9.1f} {record.client_total_ms:>8.1f} "
            f"{_fmt_ms(record.client_minus_server_ms):>8} {record.response_bytes:>10}"
        )



def _fmt_ms(value: float | None) -> str:
    if value is None:
        return "-"
    return f"{value:.1f}"



def main() -> None:
    parser = argparse.ArgumentParser(description="Benchmark XMLA Execute breakdowns.")
    parser.add_argument("--url", default="http://127.0.0.1:8080/xmla")
    parser.add_argument("--server-log", type=Path, help="Optional server stderr log to parse after the run.")
    parser.add_argument("--query-set", default="chicago-phase8", choices=["chicago-phase8"])
    parser.add_argument("--format", dest="formats", action="append", help="Execute format to send. Default: Native and Tabular.")
    parser.add_argument("--passes", type=int, default=2)
    parser.add_argument("--timeout-seconds", type=float, default=600.0)
    parser.add_argument("--chunk-size", type=int, default=64 * 1024)
    parser.add_argument("--output-json", type=Path, help="Optional path for the combined benchmark JSON output.")
    args = parser.parse_args()

    formats = [fmt for fmt in (args.formats or ["Native", "Tabular"]) if fmt.strip()]
    specs = _build_query_specs(args.query_set, formats, max(1, args.passes))

    client_timings: list[ClientTiming] = []
    for idx, spec in enumerate(specs, start=1):
        timing = _run_request(args.url, spec, timeout_seconds=float(args.timeout_seconds), chunk_size=max(1024, int(args.chunk_size)))
        client_timings.append(timing)
        print(
            f"completed {idx}/{len(specs)} pass={spec.pass_index} fmt={timing.fmt} "
            f"query={spec.label} total_ms={timing.total_ms:.1f} bytes={timing.response_bytes}"
        )

    execute_stages: list[ExecuteStage] = []
    http_stages: list[HTTPStage] = []
    if args.server_log:
        execute_stages, http_stages = _parse_server_log(args.server_log)

    combined = _combine_records(client_timings, execute_stages, http_stages)
    print()
    _print_records(combined)

    if args.output_json:
        payload = {
            "records": [asdict(record) for record in combined],
        }
        args.output_json.write_text(json.dumps(payload, indent=2), encoding="utf-8")
        print(f"\nwrote {args.output_json}")


if __name__ == "__main__":
    main()



