"""
Automated Excel PivotTable test via win32com.

This script:
1. Starts the piv server in background
2. Creates an Excel PivotTable connected to it via XMLA/MSOLAP
3. Drags a dimension field to trigger the drilldown query
4. Checks for the null-in-rowset error
5. Reports success/failure

Usage:
    python tests/test_excel_win32com.py

Requires: pywin32, Excel installed, piv installed in dev mode.
"""
import argparse
import subprocess
import sys
import time
import os
import socket
import threading
import urllib.request
import pytest


def check_win32com():
    try:
        import win32com.client  # noqa: F401
        return True
    except ImportError:
        return False


def wait_for_server(port=8080, timeout=20):
    """Poll until the server responds or timeout."""
    url = f"http://localhost:{port}/xmla"
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            # POST an empty body — the server will return something (even an error)
            req = urllib.request.Request(url, data=b"", method="POST")
            req.add_header("Content-Type", "text/xml")
            urllib.request.urlopen(req, timeout=3)
            return True
        except urllib.error.HTTPError:
            # Any HTTP response (even 4xx/5xx) means the server is up
            return True
        except Exception:
            time.sleep(1)
    return False


def start_server(port=8080):
    """Start piv serve in background, return the process."""
    csv_path = os.path.join(os.path.dirname(__file__), "sample_sales.csv")
    csv_path = os.path.abspath(csv_path)
    proc = subprocess.Popen(
        [sys.executable, "-m", "piv_cli.main", "serve", csv_path,
         "--port", str(port), "--no-open"],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        cwd=os.path.dirname(os.path.dirname(__file__)),
    )
    # Wait for the server to be ready
    if not wait_for_server(port, timeout=15):
        if proc.poll() is not None:
            stderr = proc.stderr.read().decode()
            print(f"  Server exited early. stderr:\n{stderr}")
        else:
            print("  Server did not respond in time (15s).")
            proc.terminate()
        return None
    print(f"  Server ready on port {port}")
    return proc


def find_free_port():
    """Pick an ephemeral TCP port."""
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def _excel_pid(excel_app) -> int | None:
    try:
        import win32process
    except Exception:
        return None
    try:
        hwnd = int(excel_app.Hwnd)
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

    def _cb(hwnd, _):
        nonlocal hit
        if hit is not None:
            return False
        try:
            _tid, pid = win32process.GetWindowThreadProcessId(hwnd)
        except Exception:
            return True
        try:
            title = (win32gui.GetWindowText(hwnd) or "").strip()
        except Exception:
            return True
        if not title:
            return True
        lower = title.lower()
        if any(needle in lower for needle in needles):
            if excel_pid and int(pid) != int(excel_pid):
                # Keep scanning to prefer the dialog owned by this Excel instance.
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

    # Fallback: detect the dialog globally even if it isn't owned by Excel PID.
    # Some systems host this wizard in a separate process.
    def _cb_any(hwnd, _):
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
    """Watch for hidden Excel modal dialogs and fail fast."""

    def __init__(self, excel_pid: int | None, *, poll_seconds: float = 0.25):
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
                "Headless COM run cannot continue without manual input."
            )
            try:
                import win32con
                import win32gui

                # Ask the dialog to close first.
                win32gui.PostMessage(hwnd, win32con.WM_CLOSE, 0, 0)
            except Exception:
                pass
            try:
                # Ensure blocked COM call is interrupted so test fails quickly.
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


def _run_pivot_table(port=8080) -> bool:
    """Create an Excel PivotTable and test drilldown."""
    import win32com.client
    import pythoncom

    pythoncom.CoInitialize()

    excel = None
    server_proc = None
    modal_guard: _ExcelModalGuard | None = None
    try:
        # Start server
        print("[1/6] Starting piv server...")
        server_proc = start_server(port)
        if server_proc is None and port == 8080:
            alt_port = find_free_port()
            print(f"  Retrying on free port {alt_port}...")
            server_proc = start_server(alt_port)
            if server_proc is not None:
                port = alt_port
        if server_proc is None:
            print("FAIL: Could not start server")
            return False

        print("[2/6] Launching Excel (headless)...")
        # DispatchEx creates an isolated instance so existing UI dialogs
        # in another Excel process don't break the headless check.
        excel = win32com.client.DispatchEx("Excel.Application")
        excel.Visible = False
        excel.DisplayAlerts = False
        excel.Interactive = False
        modal_guard = _ExcelModalGuard(_excel_pid(excel))
        modal_guard.start()

        wb = excel.Workbooks.Add()
        ws = wb.ActiveSheet

        # OLAP connection string for MSOLAP
        # Full set of properties that Excel normally generates for OLAP connections
        # so the MSOLAP provider has all it needs and doesn't pop a dialog.
        conn_str = (
            f"Provider=MSOLAP.8;"
            f"Persist Security Info=True;"
            f"Data Source=http://localhost:{port}/xmla;"
            f"Initial Catalog=auto;"
            f"MDX Compatibility=1;"
            f"Safety Options=2;"
            f"MDX Missing Member Mode=Error;"
            f"Update Isolation Level=2;"
        )

        print("[3/6] Creating WorkbookConnection + PivotTable...")
        wbc = wb.Connections.Add2(
            "PivConn",      # Name
            "",             # Description
            f"OLEDB;{conn_str}",  # ConnectionString
            "Sample Sales", # CommandText
            1,              # lCmdtype: xlCmdCube
        )
        # Use the OLE DB connection as source for PivotCache
        pc = wb.PivotCaches().Create(
            SourceType=2,          # xlExternal
            SourceData=wbc,
        )

        print("[4/6] Creating PivotTable...")
        pt = pc.CreatePivotTable(
            TableDestination=ws.Range("A3"),
            TableName="TestPivot",
        )
        if modal_guard and modal_guard.triggered:
            print(f"\nFAIL: {modal_guard.message}")
            wb.Close(SaveChanges=False)
            return False

        print("[5/6] Adding measure + dimension fields (triggers drilldown)...")
        # For OLAP PivotTables, use CubeFields (PivotFields is often empty/non-addressable).
        # The auto-inferred model uses flat [CubeName].[column] names, not hierarchies.
        cube_fields = pt.CubeFields
        cube_fields.Item("[Sample Sales].[city]").Orientation = 1       # xlRowField
        cube_fields.Item("[Sample Sales].[country]").Orientation = 1    # xlRowField
        cube_fields.Item("[Measures].[Row Count]").Orientation = 4      # xlDataField

        time.sleep(2)

        print("[6/6] Reading PivotTable data...")
        body = pt.DataBodyRange
        sample_val = None
        non_null_count = 0
        if body is not None:
            for r in range(1, body.Rows.Count + 1):
                for c in range(1, body.Columns.Count + 1):
                    cell_val = body.Cells(r, c).Value
                    if cell_val is not None:
                        non_null_count += 1
                        if sample_val is None:
                            sample_val = cell_val
        print(f"  DataBodyRange: {body.Address if body is not None else None}")
        print(f"  First non-null data value: {sample_val}")
        print(f"  Non-null value count: {non_null_count}")

        if sample_val is None:
            print("FAIL: PivotTable rendered but returned no data values")
            wb.Close(SaveChanges=False)
            return False

        print("  PivotTable has data and did not raise XMLA rowset errors")
        wb.Close(SaveChanges=False)
        return True

    except Exception as e:
        if modal_guard and modal_guard.triggered:
            print(f"\nFAIL: {modal_guard.message}")
            return False
        err_msg = str(e).lower()
        if "null values" in err_msg or "rowset store" in err_msg:
            print(f"\nFAIL: The null-in-rowset error STILL occurs:\n  {e}")
            return False
        elif "pivot" in err_msg or "ole" in err_msg or "msolap" in err_msg:
            print(f"\nFAIL: Excel/MSOLAP error:\n  {e}")
            return False
        else:
            print(f"\nERROR (possibly unrelated):\n  {e}")
            return False
    finally:
        if modal_guard:
            try:
                modal_guard.stop()
            except Exception:
                pass
        if excel:
            try:
                excel.Interactive = True
            except Exception:
                pass
            try:
                excel.Quit()
            except Exception:
                pass
        if server_proc:
            server_proc.terminate()
            try:
                server_proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                server_proc.kill()
        try:
            pythoncom.CoUninitialize()
        except Exception:
            pass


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
        parts = [p.strip().strip('"') for p in line.split('","')]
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


def _run_pivot_table_supervised(port=8080, timeout_seconds=75) -> bool:
    """Run COM flow in a worker process so hangs can be timed out reliably."""
    worker_cmd = [sys.executable, os.path.abspath(__file__), "--worker", "--port", str(port)]
    before_excel = _list_excel_pids()
    proc = subprocess.Popen(
        worker_cmd,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        cwd=os.path.dirname(os.path.dirname(__file__)),
    )
    try:
        stdout, stderr = proc.communicate(timeout=timeout_seconds)
    except subprocess.TimeoutExpired:
        found = _find_analysis_services_dialog(None)
        modal_note = ""
        if found:
            hwnd, title, modal_pid = found
            modal_note = f" Detected blocking modal: '{title}' (pid={modal_pid})."
            try:
                import win32con
                import win32gui

                win32gui.PostMessage(hwnd, win32con.WM_CLOSE, 0, 0)
            except Exception:
                pass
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
        print(
            f"\nFAIL: Excel COM worker timed out after {timeout_seconds}s."
            f"{modal_note} This usually means Excel is waiting on a hidden UI dialog."
        )
        return False

    if stdout:
        print(stdout, end="" if stdout.endswith("\n") else "\n")
    if stderr:
        print(stderr, end="" if stderr.endswith("\n") else "\n")
    return proc.returncode == 0


@pytest.mark.excel_com
def test_pivot_table():
    assert _run_pivot_table_supervised(), "Excel COM pivot table flow failed"


def main():
    parser = argparse.ArgumentParser(add_help=False)
    parser.add_argument("--worker", action="store_true")
    parser.add_argument("--port", type=int, default=8080)
    args, _unknown = parser.parse_known_args()

    if args.worker:
        # Worker mode: run COM flow once and return only success/failure code.
        ok = _run_pivot_table(port=args.port)
        sys.exit(0 if ok else 1)

    if not check_win32com():
        print("SKIP: pywin32 not installed. Install with: uv run --python 3.11 --extra dev python -m pytest tests -q")
        sys.exit(0)

    print("=" * 60)
    print("  Excel PivotTable — Null Rowset Store Test")
    print("=" * 60)
    print()

    success = _run_pivot_table_supervised(port=args.port)

    print()
    print("=" * 60)
    if success:
        print("  RESULT: PASS")
    else:
        print("  RESULT: FAIL")
    print("=" * 60)
    sys.exit(0 if success else 1)


if __name__ == "__main__":
    main()
