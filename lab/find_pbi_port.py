"""
Find the active local Analysis Services port used by Power BI Desktop.

Usage:
  uv run --python 3.11 python lab/find_pbi_port.py
"""

from __future__ import annotations

import argparse
import os
import sys
from pathlib import Path


def _workspace_root() -> Path:
    localapp = os.environ.get("LOCALAPPDATA")
    if not localapp:
        raise RuntimeError("LOCALAPPDATA is not set.")
    return Path(localapp) / "Microsoft" / "Power BI Desktop" / "AnalysisServicesWorkspaces"


def find_latest_powerbi_port() -> int:
    root = _workspace_root()
    if not root.exists():
        raise RuntimeError(f"Power BI workspace folder not found: {root}")

    candidates = []
    for ws in root.iterdir():
        if not ws.is_dir():
            continue
        port_file = ws / "Data" / "msmdsrv.port.txt"
        if port_file.exists():
            candidates.append((ws.stat().st_mtime, port_file))

    if not candidates:
        raise RuntimeError(
            "No Power BI workspace with msmdsrv.port.txt found. "
            "Open a Power BI Desktop model first."
        )

    _, latest_port_file = max(candidates, key=lambda t: t[0])
    raw_bytes = latest_port_file.read_bytes()
    decoded_candidates = []
    for enc in ("utf-8", "utf-16-le", "utf-16"):
        try:
            decoded_candidates.append(raw_bytes.decode(enc))
        except Exception:
            pass
    raw = ""
    for candidate in decoded_candidates:
        cleaned = candidate.replace("\x00", "").strip()
        if cleaned:
            raw = cleaned
            break
    if not raw.isdigit():
        raise RuntimeError(f"Invalid port in {latest_port_file}: {raw!r}")
    return int(raw)


def main() -> None:
    parser = argparse.ArgumentParser(description="Print the active local Power BI Analysis Services port.")
    parser.parse_args()
    try:
        port = find_latest_powerbi_port()
    except Exception as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        raise SystemExit(1) from exc
    print(port)


if __name__ == "__main__":
    main()
