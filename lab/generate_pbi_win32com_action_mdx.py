"""
Generate MDX query corpus from automated Excel Pivot actions against live Power BI.

Workflow:
1) Detect active local Power BI AS port.
2) Resolve active Power BI FlightRecorder trace for that port.
3) Snapshot trace MDX occurrences, drive Excel Pivot actions via win32com.
4) Re-read trace and keep only newly emitted MDX occurrences.
5) Save the first N MDX statements (default 300) to JSON + MDX files.

Usage:
  uv run --python 3.11 python lab/generate_pbi_win32com_action_mdx.py --actions 300
"""

from __future__ import annotations

import argparse
from collections import Counter
import datetime as dt
import json
import os
import random
import re
import signal
import socket
import subprocess
import sys
import time
from pathlib import Path
from typing import Any, Callable

try:
    import pythoncom
except Exception:  # pragma: no cover - optional Windows dependency
    pythoncom = None

try:
    import win32com.client as win32com_client
except Exception:  # pragma: no cover - optional Windows dependency
    win32com_client = None

try:
    from pywintypes import com_error
except Exception:  # pragma: no cover - optional Windows dependency
    class com_error(Exception):
        pass

try:
    from find_pbi_port import find_latest_powerbi_port
    from compare_trace_mdx import _extract_mdx_occurrences, _latest_trace_path, _trace_path_for_port
except Exception:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    from find_pbi_port import find_latest_powerbi_port  # type: ignore[no-redef]
    from compare_trace_mdx import (  # type: ignore[no-redef]
        _extract_mdx_occurrences,
        _latest_trace_path,
        _trace_path_for_port,
    )


# Excel enums used by automation
XL_HIDDEN = 0
XL_ROW = 1
XL_COLUMN = 2
XL_PAGE = 3
XL_DATA = 4

XL_ASC = 1
XL_DESC = 2

XL_COMPACT_ROW = 0
XL_TABULAR_ROW = 1
XL_OUTLINE_ROW = 2

SUBTOTALS_OFF = (False,) * 12
SUBTOTALS_AUTO = (True,) + (False,) * 11


def _log(message: str) -> None:
    ts = dt.datetime.now().strftime("%H:%M:%S")
    print(f"[{ts}] {message}", flush=True)


def _utc_now() -> str:
    return dt.datetime.now(dt.timezone.utc).replace(microsecond=0).isoformat().replace("+00:00", "Z")


def _wait_for_port(host: str, port: int, timeout_seconds: float) -> bool:
    deadline = time.time() + max(0.0, timeout_seconds)
    while time.time() < deadline:
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
            sock.settimeout(0.5)
            try:
                sock.connect((host, port))
                return True
            except Exception:
                time.sleep(0.2)
    return False


def _list_recording_dirs(root: Path, session_label: str) -> list[Path]:
    if not root.exists():
        return []
    out = []
    for d in root.iterdir():
        if not d.is_dir():
            continue
        if session_label in d.name:
            out.append(d)
    return sorted(out, key=lambda p: p.stat().st_mtime)


def _start_proxy(
    repo_root: Path,
    *,
    pbi_port: int,
    listen_port: int,
    session_label: str,
) -> tuple[subprocess.Popen[str], Path]:
    recordings_root = repo_root / "lab" / "recordings"
    before = _list_recording_dirs(recordings_root, session_label)

    cmd = [
        sys.executable,
        str(repo_root / "lab" / "tcp_proxy.py"),
        "--target-port",
        str(pbi_port),
        "--listen-port",
        str(listen_port),
        "--session",
        session_label,
        "--force-text-xml",
        "--connection-idle-timeout-seconds",
        "0",
        "--max-runtime-seconds",
        "0",
    ]

    creationflags = 0
    if os.name == "nt":
        creationflags = subprocess.CREATE_NEW_PROCESS_GROUP  # type: ignore[attr-defined]

    proc = subprocess.Popen(
        cmd,
        cwd=str(repo_root),
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        encoding="utf-8",
        errors="replace",
        creationflags=creationflags,
    )

    if not _wait_for_port("127.0.0.1", listen_port, timeout_seconds=20.0):
        raise RuntimeError(f"Proxy did not open 127.0.0.1:{listen_port} in time.")

    # Keep a startup snapshot so we can find the exact new session directory later.
    marker = repo_root / "lab" / f".proxy_{session_label}_before.json"
    marker.write_text(json.dumps({"before": [d.name for d in before]}, indent=2), encoding="utf-8")
    return proc, marker


def _stop_proxy(proc: subprocess.Popen[str], timeout_seconds: float = 8.0) -> None:
    if proc.poll() is not None:
        return
    try:
        if os.name == "nt":
            proc.send_signal(signal.CTRL_BREAK_EVENT)
        else:
            proc.terminate()
    except Exception:
        pass
    try:
        proc.wait(timeout=timeout_seconds)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=3.0)


def _resolve_session_dir(repo_root: Path, session_label: str, marker_file: Path) -> Path:
    recordings_root = repo_root / "lab" / "recordings"
    before_names: set[str] = set()
    if marker_file.exists():
        try:
            payload = json.loads(marker_file.read_text(encoding="utf-8"))
            before_names = set(payload.get("before", []))
        except Exception:
            before_names = set()
        try:
            marker_file.unlink()
        except Exception:
            pass

    candidates = _list_recording_dirs(recordings_root, session_label)
    new_dirs = [d for d in candidates if d.name not in before_names]
    if new_dirs:
        return new_dirs[-1]
    if candidates:
        return candidates[-1]
    raise RuntimeError(f"No recording directory found for session label {session_label!r}.")


def _refresh(excel: Any, pt: Any, settle_seconds: float = 0.15) -> None:
    try:
        pt.RefreshTable()
    except Exception:
        pass
    try:
        excel.CalculateUntilAsyncQueriesDone()
    except Exception:
        pass
    time.sleep(max(0.0, settle_seconds))


def _cube_field_names(pt: Any) -> list[str]:
    out: list[str] = []
    for i in range(1, int(pt.CubeFields.Count) + 1):
        try:
            out.append(str(pt.CubeFields.Item(i).Name))
        except Exception:
            continue
    return out


def _cube_fields_by_orientation(pt: Any, orientation: int) -> list[str]:
    out: list[str] = []
    for i in range(1, int(pt.CubeFields.Count) + 1):
        try:
            cf = pt.CubeFields.Item(i)
            if int(cf.Orientation) == orientation:
                out.append(str(cf.Name))
        except Exception:
            continue
    return out


def _pivot_field_prefix(pivot_field_name: str) -> str | None:
    # Example: [financials].[Country].[Country] -> [financials].[Country]
    idx = pivot_field_name.rfind(".[")
    if idx <= 0:
        return None
    return pivot_field_name[:idx]


def _pick(seq: list[Any], rnd: random.Random) -> Any | None:
    if not seq:
        return None
    return seq[rnd.randrange(len(seq))]


def _toggle_bool(value: Any) -> bool:
    return not bool(value)


def _resolve_trace_path_for_port(pbi_port: int) -> Path:
    trace_path = _trace_path_for_port(int(pbi_port)) or _latest_trace_path()
    if not trace_path.exists():
        raise RuntimeError(f"Flight recorder trace not found: {trace_path}")
    return trace_path


def _extract_trace_mdx_occurrences(trace_path: Path) -> list[str]:
    return list(_extract_mdx_occurrences(trace_path))


def _slice_new_occurrences(before: list[str], after: list[str]) -> list[str]:
    if not before:
        return after
    if len(after) >= len(before) and after[: len(before)] == before:
        return after[len(before) :]
    # Fallback: keep only trailing occurrences not already in the same order.
    # This handles trace rollover/rotation without silently returning nothing.
    max_prefix = min(len(before), len(after))
    prefix_len = 0
    for i in range(max_prefix, -1, -1):
        if before[-i:] == after[:i]:
            prefix_len = i
            break
    return after[prefix_len:]


_MEMBER_KEY_RE = re.compile(r"&\[[^\]]+\]")
_NUMERIC_TOKEN_RE = re.compile(r"\b[+-]?(?:\d+(?:\.\d+)?(?:E[+-]?\d+)?)\b", flags=re.IGNORECASE)
_CIM_MEASURE_RE = re.compile(r"\[CIM[^\]]*\]", flags=re.IGNORECASE)


def _normalize_query(query: str) -> str:
    return " ".join((query or "").split())


def _mdx_feature_flags(query: str) -> set[str]:
    u = _normalize_query(query).upper()
    out: set[str] = set()
    if u.startswith("WITH "):
        out.add("with_clause")
    if " WHERE " in u:
        out.add("where")
    if "NON EMPTY" in u:
        out.add("non_empty")
    if "DRILLDOWN" in u:
        out.add("drilldown")
    if "CROSSJOIN" in u:
        out.add("crossjoin")
    if ".ALLMEMBERS" in u:
        out.add("all_members")
    if ".MEMBERS" in u:
        out.add("members")
    if "GENERATE(" in u:
        out.add("generate")
    if "WITH MEMBER" in u:
        out.add("calc_member")
    if "WITH MEASURE" in u:
        out.add("calc_measure")
    if "FROM (SELECT" in u:
        out.add("subselect")
    if "DIMENSION PROPERTIES" in u:
        out.add("properties")
    return out


def _mdx_signature(query: str) -> str:
    u = _normalize_query(query).upper()
    u = _MEMBER_KEY_RE.sub("&[*]", u)
    u = _CIM_MEASURE_RE.sub("[CIM]", u)
    u = _NUMERIC_TOKEN_RE.sub("N", u)
    return u


def _feature_counts(queries: list[str]) -> Counter[str]:
    c: Counter[str] = Counter()
    for q in queries:
        for feature in _mdx_feature_flags(q):
            c[feature] += 1
    return c


def _select_diverse_queries(mdx_occurrences: list[str], target: int) -> dict[str, Any]:
    normalized = [_normalize_query(q) for q in mdx_occurrences if _normalize_query(q)]
    if not normalized:
        return {
            "queries": [],
            "unique_query_count": 0,
            "unique_signature_count": 0,
            "feature_counts_selected": {},
            "feature_counts_pool": {},
        }

    sig_counts: Counter[str] = Counter(_mdx_signature(q) for q in normalized)

    rep_by_sig: dict[str, dict[str, Any]] = {}
    for idx, q in enumerate(normalized):
        sig = _mdx_signature(q)
        if sig in rep_by_sig:
            continue
        rep_by_sig[sig] = {
            "idx": idx,
            "query": q,
            "sig": sig,
            "features": _mdx_feature_flags(q),
            "sig_count": int(sig_counts[sig]),
        }

    candidates = list(rep_by_sig.values())
    selected_rep: list[dict[str, Any]] = []
    covered_features: set[str] = set()
    max_unique = min(max(1, int(target)), len(candidates))

    # Greedy coverage: maximize unseen feature families first, then prefer
    # rarer query signatures.
    while candidates and len(selected_rep) < max_unique:
        best = max(
            candidates,
            key=lambda item: (
                len(set(item["features"]) - covered_features),
                -int(item["sig_count"]),
                len(set(item["features"])),
                -int(item["idx"]),
            ),
        )
        selected_rep.append(best)
        covered_features.update(set(best["features"]))
        candidates = [c for c in candidates if c["sig"] != best["sig"]]

    selected_queries = [str(item["query"]) for item in selected_rep]
    selected_set = set(selected_queries)
    if len(selected_queries) < int(target):
        tail = [
            {"idx": idx, "query": q, "sig_count": int(sig_counts[_mdx_signature(q)]), "features": _mdx_feature_flags(q)}
            for idx, q in enumerate(normalized)
            if q not in selected_set
        ]
        tail.sort(key=lambda item: (item["sig_count"], -len(item["features"]), item["idx"]))
        for item in tail:
            selected_queries.append(str(item["query"]))
            if len(selected_queries) >= int(target):
                break

    return {
        "queries": selected_queries[: int(target)],
        "unique_query_count": len(set(normalized)),
        "unique_signature_count": len(sig_counts),
        "feature_counts_selected": dict(_feature_counts(selected_queries[: int(target)])),
        "feature_counts_pool": dict(_feature_counts(normalized)),
    }


def _default_feature_quotas(target_queries: int) -> dict[str, int]:
    t = max(1, int(target_queries))
    return {
        "with_clause": max(1, t // 60),
        "calc_measure": max(1, t // 60),
        "calc_member": max(1, t // 100),
        "subselect": max(1, t // 80),
        "generate": max(1, t // 120),
        "crossjoin": max(6, t // 15),
        "drilldown": max(6, t // 15),
        "where": max(4, t // 20),
    }


def _missing_feature_quotas(feature_counts: dict[str, int], quotas: dict[str, int]) -> dict[str, int]:
    missing: dict[str, int] = {}
    for feature, required in quotas.items():
        have = int(feature_counts.get(feature, 0))
        if have < int(required):
            missing[feature] = int(required) - have
    return missing


def _save_outputs(
    *,
    out_json: Path,
    out_mdx: Path,
    out_actions: Path,
    pbi_port: int,
    trace_path: Path,
    actions_requested: int,
    actions_succeeded: int,
    attempts: int,
    action_log: list[dict[str, Any]],
    mdx_all: list[str],
    mdx_saved: list[str],
    diversity_summary: dict[str, Any] | None = None,
) -> None:
    out_json.parent.mkdir(parents=True, exist_ok=True)
    payload = {
        "generated_at_utc": _utc_now(),
        "pbi_port": pbi_port,
        "trace_path": str(trace_path),
        "mdx_source": "powerbi_flightrecorder",
        "actions_requested": actions_requested,
        "actions_succeeded": actions_succeeded,
        "action_attempts": attempts,
        "mdx_extracted_total": len(mdx_all),
        "queries_saved": len(mdx_saved),
        "diversity": diversity_summary or {},
        "queries": [{"index": i, "mdx": q, "occurrences_total": 1} for i, q in enumerate(mdx_saved)],
    }
    out_json.write_text(json.dumps(payload, indent=2, ensure_ascii=True) + "\n", encoding="utf-8")

    lines: list[str] = []
    for i, q in enumerate(mdx_saved):
        lines.append(f"-- query_index={i}")
        lines.append(q)
        lines.append("")
    out_mdx.write_text("\n".join(lines).rstrip() + "\n", encoding="utf-8")

    actions_payload = {
        "generated_at_utc": _utc_now(),
        "actions_requested": actions_requested,
        "actions_succeeded": actions_succeeded,
        "action_attempts": attempts,
        "actions": action_log,
    }
    out_actions.write_text(json.dumps(actions_payload, indent=2, ensure_ascii=True) + "\n", encoding="utf-8")


def _require_excel_com() -> None:
    if pythoncom is None or win32com_client is None:
        raise RuntimeError("Excel COM automation requires pythoncom and win32com.client")

def _run_excel_actions(
    *,
    pbi_port: int,
    actions_target: int,
    seed: int,
    progress_every: int,
    heartbeat_seconds: float,
    focus_missing_features: dict[str, int] | None = None,
) -> tuple[int, int, list[dict[str, Any]]]:
    _require_excel_com()
    rnd = random.Random(seed)
    action_log: list[dict[str, Any]] = []

    excel = None
    pythoncom.CoInitialize()
    try:
        _log("[actions] launching Excel COM instance...")
        excel = win32com_client.DispatchEx("Excel.Application")
        excel.Visible = False
        excel.DisplayAlerts = False

        wb = excel.Workbooks.Add()
        ws = wb.ActiveSheet
        conn_str = f"Provider=MSOLAP;Data Source=localhost:{pbi_port};"
        wbc = wb.Connections.Add2("PbiWin32ComConn", "", f"OLEDB;{conn_str}", "Model", 1)
        pt = wb.PivotCaches().Create(SourceType=2, SourceData=wbc).CreatePivotTable(
            TableDestination=ws.Range("A3"),
            TableName="PbiActionPivot",
        )
        _log("[actions] workbook + pivot created")

        cube_names = _cube_field_names(pt)
        dim_fields = [n for n in cube_names if not n.startswith("[Measures].")]
        measure_fields = [n for n in cube_names if n.startswith("[Measures].")]
        if not measure_fields:
            raise RuntimeError("No measure field exposed by cube fields.")
        base_measure = measure_fields[0]
        _log(
            f"[actions] discovered fields: dimensions={len(dim_fields)} measures={len(measure_fields)} base_measure={base_measure}"
        )

        # Seed a valid base layout.
        if dim_fields:
            pt.CubeFields.Item(dim_fields[0]).Orientation = XL_ROW
        if len(dim_fields) > 1:
            pt.CubeFields.Item(dim_fields[1]).Orientation = XL_COLUMN
        pt.CubeFields.Item(base_measure).Orientation = XL_DATA
        _refresh(excel, pt)
        _log("[actions] base layout applied")

        # Lazy member cache per hierarchy. We populate only when a filter
        # action actually needs members for a specific field.
        member_cache: dict[str, list[str]] = {}
        _log("[actions] member cache mode: lazy (on-demand)")

        calc_member_seq = 0

        def record(action: str, ok: bool, detail: str = "") -> None:
            action_log.append({"ts_utc": _utc_now(), "action": action, "ok": ok, "detail": detail})

        def cached_members_for_field(field_name: str) -> list[str]:
            if field_name in member_cache:
                return member_cache[field_name]
            started = time.time()
            vals: list[str] = []
            try:
                cf = pt.CubeFields.Item(field_name)
                original_orientation = int(cf.Orientation)
                changed_orientation = original_orientation != XL_ROW
                if changed_orientation:
                    cf.Orientation = XL_ROW
                _refresh(excel, pt)

                target_rf = None
                for i in range(1, int(pt.RowFields.Count) + 1):
                    cand = pt.RowFields.Item(i)
                    if str(cand.Name).startswith(field_name + "."):
                        target_rf = cand
                        break
                if target_rf is not None:
                    max_items = min(int(target_rf.PivotItems().Count), 25)
                    for i in range(1, max_items + 1):
                        nm = str(target_rf.PivotItems(i).Name)
                        if ".&[" in nm:
                            vals.append(nm)

                if changed_orientation:
                    cf.Orientation = original_orientation
                    _refresh(excel, pt)
            except Exception:
                vals = []

            member_cache[field_name] = vals
            elapsed = time.time() - started
            _log(
                f"[cache] field={field_name} members={len(vals)} elapsed={elapsed:.1f}s cached_total={len(member_cache)}"
            )
            return vals

        def action_add_to_axis(target_axis: int) -> bool:
            placed = set(_cube_fields_by_orientation(pt, target_axis))
            candidates = [f for f in dim_fields if f not in placed]
            field = _pick(candidates, rnd)
            if not field:
                return False
            pt.CubeFields.Item(field).Orientation = target_axis
            return True

        def action_remove_from_axis(target_axis: int) -> bool:
            placed = _cube_fields_by_orientation(pt, target_axis)
            field = _pick(placed, rnd)
            if not field:
                return False
            pt.CubeFields.Item(field).Orientation = XL_HIDDEN
            return True

        def action_move_axis(axis_name: str) -> bool:
            if axis_name == "row":
                coll = pt.RowFields
            elif axis_name == "col":
                coll = pt.ColumnFields
            else:
                coll = pt.PageFields
            count = int(coll.Count)
            if count < 2:
                return False
            src_idx = rnd.randint(1, count)
            dst_idx = rnd.randint(1, count)
            if src_idx == dst_idx:
                dst_idx = 1 if src_idx != 1 else count
            coll.Item(src_idx).Position = dst_idx
            return True

        def action_switch_axis(src: int, dst: int) -> bool:
            placed = _cube_fields_by_orientation(pt, src)
            field = _pick(placed, rnd)
            if not field:
                return False
            pt.CubeFields.Item(field).Orientation = dst
            return True

        def action_measure_add() -> bool:
            pt.CubeFields.Item(base_measure).Orientation = XL_DATA
            return True

        def action_measure_remove() -> bool:
            pt.CubeFields.Item(base_measure).Orientation = XL_HIDDEN
            return True

        def action_values_axis() -> bool:
            if int(pt.DataFields.Count) <= 0:
                return False
            target = XL_ROW if int(pt.DataPivotField.Orientation) != XL_ROW else XL_COLUMN
            pt.DataPivotField.Orientation = target
            return True

        def action_layout() -> bool:
            layout = _pick([XL_COMPACT_ROW, XL_TABULAR_ROW, XL_OUTLINE_ROW], rnd)
            if layout is None:
                return False
            pt.RowAxisLayout(layout)
            return True

        def action_sort(axis: str, order: int) -> bool:
            if int(pt.DataFields.Count) <= 0:
                return False
            data_name = str(pt.DataFields.Item(1).Name)
            coll = pt.RowFields if axis == "row" else pt.ColumnFields
            if int(coll.Count) <= 0:
                return False
            pf = coll.Item(rnd.randint(1, int(coll.Count)))
            pf.AutoSort(order, data_name)
            return True

        def action_subtotals(axis: str, mode: str) -> bool:
            coll = pt.RowFields if axis == "row" else pt.ColumnFields
            if int(coll.Count) <= 0:
                return False
            pf = coll.Item(rnd.randint(1, int(coll.Count)))
            pf.Subtotals = SUBTOTALS_OFF if mode == "off" else SUBTOTALS_AUTO
            return True

        def action_toggle_grand_rows() -> bool:
            pt.RowGrand = _toggle_bool(pt.RowGrand)
            return True

        def action_toggle_grand_cols() -> bool:
            pt.ColumnGrand = _toggle_bool(pt.ColumnGrand)
            return True

        def action_expand_rows_surrogate() -> bool:
            placed = set(_cube_fields_by_orientation(pt, XL_ROW))
            candidates = [f for f in dim_fields if f not in placed]
            field = _pick(candidates, rnd)
            if not field:
                return False
            pt.CubeFields.Item(field).Orientation = XL_ROW
            return True

        def action_collapse_rows_surrogate() -> bool:
            placed = _cube_fields_by_orientation(pt, XL_ROW)
            if len(placed) <= 1:
                return False
            pt.CubeFields.Item(placed[-1]).Orientation = XL_HIDDEN
            return True

        def action_expand_cols_surrogate() -> bool:
            placed = set(_cube_fields_by_orientation(pt, XL_COLUMN))
            candidates = [f for f in dim_fields if f not in placed]
            field = _pick(candidates, rnd)
            if not field:
                return False
            pt.CubeFields.Item(field).Orientation = XL_COLUMN
            return True

        def action_collapse_cols_surrogate() -> bool:
            placed = _cube_fields_by_orientation(pt, XL_COLUMN)
            if len(placed) <= 1:
                return False
            pt.CubeFields.Item(placed[-1]).Orientation = XL_HIDDEN
            return True

        def action_page_next_item() -> bool:
            if int(pt.PageFields.Count) <= 0:
                return False
            pf = pt.PageFields.Item(rnd.randint(1, int(pt.PageFields.Count)))
            pf_prefix = _pivot_field_prefix(str(pf.Name))
            if not pf_prefix:
                return False
            members = cached_members_for_field(pf_prefix)
            if len(members) <= 1:
                return False
            try:
                cur = str(pf.CurrentPageName)
            except Exception:
                cur = members[0]
            idx = members.index(cur) if cur in members else 0
            pf.CurrentPageName = members[(idx + 1) % len(members)]
            return True

        def action_page_clear_filters() -> bool:
            if int(pt.PageFields.Count) <= 0:
                return False
            pf = pt.PageFields.Item(rnd.randint(1, int(pt.PageFields.Count)))
            pf.ClearAllFilters()
            return True

        def action_filter_row_visible() -> bool:
            if int(pt.RowFields.Count) <= 0:
                return False
            rf = pt.RowFields.Item(rnd.randint(1, int(pt.RowFields.Count)))
            prefix = _pivot_field_prefix(str(rf.Name))
            if not prefix:
                return False
            members = cached_members_for_field(prefix)
            if not members:
                return False
            target = _pick(members, rnd)
            if not target:
                return False
            rf.VisibleItemsList = [target]
            return True

        def action_filter_col_visible() -> bool:
            if int(pt.ColumnFields.Count) <= 0:
                return False
            cf = pt.ColumnFields.Item(rnd.randint(1, int(pt.ColumnFields.Count)))
            prefix = _pivot_field_prefix(str(cf.Name))
            if not prefix:
                return False
            members = cached_members_for_field(prefix)
            if not members:
                return False
            target = _pick(members, rnd)
            if not target:
                return False
            cf.VisibleItemsList = [target]
            return True

        def action_filter_page_member() -> bool:
            if int(pt.PageFields.Count) <= 0:
                return False
            pf = pt.PageFields.Item(rnd.randint(1, int(pt.PageFields.Count)))
            prefix = _pivot_field_prefix(str(pf.Name))
            if not prefix:
                return False
            members = cached_members_for_field(prefix)
            if not members:
                return False
            target = _pick(members, rnd)
            if not target:
                return False
            pf.CurrentPageName = target
            return True

        def action_filter_hidden_field_via_page() -> bool:
            hidden = _cube_fields_by_orientation(pt, XL_HIDDEN)
            hidden_dims = [h for h in hidden if not h.startswith("[Measures].")]
            field = _pick(hidden_dims, rnd)
            if not field:
                return False
            members = cached_members_for_field(field)
            if not members:
                return False
            pt.CubeFields.Item(field).Orientation = XL_PAGE
            _refresh(excel, pt)
            pf = pt.PageFields.Item(int(pt.PageFields.Count))
            pf.CurrentPageName = members[rnd.randrange(len(members))]
            return True

        def action_clear_row_or_col_filters() -> bool:
            candidates: list[Any] = []
            for i in range(1, int(pt.RowFields.Count) + 1):
                candidates.append(pt.RowFields.Item(i))
            for i in range(1, int(pt.ColumnFields.Count) + 1):
                candidates.append(pt.ColumnFields.Item(i))
            field = _pick(candidates, rnd)
            if field is None:
                return False
            field.ClearAllFilters()
            return True

        def action_add_calc_member(kind: str) -> bool:
            nonlocal calc_member_seq
            calc_member_seq += 1
            name = f"CALC_{kind}_{calc_member_seq:03d}"
            if kind == "avg":
                formula = "AVG(EXISTING [financials].[Country].[Country].Members, [Measures].[__Default measure])"
            elif kind == "cnt":
                formula = "COUNT(EXISTING [financials].[Country].[Country].Members)"
            else:
                formula = "[Measures].[__Default measure] * 2"
            pt.CalculatedMembers.Add(name, formula)
            return True

        def action_remove_calc_member() -> bool:
            cm = pt.CalculatedMembers
            count = int(cm.Count)
            if count <= 0:
                return False
            victim = cm.Item(rnd.randint(1, count))
            victim.Delete()
            return True

        action_map: dict[str, Callable[[], bool]] = {
            "add_row": lambda: action_add_to_axis(XL_ROW),
            "add_col": lambda: action_add_to_axis(XL_COLUMN),
            "add_filter": lambda: action_add_to_axis(XL_PAGE),
            "remove_row": lambda: action_remove_from_axis(XL_ROW),
            "remove_col": lambda: action_remove_from_axis(XL_COLUMN),
            "remove_filter": lambda: action_remove_from_axis(XL_PAGE),
            "move_row": lambda: action_move_axis("row"),
            "move_col": lambda: action_move_axis("col"),
            "move_filter": lambda: action_move_axis("filter"),
            "row_to_col": lambda: action_switch_axis(XL_ROW, XL_COLUMN),
            "col_to_row": lambda: action_switch_axis(XL_COLUMN, XL_ROW),
            "row_to_filter": lambda: action_switch_axis(XL_ROW, XL_PAGE),
            "filter_to_row": lambda: action_switch_axis(XL_PAGE, XL_ROW),
            "filter_to_col": lambda: action_switch_axis(XL_PAGE, XL_COLUMN),
            "add_measure": action_measure_add,
            "remove_measure": action_measure_remove,
            "values_axis_toggle": action_values_axis,
            "layout_change": action_layout,
            "sort_row_asc": lambda: action_sort("row", XL_ASC),
            "sort_row_desc": lambda: action_sort("row", XL_DESC),
            "sort_col_asc": lambda: action_sort("col", XL_ASC),
            "sort_col_desc": lambda: action_sort("col", XL_DESC),
            "row_subtotals_off": lambda: action_subtotals("row", "off"),
            "row_subtotals_auto": lambda: action_subtotals("row", "auto"),
            "col_subtotals_off": lambda: action_subtotals("col", "off"),
            "col_subtotals_auto": lambda: action_subtotals("col", "auto"),
            "toggle_grand_totals_rows": action_toggle_grand_rows,
            "toggle_grand_totals_cols": action_toggle_grand_cols,
            "expand_rows_surrogate": action_expand_rows_surrogate,
            "collapse_rows_surrogate": action_collapse_rows_surrogate,
            "expand_cols_surrogate": action_expand_cols_surrogate,
            "collapse_cols_surrogate": action_collapse_cols_surrogate,
            "page_next_item": action_page_next_item,
            "page_clear_filters": action_page_clear_filters,
            "filter_row_visible_items": action_filter_row_visible,
            "filter_col_visible_items": action_filter_col_visible,
            "filter_page_current_member": action_filter_page_member,
            "filter_hidden_field_to_page": action_filter_hidden_field_via_page,
            "clear_row_or_col_filters": action_clear_row_or_col_filters,
            "add_calc_measure_avg": lambda: action_add_calc_member("avg"),
            "add_calc_measure_count": lambda: action_add_calc_member("cnt"),
            "add_calc_measure_scaled": lambda: action_add_calc_member("scaled"),
            "remove_calc_measure": action_remove_calc_member,
        }

        scenario_buckets: dict[str, list[str]] = {
            "axis_mix": [
                "add_row",
                "add_col",
                "remove_row",
                "remove_col",
                "move_row",
                "move_col",
                "row_to_col",
                "col_to_row",
                "expand_rows_surrogate",
                "collapse_rows_surrogate",
                "expand_cols_surrogate",
                "collapse_cols_surrogate",
            ],
            "filters": [
                "add_filter",
                "remove_filter",
                "row_to_filter",
                "filter_to_row",
                "filter_to_col",
                "page_next_item",
                "page_clear_filters",
                "filter_row_visible_items",
                "filter_col_visible_items",
                "filter_page_current_member",
                "filter_hidden_field_to_page",
                "clear_row_or_col_filters",
            ],
            "sorts": [
                "sort_row_asc",
                "sort_row_desc",
                "sort_col_asc",
                "sort_col_desc",
            ],
            "totals_layout": [
                "layout_change",
                "row_subtotals_off",
                "row_subtotals_auto",
                "col_subtotals_off",
                "col_subtotals_auto",
                "toggle_grand_totals_rows",
                "toggle_grand_totals_cols",
                "values_axis_toggle",
            ],
            "calc": [
                "add_measure",
                "remove_measure",
                "add_calc_measure_avg",
                "add_calc_measure_count",
                "add_calc_measure_scaled",
                "remove_calc_measure",
            ],
        }
        scenario_order = ["axis_mix", "filters", "totals_layout", "sorts", "calc"]
        scenario_weights: dict[str, float] = {k: 1.0 for k in scenario_order}
        missing = dict(focus_missing_features or {})
        if any(k in missing for k in ("with_clause", "calc_measure", "calc_member")):
            scenario_weights["calc"] += 4.0
        if any(k in missing for k in ("subselect", "generate", "where")):
            scenario_weights["filters"] += 3.0
        if any(k in missing for k in ("crossjoin", "drilldown")):
            scenario_weights["axis_mix"] += 3.0
            scenario_weights["totals_layout"] += 2.0
        if missing:
            _log(f"[actions] focus missing features: {missing}")

        warmup_actions = [
            "add_row",
            "add_col",
            "add_filter",
            "add_measure",
            "expand_rows_surrogate",
            "expand_cols_surrogate",
            "sort_row_desc",
            "sort_col_desc",
            "filter_page_current_member",
            "layout_change",
        ]

        def _pick_scenario() -> str:
            total = sum(float(scenario_weights.get(name, 0.0)) for name in scenario_order)
            if total <= 0:
                return scenario_order[0]
            pivot = rnd.random() * total
            acc = 0.0
            for name in scenario_order:
                acc += float(scenario_weights.get(name, 0.0))
                if pivot <= acc:
                    return name
            return scenario_order[-1]

        def _choose_action_name(step_successes: int) -> tuple[str, str]:
            if step_successes < len(warmup_actions):
                action_name = warmup_actions[step_successes]
                if action_name in action_map:
                    return "warmup", action_name
            scenario = _pick_scenario()
            bucket = scenario_buckets.get(scenario, [])
            if not bucket:
                action_name = _pick(list(action_map.keys()), rnd) or "add_row"
                return "random", action_name
            action_name = _pick(bucket, rnd) or bucket[0]
            if action_name not in action_map:
                action_name = _pick(list(action_map.keys()), rnd) or "add_row"
                return "random", action_name
            return scenario, action_name

        successes = 0
        attempts = 0
        max_attempts = max(actions_target * 25, 2000)
        progress_step = max(1, int(progress_every))
        heartbeat_step = max(1.0, float(heartbeat_seconds))
        loop_started = time.time()
        last_success_at = loop_started
        last_heartbeat_at = loop_started
        noops = 0
        failures = 0
        _log(
            f"[actions] starting randomized loop: target_successes={actions_target} max_attempts={max_attempts} "
            f"progress_every={progress_step} heartbeat={heartbeat_step:.1f}s"
        )
        while successes < actions_target and attempts < max_attempts:
            attempts += 1
            scenario_name, action_name = _choose_action_name(successes)
            action_fn = action_map[action_name]
            try:
                changed = bool(action_fn())
                if not changed:
                    noops += 1
                    record(action_name, False, f"scenario={scenario_name}; no-op")
                    continue
                _refresh(excel, pt)
                successes += 1
                last_success_at = time.time()
                record(action_name, True, f"scenario={scenario_name}")
                if successes % progress_step == 0 or successes == actions_target:
                    elapsed = max(0.001, time.time() - loop_started)
                    rate = successes / elapsed
                    _log(
                        f"[actions] progress: successes={successes}/{actions_target} attempts={attempts} "
                        f"noops={noops} failures={failures} rate={rate:.2f}/s last={action_name} "
                        f"scenario={scenario_name}"
                    )
            except com_error as exc:
                failures += 1
                record(action_name, False, f"scenario={scenario_name}; com_error: {exc}")
                if failures <= 3 or failures % 25 == 0:
                    _log(f"[actions] com_error on {action_name} (failure #{failures}): {exc}")
            except Exception as exc:
                failures += 1
                record(action_name, False, f"scenario={scenario_name}; error: {exc}")
                if failures <= 3 or failures % 25 == 0:
                    _log(f"[actions] error on {action_name} (failure #{failures}): {exc}")
            now = time.time()
            if now - last_heartbeat_at >= heartbeat_step:
                stalled_for = now - last_success_at
                _log(
                    f"[heartbeat] alive: successes={successes}/{actions_target} attempts={attempts} "
                    f"noops={noops} failures={failures} stalled_for={stalled_for:.1f}s"
                )
                last_heartbeat_at = now

        elapsed_total = time.time() - loop_started
        _log(
            f"[actions] loop finished: successes={successes}/{actions_target} attempts={attempts} "
            f"noops={noops} failures={failures} elapsed={elapsed_total:.1f}s"
        )
        wb.Close(SaveChanges=False)
        return successes, attempts, action_log
    finally:
        if excel is not None:
            try:
                excel.Quit()
            except Exception:
                pass
        try:
            pythoncom.CoUninitialize()
        except Exception:
            pass


def main() -> None:
    parser = argparse.ArgumentParser(description="Generate MDX corpus by running win32com Pivot actions on live Power BI.")
    parser.add_argument("--actions", type=int, default=300, help="Number of successful actions to execute (default: 300).")
    parser.add_argument("--seed", type=int, default=20260228, help="Random seed (default: 20260228).")
    parser.add_argument(
        "--out-json",
        default="lab/pbi_win32com_300_actions_queries.json",
        help="Output JSON file path.",
    )
    parser.add_argument(
        "--out-mdx",
        default="lab/pbi_win32com_300_actions_queries.mdx",
        help="Output MDX text file path.",
    )
    parser.add_argument(
        "--out-actions",
        default="lab/pbi_win32com_300_actions_action_log.json",
        help="Output action log JSON file path.",
    )
    parser.add_argument(
        "--progress-every",
        type=int,
        default=10,
        help="Emit progress log every N successful actions (default: 10).",
    )
    parser.add_argument(
        "--heartbeat-seconds",
        type=float,
        default=20.0,
        help="Emit heartbeat log every N seconds during long loops (default: 20).",
    )
    args = parser.parse_args()

    repo_root = Path(__file__).resolve().parent.parent
    out_json = (repo_root / args.out_json).resolve()
    out_mdx = (repo_root / args.out_mdx).resolve()
    out_actions = (repo_root / args.out_actions).resolve()

    pbi_port = find_latest_powerbi_port()
    _log(f"[1/6] Power BI port: {pbi_port}")
    trace_path = _resolve_trace_path_for_port(int(pbi_port))
    _log(f"[2/6] FlightRecorder trace: {trace_path}")
    mdx_before = _extract_trace_mdx_occurrences(trace_path)
    _log(f"      baseline trace MDX occurrences: {len(mdx_before)}")

    successes = 0
    attempts = 0
    action_log: list[dict[str, Any]] = []
    target_queries = max(1, int(args.actions))
    max_rounds = 10
    mdx_after: list[str] = list(mdx_before)
    mdx_all: list[str] = []
    mdx_saved: list[str] = []
    diversity_summary: dict[str, Any] = {}
    quotas = _default_feature_quotas(target_queries)
    missing_quotas: dict[str, int] = dict(quotas)
    _log(f"      diversity quotas: {quotas}")

    _log(
        f"[3/6] Running Excel win32com actions and collecting MDX (target_queries={target_queries}, "
        f"seed={args.seed}, progress_every={args.progress_every}, heartbeat={args.heartbeat_seconds}s) ..."
    )
    for round_idx in range(max_rounds):
        missing_queries = target_queries - len(mdx_saved)
        if missing_queries <= 0 and not missing_quotas:
            break
        actions_to_run = target_queries if round_idx == 0 else max(20, missing_queries * 3)
        _log(
            f"      round {round_idx + 1}/{max_rounds}: run_actions={actions_to_run} "
            f"queries_missing={missing_queries} quota_missing={missing_quotas}"
        )
        batch_successes, batch_attempts, batch_log = _run_excel_actions(
            pbi_port=int(pbi_port),
            actions_target=actions_to_run,
            seed=int(args.seed) + round_idx,
            progress_every=max(1, int(args.progress_every)),
            heartbeat_seconds=max(1.0, float(args.heartbeat_seconds)),
            focus_missing_features=missing_quotas,
        )
        successes += int(batch_successes)
        attempts += int(batch_attempts)
        action_log.extend(batch_log)
        _log(
            f"      round {round_idx + 1}: successful_actions={batch_successes} attempts={batch_attempts} "
            f"totals={successes}/{attempts}"
        )

        _log("[4/6] Reading FlightRecorder and extracting newly emitted MDX ...")
        mdx_after = _extract_trace_mdx_occurrences(trace_path)
        mdx_all = _slice_new_occurrences(mdx_before, mdx_after)
        retries = 6
        while not mdx_all and retries > 0:
            retries -= 1
            time.sleep(2.0)
            mdx_after = _extract_trace_mdx_occurrences(trace_path)
            mdx_all = _slice_new_occurrences(mdx_before, mdx_after)
        selection = _select_diverse_queries(mdx_all, target_queries)
        mdx_saved = list(selection["queries"])
        feature_counts_selected = dict(selection.get("feature_counts_selected", {}))
        missing_quotas = _missing_feature_quotas(feature_counts_selected, quotas)
        diversity_summary = {
            "target_queries": target_queries,
            "unique_query_count_pool": int(selection.get("unique_query_count", 0)),
            "unique_signature_count_pool": int(selection.get("unique_signature_count", 0)),
            "feature_counts_pool": dict(selection.get("feature_counts_pool", {})),
            "feature_counts_selected": feature_counts_selected,
            "quotas": quotas,
            "missing_quotas": missing_quotas,
        }
        _log(
            f"      trace extraction so far: baseline={len(mdx_before)} after={len(mdx_after)} new={len(mdx_all)} "
            f"selected={len(mdx_saved)} unique_pool={selection.get('unique_query_count', 0)} "
            f"unique_signatures={selection.get('unique_signature_count', 0)}"
        )
        _log(f"      selected feature counts: {feature_counts_selected}")
        if missing_quotas:
            _log(f"      missing quotas after round {round_idx + 1}: {missing_quotas}")

    if not mdx_all:
        raise RuntimeError(
            "No new model MDX queries found in FlightRecorder after actions."
        )
    if not mdx_saved:
        selection = _select_diverse_queries(mdx_all, target_queries)
        mdx_saved = list(selection["queries"])
        diversity_summary = {
            "target_queries": target_queries,
            "unique_query_count_pool": int(selection.get("unique_query_count", 0)),
            "unique_signature_count_pool": int(selection.get("unique_signature_count", 0)),
            "feature_counts_pool": dict(selection.get("feature_counts_pool", {})),
            "feature_counts_selected": dict(selection.get("feature_counts_selected", {})),
            "quotas": quotas,
            "missing_quotas": _missing_feature_quotas(dict(selection.get("feature_counts_selected", {})), quotas),
        }
    if len(mdx_saved) < target_queries:
        raise RuntimeError(
            f"Captured only {len(mdx_saved)} model MDX queries; need {target_queries}."
        )
    if missing_quotas:
        _log(
            f"      warning: quotas still missing after {max_rounds} rounds. "
            f"Saving best-effort diverse selection. missing={missing_quotas}"
        )
    _log(
        f"      extracted model MDX queries: baseline={len(mdx_before)} after={len(mdx_after)} "
        f"new={len(mdx_all)} saved={len(mdx_saved)}"
    )

    _log("[5/6] Writing outputs ...")
    _save_outputs(
        out_json=out_json,
        out_mdx=out_mdx,
        out_actions=out_actions,
        pbi_port=pbi_port,
        trace_path=trace_path,
        actions_requested=int(args.actions),
        actions_succeeded=successes,
        attempts=attempts,
        action_log=action_log,
        mdx_all=mdx_all,
        mdx_saved=mdx_saved,
        diversity_summary=diversity_summary,
    )
    _log("[6/6] Done.")
    _log(f"  JSON: {out_json}")
    _log(f"  MDX:  {out_mdx}")
    _log(f"  Log:  {out_actions}")


if __name__ == "__main__":
    main()
