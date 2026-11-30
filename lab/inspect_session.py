"""
Inspect a recorded lab TCP session.

Examples:
  uv run --python 3.11 python lab/inspect_session.py lab/recordings/20260226_120000_rows
  uv run --python 3.11 python lab/inspect_session.py lab/recordings/<session> --exchange 12 --connection 0
"""

from __future__ import annotations

import argparse
from pathlib import Path

from lxml import etree

from xmla_parser import parse_recording_session, summarize_session


def _pretty(root: etree._Element | None) -> str:
    if root is None:
        return "(unparseable or missing)"
    return etree.tostring(root, encoding="unicode", pretty_print=True)


def main() -> None:
    parser = argparse.ArgumentParser(description="Inspect a recorded XMLA proxy session.")
    parser.add_argument("session_dir", help="Path to lab/recordings/<session>")
    parser.add_argument("--connection", type=int, help="Filter by connection id")
    parser.add_argument("--exchange", type=int, help="Show a specific exchange index")
    args = parser.parse_args()

    session_dir = Path(args.session_dir)
    if not session_dir.exists():
        raise SystemExit(f"Session path not found: {session_dir}")

    print(summarize_session(session_dir))
    exchanges = parse_recording_session(session_dir)
    if args.connection is not None:
        exchanges = [e for e in exchanges if e.connection_id == args.connection]
    if args.exchange is None:
        return

    hit = None
    for ex in exchanges:
        if ex.exchange_index == args.exchange:
            hit = ex
            break
    if hit is None:
        raise SystemExit("Exchange not found for given filters.")

    print("\n=== Exchange detail ===")
    print(f"connection: {hit.connection_id}")
    print(f"index: {hit.exchange_index}")
    print(f"type: {hit.request_type}")
    print(f"session_id: {hit.session_id}")
    print(f"discover_type: {hit.discover_type}")
    print(f"is_error: {hit.is_error}")
    if hit.error_message:
        print(f"error_message: {hit.error_message}")
    if hit.cell_count is not None:
        print(f"cell_count: {hit.cell_count}")
    print(f"parse_confidence: {hit.parse_confidence}")
    print(f"request_path: {hit.request_path}")
    print(f"response_path: {hit.response_path}")

    print("\n--- Request XML ---")
    print(_pretty(hit.request_xml))
    print("\n--- Response XML ---")
    print(_pretty(hit.response_xml))


if __name__ == "__main__":
    main()

