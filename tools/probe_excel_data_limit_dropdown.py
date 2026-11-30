"""Exercise Excel's Data Limit page-filter dropdown against a Piv server.

This is a Windows-only regression probe for a failure mode that normal PivotItem
COM enumeration does not hit: Excel opens the page-field dropdown by sending
Native Execute member-list and cChildren probes. The probe creates a PivotTable,
sets Data Limit to one or more values, opens the dropdown after each value, and
prints the relevant Data Limit XMLA requests found in the server log.
"""

from __future__ import annotations

import argparse
import re
import sys
import time
from pathlib import Path
from types import SimpleNamespace

try:
    import pythoncom
    import win32com.client as win32com_client
except Exception as exc:  # pragma: no cover - Windows-only tool
    raise RuntimeError("This probe requires Excel COM automation on Windows") from exc

try:
    from tools import benchmark_excel_refresh as bench
except Exception:
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
    from tools import benchmark_excel_refresh as bench  # type: ignore[no-redef]


_DATA_LIMIT_LINE_RE = re.compile(
    r"XMLA decoded request .*?(?:<Statement>(?P<statement>.*?)</Statement>|<RequestType>(?P<request_type>.*?)</RequestType>)",
    re.DOTALL,
)


def _server_args(args: argparse.Namespace) -> SimpleNamespace:
    return SimpleNamespace(
        log_transport_headers=1,
        log_decoded_requests=1,
        enable_response_sx=args.enable_response_sx,
        enable_response_xpress=args.enable_response_xpress,
        enable_binary_discover=0,
        binary_all=args.binary_all,
        execute_cache_size=0,
        execute_stream_cache=1,
        execute_cache_pin_base=0,
        execute_prewarm_enabled=0,
        execute_initial_prewarm_enabled=0,
        tls=0,
        server_kind="go",
        model=args.model,
    )


def _interesting_log_lines(text: str) -> list[str]:
    out: list[str] = []
    for match in _DATA_LIMIT_LINE_RE.finditer(text):
        statement = (match.group("statement") or "").replace("&amp;", "&")
        request_type = match.group("request_type") or ""
        compact = " ".join((statement or request_type).split())
        if "Data Limit" in compact or "MDSCHEMA_MEMBERS" in compact:
            out.append(compact)
    return out


def _assert_selection_requests_seen(log_text: str, selections: list[str]) -> None:
    missing: list[str] = []
    for selection in selections:
        if selection.lower() == "all":
            needles = [
                "[Data Limit].[Data Limit].[All]",
                "[Data Limit].[Data Limit].[(All)]",
            ]
        else:
            escaped = selection.replace("&", "&amp;")
            needles = [
                f"[Data Limit].[Data Limit].&[{selection}]",
                f"[Data Limit].[Data Limit].&amp;[{escaped}]",
            ]
        if not any(needle in log_text for needle in needles):
            missing.append(selection)
    if missing:
        raise RuntimeError(f"missing Data Limit selection XMLA requests for: {', '.join(missing)}")


def _open_dropdown(excel: object, worksheet: object, cell_address: str, wait_seconds: float) -> None:
    excel.Visible = True
    excel.Interactive = True
    excel.ScreenUpdating = True
    _activate_excel_window(excel)
    worksheet.Activate()
    worksheet.Range(cell_address).Select()
    try:
        excel.SendKeys("%{DOWN}", False)
    except Exception:
        shell = win32com_client.Dispatch("WScript.Shell")
        _activate_excel_window(excel)
        shell.SendKeys("%{DOWN}")
    time.sleep(wait_seconds)


def _close_dropdown(excel: object) -> None:
    try:
        excel.SendKeys("{ESC}", False)
    except Exception:
        shell = win32com_client.Dispatch("WScript.Shell")
        shell.SendKeys("{ESC}")


def _window_text(hwnd: int) -> str:
    try:
        import win32gui

        return win32gui.GetWindowText(hwnd)
    except Exception:
        return ""


def _window_class(hwnd: int) -> str:
    try:
        import win32gui

        return win32gui.GetClassName(hwnd)
    except Exception:
        return ""


def _window_rect(hwnd: int) -> tuple[int, int, int, int]:
    try:
        import win32gui

        left, top, right, bottom = win32gui.GetWindowRect(hwnd)
        return int(left), int(top), int(right), int(bottom)
    except Exception:
        return (0, 0, 0, 0)


def _collect_window_texts(root_hwnd: int, max_depth: int = 8) -> list[tuple[int, int, str, str, tuple[int, int, int, int]]]:
    import win32gui

    out: list[tuple[int, int, str, str, tuple[int, int, int, int]]] = []
    seen: set[int] = set()

    def walk(hwnd: int, depth: int) -> None:
        if hwnd in seen or depth > max_depth:
            return
        seen.add(hwnd)
        text = _window_text(hwnd)
        cls = _window_class(hwnd)
        rect = _window_rect(hwnd)
        if text or cls:
            out.append((hwnd, depth, cls, text, rect))

        def enum_child(child: int, _param: object) -> bool:
            walk(child, depth + 1)
            return True

        try:
            win32gui.EnumChildWindows(hwnd, enum_child, None)
        except Exception:
            pass

    walk(root_hwnd, 0)
    return out


def _visible_top_level_windows() -> list[int]:
    import win32gui

    windows: list[int] = []

    def enum(hwnd: int, _param: object) -> bool:
        if win32gui.IsWindowVisible(hwnd):
            windows.append(hwnd)
        return True

    win32gui.EnumWindows(enum, None)
    return windows


def _dropdown_candidate_windows(excel_hwnd: int) -> list[int]:
    excel_rect = _window_rect(excel_hwnd) if excel_hwnd else (0, 0, 0, 0)
    excel_left, excel_top, excel_right, excel_bottom = excel_rect
    candidates: list[int] = []
    for hwnd in _visible_top_level_windows():
        if hwnd == excel_hwnd:
            continue
        left, top, right, bottom = _window_rect(hwnd)
        width = max(0, right - left)
        height = max(0, bottom - top)
        if width <= 0 or height <= 0:
            continue
        horizontally_overlaps = left < excel_right and right > excel_left
        vertically_overlaps = top < excel_bottom and bottom > excel_top
        if horizontally_overlaps and vertically_overlaps:
            candidates.append(hwnd)
    return candidates


def _dump_dropdown_windows(excel_hwnd: int) -> str:
    lines: list[str] = []
    for hwnd in _dropdown_candidate_windows(excel_hwnd):
        lines.append(
            f"HWND={hwnd} class={_window_class(hwnd)!r} text={_window_text(hwnd)!r} rect={_window_rect(hwnd)!r}"
        )
        for child_hwnd, depth, cls, text, rect in _collect_window_texts(hwnd):
            if child_hwnd == hwnd:
                continue
            indent = "  " * depth
            lines.append(f"{indent}HWND={child_hwnd} class={cls!r} text={text!r} rect={rect!r}")
    return "\n".join(lines)


def _activate_excel_window(excel: object) -> None:
    try:
        import win32con
        import win32gui

        hwnd = int(getattr(excel, "Hwnd"))
        if hwnd:
            win32gui.ShowWindow(hwnd, win32con.SW_RESTORE)
            win32gui.SetForegroundWindow(hwnd)
            time.sleep(0.1)
            return
    except Exception:
        pass
    try:
        shell = win32com_client.Dispatch("WScript.Shell")
        caption = str(getattr(excel, "Caption"))
        if caption:
            shell.AppActivate(caption)
    except Exception:
        pass


def _assert_excel_responsive(excel_hwnd: int, context: str) -> None:
    try:
        import win32con
        import win32gui

        if not excel_hwnd:
            return
        result = win32gui.SendMessageTimeout(excel_hwnd, win32con.WM_NULL, 0, 0, win32con.SMTO_ABORTIFHUNG, 1000)
        if result in (0, None) or (isinstance(result, tuple) and result and result[0] == 0):
            raise RuntimeError(f"Excel window did not answer WM_NULL while {context}")
    except Exception as exc:
        raise RuntimeError(f"Excel stopped responding while {context}") from exc


def _refresh_and_wait(excel: object, workbook: object, pivot_table: object, max_refresh_ms: float) -> float:
    elapsed_ms, _shape, _last_row = bench._refresh_and_measure(
        excel,
        workbook,
        pivot_table,
        "pivot-table",
    )
    if max_refresh_ms > 0 and elapsed_ms > max_refresh_ms:
        raise RuntimeError(
            f"PivotTable refresh took {elapsed_ms:.1f} ms, exceeding the "
            f"{max_refresh_ms:.1f} ms Data Limit regression threshold"
        )
    return elapsed_ms


def _assert_data_limit_filter(pivot_table: object, configured_filter_fields: list[tuple[str, str]]) -> None:
    if not any(raw.strip().lower() == "data limit" for raw, _resolved in configured_filter_fields):
        raise RuntimeError(f"Data Limit page field was not configured: {configured_filter_fields!r}")
    pivot_fields = getattr(pivot_table, "PivotFields")()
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
                by_name[value.strip().lower()] = field
    field = by_name.get("data limit")
    if field is None:
        raise RuntimeError("Data Limit page field was configured but is not visible in PivotFields")
    for attr in ("Name", "Caption", "SourceName"):
        try:
            value = str(getattr(field, attr))
        except Exception:
            continue
        if value.strip().lower() == "data limit":
            return
    raise RuntimeError(f"unexpected Data Limit page field object: {bench._describe_com_object(field, ('Name', 'Caption', 'SourceName'))}")


def _run(args: argparse.Namespace) -> int:
    pythoncom.CoInitialize()
    excel = None
    workbook = None
    server_proc = None
    modal_guard = None
    server_log = Path(args.server_log)
    server_out_log = Path(args.server_out_log)
    port = int(args.port) if int(args.port) > 0 else bench._find_free_port()
    try:
        server_proc = bench._start_server(
            Path(args.server_exe),
            Path(args.csv),
            port,
            server_log,
            server_out_log,
            _server_args(args),
        )
        if not bench._wait_for_server(port, timeout_seconds=float(args.server_start_timeout_seconds)):
            raise RuntimeError(f"server did not start on 127.0.0.1:{port}")

        excel = win32com_client.DispatchEx("Excel.Application")
        excel.Caption = "Piv Data Limit Dropdown Probe"
        excel.Visible = bool(args.open_dropdown)
        excel.DisplayAlerts = False
        excel.Interactive = True
        excel_hwnd = int(getattr(excel, "Hwnd", 0) or 0)
        modal_guard = bench._ExcelModalGuard(bench._excel_pid(excel))
        modal_guard.start()

        workbook = excel.Workbooks.Add()
        worksheet = workbook.Worksheets(1)
        connection = workbook.Connections.Add2(
            "PivDataLimitDropdownProbe",
            "",
            "OLEDB;" + bench._connection_string(port),
            str(args.cube),
            1,
        )
        pivot_cache = workbook.PivotCaches().Create(SourceType=2, SourceData=connection)
        pivot_table = pivot_cache.CreatePivotTable(
            TableDestination=worksheet.Range("A3"),
            TableName="PivDataLimitDropdownProbe",
        )
        initial_filter_fields = "" if bool(args.add_data_limit_after_first_refresh) else "Data Limit"
        configured_filter_fields = bench._configure_pivot_layout(
            pivot_table,
            str(args.cube),
            str(args.row_fields),
            str(args.column_fields),
            initial_filter_fields,
            "",
            str(args.measures),
            str(args.measure_axis),
        )
        if modal_guard.triggered:
            raise RuntimeError(modal_guard.message)
        print("initial_refresh applying", flush=True)
        initial_ms = _refresh_and_wait(excel, workbook, pivot_table, float(args.max_refresh_ms))
        print(f"initial_refresh_ms={initial_ms:.1f}", flush=True)
        if modal_guard.triggered:
            raise RuntimeError(modal_guard.message)

        if bool(args.add_data_limit_after_first_refresh):
            print("adding_data_limit_filter", flush=True)
            added_fields = bench._add_page_filter_fields(
                pivot_table,
                str(args.cube),
                "Data Limit",
                "",
            )
            configured_filter_fields.extend(added_fields)
            if modal_guard.triggered:
                raise RuntimeError(modal_guard.message)
        _assert_data_limit_filter(pivot_table, configured_filter_fields)

        log_offset = server_log.stat().st_size if server_log.exists() else 0
        selections = [part.strip() for part in str(args.selections).split(",") if part.strip()]
        validation_log_start = log_offset
        for index, selection in enumerate(selections, start=1):
            print(f"selection={index}:{selection} applying", flush=True)
            bench._apply_filter_selections(
                pivot_table,
                [("Data Limit", "[Data Limit].[Data Limit]")],
                {"data limit": selection},
            )
            refresh_ms = _refresh_and_wait(excel, workbook, pivot_table, float(args.max_refresh_ms))
            print(f"selection={index}:{selection} refresh_ms={refresh_ms:.1f}", flush=True)
            if modal_guard.triggered:
                raise RuntimeError(modal_guard.message)
            time.sleep(0.25)
            if bool(args.open_dropdown):
                print(f"selection={index}:{selection} opening_dropdown", flush=True)
                _open_dropdown(excel, worksheet, str(args.dropdown_cell), float(args.dropdown_wait_seconds))
                _assert_excel_responsive(excel_hwnd, "opening the Data Limit page-filter dropdown")
                if bool(args.dump_dropdown_windows):
                    print(_dump_dropdown_windows(excel_hwnd), flush=True)
                if modal_guard.triggered:
                    raise RuntimeError(modal_guard.message)
                window_text, log_offset = bench._read_log_delta(server_log, log_offset)
                interesting = _interesting_log_lines(window_text)
                print(f"selection={index}:{selection} dropdown_requests={len(interesting)}", flush=True)
                for line in interesting[-12:]:
                    print(line, flush=True)
                _close_dropdown(excel)
                time.sleep(0.25)
            else:
                print(f"selection={index}:{selection} dropdown_skipped", flush=True)

        validation_log_text, _ = bench._read_log_delta(server_log, validation_log_start)
        _assert_selection_requests_seen(validation_log_text, selections)
        print("selection_requests_verified=1", flush=True)

        return 0
    finally:
        if modal_guard is not None:
            modal_guard.stop()
        if workbook is not None:
            try:
                workbook.Close(False)
            except Exception:
                pass
        if excel is not None:
            try:
                excel.Quit()
            except Exception:
                pass
        bench._stop_server(server_proc)
        pythoncom.CoUninitialize()


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--server-exe", type=Path, required=True)
    parser.add_argument("--csv", type=Path, required=True)
    parser.add_argument("--cube", default="Chicago Crimes")
    parser.add_argument("--row-fields", default="Case Number,Arrest")
    parser.add_argument("--column-fields", default="")
    parser.add_argument("--measures", default="Row Count,Latitude")
    parser.add_argument("--measure-axis", default="default")
    parser.add_argument("--selections", default="All,Top 2000,Top 1000,Top 2000,All")
    parser.add_argument("--dropdown-cell", default="B1")
    parser.add_argument("--dropdown-wait-seconds", type=float, default=4.0)
    parser.add_argument("--open-dropdown", type=int, default=1)
    parser.add_argument("--dump-dropdown-windows", type=int, default=0)
    parser.add_argument("--max-refresh-ms", type=float, default=15000.0)
    parser.add_argument("--add-data-limit-after-first-refresh", type=int, default=1)
    parser.add_argument("--port", type=int, default=0)
    parser.add_argument("--model", type=Path)
    parser.add_argument("--server-start-timeout-seconds", type=float, default=120.0)
    parser.add_argument("--enable-response-sx", type=int, default=1)
    parser.add_argument("--enable-response-xpress", type=int, default=1)
    parser.add_argument("--binary-all", type=int, default=1)
    parser.add_argument("--server-log", type=Path, required=True)
    parser.add_argument("--server-out-log", type=Path)
    args = parser.parse_args()
    if args.server_out_log is None:
        args.server_out_log = Path(str(args.server_log).replace(".err.log", ".out.log"))
    return _run(args)


if __name__ == "__main__":
    raise SystemExit(main())
