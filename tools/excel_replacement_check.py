"""Excel check: replacing a CSV behind a saved Piv connection.

Builds a PivotTable through real Excel against a running Piv service, rewrites
the same CSV path with different data (immediately, inside the old 1-second
timestamp tolerance), refreshes, and checks that Excel shows only the new
file's members and grand total. Then saves, reopens, refreshes, and checks
again.

usage: uv run --python 3.11 --extra dev python tools/excel_replacement_check.py [--port 19840]
"""

import argparse
import tempfile
import time
from pathlib import Path


def write_fixture(path: Path, prefix: str, groups: int) -> int:
    rows = ["Bucket,Amount"]
    for g in range(groups):
        for r in range(g + 1):
            rows.append(f"{prefix}{g:04d},{(g * 13 + r * 7) % 41 - 20}")
    path.write_text("\n".join(rows) + "\n", encoding="utf-8")
    return len(rows) - 1


def connection_string(port: int, source: Path) -> str:
    return (
        "OLEDB;Provider=MSOLAP.8;Persist Security Info=True;"
        f"Data Source=http://127.0.0.1:{port}/xmla;Initial Catalog=piv;Cube={source};"
        "MDX Compatibility=1;Safety Options=2;MDX Missing Member Mode=Error;"
    )


def read_pivot(pt) -> tuple[list[str], str]:
    body = pt.TableRange1
    labels, total = [], ""
    for i in range(1, int(body.Rows.Count) + 1):
        label = str(body.Cells(i, 1).Value or "")
        value = body.Cells(i, 2).Value
        if label.startswith(("A-", "B-")):
            labels.append(label)
        if label.lower().startswith("grand total"):
            total = str(int(value)) if value is not None else ""
    return labels, total


def main() -> None:
    import pythoncom
    import win32com.client as win32

    parser = argparse.ArgumentParser()
    parser.add_argument("--port", type=int, default=19840)
    args = parser.parse_args()
    work = Path(tempfile.mkdtemp(prefix="piv-replace-"))
    source = work / "sales.csv"
    rows_a = write_fixture(source, "A-", 30)

    pythoncom.CoInitialize()
    excel = win32.DispatchEx("Excel.Application")
    excel.Visible = False
    excel.DisplayAlerts = False
    book_path = work / "replace.xlsx"
    try:
        book = excel.Workbooks.Add()
        conn = book.Connections.Add2("PivReplace", "", connection_string(args.port, source), str(source), 1)
        cache = book.PivotCaches().Create(SourceType=2, SourceData=conn)
        pt = cache.CreatePivotTable(TableDestination=book.Worksheets(1).Range("A3"), TableName="PivReplace")
        fields = pt.CubeFields
        bucket = next(fields.Item(i).Name for i in range(1, int(fields.Count) + 1) if str(fields.Item(i).Name).endswith(".[Bucket]"))
        pt.ManualUpdate = True
        fields.Item(bucket).Orientation = 1
        pt.AddDataField(fields.Item("[Measures].[Row Count]"), "Rows")
        pt.ManualUpdate = False
        pt.RefreshTable()
        excel.CalculateUntilAsyncQueriesDone()
        labels, total = read_pivot(pt)
        assert total == str(rows_a) and labels and all(l.startswith("A-") for l in labels), (total, labels[:3])
        print(f"A: {len(labels)} members, grand total {total}")

        rows_b = write_fixture(source, "B-", 34)  # same path, immediately
        started = time.perf_counter()
        book.RefreshAll()
        excel.CalculateUntilAsyncQueriesDone()
        refresh_ms = (time.perf_counter() - started) * 1000
        labels, total = read_pivot(pt)
        assert total == str(rows_b) and labels and all(l.startswith("B-") for l in labels), (total, labels[:3])
        print(f"B after in-place rewrite: {len(labels)} members, grand total {total}, refresh {refresh_ms:.0f} ms")

        book.SaveAs(str(book_path))
        book.Close(False)
        book = excel.Workbooks.Open(str(book_path))
        book.RefreshAll()
        excel.CalculateUntilAsyncQueriesDone()
        labels, total = read_pivot(book.Worksheets(1).PivotTables(1))
        assert total == str(rows_b) and all(l.startswith("B-") for l in labels), (total, labels[:3])
        print(f"B after save/reopen/refresh: {len(labels)} members, grand total {total}")
        book.Close(False)
        print("excel-replacement-ok")
    finally:
        excel.Quit()
        pythoncom.CoUninitialize()


if __name__ == "__main__":
    main()
