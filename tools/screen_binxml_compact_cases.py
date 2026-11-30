"""Parallel non-Excel screen for BINXML response-size experiments.

This intentionally does not automate Excel. It starts independent piv servers
with different BINXML flags, sends the high-cardinality Chicago Native Execute
request with SX+XPRESS response negotiation, and records server-side payload
and timing buckets. Use Excel COM only for the finalists, because concurrent
Excel refreshes share desktop state and produce unreliable timings.
"""

from __future__ import annotations

import argparse
import concurrent.futures
import dataclasses
import json
import os
import re
import socket
import subprocess
import time
import urllib.request
from pathlib import Path

import benchmark_execute_breakdown as breakdown


DEFAULT_MDX = (
    "SELECT NON EMPTY Hierarchize({DrilldownLevel({[Chicago Crimes].[Block].[All]},,,INCLUDE_CALC_MEMBERS)}) "
    "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
    "FROM [Chicago Crimes] WHERE ([Measures].[Row Count]) CELL PROPERTIES VALUE"
)

CASE_ENVS: dict[str, dict[str, str]] = {
    "baseline": {},
    "omit_xsi": {"PIV_XMLA_BINXML_OMIT_VALUE_XSI_TYPE": "1"},
    "omit_display": {"PIV_XMLA_BINXML_OMIT_ZERO_DISPLAY_INFO": "1"},
    "omit_dimprops": {"PIV_XMLA_BINXML_OMIT_DIMENSION_PROPS": "all"},
    "omit_lname": {"PIV_XMLA_BINXML_OMIT_MEMBER_LNAME": "1"},
    "omit_hierarchy": {"PIV_XMLA_BINXML_OMIT_MEMBER_HIERARCHY_ATTR": "1"},
    "omit_dimprops_xsi": {
        "PIV_XMLA_BINXML_OMIT_DIMENSION_PROPS": "all",
        "PIV_XMLA_BINXML_OMIT_VALUE_XSI_TYPE": "1",
    },
    "omit_dimprops_lname": {
        "PIV_XMLA_BINXML_OMIT_DIMENSION_PROPS": "all",
        "PIV_XMLA_BINXML_OMIT_MEMBER_LNAME": "1",
    },
    "omit_dimprops_hierarchy": {
        "PIV_XMLA_BINXML_OMIT_DIMENSION_PROPS": "all",
        "PIV_XMLA_BINXML_OMIT_MEMBER_HIERARCHY_ATTR": "1",
    },
    "omit_tuple_safe_combo": {
        "PIV_XMLA_BINXML_OMIT_DIMENSION_PROPS": "all",
        "PIV_XMLA_BINXML_OMIT_MEMBER_LNAME": "1",
        "PIV_XMLA_BINXML_OMIT_MEMBER_HIERARCHY_ATTR": "1",
        "PIV_XMLA_BINXML_OMIT_VALUE_XSI_TYPE": "1",
    },
    "members_axis": {"PIV_XMLA_BINXML_MEMBERS_AXIS": "1"},
}

STREAM_RE = re.compile(
    r"XMLA http_stream_detail action=(?P<action>\S+) format=(?P<format>\S+) mode=(?P<mode>\S+) "
    r"write=(?P<write>\S+) encode_or_buffer=(?P<encode_or_buffer>\S+) "
    r"xpress_compress=(?P<xpress_compress>\S+) socket_write=(?P<socket_write>\S+) "
    r"xpress_chunks=(?P<xpress_chunks>\d+) xpress_input_bytes=(?P<xpress_input_bytes>\d+) "
    r"xpress_output_bytes=(?P<xpress_output_bytes>\d+)(?: mdx=(?P<mdx>.*))?$"
)

TRANSPORT_RE = re.compile(
    r"XMLA transport action=(?P<action>\S+)(?: format=(?P<format>\S+))?"
    r"(?: request_type=(?P<request_type>\S+))?.*?response_content_type=(?P<content_type>\S+) "
    r"response_transport=(?P<transport>\S+)"
)


@dataclasses.dataclass
class CaseResult:
    case: str
    ok: bool
    port: int
    status: int | None = None
    content_type: str = ""
    client_response_bytes: int = 0
    client_total_ms: float = 0.0
    server_http_total_ms: float | None = None
    server_render_ms: float | None = None
    server_sql_ms: float | None = None
    server_fetch_ms: float | None = None
    encode_or_buffer_ms: float | None = None
    xpress_compress_ms: float | None = None
    socket_write_ms: float | None = None
    xpress_input_bytes: int | None = None
    xpress_output_bytes: int | None = None
    response_transport: str = ""
    error: str = ""
    log_path: str = ""
    stdout_path: str = ""


def _find_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _soap_execute(mdx: str) -> bytes:
    mdx_escaped = mdx.replace("&", "&amp;")
    return f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Execute>
      <xmla:Command><xmla:Statement>{mdx_escaped}</xmla:Statement></xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>""".encode("utf-8")


def _wait_for_server(port: int, timeout_seconds: float) -> bool:
    deadline = time.time() + timeout_seconds
    url = f"http://127.0.0.1:{port}/health"
    while time.time() < deadline:
        try:
            with urllib.request.urlopen(url, timeout=1) as resp:
                if resp.status < 500:
                    return True
        except Exception:
            time.sleep(0.25)
    return False


def _run_request(port: int, mdx: str, timeout_seconds: float) -> tuple[int, str, int, float]:
    req = urllib.request.Request(
        f"http://127.0.0.1:{port}/xmla",
        data=_soap_execute(mdx),
        headers={
            "Content-Type": "text/xml; charset=utf-8",
            "Connection": "close",
            "User-Agent": "MSOLAP 17.0 Client",
            "X-Transport-Caps-Negotiation-Flags": "1,1,0,1,1",
        },
        method="POST",
    )
    started = time.perf_counter()
    with urllib.request.urlopen(req, timeout=timeout_seconds) as resp:
        total = 0
        while True:
            chunk = resp.read(1024 * 1024)
            if not chunk:
                break
            total += len(chunk)
        elapsed_ms = (time.perf_counter() - started) * 1000.0
        return int(resp.status), resp.headers.get("Content-Type", ""), total, elapsed_ms


def _parse_stream(line: str) -> dict[str, int | float | str] | None:
    match = STREAM_RE.search(line)
    if not match:
        return None
    return {
        "mode": match.group("mode"),
        "write_ms": breakdown._parse_go_duration_ms(match.group("write")),
        "encode_or_buffer_ms": breakdown._parse_go_duration_ms(match.group("encode_or_buffer")),
        "xpress_compress_ms": breakdown._parse_go_duration_ms(match.group("xpress_compress")),
        "socket_write_ms": breakdown._parse_go_duration_ms(match.group("socket_write")),
        "xpress_input_bytes": int(match.group("xpress_input_bytes")),
        "xpress_output_bytes": int(match.group("xpress_output_bytes")),
    }


def _parse_transport(line: str) -> str:
    match = TRANSPORT_RE.search(line)
    if not match:
        return ""
    return match.group("transport")


def _apply_log_metrics(result: CaseResult, log_path: Path, mdx: str) -> None:
    if not log_path.exists():
        return
    entries = breakdown._coalesce_log_entries(log_path.read_text(encoding="utf-8", errors="replace"))
    compact_mdx = breakdown._compact_text(mdx)
    for line in entries:
        execute = breakdown._parse_execute_line(line)
        if execute and execute.fmt == "native" and execute.mdx == compact_mdx:
            result.server_render_ms = execute.render_ms
            result.server_sql_ms = execute.sql_ms
            result.server_fetch_ms = execute.fetch_ms
        http = breakdown._parse_http_line(line)
        if http and http.action == "execute" and http.fmt == "native" and http.mdx == compact_mdx:
            result.server_http_total_ms = http.total_ms
        stream = _parse_stream(line)
        if stream:
            result.encode_or_buffer_ms = float(stream["encode_or_buffer_ms"])
            result.xpress_compress_ms = float(stream["xpress_compress_ms"])
            result.socket_write_ms = float(stream["socket_write_ms"])
            result.xpress_input_bytes = int(stream["xpress_input_bytes"])
            result.xpress_output_bytes = int(stream["xpress_output_bytes"])
        transport = _parse_transport(line)
        if transport:
            result.response_transport = transport


def run_case(args: argparse.Namespace, case: str) -> CaseResult:
    port = _find_free_port()
    output_dir = Path(args.output_dir)
    output_dir.mkdir(parents=True, exist_ok=True)
    log_path = output_dir / f"{case}.err.log"
    stdout_path = output_dir / f"{case}.out.log"
    log_path.write_text("", encoding="utf-8")
    stdout_path.write_text("", encoding="utf-8")

    env = os.environ.copy()
    env.update(
        {
            "PIV_DUCKDB_LOG_QUERIES": "1",
            "PIV_XMLA_LOG_EXECUTE_STAGES": "1",
            "PIV_XMLA_LOG_HTTP_TIMING": "1",
            "PIV_XMLA_LOG_TRANSPORT_HEADERS": "1",
            "PIV_XMLA_ENABLE_RESPONSE_SX": "1",
            "PIV_XMLA_ENABLE_RESPONSE_XPRESS": "1",
            "PIV_XMLA_BINARY_ALL": "1",
            "PIV_EXECUTE_CACHE_SIZE": "0",
            "PIV_EXECUTE_CACHE_PIN_BASE": "0",
            "PIV_EXECUTE_PREWARM_ENABLED": "0",
            "PIV_EXECUTE_INITIAL_PREWARM_ENABLED": "0",
            "PIV_DUCKDB_EXPLAIN_ANALYZE": "0",
        }
    )
    for name in CASE_ENVS:
        for env_name in CASE_ENVS[name]:
            env.pop(env_name, None)
    env.update(CASE_ENVS[case])

    proc: subprocess.Popen[str] | None = None
    result = CaseResult(case=case, ok=False, port=port, log_path=str(log_path), stdout_path=str(stdout_path))
    with stdout_path.open("w", encoding="utf-8") as stdout_handle, log_path.open("w", encoding="utf-8") as stderr_handle:
        try:
            proc = subprocess.Popen(
                [str(Path(args.server_exe)), "serve", str(Path(args.csv)), "--port", str(port), "--no-open"],
                cwd=str(Path(args.server_exe).parent),
                stdout=stdout_handle,
                stderr=stderr_handle,
                text=True,
                env=env,
            )
            if not _wait_for_server(port, float(args.server_start_timeout_seconds)):
                result.error = f"server did not start on port {port}"
                return result
            status, content_type, response_bytes, elapsed_ms = _run_request(port, str(args.mdx), float(args.timeout_seconds))
            result.status = status
            result.content_type = content_type
            result.client_response_bytes = response_bytes
            result.client_total_ms = elapsed_ms
            result.ok = status == 200
        except Exception as exc:
            result.error = repr(exc)
        finally:
            if proc is not None:
                proc.terminate()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=5)
    _apply_log_metrics(result, log_path, str(args.mdx))
    return result


def main() -> None:
    parser = argparse.ArgumentParser(description="Parallel screen of BINXML compact response experiments.")
    parser.add_argument("--server-exe", required=True)
    parser.add_argument("--csv", required=True)
    parser.add_argument("--output-dir", required=True)
    parser.add_argument("--output-json", required=True)
    parser.add_argument("--mdx", default=DEFAULT_MDX)
    parser.add_argument("--cases", default=",".join(CASE_ENVS.keys()))
    parser.add_argument("--parallelism", type=int, default=2)
    parser.add_argument("--timeout-seconds", type=float, default=180.0)
    parser.add_argument("--server-start-timeout-seconds", type=float, default=90.0)
    args = parser.parse_args()

    cases = [case.strip() for case in str(args.cases).split(",") if case.strip()]
    unknown = [case for case in cases if case not in CASE_ENVS]
    if unknown:
        raise SystemExit(f"unknown cases: {', '.join(unknown)}")
    parallelism = max(1, min(int(args.parallelism), len(cases)))

    results: list[CaseResult] = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=parallelism) as pool:
        future_to_case = {pool.submit(run_case, args, case): case for case in cases}
        for future in concurrent.futures.as_completed(future_to_case):
            result = future.result()
            results.append(result)
            print(
                f"{result.case}: ok={result.ok} status={result.status} bytes={result.client_response_bytes} "
                f"xpress_in={result.xpress_input_bytes} xpress_out={result.xpress_output_bytes} "
                f"encode={result.encode_or_buffer_ms} xpress={result.xpress_compress_ms} "
                f"http={result.server_http_total_ms} err={result.error}",
                flush=True,
            )

    ordered = sorted(results, key=lambda item: cases.index(item.case))
    Path(args.output_json).parent.mkdir(parents=True, exist_ok=True)
    Path(args.output_json).write_text(
        json.dumps([dataclasses.asdict(item) for item in ordered], indent=2),
        encoding="utf-8",
    )


if __name__ == "__main__":
    main()
