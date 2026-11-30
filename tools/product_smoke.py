"""Windows product smoke test for the Piv v1 tray flow.

This is intentionally small and uses a temp copy of the CSV so it can mutate the
source mtime without touching checked-in fixtures.
"""

from __future__ import annotations

import argparse
import re
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path


def wait_for_health(port: int, proc: subprocess.Popen[object], timeout: float = 30.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        if proc.poll() is not None:
            raise RuntimeError(f"piv tray exited early with code {proc.returncode}")
        try:
            with urllib.request.urlopen(f"http://127.0.0.1:{port}/health", timeout=1) as response:
                if b"ok" in response.read():
                    return
        except Exception:
            time.sleep(0.25)
    raise RuntimeError(f"piv tray did not become healthy on port {port}")


def resolve_cube_field(pt: object, candidates: list[str]) -> str:
    cube_fields = pt.CubeFields
    names = [str(cube_fields.Item(i).Name) for i in range(1, int(cube_fields.Count) + 1)]
    by_lower = {name.lower(): name for name in names}
    for candidate in candidates:
        hit = by_lower.get(candidate.lower())
        if hit:
            return hit
    raise RuntimeError(f"missing cube field. looked_for={candidates} sample={names[:30]}")


def connection_string(port: int, source: Path) -> str:
    return (
        "Provider=MSOLAP.8;"
        "Persist Security Info=True;"
        f"Data Source=http://127.0.0.1:{port}/xmla;"
        "Initial Catalog=piv;"
        f"Cube={source};"
        "MDX Compatibility=1;"
        "Safety Options=2;"
        "MDX Missing Member Mode=Error;"
    )


def run_excel_flow(exe: Path, source: Path, port: int) -> None:
    import pythoncom
    import win32com.client as win32

    pythoncom.CoInitialize()
    excel = None
    workbook = None
    saved_workbook = source.with_suffix(".xlsx")
    try:
        excel = win32.DispatchEx("Excel.Application")
        excel.Visible = False
        excel.DisplayAlerts = False
        excel.Interactive = False

        workbook = excel.Workbooks.Add()
        worksheet = workbook.Worksheets(1)
        connection = workbook.Connections.Add2(
            "PivProductSmoke",
            "",
            "OLEDB;" + connection_string(port, source),
            str(source),
            1,
        )
        pivot_cache = workbook.PivotCaches().Create(SourceType=2, SourceData=connection)
        pivot_table = pivot_cache.CreatePivotTable(
            TableDestination=worksheet.Range("A3"),
            TableName="PivProductSmokePivot",
        )
        cube_fields = pivot_table.CubeFields
        row_field = resolve_cube_field(
            pivot_table,
            [
                # Current model: one source-table field group named after the file.
                f"[{source.stem.replace('_', ' ').title()}].[product_category]",
                # Older layouts with detected hierarchies or path-named cubes.
                "[Product].[Category]",
                "[Product].[product_category].[product_category]",
                f"[{source}].[product_category].[product_category]",
            ],
        )
        measure = resolve_cube_field(pivot_table, ["[Measures].[Row Count]"])
        pivot_table.ManualUpdate = True
        cube_fields.Item(row_field).Orientation = 1
        cube_fields.Item(row_field).Position = 1
        pivot_table.AddDataField(cube_fields.Item(measure), "Row Count")
        pivot_table.ManualUpdate = False
        if not pivot_table.RefreshTable():
            raise RuntimeError("initial PivotTable refresh returned false")

        workbook.SaveAs(str(saved_workbook))
        workbook.Close(False)
        workbook = None

        workbook = excel.Workbooks.Open(str(saved_workbook))
        workbook.RefreshAll()
        excel.CalculateUntilAsyncQueriesDone()

        with source.open("a", encoding="utf-8") as f:
            f.write("\nSmoke Category,Smoke Subcategory,Smoke Product,US,West,Seattle,1,smoke-1,1,2026-01-01,1,0")
        time.sleep(1.1)
        workbook.RefreshAll()
        excel.CalculateUntilAsyncQueriesDone()
    finally:
        try:
            if workbook is not None:
                workbook.Close(False)
        except Exception:
            pass
        try:
            if excel is not None:
                excel.Quit()
        except Exception:
            pass
        pythoncom.CoUninitialize()


def main() -> int:
    parser = argparse.ArgumentParser(description="Piv v1 Windows product smoke")
    parser.add_argument("--exe", type=Path, required=True)
    parser.add_argument("--csv", type=Path, required=True)
    parser.add_argument("--port", type=int, default=19855)
    args = parser.parse_args()

    exe = args.exe.resolve()
    csv = args.csv.resolve()
    if not exe.exists():
        raise SystemExit(f"missing exe: {exe}")
    if not csv.exists():
        raise SystemExit(f"missing csv: {csv}")

    with tempfile.TemporaryDirectory(prefix="piv-product-smoke-") as tmp_dir:
        work_csv = Path(tmp_dir) / "sample_sales.csv"
        shutil.copy2(csv, work_csv)

        odc = subprocess.check_output(
            [str(exe), "open", str(work_csv), "--port", str(args.port), "--no-open"],
            text=True,
        )
        match = re.search(r"ODC file:\s*(.+)", odc)
        if not match:
            raise RuntimeError(f"could not find ODC path in output: {odc!r}")
        odc_text = Path(match.group(1).strip()).read_text(encoding="utf-8")
        if str(work_csv) not in odc_text:
            raise RuntimeError("ODC does not contain source CSV path")

        proc = subprocess.Popen([str(exe), "tray", "--port", str(args.port)])
        try:
            wait_for_health(args.port, proc)
            run_excel_flow(exe, work_csv, args.port)
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    proc.kill()

    print("product-smoke-ok")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
