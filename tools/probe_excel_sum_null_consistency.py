"""Validate that all-null SUM groups stay blank across Excel layouts.

This Windows-only COM probe covers a regression where the same nullable numeric
measure behaved differently when a second dimension was added to columns. The
expected behavior is deliberately simple: if a group contains only null source
values for the selected SUM measure, Excel should render blank cells both with
and without the column-axis field.
"""

from __future__ import annotations

import argparse
import sys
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


def _row_values(worksheet: object, label: str, max_columns: int) -> list[object] | None:
    used = worksheet.UsedRange
    rows = int(used.Rows.Count)
    cols = min(int(used.Columns.Count), max_columns)
    for row in range(1, rows + 1):
        value = worksheet.Cells(row, 1).Value
        if value is None or str(value).strip() != label:
            continue
        return [worksheet.Cells(row, col).Value for col in range(1, cols + 1)]
    return None


def _assert_blank_measure_cells(label: str, values: list[object] | None, context: str) -> None:
    if values is None:
        raise RuntimeError(f"{label!r} was not rendered in {context}")
    non_blank = [value for value in values[1:] if value not in (None, "")]
    if non_blank:
        raise RuntimeError(f"{label!r} expected blank SUM cells in {context}, got {non_blank[:8]!r}")


def _run(args: argparse.Namespace) -> int:
    pythoncom.CoInitialize()
    excel = None
    workbook = None
    server_proc = None
    port = int(args.port) if int(args.port) > 0 else bench._find_free_port()
    try:
        server_proc = bench._start_server(
            Path(args.server_exe),
            Path(args.csv),
            port,
            Path(args.server_log),
            Path(args.server_out_log),
            _server_args(args),
        )
        if not bench._wait_for_server(port, timeout_seconds=float(args.server_start_timeout_seconds)):
            raise RuntimeError(f"server did not start on 127.0.0.1:{port}")

        excel = win32com_client.DispatchEx("Excel.Application")
        excel.Caption = "Piv SUM Null Consistency Probe"
        excel.Visible = bool(args.visible)
        excel.DisplayAlerts = False

        workbook = excel.Workbooks.Add()
        worksheet = workbook.Worksheets(1)
        connection = workbook.Connections.Add2(
            "PivSumNullConsistencyProbe",
            "",
            "OLEDB;" + bench._connection_string(port),
            str(args.cube),
            1,
        )
        pivot_cache = workbook.PivotCaches().Create(SourceType=2, SourceData=connection)
        pivot_table = pivot_cache.CreatePivotTable(
            TableDestination=worksheet.Range("A3"),
            TableName="PivSumNullConsistencyProbe",
        )
        bench._configure_pivot_layout(
            pivot_table,
            str(args.cube),
            str(args.row_field),
            str(args.column_field),
            "Data Limit",
            "Data Limit=Full data",
            str(args.measure),
            "default",
        )
        elapsed_ms, shape, _last_row = bench._refresh_and_measure(excel, workbook, pivot_table, "pivot-table")
        print(f"with_column_refresh_ms={elapsed_ms:.1f} shape={shape}", flush=True)
        for label in args.null_member:
            values = _row_values(worksheet, label, int(args.max_columns))
            print(f"with_column {label!r}: {values}", flush=True)
            _assert_blank_measure_cells(label, values, f"{args.column_field} column layout")

        cube_field = pivot_table.CubeFields.Item(bench._resolve_cube_field_name(pivot_table, bench._cube_field_candidates(str(args.cube), str(args.column_field))))
        cube_field.Orientation = 0
        elapsed_ms, shape, _last_row = bench._refresh_and_measure(excel, workbook, pivot_table, "pivot-table")
        print(f"without_column_refresh_ms={elapsed_ms:.1f} shape={shape}", flush=True)
        for label in args.null_member:
            values = _row_values(worksheet, label, int(args.max_columns))
            print(f"without_column {label!r}: {values}", flush=True)
            _assert_blank_measure_cells(label, values, "row-only layout")
        return 0
    finally:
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
    parser.add_argument("--row-field", default="Block")
    parser.add_argument("--column-field", default="Year")
    parser.add_argument("--measure", default="Community Area")
    parser.add_argument("--null-member", action="append", default=["0000X E 100 ST", "0000X E 100 PL", "0000X E 101 PL"])
    parser.add_argument("--max-columns", type=int, default=40)
    parser.add_argument("--visible", type=int, default=0)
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
