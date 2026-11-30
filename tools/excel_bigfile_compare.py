"""What happens to Excel with a big CSV: opened directly vs. through Piv.

Opens the CSV directly in a fresh hidden Excel instance and measures how long
Excel is blocked, its peak memory, and the size of the workbook you would
send a colleague. Then builds a Piv PivotTable on the same file (through a
running Piv service) in another fresh Excel instance and measures the same.

usage: uv run --python 3.11 --extra dev python tools/excel_bigfile_compare.py <big.csv> --field customer --measure revenue [--port 19840]
"""

import argparse
import json
import tempfile
import time
from pathlib import Path


def excel_memory_mb(excel) -> tuple[int, int]:
    import win32api
    import win32con
    import win32process

    _, pid = win32process.GetWindowThreadProcessId(excel.Hwnd)
    handle = win32api.OpenProcess(win32con.PROCESS_QUERY_INFORMATION | win32con.PROCESS_VM_READ, False, pid)
    info = win32process.GetProcessMemoryInfo(handle)
    return info["WorkingSetSize"] >> 20, info["PeakWorkingSetSize"] >> 20


def new_excel():
    import win32com.client as win32

    excel = win32.DispatchEx("Excel.Application")
    excel.Visible = False
    excel.DisplayAlerts = False
    return excel


def direct_open(csv: Path, out: Path) -> dict:
    excel = new_excel()
    try:
        started = time.perf_counter()
        book = excel.Workbooks.Open(str(csv))
        opened_s = time.perf_counter() - started
        rows = int(book.Worksheets(1).UsedRange.Rows.Count)
        current, peak = excel_memory_mb(excel)
        target = out / "direct.xlsx"
        started = time.perf_counter()
        book.SaveAs(str(target), FileFormat=51)
        save_s = time.perf_counter() - started
        book.Close(False)
        return {"mode": "open CSV directly", "blocked_s": round(opened_s, 1), "rows_loaded": rows,
                "excel_memory_mb": current, "excel_peak_mb": peak,
                "workbook_mb": round(target.stat().st_size / 2**20, 1), "save_s": round(save_s, 1)}
    finally:
        excel.Quit()


def through_piv(csv: Path, out: Path, port: int, field: str, measure: str) -> dict:
    excel = new_excel()
    try:
        conn_str = (
            "OLEDB;Provider=MSOLAP.8;Persist Security Info=True;"
            f"Data Source=http://127.0.0.1:{port}/xmla;Initial Catalog=piv;Cube={csv};"
            "MDX Compatibility=1;Safety Options=2;MDX Missing Member Mode=Error;"
        )
        started = time.perf_counter()
        book = excel.Workbooks.Add()
        conn = book.Connections.Add2("Piv", "", conn_str, str(csv), 1)
        cache = book.PivotCaches().Create(SourceType=2, SourceData=conn)
        pt = cache.CreatePivotTable(TableDestination=book.Worksheets(1).Range("A3"), TableName="PivBig")
        fields = pt.CubeFields
        names = [str(fields.Item(i).Name) for i in range(1, int(fields.Count) + 1)]
        row_field = next(n for n in names if n.lower().endswith(f".[{field.lower()}]"))
        pt.ManualUpdate = True
        fields.Item(row_field).Orientation = 1
        pt.AddDataField(fields.Item(f"[Measures].[{measure}]"), measure)
        pt.ManualUpdate = False
        pt.RefreshTable()
        excel.CalculateUntilAsyncQueriesDone()
        ready_s = time.perf_counter() - started
        body_rows = int(pt.TableRange1.Rows.Count)
        current, peak = excel_memory_mb(excel)
        target = out / "piv.xlsx"
        book.SaveAs(str(target), FileFormat=51)
        book.Close(False)
        return {"mode": "pivot through Piv", "blocked_s": round(ready_s, 1), "pivot_rows": body_rows,
                "excel_memory_mb": current, "excel_peak_mb": peak,
                "workbook_mb": round(target.stat().st_size / 2**20, 3)}
    finally:
        excel.Quit()


def main() -> None:
    import pythoncom

    parser = argparse.ArgumentParser()
    parser.add_argument("csv", type=Path)
    parser.add_argument("--field", required=True)
    parser.add_argument("--measure", required=True)
    parser.add_argument("--port", type=int, default=19840)
    args = parser.parse_args()
    csv = args.csv.resolve()
    out = Path(tempfile.mkdtemp(prefix="piv-bigfile-"))
    pythoncom.CoInitialize()
    try:
        results = [
            {"file_mb": round(csv.stat().st_size / 2**20)},
            through_piv(csv, out, args.port, args.field, args.measure),
            direct_open(csv, out),
        ]
    finally:
        pythoncom.CoUninitialize()
    for r in results:
        print(json.dumps(r))


if __name__ == "__main__":
    main()
