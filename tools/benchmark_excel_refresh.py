r"""
Benchmark Excel PivotTable refresh end-to-end against a running piv server.

This measures:
- Excel total refresh wall time
- server execute-stage totals inside the refresh window
- server HTTP totals inside the refresh window
- Excel-only remainder after subtracting server HTTP totals

Example:
    go build -buildvcs=false -tags duckdb -o piv.exe ./cmd/piv

    uv run --python 3.11 python tools/benchmark_excel_refresh.py \
        --server-exe .\piv.exe \
        --csv .\tests\fixtures\sample_sales.csv \
        --server-log .\var\log\excel_refresh.err.log \
        --output-json .\var\log\excel_refresh.json
"""
from __future__ import annotations

import argparse
import json
import os
import platform
import re
import socket
import subprocess
import sys
import threading
import time
import traceback
import urllib.error
import urllib.request
from dataclasses import asdict, dataclass
from pathlib import Path

try:
    import pythoncom
except Exception:  # pragma: no cover - optional Windows dependency
    pythoncom = None

try:
    import win32com.client as win32com_client
except Exception:  # pragma: no cover - optional Windows dependency
    win32com_client = None

try:
    from tools import benchmark_execute_breakdown as breakdown
except Exception:
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
    from tools import benchmark_execute_breakdown as breakdown  # type: ignore[no-redef]

XL_ROW = 1
XL_COLUMN = 2
XL_PAGE = 3
XL_CALCULATION_MANUAL = -4135


@dataclass
class PrimaryNativeRequest:
    mdx: str
    response_bytes: int
    response_content_type: str
    response_transport: str
    response_caps: str
    execute_total_ms: float | None
    sql_ms: float | None
    fetch_ms: float | None
    render_ms: float | None
    http_write_ms: float | None
    http_total_ms: float | None
    layout_ms: float | None = None
    axis_tuples_ms: float | None = None
    data_limit_ms: float | None = None
    cell_eval_ms: float | None = None
    visible_cell_eval_ms: float | None = None
    others_aggregate_ms: float | None = None
    render_write_ms: float | None = None
    data_limit_axis: str = ""
    hidden_tuples: int | None = None
    data_limit_fast: bool | None = None
    encode_or_buffer_ms: float | None = None
    xpress_compress_ms: float | None = None
    socket_write_ms: float | None = None
    xpress_chunks: int | None = None
    xpress_input_bytes: int | None = None
    xpress_output_bytes: int | None = None


@dataclass
class RefreshWindowSummary:
    request_count: int
    execute_count: int
    discover_count: int
    server_execute_total_ms: float
    server_execute_sql_ms: float
    server_execute_fetch_ms: float
    server_execute_render_ms: float
    server_http_read_ms: float
    server_http_dispatch_ms: float
    server_http_write_ms: float
    server_http_total_ms: float
    server_execute_http_total_ms: float
    server_non_execute_http_total_ms: float
    response_content_types: list[str]
    response_transports: list[str]
    execute_cache_hit_rate: float | None
    primary_native_request: PrimaryNativeRequest | None


@dataclass
class RefreshPassRecord:
    pass_index: int
    excel_total_ms: float
    excel_only_ms: float | None
    validation_ms: float
    table_rows: int
    table_cols: int
    body_rows: int
    body_cols: int
    last_row_labels: list[str]
    last_row_values: list[object]
    server_working_set_bytes: int | None
    filter_items: dict[str, list[str]] | None
    window: RefreshWindowSummary


@dataclass
class TransportStage:
    action: str
    fmt: str
    request_type: str
    response_content_type: str
    response_transport: str
    response_caps: str


@dataclass
class ExecuteDetailStage:
    fmt: str
    mdx: str
    layout_ms: float
    axis_tuples_ms: float
    data_limit_ms: float
    cell_eval_ms: float
    visible_cell_eval_ms: float
    others_aggregate_ms: float
    render_write_ms: float
    data_limit_axis: str
    hidden_tuples: int
    data_limit_fast: bool


@dataclass
class HTTPStreamDetailStage:
    action: str
    fmt: str
    mdx: str
    mode: str
    write_ms: float
    encode_or_buffer_ms: float
    xpress_compress_ms: float
    socket_write_ms: float
    xpress_chunks: int
    xpress_input_bytes: int
    xpress_output_bytes: int


_TRANSPORT_RE = re.compile(
    r"XMLA transport action=(?P<action>\S+)"
    r"(?: format=(?P<format>\S+))?"
    r"(?: request_type=(?P<request_type>\S+))?"
    r".*? response_content_type=(?P<response_content_type>\S+)"
    r" response_transport=(?P<response_transport>\S+)"
    r".*?(?: response_caps=(?P<response_caps>\S+))?$"
)
_EXECUTE_DETAIL_RE = re.compile(
    r"XMLA execute_detail format=(?P<format>\S+) "
    r"layout=(?P<layout>\S+) axis_tuples=(?P<axis_tuples>\S+) "
    r"row_display=(?P<row_display>\S+) data_limit=(?P<data_limit>\S+) "
    r"cell_eval=(?P<cell_eval>\S+) visible_cell_eval=(?P<visible_cell_eval>\S+) "
    r"full_cell_eval=(?P<full_cell_eval>\S+) others_aggregate=(?P<others_aggregate>\S+) "
    r"render_write=(?P<render_write>\S+) axis0_full=(?P<axis0_full>\d+) "
    r"axis0_visible=(?P<axis0_visible>\d+) axis1_full=(?P<axis1_full>\d+) "
    r"axis1_visible=(?P<axis1_visible>\d+) data_limit_axis=(?P<data_limit_axis>\S*) "
    r"hidden_tuples=(?P<hidden_tuples>\d+) data_limit_fast=(?P<data_limit_fast>true|false) "
    r"mdx=(?P<mdx>.*)$"
)
_HTTP_STREAM_DETAIL_RE = re.compile(
    r"XMLA http_stream_detail action=(?P<action>\S+) format=(?P<format>\S+) "
    r"mode=(?P<mode>\S+) write=(?P<write>\S+) "
    r"encode_or_buffer=(?P<encode_or_buffer>\S+) xpress_compress=(?P<xpress_compress>\S+) "
    r"socket_write=(?P<socket_write>\S+) xpress_chunks=(?P<xpress_chunks>\d+) "
    r"xpress_input_bytes=(?P<xpress_input_bytes>\d+) xpress_output_bytes=(?P<xpress_output_bytes>\d+) "
    r"mdx=(?P<mdx>.*)$"
)


def _require_excel_com() -> None:
    if pythoncom is None or win32com_client is None:
        raise RuntimeError("Excel COM automation requires pythoncom and win32com.client")


def _find_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _wait_for_server(port: int, timeout_seconds: float = 30.0, *, use_tls: bool = False) -> bool:
    scheme = "https" if use_tls else "http"
    url = f"{scheme}://127.0.0.1:{port}/xmla"
    deadline = time.time() + max(0.0, timeout_seconds)
    ctx = None
    if use_tls:
        import ssl
        ctx = ssl.create_default_context()
        ctx.check_hostname = False
        ctx.verify_mode = ssl.CERT_NONE
    while time.time() < deadline:
        try:
            req = urllib.request.Request(url, data=b"", method="POST")
            req.add_header("Content-Type", "text/xml; charset=utf-8")
            urllib.request.urlopen(req, timeout=2, context=ctx)
            return True
        except urllib.error.HTTPError:
            return True
        except Exception:
            time.sleep(0.5)
    return False


def _list_excel_pids() -> set[int]:
    pids: set[int] = set()
    try:
        proc = subprocess.run(
            ["tasklist", "/FI", "IMAGENAME eq EXCEL.EXE", "/FO", "CSV", "/NH"],
            capture_output=True,
            text=True,
            check=False,
            timeout=5,
        )
    except Exception:
        return pids
    for raw_line in proc.stdout.splitlines():
        line = raw_line.strip()
        if not line or line.upper().startswith("INFO:"):
            continue
        parts = [part.strip().strip('"') for part in line.split('","')]
        if len(parts) < 2:
            continue
        try:
            pids.add(int(parts[1].replace(",", "")))
        except Exception:
            continue
    return pids


def _kill_excel_pids(pids: set[int]) -> None:
    for pid in sorted(pids):
        try:
            subprocess.run(
                ["taskkill", "/PID", str(pid), "/T", "/F"],
                capture_output=True,
                text=True,
                check=False,
                timeout=5,
            )
        except Exception:
            continue


def _excel_pid(excel_app: object) -> int | None:
    try:
        import win32process
    except Exception:
        return None
    try:
        hwnd = int(getattr(excel_app, "Hwnd"))
        _tid, pid = win32process.GetWindowThreadProcessId(hwnd)
        return int(pid) if pid else None
    except Exception:
        return None


def _find_analysis_services_dialog(excel_pid: int | None) -> tuple[int, str, int] | None:
    try:
        import win32gui
        import win32process
    except Exception:
        return None

    hit: tuple[int, str, int] | None = None
    needles = (
        "analysis services connection",
        "connect to analysis services",
    )

    def _cb(hwnd: int, _unused: object) -> bool:
        nonlocal hit
        if hit is not None:
            return False
        try:
            _tid, pid = win32process.GetWindowThreadProcessId(hwnd)
            title = (win32gui.GetWindowText(hwnd) or "").strip()
        except Exception:
            return True
        if not title:
            return True
        lower = title.lower()
        if any(needle in lower for needle in needles):
            if excel_pid and int(pid) != int(excel_pid):
                return True
            hit = (hwnd, title, int(pid))
            return False
        return True

    try:
        win32gui.EnumWindows(_cb, None)
    except Exception:
        return hit
    if hit is not None:
        return hit

    def _cb_any(hwnd: int, _unused: object) -> bool:
        nonlocal hit
        if hit is not None:
            return False
        try:
            _tid, pid = win32process.GetWindowThreadProcessId(hwnd)
            title = (win32gui.GetWindowText(hwnd) or "").strip()
        except Exception:
            return True
        if not title:
            return True
        lower = title.lower()
        if any(needle in lower for needle in needles):
            hit = (hwnd, title, int(pid))
            return False
        return True

    try:
        win32gui.EnumWindows(_cb_any, None)
    except Exception:
        return hit
    return hit


class _ExcelModalGuard:
    def __init__(self, excel_pid: int | None, *, poll_seconds: float = 0.25) -> None:
        self.excel_pid = excel_pid
        self.poll_seconds = poll_seconds
        self.triggered = False
        self.message = ""
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None

    def start(self) -> None:
        if not self.excel_pid:
            return
        self._thread = threading.Thread(target=self._run, name="excel-modal-guard", daemon=True)
        self._thread.start()

    def stop(self) -> None:
        self._stop.set()
        if self._thread and self._thread.is_alive():
            self._thread.join(timeout=1.0)

    def _run(self) -> None:
        while not self._stop.wait(self.poll_seconds):
            found = _find_analysis_services_dialog(self.excel_pid)
            if not found:
                continue
            hwnd, title, modal_pid = found
            self.triggered = True
            self.message = (
                f"Detected blocking modal dialog '{title}' (pid={modal_pid}). "
                "MSOLAP fell back to the Analysis Services wizard."
            )
            try:
                import win32con
                import win32gui

                win32gui.PostMessage(hwnd, win32con.WM_CLOSE, 0, 0)
            except Exception:
                pass
            try:
                subprocess.run(
                    ["taskkill", "/PID", str(self.excel_pid), "/T", "/F"],
                    capture_output=True,
                    text=True,
                    timeout=5,
                    check=False,
                )
            except Exception:
                pass
            return


def _read_log_delta(path: Path, offset: int) -> tuple[str, int]:
    if not path.exists():
        return "", 0
    with path.open("rb") as handle:
        handle.seek(max(0, int(offset)))
        data = handle.read()
        new_offset = handle.tell()
    return data.decode("utf-8", errors="replace"), new_offset


def _parse_transport_line(line: str) -> TransportStage | None:
    match = _TRANSPORT_RE.search(line)
    if not match:
        return None
    return TransportStage(
        action=match.group("action"),
        fmt=(match.group("format") or "").lower(),
        request_type=match.group("request_type") or "",
        response_content_type=match.group("response_content_type") or "",
        response_transport=match.group("response_transport") or "",
        response_caps=match.group("response_caps") or "",
    )


def _parse_execute_detail_line(line: str) -> ExecuteDetailStage | None:
    match = _EXECUTE_DETAIL_RE.search(line)
    if not match:
        return None
    return ExecuteDetailStage(
        fmt=(match.group("format") or "").lower(),
        mdx=breakdown._compact_text(match.group("mdx") or ""),
        layout_ms=breakdown._parse_go_duration_ms(match.group("layout")),
        axis_tuples_ms=breakdown._parse_go_duration_ms(match.group("axis_tuples")),
        data_limit_ms=breakdown._parse_go_duration_ms(match.group("data_limit")),
        cell_eval_ms=breakdown._parse_go_duration_ms(match.group("cell_eval")),
        visible_cell_eval_ms=breakdown._parse_go_duration_ms(match.group("visible_cell_eval")),
        others_aggregate_ms=breakdown._parse_go_duration_ms(match.group("others_aggregate")),
        render_write_ms=breakdown._parse_go_duration_ms(match.group("render_write")),
        data_limit_axis=match.group("data_limit_axis") or "",
        hidden_tuples=int(match.group("hidden_tuples") or 0),
        data_limit_fast=match.group("data_limit_fast") == "true",
    )


def _parse_http_stream_detail_line(line: str) -> HTTPStreamDetailStage | None:
    match = _HTTP_STREAM_DETAIL_RE.search(line)
    if not match:
        return None
    return HTTPStreamDetailStage(
        action=(match.group("action") or "").lower(),
        fmt=(match.group("format") or "").lower(),
        mdx=breakdown._compact_text(match.group("mdx") or ""),
        mode=match.group("mode") or "",
        write_ms=breakdown._parse_go_duration_ms(match.group("write")),
        encode_or_buffer_ms=breakdown._parse_go_duration_ms(match.group("encode_or_buffer")),
        xpress_compress_ms=breakdown._parse_go_duration_ms(match.group("xpress_compress")),
        socket_write_ms=breakdown._parse_go_duration_ms(match.group("socket_write")),
        xpress_chunks=int(match.group("xpress_chunks") or 0),
        xpress_input_bytes=int(match.group("xpress_input_bytes") or 0),
        xpress_output_bytes=int(match.group("xpress_output_bytes") or 0),
    )


def _parse_window_text(
    text: str,
) -> tuple[
    list[breakdown.ExecuteStage],
    list[breakdown.HTTPStage],
    list[TransportStage],
    list[ExecuteDetailStage],
    list[HTTPStreamDetailStage],
]:
    execute_stages: list[breakdown.ExecuteStage] = []
    http_stages: list[breakdown.HTTPStage] = []
    transport_stages: list[TransportStage] = []
    execute_detail_stages: list[ExecuteDetailStage] = []
    http_stream_detail_stages: list[HTTPStreamDetailStage] = []
    for line in breakdown._coalesce_log_entries(text):
        stage = breakdown._parse_execute_line(line)
        if stage is not None:
            execute_stages.append(stage)
            continue
        http_stage = breakdown._parse_http_line(line)
        if http_stage is not None:
            http_stages.append(http_stage)
            continue
        transport_stage = _parse_transport_line(line)
        if transport_stage is not None:
            transport_stages.append(transport_stage)
            continue
        execute_detail_stage = _parse_execute_detail_line(line)
        if execute_detail_stage is not None:
            execute_detail_stages.append(execute_detail_stage)
            continue
        http_stream_detail_stage = _parse_http_stream_detail_line(line)
        if http_stream_detail_stage is not None:
            http_stream_detail_stages.append(http_stream_detail_stage)
    return execute_stages, http_stages, transport_stages, execute_detail_stages, http_stream_detail_stages


def _consume_matching_execute(
    stages: list[breakdown.ExecuteStage], start: int, http_stage: breakdown.HTTPStage
) -> tuple[breakdown.ExecuteStage | None, int]:
    if not http_stage.mdx:
        return None, start
    for idx in range(start, len(stages)):
        stage = stages[idx]
        if stage.fmt == http_stage.fmt and stage.mdx == http_stage.mdx:
            return stage, idx + 1
    return None, start


def _consume_matching_transport(
    stages: list[TransportStage], start: int, http_stage: breakdown.HTTPStage
) -> tuple[TransportStage | None, int]:
    for idx in range(start, len(stages)):
        stage = stages[idx]
        if stage.action != http_stage.action:
            continue
        if http_stage.fmt and stage.fmt != http_stage.fmt:
            continue
        if getattr(http_stage, "request_type", "") and stage.request_type != getattr(http_stage, "request_type", ""):
            continue
        return stage, idx + 1
    return None, start


def _consume_matching_execute_detail(
    stages: list[ExecuteDetailStage], start: int, http_stage: breakdown.HTTPStage
) -> tuple[ExecuteDetailStage | None, int]:
    if not http_stage.mdx:
        return None, start
    for idx in range(start, len(stages)):
        stage = stages[idx]
        if stage.fmt == http_stage.fmt and stage.mdx == http_stage.mdx:
            return stage, idx + 1
    return None, start


def _consume_matching_http_stream_detail(
    stages: list[HTTPStreamDetailStage], start: int, http_stage: breakdown.HTTPStage
) -> tuple[HTTPStreamDetailStage | None, int]:
    if not http_stage.mdx:
        return None, start
    for idx in range(start, len(stages)):
        stage = stages[idx]
        if stage.action != http_stage.action:
            continue
        if http_stage.fmt and stage.fmt != http_stage.fmt:
            continue
        if stage.mdx == http_stage.mdx:
            return stage, idx + 1
    return None, start


def _summarize_refresh_window(text: str) -> RefreshWindowSummary:
    execute_stages, http_stages, transport_stages, execute_detail_stages, http_stream_detail_stages = _parse_window_text(text)
    execute_idx = 0
    transport_idx = 0
    execute_detail_idx = 0
    http_stream_detail_idx = 0
    request_count = 0
    execute_count = 0
    discover_count = 0
    server_execute_total_ms = 0.0
    server_execute_sql_ms = 0.0
    server_execute_fetch_ms = 0.0
    server_execute_render_ms = 0.0
    server_http_read_ms = 0.0
    server_http_dispatch_ms = 0.0
    server_http_write_ms = 0.0
    server_http_total_ms = 0.0
    server_execute_http_total_ms = 0.0
    primary_native_request: PrimaryNativeRequest | None = None
    response_content_types: set[str] = set()
    response_transports: set[str] = set()

    for http_stage in http_stages:
        request_count += 1
        transport_stage, transport_idx = _consume_matching_transport(transport_stages, transport_idx, http_stage)
        if transport_stage is not None:
            if transport_stage.response_content_type:
                response_content_types.add(transport_stage.response_content_type)
            if transport_stage.response_transport:
                response_transports.add(transport_stage.response_transport)
        server_http_read_ms += http_stage.read_ms
        server_http_dispatch_ms += http_stage.dispatch_ms
        server_http_write_ms += http_stage.write_ms
        server_http_total_ms += http_stage.total_ms

        if http_stage.action == "execute":
            execute_count += 1
            server_execute_http_total_ms += http_stage.total_ms
            execute_stage, execute_idx = _consume_matching_execute(execute_stages, execute_idx, http_stage)
            execute_detail_stage, execute_detail_idx = _consume_matching_execute_detail(
                execute_detail_stages, execute_detail_idx, http_stage
            )
            http_stream_detail_stage, http_stream_detail_idx = _consume_matching_http_stream_detail(
                http_stream_detail_stages, http_stream_detail_idx, http_stage
            )
            if execute_stage is not None:
                server_execute_total_ms += execute_stage.total_ms
                server_execute_sql_ms += execute_stage.sql_ms
                server_execute_fetch_ms += execute_stage.fetch_ms
                server_execute_render_ms += execute_stage.render_ms
            if http_stage.fmt == "native":
                candidate = PrimaryNativeRequest(
                    mdx=http_stage.mdx,
                    response_bytes=http_stage.response_bytes,
                    response_content_type=(
                        transport_stage.response_content_type if transport_stage is not None else ""
                    ),
                    response_transport=transport_stage.response_transport if transport_stage is not None else "",
                    response_caps=transport_stage.response_caps if transport_stage is not None else "",
                    execute_total_ms=execute_stage.total_ms if execute_stage is not None else None,
                    sql_ms=execute_stage.sql_ms if execute_stage is not None else None,
                    fetch_ms=execute_stage.fetch_ms if execute_stage is not None else None,
                    render_ms=execute_stage.render_ms if execute_stage is not None else None,
                    http_write_ms=http_stage.write_ms,
                    http_total_ms=http_stage.total_ms,
                    layout_ms=execute_detail_stage.layout_ms if execute_detail_stage is not None else None,
                    axis_tuples_ms=execute_detail_stage.axis_tuples_ms if execute_detail_stage is not None else None,
                    data_limit_ms=execute_detail_stage.data_limit_ms if execute_detail_stage is not None else None,
                    cell_eval_ms=execute_detail_stage.cell_eval_ms if execute_detail_stage is not None else None,
                    visible_cell_eval_ms=(
                        execute_detail_stage.visible_cell_eval_ms if execute_detail_stage is not None else None
                    ),
                    others_aggregate_ms=(
                        execute_detail_stage.others_aggregate_ms if execute_detail_stage is not None else None
                    ),
                    render_write_ms=execute_detail_stage.render_write_ms if execute_detail_stage is not None else None,
                    data_limit_axis=execute_detail_stage.data_limit_axis if execute_detail_stage is not None else "",
                    hidden_tuples=execute_detail_stage.hidden_tuples if execute_detail_stage is not None else None,
                    data_limit_fast=execute_detail_stage.data_limit_fast if execute_detail_stage is not None else None,
                    encode_or_buffer_ms=(
                        http_stream_detail_stage.encode_or_buffer_ms if http_stream_detail_stage is not None else None
                    ),
                    xpress_compress_ms=(
                        http_stream_detail_stage.xpress_compress_ms if http_stream_detail_stage is not None else None
                    ),
                    socket_write_ms=(
                        http_stream_detail_stage.socket_write_ms if http_stream_detail_stage is not None else None
                    ),
                    xpress_chunks=http_stream_detail_stage.xpress_chunks if http_stream_detail_stage is not None else None,
                    xpress_input_bytes=(
                        http_stream_detail_stage.xpress_input_bytes if http_stream_detail_stage is not None else None
                    ),
                    xpress_output_bytes=(
                        http_stream_detail_stage.xpress_output_bytes if http_stream_detail_stage is not None else None
                    ),
                )
                if primary_native_request is None or candidate.response_bytes > primary_native_request.response_bytes:
                    primary_native_request = candidate
        elif http_stage.action == "discover":
            discover_count += 1

    return RefreshWindowSummary(
        request_count=request_count,
        execute_count=execute_count,
        discover_count=discover_count,
        server_execute_total_ms=server_execute_total_ms,
        server_execute_sql_ms=server_execute_sql_ms,
        server_execute_fetch_ms=server_execute_fetch_ms,
        server_execute_render_ms=server_execute_render_ms,
        server_http_read_ms=server_http_read_ms,
        server_http_dispatch_ms=server_http_dispatch_ms,
        server_http_write_ms=server_http_write_ms,
        server_http_total_ms=server_http_total_ms,
        server_execute_http_total_ms=server_execute_http_total_ms,
        server_non_execute_http_total_ms=max(0.0, server_http_total_ms - server_execute_http_total_ms),
        response_content_types=sorted(response_content_types),
        response_transports=sorted(response_transports),
        execute_cache_hit_rate=0.0,
        primary_native_request=primary_native_request,
    )


def _connection_string(
    port: int,
    *,
    protocol_format: str = "",
    transport_compression: str = "",
    extra: str = "",
    use_tls: bool = False,
) -> str:
    scheme = "https" if use_tls else "http"
    parts = [
        "Provider=MSOLAP.8;"
        "Persist Security Info=True;"
        f"Data Source={scheme}://127.0.0.1:{port}/xmla;"
        "Initial Catalog=auto;"
        "MDX Compatibility=1;"
        "Safety Options=2;"
        "MDX Missing Member Mode=Error;"
        "Update Isolation Level=2;"
    ]
    protocol_format = str(protocol_format).strip()
    if protocol_format:
        parts.append(f"Protocol Format={protocol_format};")
    transport_compression = str(transport_compression).strip()
    if transport_compression:
        parts.append(f"Transport Compression={transport_compression};")
    extra = str(extra).strip()
    if extra:
        if not extra.endswith(";"):
            extra += ";"
        parts.append(extra)
    return "".join(parts)


def _cube_field_names(pt: object) -> list[str]:
    out: list[str] = []
    cube_fields = getattr(pt, "CubeFields")
    for idx in range(1, int(cube_fields.Count) + 1):
        try:
            out.append(str(cube_fields.Item(idx).Name))
        except Exception:
            continue
    return out


def _resolve_cube_field_name(pt: object, candidates: list[str]) -> str:
    names = _cube_field_names(pt)
    by_lower = {name.lower(): name for name in names}
    for candidate in candidates:
        hit = by_lower.get(candidate.lower())
        if hit is not None:
            return hit
    raise RuntimeError(
        "Missing expected cube field. looked_for="
        f"{candidates} available_sample={names[:20]}"
    )


def _parse_field_list(raw: str, *, allow_empty: bool, label: str) -> list[str]:
    fields = [part.strip() for part in str(raw).split(",") if part.strip()]
    if not fields and not allow_empty:
        raise ValueError(f"{label} field list must not be empty")
    return fields


def _parse_row_fields(raw: str) -> list[str]:
    return _parse_field_list(raw, allow_empty=False, label="row")


def _parse_column_fields(raw: str) -> list[str]:
    return _parse_field_list(raw, allow_empty=True, label="column")


def _parse_filter_fields(raw: str) -> list[str]:
    return _parse_field_list(raw, allow_empty=True, label="filter")


def _parse_measures(raw: str) -> list[str]:
    measures = [part.strip() for part in str(raw).split(",") if part.strip()]
    if not measures:
        raise ValueError("measure list must not be empty")
    return measures


def _parse_filter_selections(raw: str) -> dict[str, str]:
    selections: dict[str, str] = {}
    for part in str(raw).split(";"):
        part = part.strip()
        if not part:
            continue
        if "=" not in part:
            raise ValueError("filter selections must use Field=Member pairs separated by semicolons")
        field, member = part.split("=", 1)
        field = field.strip()
        member = member.strip()
        if not field or not member:
            raise ValueError("filter selections must use non-empty Field=Member pairs")
        selections[field.lower()] = member
    return selections


def _cube_field_candidates(cube: str, field_name: str) -> list[str]:
    text = str(field_name).strip()
    if text.startswith("[") and text.endswith("]"):
        return [text]
    return [
        f"[{cube}].[{text}].[{text}]",
        f"[{cube}].[{text}]",
        f"[{text}].[{text}]",
        f"[{text}]",
    ]


def _bracketed_name_parts(name: str) -> list[str]:
    parts: list[str] = []
    text = str(name)
    pos = 0
    while True:
        start = text.find("[", pos)
        if start < 0:
            break
        end = text.find("]", start + 1)
        if end < 0:
            break
        part = text[start + 1 : end].strip()
        if part:
            parts.append(part)
        pos = end + 1
    return parts


def _filter_field_lookup_keys(raw_field_name: str, cube_field_name: str) -> list[str]:
    keys: list[str] = []
    for field_name in (raw_field_name, cube_field_name):
        text = str(field_name).strip()
        if not text:
            continue
        keys.append(text)
        parts = _bracketed_name_parts(text)
        if not parts:
            continue
        keys.append(parts[-1])
        keys.append(f"[{parts[-1]}]")
        if len(parts) >= 2:
            keys.append(f"[{parts[-2]}].[{parts[-1]}]")
        # Excel often exposes OLAP page fields by their caption/source name
        # rather than by the unique cube field name used to place the field.
        # Keep every bracketed segment available as a fallback so probes can
        # select fields specified as [Dimension].[Hierarchy] or [Cube].[Dim].
        for part in reversed(parts[:-1]):
            keys.append(part)
    return _dedupe_preserve_order(keys)


def _filter_selection_for_field(
    selections: dict[str, str],
    raw_field_name: str,
    cube_field_name: str,
) -> str | None:
    for key in _filter_field_lookup_keys(raw_field_name, cube_field_name):
        selection = selections.get(key.lower())
        if selection:
            return selection
    return None


def _find_filter_pivot_field(
    by_name: dict[str, object],
    raw_field_name: str,
    cube_field_name: str,
) -> object | None:
    for key in _filter_field_lookup_keys(raw_field_name, cube_field_name):
        field = by_name.get(key.lower())
        if field is not None:
            return field
    return None


def _measure_field_candidates(measure_name: str) -> list[str]:
    text = str(measure_name).strip()
    if text.startswith("[") and text.endswith("]"):
        return [text]
    return [f"[Measures].[{text}]"]


def _set_attr_if_possible(obj: object, name: str, value: object) -> bool:
    try:
        setattr(obj, name, value)
        return True
    except Exception:
        return False


def _set_attr_capture_error(obj: object, name: str, value: object) -> tuple[bool, str]:
    try:
        setattr(obj, name, value)
        return True, ""
    except Exception as exc:
        return False, str(exc)


def _call_if_possible(obj: object, name: str, *args: object) -> bool:
    try:
        getattr(obj, name)(*args)
        return True
    except Exception:
        return False


def _apply_fast_excel_options(excel: object) -> None:
    # These settings remove Excel UI/calculation work around the measured OLAP
    # refresh. The benchmark owns this hidden DispatchEx instance, so restoring
    # them is unnecessary before Quit().
    for name, value in (
        ("ScreenUpdating", False),
        ("EnableEvents", False),
        ("DisplayStatusBar", False),
        ("Calculation", XL_CALCULATION_MANUAL),
        ("AskToUpdateLinks", False),
        ("AlertBeforeOverwriting", False),
    ):
        _set_attr_if_possible(excel, name, value)


def _apply_fast_pivot_options(
    workbook: object,
    worksheet: object,
    pivot_cache: object,
    pt: object,
    mode: str,
) -> None:
    normalized = str(mode).strip().lower()
    if normalized in ("", "full"):
        return
    if normalized not in ("fast", "minimal"):
        raise ValueError(f"excel render mode must be one of full, fast, minimal; got {mode!r}")

    _set_attr_if_possible(worksheet, "DisplayPageBreaks", False)
    _set_attr_if_possible(pivot_cache, "BackgroundQuery", False)
    _set_attr_if_possible(pivot_cache, "RefreshOnFileOpen", False)
    _set_attr_if_possible(pivot_cache, "MissingItemsLimit", 0)
    _set_attr_if_possible(workbook, "UpdateLinks", 0)

    for name, value in (
        ("HasAutoFormat", False),
        ("PreserveFormatting", False),
        ("DisplayErrorString", False),
        ("DisplayNullString", False),
        ("EnableDrilldown", False),
        ("PrintDrillIndicators", False),
        ("ShowDrillIndicators", False),
        ("InGridDropZones", False),
        ("RepeatItemsOnEachPrintedPage", False),
        ("ShowTableStyleRowHeaders", False),
        ("ShowTableStyleColumnHeaders", False),
        ("ShowTableStyleRowStripes", False),
        ("ShowTableStyleColumnStripes", False),
    ):
        _set_attr_if_possible(pt, name, value)

    if normalized == "minimal":
        for name, value in (
            ("DisplayFieldCaptions", False),
            ("RowGrand", False),
            ("ColumnGrand", False),
        ):
            _set_attr_if_possible(pt, name, value)
        _disable_subtotals(pt)


def _disable_subtotals(pt: object) -> None:
    try:
        pivot_fields = getattr(pt, "PivotFields")()
    except Exception:
        return
    try:
        count = int(pivot_fields.Count)
    except Exception:
        return
    no_subtotals = tuple([False] * 12)
    for idx in range(1, count + 1):
        try:
            field = pivot_fields.Item(idx)
        except Exception:
            continue
        _set_attr_if_possible(field, "Subtotals", no_subtotals)


def _set_data_pivot_axis(pt: object, axis: str, row_count: int, column_count: int) -> None:
    normalized = str(axis).strip().lower()
    if normalized in ("", "default"):
        return
    if normalized not in ("rows", "columns"):
        raise ValueError(f"measure axis must be one of default, rows, columns; got {axis!r}")
    data_field = getattr(pt, "DataPivotField")
    if normalized == "rows":
        data_field.Orientation = XL_ROW
        data_field.Position = row_count + 1
    else:
        data_field.Orientation = XL_COLUMN
        data_field.Position = column_count + 1


def _configure_pivot_layout(
    pt: object,
    cube: str,
    row_fields_raw: str,
    column_fields_raw: str,
    filter_fields_raw: str,
    filter_selections_raw: str,
    measures_raw: str,
    measure_axis: str,
) -> list[tuple[str, str]]:
    cube_fields = getattr(pt, "CubeFields")
    filter_fields: list[tuple[str, str]] = []
    try:
        setattr(pt, "ManualUpdate", True)
    except Exception:
        pass
    try:
        row_fields = [
            _resolve_cube_field_name(pt, _cube_field_candidates(cube, field_name))
            for field_name in _parse_row_fields(row_fields_raw)
        ]
        column_fields = [
            _resolve_cube_field_name(pt, _cube_field_candidates(cube, field_name))
            for field_name in _parse_column_fields(column_fields_raw)
        ]
        filter_fields = [
            (
                field_name,
                _resolve_cube_field_name(pt, _cube_field_candidates(cube, field_name)),
            )
            for field_name in _parse_filter_fields(filter_fields_raw)
        ]
        measures = [
            _resolve_cube_field_name(pt, _measure_field_candidates(measure_name))
            for measure_name in _parse_measures(measures_raw)
        ]
        for index, field_name in enumerate(row_fields, start=1):
            cube_field = cube_fields.Item(field_name)
            cube_field.Orientation = XL_ROW
            cube_field.Position = index
        for index, field_name in enumerate(column_fields, start=1):
            cube_field = cube_fields.Item(field_name)
            cube_field.Orientation = XL_COLUMN
            cube_field.Position = index
        for index, (_raw_field_name, field_name) in enumerate(filter_fields, start=1):
            cube_field = cube_fields.Item(field_name)
            cube_field.Orientation = XL_PAGE
            cube_field.Position = index
        for measure in measures:
            caption = measure
            if measure.startswith("[Measures].[") and measure.endswith("]"):
                caption = measure[len("[Measures].[") : -1]
            getattr(pt, "AddDataField")(cube_fields.Item(measure), caption)
        _set_data_pivot_axis(pt, measure_axis, len(row_fields), len(column_fields))
    finally:
        try:
            setattr(pt, "ManualUpdate", False)
        except Exception:
            pass
    if filter_fields:
        _apply_filter_selections(
            pt,
            filter_fields,
            _parse_filter_selections(filter_selections_raw),
        )
    return filter_fields


def _add_page_filter_fields(
    pt: object,
    cube: str,
    filter_fields_raw: str,
    filter_selections_raw: str,
) -> list[tuple[str, str]]:
    cube_fields = getattr(pt, "CubeFields")
    filter_fields: list[tuple[str, str]] = [
        (
            field_name,
            _resolve_cube_field_name(pt, _cube_field_candidates(cube, field_name)),
        )
        for field_name in _parse_filter_fields(filter_fields_raw)
    ]
    if not filter_fields:
        return []
    try:
        setattr(pt, "ManualUpdate", True)
    except Exception:
        pass
    try:
        for index, (_raw_field_name, field_name) in enumerate(filter_fields, start=1):
            cube_field = cube_fields.Item(field_name)
            cube_field.Orientation = XL_PAGE
            cube_field.Position = index
    finally:
        try:
            setattr(pt, "ManualUpdate", False)
        except Exception:
            pass
    _apply_filter_selections(
        pt,
        filter_fields,
        _parse_filter_selections(filter_selections_raw),
    )
    return filter_fields


def _configure_chicago_layout(pt: object, cube: str, row_fields_raw: str) -> None:
    _configure_pivot_layout(pt, cube, row_fields_raw, "", "", "", "Row Count", "default")


def _apply_filter_selections(
    pt: object,
    filter_fields: list[tuple[str, str]],
    selections: dict[str, str],
) -> None:
    if not selections:
        return
    pivot_fields = getattr(pt, "PivotFields")()
    by_name: dict[str, object] = {}
    for idx in range(1, int(pivot_fields.Count) + 1):
        try:
            field = pivot_fields.Item(idx)
        except Exception:
            continue
        for attr in ("Name", "Caption", "SourceName"):
            try:
                value = str(getattr(field, attr))
            except Exception:
                continue
            if value:
                by_name[value.lower()] = field
    for raw_field_name, cube_field_name in filter_fields:
        selection = _filter_selection_for_field(selections, raw_field_name, cube_field_name)
        if not selection:
            continue
        field = _find_filter_pivot_field(by_name, raw_field_name, cube_field_name)
        if field is None:
            raise RuntimeError(f"filter field was not available after layout: {raw_field_name}")
        member_candidates = _filter_selection_member_candidates(raw_field_name, cube_field_name, selection)
        attempted: list[str] = []
        if cube_field_name.startswith("[") and cube_field_name.endswith("]"):
            member_candidates.append(f"{cube_field_name}.&[{selection}]")
        member_candidates.append(selection)
        selected = False
        for member in _dedupe_preserve_order(member_candidates):
            for attr_name, attr_value in (
                ("CurrentPageName", member),
                ("CurrentPage", member),
                ("VisibleItemsList", (member,)),
                ("VisibleItemsList", [member]),
            ):
                ok, err = _set_attr_capture_error(field, attr_name, attr_value)
                if ok:
                    selected = True
                    break
                attempted.append(f"{attr_name}={member!r}: {err}")
            if selected:
                break
        if not selected:
            field_attrs = _describe_com_object(
                field,
                ("Name", "Caption", "SourceName", "CurrentPageName", "CurrentPage"),
            )
            raise RuntimeError(
                f"could not select {selection!r} on filter field {raw_field_name!r}; "
                f"field={field_attrs}; attempts={attempted[:12]}"
            )


def _filter_selection_member_candidates(raw_field_name: str, cube_field_name: str, selection: str) -> list[str]:
    selection = str(selection).strip()
    if not selection:
        return []
    candidates: list[str] = []
    lowered_field = str(raw_field_name).strip().lower()
    lowered_cube_field = str(cube_field_name).strip().lower()
    if lowered_field == "data limit" or lowered_cube_field == "[data limit].[data limit]":
        if selection.lower() == "all":
            candidates.extend(
                [
                    "[Data Limit].[Data Limit].[All]",
                ]
            )
        elif selection.lower() in {"full", "full data", "no limit", "unlimited"}:
            candidates.extend(
                [
                    "[Data Limit].[Data Limit].&[Full data]",
                    "[Data Limit].[Data Limit].[Data Limit].&[Full data]",
                ]
            )
        else:
            candidates.extend(
                [
                    f"[Data Limit].[Data Limit].&[{selection}]",
                    f"[Data Limit].[Data Limit].[Data Limit].&[{selection}]",
                ]
            )
    if selection.startswith("[") and selection.endswith("]"):
        candidates.append(selection)
    return _dedupe_preserve_order(candidates)


def _dedupe_preserve_order(values: list[str]) -> list[str]:
    seen: set[str] = set()
    out: list[str] = []
    for value in values:
        key = value.lower()
        if key in seen:
            continue
        seen.add(key)
        out.append(value)
    return out


def _describe_com_object(obj: object, attrs: tuple[str, ...]) -> dict[str, str]:
    out: dict[str, str] = {}
    for attr in attrs:
        try:
            out[attr] = str(getattr(obj, attr))
        except Exception as exc:
            out[attr] = f"<error: {exc}>"
    return out


def _pivot_fields_by_name(pt: object) -> dict[str, object]:
    pivot_fields = getattr(pt, "PivotFields")()
    by_name: dict[str, object] = {}
    for idx in range(1, int(pivot_fields.Count) + 1):
        try:
            field = pivot_fields.Item(idx)
        except Exception:
            continue
        for attr in ("Name", "Caption", "SourceName"):
            try:
                value = str(getattr(field, attr))
            except Exception:
                continue
            if value:
                by_name[value.lower()] = field
    return by_name


def _collect_pivot_item_captions(field: object) -> list[str]:
    try:
        items_collection = field.PivotItems()
        count = int(items_collection.Count)
    except Exception as exc:
        raise RuntimeError(f"could not enumerate PivotItems: {exc}") from exc
    items: list[str] = []
    for idx in range(1, count + 1):
        try:
            item = items_collection.Item(idx)
        except Exception:
            continue
        value = ""
        for attr in ("Caption", "Name", "SourceName", "Value"):
            try:
                candidate = str(getattr(item, attr))
            except Exception:
                continue
            if candidate:
                value = candidate
                break
        if value:
            items.append(value)
    return items


def _collect_cube_field_pivot_items(field: object) -> list[str]:
    try:
        cube_field = getattr(field, "CubeField")
    except Exception:
        return []
    try:
        pivot_fields = getattr(cube_field, "PivotFields")
        count = int(pivot_fields.Count)
    except Exception:
        return []
    for idx in range(1, count + 1):
        try:
            child_field = pivot_fields.Item(idx)
            items = _collect_pivot_item_captions(child_field)
        except Exception:
            continue
        if items:
            return items
    return []


def _capture_filter_items(pt: object, filter_fields: list[tuple[str, str]]) -> dict[str, list[str]]:
    if not filter_fields:
        return {}
    by_name = _pivot_fields_by_name(pt)
    captured: dict[str, list[str]] = {}
    for raw_field_name, cube_field_name in filter_fields:
        field = _find_filter_pivot_field(by_name, raw_field_name, cube_field_name)
        if field is None:
            raise RuntimeError(f"filter field was not available for item inspection: {raw_field_name}")
        try:
            items = _collect_pivot_item_captions(field)
        except Exception as exc:
            raise RuntimeError(f"could not enumerate PivotItems for filter field {raw_field_name!r}: {exc}") from exc
        if not items:
            items = _collect_cube_field_pivot_items(field)
        captured[raw_field_name] = items
    return captured


def _capture_table_shape(pt: object) -> tuple[int, int, int, int]:
    table_range = getattr(pt, "TableRange1")
    try:
        body_range = getattr(pt, "DataBodyRange")
    except Exception:
        body_range = None
    table_rows = int(table_range.Rows.Count) if table_range is not None else 0
    table_cols = int(table_range.Columns.Count) if table_range is not None else 0
    body_rows = int(body_range.Rows.Count) if body_range is not None else 0
    body_cols = int(body_range.Columns.Count) if body_range is not None else 0
    return table_rows, table_cols, body_rows, body_cols


def _capture_last_body_row(pt: object) -> tuple[list[str], list[object]]:
    try:
        body_range = getattr(pt, "DataBodyRange")
    except Exception:
        return [], []
    if body_range is None:
        return [], []

    try:
        body_rows = int(body_range.Rows.Count)
        body_cols = int(body_range.Columns.Count)
        body_first_row = int(body_range.Row)
        body_first_col = int(body_range.Column)
        table_range = getattr(pt, "TableRange1")
        label_first_col = int(table_range.Column)
        worksheet = getattr(body_range, "Worksheet")
    except Exception:
        return [], []
    if body_rows <= 0 or body_cols <= 0:
        return [], []

    label_count = body_first_col - label_first_col
    last_col = body_first_col + body_cols - 1
    last_result = None
    for sheet_row in range(body_first_row + body_rows - 1, body_first_row - 1, -1):
        first = worksheet.Cells(sheet_row, label_first_col)
        last = worksheet.Cells(sheet_row, last_col)
        block = worksheet.Range(first, last).Value
        # COM returns a scalar for one cell, and a tuple of rows otherwise.
        row = list(block[0]) if isinstance(block, tuple) else [block]
        if len(row) != label_count + body_cols:
            raise ValueError("Excel returned an incomplete validation row")
        labels = ["" if value is None else str(value) for value in row[:label_count]]
        result = (labels, row[label_count:])
        if last_result is None:
            last_result = result
        if not _is_excel_grand_total_label(labels):
            return result
    return last_result


def _is_excel_grand_total_label(labels: list[str]) -> bool:
    non_empty = [label.strip().lower() for label in labels if label.strip()]
    return len(non_empty) == 1 and non_empty[0] == "grand total"


def _waited_refresh_ms(
    excel: object,
    workbook: object,
    pt: object,
    refresh_method: str,
) -> float:
    method = str(refresh_method).strip().lower().replace("_", "-")
    started = time.perf_counter()
    if method == "pivot-cache":
        getattr(pt, "PivotCache")().Refresh()
    elif method == "workbook":
        getattr(workbook, "RefreshAll")()
    elif method == "pivot-table":
        getattr(pt, "RefreshTable")()
    else:
        raise ValueError(f"refresh method must be one of pivot-table, pivot-cache, workbook; got {refresh_method!r}")
    excel.CalculateUntilAsyncQueriesDone()
    return (time.perf_counter() - started) * 1000.0


def _refresh_and_measure(
    excel: object,
    workbook: object,
    pt: object,
    refresh_method: str,
) -> tuple[float, tuple[int, int, int, int], tuple[list[str], list[object]]]:
    elapsed_ms = _waited_refresh_ms(excel, workbook, pt, refresh_method)
    return elapsed_ms, _capture_table_shape(pt), _capture_last_body_row(pt)


def _env_flag(value: int | bool) -> str:
    if isinstance(value, bool):
        return "1" if value else "0"
    return "1" if int(value) != 0 else "0"


def _process_working_set_bytes(pid: int | None) -> int | None:
    if not pid or platform.system().lower() != "windows":
        return None
    try:
        import ctypes
        from ctypes import wintypes
    except Exception:
        return None

    class ProcessMemoryCounters(ctypes.Structure):
        _fields_ = [
            ("cb", wintypes.DWORD),
            ("PageFaultCount", wintypes.DWORD),
            ("PeakWorkingSetSize", ctypes.c_size_t),
            ("WorkingSetSize", ctypes.c_size_t),
            ("QuotaPeakPagedPoolUsage", ctypes.c_size_t),
            ("QuotaPagedPoolUsage", ctypes.c_size_t),
            ("QuotaPeakNonPagedPoolUsage", ctypes.c_size_t),
            ("QuotaNonPagedPoolUsage", ctypes.c_size_t),
            ("PagefileUsage", ctypes.c_size_t),
            ("PeakPagefileUsage", ctypes.c_size_t),
        ]

    process_query_limited_information = 0x1000
    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
    psapi = ctypes.WinDLL("psapi", use_last_error=True)
    handle = kernel32.OpenProcess(process_query_limited_information, False, int(pid))
    if not handle:
        return None
    try:
        counters = ProcessMemoryCounters()
        counters.cb = ctypes.sizeof(ProcessMemoryCounters)
        ok = psapi.GetProcessMemoryInfo(handle, ctypes.byref(counters), counters.cb)
        if not ok:
            return None
        return int(counters.WorkingSetSize)
    finally:
        kernel32.CloseHandle(handle)


def _start_server(
    server_exe: Path | None,
    csv_path: Path,
    port: int,
    server_log: Path,
    server_out_log: Path,
    args: argparse.Namespace,
) -> subprocess.Popen[str]:
    server_log.parent.mkdir(parents=True, exist_ok=True)
    server_out_log.parent.mkdir(parents=True, exist_ok=True)
    server_log.write_text("", encoding="utf-8")
    server_out_log.write_text("", encoding="utf-8")

    env = os.environ.copy()
    env.update(
        {
            "PIV_DUCKDB_LOG_QUERIES": "1",
            "PIV_XMLA_LOG_EXECUTE_STAGES": "1",
            "PIV_XMLA_LOG_HTTP_TIMING": "1",
            "PIV_XMLA_LOG_TRANSPORT_HEADERS": _env_flag(args.log_transport_headers),
            "PIV_XMLA_LOG_DECODED_REQUESTS": _env_flag(getattr(args, "log_decoded_requests", 0)),
            "PIV_XMLA_ENABLE_RESPONSE_SX": _env_flag(args.enable_response_sx),
            "PIV_XMLA_ENABLE_RESPONSE_XPRESS": _env_flag(args.enable_response_xpress),
            "PIV_XMLA_ENABLE_BINARY_DISCOVER": _env_flag(args.enable_binary_discover),
            "PIV_XMLA_BINARY_ALL": _env_flag(getattr(args, "binary_all", 1)),
            "PIV_EXECUTE_CACHE_SIZE": str(int(args.execute_cache_size)),
            "PIV_EXECUTE_STREAM_CACHE": _env_flag(args.execute_stream_cache),
            "PIV_EXECUTE_CACHE_PIN_BASE": _env_flag(args.execute_cache_pin_base),
            "PIV_EXECUTE_PREWARM_ENABLED": _env_flag(args.execute_prewarm_enabled),
            "PIV_EXECUTE_INITIAL_PREWARM_ENABLED": _env_flag(args.execute_initial_prewarm_enabled),
            "PIV_DUCKDB_EXPLAIN_ANALYZE": "0",
        }
    )
    if getattr(args, "tls", 0):
        cert_dir = Path(__file__).resolve().parents[1] / "lab" / "tls_certs"
        env["PIV_XMLA_TLS_CERT_FILE"] = str(cert_dir / "server.crt")
        env["PIV_XMLA_TLS_KEY_FILE"] = str(cert_dir / "server.key")

    stdout_handle = server_out_log.open("w", encoding="utf-8")
    stderr_handle = server_log.open("w", encoding="utf-8")
    server_kind = str(getattr(args, "server_kind", "go")).strip().lower()
    if server_kind == "python":
        command = [
            sys.executable,
            "-m",
            "piv_cli.main",
            "serve",
            str(csv_path),
            "--port",
            str(port),
            "--no-open",
        ]
        if getattr(args, "model", None):
            command.extend(["--model", str(Path(args.model))])
        cwd = str(Path(__file__).resolve().parents[1])
    else:
        if server_exe is None:
            raise ValueError("--server-exe is required for --server-kind go")
        command = [
            str(server_exe),
            "serve",
            str(csv_path),
            "--port",
            str(port),
            "--no-open",
        ]
        if getattr(args, "model", None):
            command.extend(["--model", str(Path(args.model))])
        cwd = str(server_exe.parent)

    try:
        proc = subprocess.Popen(
            command,
            cwd=cwd,
            stdout=stdout_handle,
            stderr=stderr_handle,
            text=True,
            env=env,
        )
    except Exception:
        stdout_handle.close()
        stderr_handle.close()
        raise

    proc._codex_stdout_handle = stdout_handle  # type: ignore[attr-defined]
    proc._codex_stderr_handle = stderr_handle  # type: ignore[attr-defined]
    return proc


def _stop_server(proc: subprocess.Popen[str] | None) -> None:
    if proc is None:
        return
    try:
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)
    finally:
        for attr_name in ("_codex_stdout_handle", "_codex_stderr_handle"):
            handle = getattr(proc, attr_name, None)
            if handle is not None:
                try:
                    handle.close()
                except Exception:
                    pass


def _run_worker(args: argparse.Namespace) -> int:
    _require_excel_com()
    pythoncom.CoInitialize()

    excel = None
    workbook = None
    server_proc = None
    modal_guard: _ExcelModalGuard | None = None
    records: list[RefreshPassRecord] = []
    server_log = Path(args.server_log)
    server_out_log = Path(args.server_out_log)
    port = int(args.port) if int(args.port) > 0 else _find_free_port()
    connect_port = int(args.connect_port) if int(args.connect_port) > 0 else port

    try:
        server_exe = Path(args.server_exe) if args.server_exe else None
        server_proc = _start_server(server_exe, Path(args.csv), port, server_log, server_out_log, args)
        if not _wait_for_server(port, timeout_seconds=float(args.server_start_timeout_seconds), use_tls=bool(getattr(args, "tls", 0))):
            raise RuntimeError(f"server did not start on 127.0.0.1:{port}")

        excel = win32com_client.DispatchEx("Excel.Application")
        excel.Visible = False
        excel.DisplayAlerts = False
        excel.Interactive = False
        if str(args.excel_render_mode).strip().lower() != "full":
            _apply_fast_excel_options(excel)
        modal_guard = _ExcelModalGuard(_excel_pid(excel))
        modal_guard.start()
        workbook = excel.Workbooks.Add()
        worksheet = workbook.Worksheets(1)
        connection = workbook.Connections.Add2(
            "PivExcelBenchmark",
            "",
            "OLEDB;"
            + _connection_string(
                connect_port,
                protocol_format=str(args.protocol_format),
                transport_compression=str(args.transport_compression),
                extra=str(args.connection_string_extra),
                use_tls=bool(getattr(args, "tls", 0)),
            ),
            str(args.cube),
            1,
        )
        pivot_cache = workbook.PivotCaches().Create(SourceType=2, SourceData=connection)
        pivot_table = pivot_cache.CreatePivotTable(
            TableDestination=worksheet.Range("A3"),
            TableName="ChicagoBenchmarkPivot",
        )
        _apply_fast_pivot_options(
            workbook,
            worksheet,
            pivot_cache,
            pivot_table,
            str(args.excel_render_mode),
        )
        if modal_guard.triggered:
            raise RuntimeError(modal_guard.message)
        configured_filter_fields = _configure_pivot_layout(
            pivot_table,
            str(args.cube),
            str(args.row_fields),
            str(args.column_fields),
            str(args.filter_fields),
            str(args.filter_selections),
            str(args.measures),
            str(args.measure_axis),
        )
        post_filter_fields_raw = str(getattr(args, "post_filter_fields", ""))
        if _parse_filter_fields(post_filter_fields_raw):
            _refresh_and_measure(excel, workbook, pivot_table, str(args.refresh_method))
            if modal_guard.triggered:
                raise RuntimeError(modal_guard.message)
            configured_filter_fields.extend(
                _add_page_filter_fields(
                    pivot_table,
                    str(args.cube),
                    post_filter_fields_raw,
                    str(args.filter_selections),
                )
            )
        inspected_filter_items: dict[str, list[str]] | None = None
        if bool(getattr(args, "inspect_filter_items", 0)):
            inspected_filter_items = _capture_filter_items(pivot_table, configured_filter_fields)
            print(f"filter_items={inspected_filter_items!r}", flush=True)

        log_offset = 0
        for warmup_index in range(1, int(args.warmups) + 1):
            log_offset = server_log.stat().st_size if server_log.exists() else 0
            warmup_ms, _shape, _last_row = _refresh_and_measure(excel, workbook, pivot_table, str(args.refresh_method))
            if modal_guard.triggered:
                raise RuntimeError(modal_guard.message)
            time.sleep(0.25)
            _window_text, log_offset = _read_log_delta(server_log, log_offset)
            print(f"warmup={warmup_index} excel_total_ms={warmup_ms:.1f}", flush=True)

        for pass_index in range(1, int(args.passes) + 1):
            log_offset = server_log.stat().st_size if server_log.exists() else 0
            excel_total_ms = _waited_refresh_ms(excel, workbook, pivot_table, str(args.refresh_method))
            validation_started = time.perf_counter()
            shape = _capture_table_shape(pivot_table)
            last_row = _capture_last_body_row(pivot_table)
            validation_ms = (time.perf_counter() - validation_started) * 1000.0
            if modal_guard.triggered:
                raise RuntimeError(modal_guard.message)
            time.sleep(0.25)
            window_text, log_offset = _read_log_delta(server_log, log_offset)
            summary = _summarize_refresh_window(window_text)
            excel_only_ms = excel_total_ms - summary.server_http_total_ms
            record = RefreshPassRecord(
                pass_index=pass_index,
                excel_total_ms=excel_total_ms,
                excel_only_ms=excel_only_ms,
                validation_ms=validation_ms,
                table_rows=shape[0],
                table_cols=shape[1],
                body_rows=shape[2],
                body_cols=shape[3],
                last_row_labels=last_row[0],
                last_row_values=last_row[1],
                server_working_set_bytes=_process_working_set_bytes(
                    server_proc.pid if server_proc is not None else None
                ),
                filter_items=inspected_filter_items,
                window=summary,
            )
            records.append(record)

            primary = summary.primary_native_request
            primary_text = "-"
            if primary is not None:
                primary_text = (
                    f"primary_native_http_total_ms={_fmt_ms(primary.http_total_ms)} "
                    f"render_ms={_fmt_ms(primary.render_ms)} bytes={primary.response_bytes} "
                    f"layout_ms={_fmt_ms(primary.layout_ms)} "
                    f"cell_eval_ms={_fmt_ms(primary.cell_eval_ms)} "
                    f"encode_or_buffer_ms={_fmt_ms(primary.encode_or_buffer_ms)} "
                    f"xpress_compress_ms={_fmt_ms(primary.xpress_compress_ms)} "
                    f"socket_write_ms={_fmt_ms(primary.socket_write_ms)} "
                    f"transport={primary.response_transport or '-'}"
                )
            print(
                f"pass={pass_index} excel_total_ms={excel_total_ms:.1f} "
                f"validation_ms={validation_ms:.1f} "
                f"server_http_total_ms={summary.server_http_total_ms:.1f} "
                f"excel_only_ms={excel_only_ms:.1f} "
                f"body_rows={shape[2]} body_cols={shape[3]} "
                f"last_row_labels={last_row[0]!r} "
                f"last_row_values={last_row[1]!r} "
                f"{primary_text}",
                flush=True,
            )

        payload = {
            "timing_scope": "refresh_and_async_wait_excluding_validation",
            "server_kind": str(args.server_kind),
            "server_exe": str(Path(args.server_exe)) if args.server_exe else "",
            "csv": str(Path(args.csv)),
            "port": port,
            "connect_port": connect_port,
            "cube": str(args.cube),
            "row_fields": _parse_row_fields(str(args.row_fields)),
            "column_fields": _parse_column_fields(str(args.column_fields)),
            "filter_fields": _parse_filter_fields(str(args.filter_fields)),
            "post_filter_fields": _parse_filter_fields(str(getattr(args, "post_filter_fields", ""))),
            "filter_selections": _parse_filter_selections(str(args.filter_selections)),
            "measures": _parse_measures(str(args.measures)),
            "measure_axis": str(args.measure_axis),
            "excel_render_mode": str(args.excel_render_mode),
            "refresh_method": str(args.refresh_method),
            "model": str(Path(args.model)) if args.model else "",
            "warmups": int(args.warmups),
            "passes": int(args.passes),
            "log_transport_headers": bool(args.log_transport_headers),
            "enable_response_sx": bool(args.enable_response_sx),
            "enable_response_xpress": bool(args.enable_response_xpress),
            "enable_binary_discover": bool(args.enable_binary_discover),
            "protocol_format": str(args.protocol_format),
            "transport_compression": str(args.transport_compression),
            "connection_string_extra": str(args.connection_string_extra),
            "execute_cache_size": int(args.execute_cache_size),
            "execute_stream_cache": bool(args.execute_stream_cache),
            "execute_cache_pin_base": bool(args.execute_cache_pin_base),
            "execute_prewarm_enabled": bool(args.execute_prewarm_enabled),
            "execute_initial_prewarm_enabled": bool(args.execute_initial_prewarm_enabled),
            "inspect_filter_items": bool(getattr(args, "inspect_filter_items", 0)),
            "filter_items": inspected_filter_items,
            "server_log": str(server_log),
            "server_out_log": str(server_out_log),
            "records": [asdict(record) for record in records],
        }
        Path(args.output_json).write_text(json.dumps(payload, indent=2), encoding="utf-8")
        print(f"wrote {args.output_json}", flush=True)
        return 0
    except Exception as exc:
        print(f"FAIL: {exc}", flush=True)
        traceback.print_exc()
        return 1
    finally:
        if modal_guard is not None:
            try:
                modal_guard.stop()
            except Exception:
                pass
        if workbook is not None:
            try:
                workbook.Close(SaveChanges=False)
            except Exception:
                pass
        if excel is not None:
            try:
                excel.Interactive = True
            except Exception:
                pass
            try:
                excel.Quit()
            except Exception:
                pass
        _stop_server(server_proc)
        try:
            pythoncom.CoUninitialize()
        except Exception:
            pass


def _run_supervised(args: argparse.Namespace) -> int:
    port = int(args.port) if int(args.port) > 0 else _find_free_port()
    connect_port = int(args.connect_port) if int(args.connect_port) > 0 else port
    before_excel = _list_excel_pids()
    worker_cmd = [
        sys.executable,
        os.path.abspath(__file__),
        "--worker",
        "--server-kind",
        str(args.server_kind),
        "--csv",
        str(Path(args.csv)),
        "--port",
        str(port),
        "--connect-port",
        str(connect_port),
        "--cube",
        str(args.cube),
        "--row-fields",
        str(args.row_fields),
        "--column-fields",
        str(args.column_fields),
        "--filter-fields",
        str(args.filter_fields),
        "--post-filter-fields",
        str(args.post_filter_fields),
        "--filter-selections",
        str(args.filter_selections),
        "--measures",
        str(args.measures),
        "--measure-axis",
        str(args.measure_axis),
        "--excel-render-mode",
        str(args.excel_render_mode),
        "--refresh-method",
        str(args.refresh_method),
        "--warmups",
        str(int(args.warmups)),
        "--passes",
        str(int(args.passes)),
        "--server-start-timeout-seconds",
        str(float(args.server_start_timeout_seconds)),
        "--log-transport-headers",
        str(int(args.log_transport_headers)),
        "--log-decoded-requests",
        str(int(getattr(args, "log_decoded_requests", 0))),
        "--enable-response-sx",
        str(int(args.enable_response_sx)),
        "--enable-response-xpress",
        str(int(args.enable_response_xpress)),
        "--enable-binary-discover",
        str(int(args.enable_binary_discover)),
        "--binary-all",
        str(int(getattr(args, "binary_all", 1))),
        "--protocol-format",
        str(args.protocol_format),
        "--transport-compression",
        str(args.transport_compression),
        "--connection-string-extra",
        str(args.connection_string_extra),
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
        "--inspect-filter-items",
        str(int(args.inspect_filter_items)),
        "--server-log",
        str(Path(args.server_log)),
        "--server-out-log",
        str(Path(args.server_out_log)),
        "--output-json",
        str(Path(args.output_json)),
        "--tls",
        str(int(getattr(args, "tls", 0))),
    ]
    if args.server_exe:
        worker_cmd.extend(["--server-exe", str(Path(args.server_exe))])
    if args.model:
        worker_cmd.extend(["--model", str(Path(args.model))])
    proc = subprocess.Popen(
        worker_cmd,
        cwd=os.path.dirname(os.path.dirname(__file__)),
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    try:
        stdout, stderr = proc.communicate(timeout=float(args.timeout_seconds))
    except subprocess.TimeoutExpired:
        proc.kill()
        try:
            stdout, stderr = proc.communicate(timeout=5)
        except Exception:
            stdout, stderr = "", ""
        after_excel = _list_excel_pids()
        _kill_excel_pids(after_excel - before_excel)
        if stdout:
            print(stdout, end="" if stdout.endswith("\n") else "\n")
        if stderr:
            print(stderr, end="" if stderr.endswith("\n") else "\n")
        print(f"FAIL: Excel benchmark timed out after {args.timeout_seconds}s", flush=True)
        return 1

    if stdout:
        print(stdout, end="" if stdout.endswith("\n") else "\n")
    if stderr:
        print(stderr, end="" if stderr.endswith("\n") else "\n")
    return int(proc.returncode or 0)


def _fmt_ms(value: float | None) -> str:
    if value is None:
        return "-"
    return f"{value:.1f}"


def main() -> None:
    parser = argparse.ArgumentParser(description="Benchmark Excel PivotTable refresh against piv.")
    parser.add_argument("--worker", action="store_true")
    parser.add_argument("--server-kind", choices=("go", "python"), default="go")
    parser.add_argument("--server-exe", type=Path)
    parser.add_argument("--csv", type=Path, required=True)
    parser.add_argument("--port", type=int, default=0)
    parser.add_argument("--connect-port", type=int, default=0)
    parser.add_argument("--cube", default="Chicago Crimes")
    parser.add_argument("--row-fields", default="Arrest,Beat,Block")
    parser.add_argument("--column-fields", default="")
    parser.add_argument("--filter-fields", default="")
    parser.add_argument("--post-filter-fields", default="")
    parser.add_argument("--filter-selections", default="")
    parser.add_argument("--measures", default="Row Count")
    parser.add_argument("--measure-axis", choices=("default", "rows", "columns"), default="default")
    parser.add_argument("--excel-render-mode", choices=("full", "fast", "minimal"), default="fast")
    parser.add_argument("--refresh-method", choices=("pivot-table", "pivot-cache", "workbook"), default="pivot-table")
    parser.add_argument("--model", type=Path)
    parser.add_argument("--warmups", type=int, default=1)
    parser.add_argument("--passes", type=int, default=2)
    parser.add_argument("--log-transport-headers", type=int, default=0)
    parser.add_argument("--log-decoded-requests", type=int, default=0)
    parser.add_argument("--enable-response-sx", type=int, default=1)
    parser.add_argument("--enable-response-xpress", type=int, default=1)
    parser.add_argument("--enable-binary-discover", type=int, default=0)
    parser.add_argument("--binary-all", type=int, default=1, help="Binary for ALL responses when NEGO=1 (Atoti-style)")
    parser.add_argument("--protocol-format", default="")
    parser.add_argument("--transport-compression", default="")
    parser.add_argument("--connection-string-extra", default="")
    parser.add_argument("--tls", type=int, default=0, help="Enable HTTPS with self-signed cert")
    parser.add_argument("--execute-cache-size", type=int, default=0)
    parser.add_argument("--execute-stream-cache", type=int, default=0)
    parser.add_argument("--execute-cache-pin-base", type=int, default=0)
    parser.add_argument("--execute-prewarm-enabled", type=int, default=0)
    parser.add_argument("--execute-initial-prewarm-enabled", type=int, default=0)
    parser.add_argument("--inspect-filter-items", type=int, default=0)
    parser.add_argument("--timeout-seconds", type=float, default=900.0)
    parser.add_argument("--server-start-timeout-seconds", type=float, default=120.0)
    parser.add_argument("--server-log", type=Path, required=True)
    parser.add_argument("--server-out-log", type=Path)
    parser.add_argument("--output-json", type=Path, required=True)
    args = parser.parse_args()

    if args.server_kind == "go" and args.server_exe is None:
        parser.error("--server-exe is required for --server-kind go")

    if args.server_out_log is None:
        suffix = ".out.log" if str(args.server_log).endswith(".err.log") else ".out.log"
        if str(args.server_log).endswith(".err.log"):
            args.server_out_log = Path(str(args.server_log).replace(".err.log", ".out.log"))
        else:
            args.server_out_log = Path(str(args.server_log) + suffix)

    if args.worker:
        raise SystemExit(_run_worker(args))
    raise SystemExit(_run_supervised(args))


if __name__ == "__main__":
    main()
