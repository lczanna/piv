"""
Parse recorded lab TCP sessions into logical XMLA exchanges.

This parser is best effort. It operates on extracted SOAP envelope files from
lab/tcp_proxy.py and preserves partial information when parsing fails.
"""

from __future__ import annotations

import json
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from lxml import etree


SOAP_NS = "http://schemas.xmlsoap.org/soap/envelope/"
XMLA_NS = "urn:schemas-microsoft-com:xml-analysis"
MDDATASET_NS = "urn:schemas-microsoft-com:xml-analysis:mddataset"


@dataclass
class Exchange:
    connection_id: int
    exchange_index: int
    request_path: Path | None
    response_path: Path | None
    request_raw: bytes | None
    response_raw: bytes | None
    request_xml: etree._Element | None
    response_xml: etree._Element | None
    parse_confidence: str
    request_type: str
    session_id: str | None
    discover_type: str | None
    mdx_query: str | None
    is_error: bool
    error_message: str | None
    cell_count: int | None


def _read_xml(path: Path | None) -> tuple[bytes | None, etree._Element | None]:
    if path is None or not path.exists():
        return None, None
    raw = path.read_bytes()
    try:
        root = etree.fromstring(raw)
    except Exception:
        return raw, None
    return raw, root


def _local_name(tag: str) -> str:
    if "}" in tag:
        return tag.split("}", 1)[1]
    return tag


def _extract_request_details(root: etree._Element | None) -> tuple[str, str | None, str | None, str | None]:
    if root is None:
        return "UNKNOWN", None, None, None

    session_id = None
    discover_type = None
    mdx_query = None

    header = root.find(f".//{{{SOAP_NS}}}Header")
    if header is not None:
        for child in header:
            if _local_name(child.tag) == "Session":
                session_id = child.get("SessionId")

    body = root.find(f".//{{{SOAP_NS}}}Body")
    if body is None or len(body) == 0:
        return "UNKNOWN", session_id, discover_type, mdx_query

    op = body[0]
    op_name = _local_name(op.tag).upper()
    if op_name == "DISCOVER":
        rt = op.find(f".//{{{XMLA_NS}}}RequestType")
        discover_type = (rt.text or "").strip() if rt is not None and rt.text else None
        return f"DISCOVER:{discover_type or 'UNKNOWN'}", session_id, discover_type, mdx_query

    if op_name == "EXECUTE":
        stmt = op.find(f".//{{{XMLA_NS}}}Statement")
        mdx_query = (stmt.text or "").strip() if stmt is not None and stmt.text else None
        return "EXECUTE", session_id, discover_type, mdx_query

    return op_name, session_id, discover_type, mdx_query


def _extract_response_details(root: etree._Element | None) -> tuple[bool, str | None, int | None]:
    if root is None:
        return False, None, None
    fault = root.find(f".//{{{SOAP_NS}}}Fault")
    if fault is not None:
        msg = "".join(fault.itertext()).strip() or "SOAP fault"
        return True, msg, None
    errors = root.xpath(".//*[local-name()='Error']")
    if errors:
        msg = "".join(errors[0].itertext()).strip() or "XMLA error"
        return True, msg, None
    cells = root.findall(f".//{{{MDDATASET_NS}}}Cell")
    return False, None, len(cells)


def _parse_connection_exchanges(connection_dir: Path, connection_id: int) -> list[Exchange]:
    req_files = sorted(connection_dir.glob("*_client_to_server.xml"))
    resp_files = sorted(connection_dir.glob("*_server_to_client.xml"))
    n = max(len(req_files), len(resp_files))
    exchanges: list[Exchange] = []
    for i in range(n):
        req_path = req_files[i] if i < len(req_files) else None
        resp_path = resp_files[i] if i < len(resp_files) else None
        req_raw, req_xml = _read_xml(req_path)
        resp_raw, resp_xml = _read_xml(resp_path)
        req_type, session_id, discover_type, mdx_query = _extract_request_details(req_xml)
        is_error, error_message, cell_count = _extract_response_details(resp_xml)
        if req_xml is not None and resp_xml is not None:
            conf = "exact"
        elif req_xml is not None or resp_xml is not None:
            conf = "partial"
        else:
            conf = "raw-only"
        exchanges.append(
            Exchange(
                connection_id=connection_id,
                exchange_index=i,
                request_path=req_path,
                response_path=resp_path,
                request_raw=req_raw,
                response_raw=resp_raw,
                request_xml=req_xml,
                response_xml=resp_xml,
                parse_confidence=conf,
                request_type=req_type,
                session_id=session_id,
                discover_type=discover_type,
                mdx_query=mdx_query,
                is_error=is_error,
                error_message=error_message,
                cell_count=cell_count,
            )
        )
    return exchanges


def parse_recording_session(session_dir: str | Path) -> list[Exchange]:
    root = Path(session_dir)
    conn_dirs = sorted(p for p in root.glob("connection_*") if p.is_dir())
    out: list[Exchange] = []
    for conn in conn_dirs:
        try:
            connection_id = int(conn.name.split("_", 1)[1])
        except Exception:
            connection_id = -1
        out.extend(_parse_connection_exchanges(conn, connection_id))
    return out


def load_metadata(session_dir: str | Path) -> dict[str, Any]:
    path = Path(session_dir) / "metadata.json"
    if not path.exists():
        return {}
    return json.loads(path.read_text(encoding="utf-8"))


def summarize_session(session_dir: str | Path) -> str:
    meta = load_metadata(session_dir)
    exchanges = parse_recording_session(session_dir)
    lines = []
    lines.append(f"Session: {Path(session_dir)}")
    if meta:
        lines.append(f"  started: {meta.get('started')}")
        lines.append(f"  target: {meta.get('target_host')}:{meta.get('target_port')}")
        lines.append(f"  listen: {meta.get('listen_port')}")
    lines.append(f"  parsed exchanges: {len(exchanges)}")
    by_conn: dict[int, list[Exchange]] = {}
    for ex in exchanges:
        by_conn.setdefault(ex.connection_id, []).append(ex)
    for conn_id in sorted(by_conn):
        conn_ex = by_conn[conn_id]
        lines.append(f"  connection {conn_id}: {len(conn_ex)} exchange(s)")
        for ex in conn_ex[:12]:
            detail = ex.request_type
            if ex.mdx_query:
                q = " ".join(ex.mdx_query.split())
                detail = f"EXECUTE: {q[:100]}"
            lines.append(f"    [{ex.exchange_index:03d}] {detail} ({ex.parse_confidence})")
        if len(conn_ex) > 12:
            lines.append("    ...")
    return "\n".join(lines)
