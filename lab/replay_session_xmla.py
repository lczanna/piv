"""
Replay captured XMLA requests from a Power BI recording against our server.

This script uses extracted `*_client_to_server.xml` and paired
`*_server_to_client.xml` files under a `lab/recordings/<session>/`
folder. It sends Discover/Execute requests to our HTTP XMLA endpoint and
compares normalized response XML with the captured Power BI response.

Usage:
  uv run --python 3.11 python lab/replay_session_xmla.py lab/recordings/<session>
  uv run --python 3.11 python lab/replay_session_xmla.py lab/recordings/<session> --our-url http://127.0.0.1:8080/xmla
"""

from __future__ import annotations

import argparse
import datetime as dt
import difflib
import json
import time
import urllib.error
import urllib.request
from dataclasses import dataclass
from pathlib import Path

from lxml import etree


SOAP_NS = "http://schemas.xmlsoap.org/soap/envelope/"
XMLA_NS = "urn:schemas-microsoft-com:xml-analysis"
DEFAULT_REQUEST_TIMEOUT_SECONDS = 20.0
DEFAULT_MAX_RUNTIME_SECONDS = 300.0


@dataclass
class ReplayResult:
    connection_id: int
    exchange_index: int
    operation: str
    request_path: str
    expected_response_path: str | None
    our_response_path: str
    http_status: int
    matched: bool | None
    note: str | None
    diff_preview: str | None


def _local_name(tag: str) -> str:
    if "}" in tag:
        return tag.split("}", 1)[1]
    return tag


def _pretty_xml(raw: bytes) -> str:
    try:
        parser = etree.XMLParser(remove_blank_text=True, recover=True)
        root = etree.fromstring(raw, parser=parser)
        return etree.tostring(root, encoding="unicode", pretty_print=True)
    except Exception:
        return raw.decode("utf-8", errors="replace")


def _normalize_xml(raw: bytes) -> bytes:
    parser = etree.XMLParser(remove_blank_text=True, recover=True)
    root = etree.fromstring(raw, parser=parser)

    # Volatile session ids differ per server run.
    for node in root.xpath("//*[@SessionId]"):
        if "SessionId" in node.attrib:
            del node.attrib["SessionId"]

    # Drop known request activity ids that are expected to vary.
    for value_node in root.xpath("//*[local-name()='Value']"):
        parent = value_node.getparent()
        if parent is None:
            continue
        pnames = parent.xpath("./*[local-name()='PropertyName']")
        if not pnames or pnames[0].text is None:
            continue
        if pnames[0].text.strip() in {
            "DbpropMsmdActivityID",
            "DbpropMsmdCurrentActivityID",
            "DbpropMsmdRequestID",
        }:
            value_node.text = ""

    return etree.tostring(root, method="c14n", exclusive=False, with_comments=False)


def _operation_name(root: etree._Element) -> str:
    body = root.find(f".//{{{SOAP_NS}}}Body")
    if body is None or len(body) == 0:
        return "UNKNOWN"
    return _local_name(body[0].tag).upper()


def _extract_session_id(root: etree._Element) -> str | None:
    header = root.find(f".//{{{SOAP_NS}}}Header")
    if header is None:
        return None
    for node in header:
        if _local_name(node.tag) == "Session":
            return node.get("SessionId")
    return None


def _has_begin_session(root: etree._Element) -> bool:
    header = root.find(f".//{{{SOAP_NS}}}Header")
    if header is None:
        return False
    for node in header:
        if _local_name(node.tag) == "BeginSession":
            return True
    return False


def _rewrite_request_session(
    req_root: etree._Element,
    session_map: dict[str, str],
    latest_new_session: str | None,
) -> tuple[bytes, str | None]:
    """
    Rewrite captured SessionId to our replay SessionId.

    Returns (request_bytes, captured_session_id_on_request).
    """
    root = etree.fromstring(etree.tostring(req_root))
    captured_sid = _extract_session_id(root)
    if captured_sid:
        replacement = session_map.get(captured_sid, latest_new_session)
        if replacement:
            header = root.find(f".//{{{SOAP_NS}}}Header")
            if header is not None:
                for node in header:
                    if _local_name(node.tag) == "Session":
                        node.set("SessionId", replacement)
                        break
    req_bytes = etree.tostring(root, encoding="utf-8", xml_declaration=True)
    return req_bytes, captured_sid


def _send_xmla(
    url: str,
    xml_payload: bytes,
    operation: str,
    request_timeout_seconds: float,
) -> tuple[int, dict[str, str], bytes]:
    soap_action = "urn:schemas-microsoft-com:xml-analysis:Discover"
    if operation == "EXECUTE":
        soap_action = "urn:schemas-microsoft-com:xml-analysis:Execute"
    headers = {
        "Content-Type": "text/xml; charset=utf-8",
        "SOAPAction": soap_action,
        "x-transport-caps-negotiation-flags": "0,1,0,1,1",
    }
    req = urllib.request.Request(url, data=xml_payload, headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=request_timeout_seconds) as resp:
            return resp.status, dict(resp.headers), resp.read()
    except urllib.error.HTTPError as exc:
        return exc.code, dict(exc.headers), exc.read()
    except Exception as exc:
        return 0, {}, str(exc).encode("utf-8", errors="replace")


def _build_diff(expected_raw: bytes, actual_raw: bytes, max_lines: int) -> str | None:
    exp = _pretty_xml(expected_raw).splitlines()
    act = _pretty_xml(actual_raw).splitlines()
    diff = list(difflib.unified_diff(exp, act, fromfile="powerbi", tofile="our", n=2))
    if not diff:
        return None
    return "\n".join(diff[:max_lines])


def _iter_exchange_paths(session_dir: Path) -> list[tuple[int, int, Path | None, Path | None]]:
    rows: list[tuple[int, int, Path | None, Path | None]] = []
    for conn_dir in sorted(p for p in session_dir.glob("connection_*") if p.is_dir()):
        try:
            connection_id = int(conn_dir.name.split("_", 1)[1])
        except Exception:
            connection_id = -1
        req_files = sorted(conn_dir.glob("*_client_to_server.xml"))
        resp_files = sorted(conn_dir.glob("*_server_to_client.xml"))
        n = max(len(req_files), len(resp_files))
        for idx in range(n):
            req = req_files[idx] if idx < len(req_files) else None
            resp = resp_files[idx] if idx < len(resp_files) else None
            rows.append((connection_id, idx, req, resp))
    return rows


def main() -> None:
    parser = argparse.ArgumentParser(description="Replay captured XMLA requests against our server.")
    parser.add_argument("session_dir", help="Path to lab/recordings/<session>")
    parser.add_argument("--our-url", default="http://127.0.0.1:8080/xmla", help="Our XMLA endpoint URL")
    parser.add_argument(
        "--include-auth",
        action="store_true",
        help="Also replay Authenticate* envelopes (normally skipped)",
    )
    parser.add_argument(
        "--request-timeout-seconds",
        type=float,
        default=DEFAULT_REQUEST_TIMEOUT_SECONDS,
        help=(
            "Timeout for a single HTTP request to our server "
            f"(default: {DEFAULT_REQUEST_TIMEOUT_SECONDS:.0f})"
        ),
    )
    parser.add_argument(
        "--max-runtime-seconds",
        type=float,
        default=DEFAULT_MAX_RUNTIME_SECONDS,
        help=f"Stop replay after this many seconds; 0 disables (default: {DEFAULT_MAX_RUNTIME_SECONDS:.0f})",
    )
    parser.add_argument("--max-diff-lines", type=int, default=80, help="Max diff lines stored per mismatch")
    parser.add_argument("--out-dir", help="Optional output directory for replay artifacts")
    args = parser.parse_args()

    session_dir = Path(args.session_dir)
    if not session_dir.exists():
        raise SystemExit(f"Session not found: {session_dir}")

    stamp = dt.datetime.now().strftime("%Y%m%d_%H%M%S")
    out_dir = Path(args.out_dir) if args.out_dir else (session_dir / f"replay_{stamp}")
    out_dir.mkdir(parents=True, exist_ok=True)

    session_map: dict[str, str] = {}
    latest_new_session: str | None = None
    results: list[ReplayResult] = []
    request_timeout_seconds = max(0.1, float(args.request_timeout_seconds))
    max_runtime_seconds = max(0.0, float(args.max_runtime_seconds))
    start_monotonic = time.monotonic()
    timed_out = False

    replayed = 0
    skipped = 0

    for conn_id, exch_idx, req_path, expected_resp_path in _iter_exchange_paths(session_dir):
        if max_runtime_seconds > 0 and (time.monotonic() - start_monotonic) >= max_runtime_seconds:
            timed_out = True
            break
        if req_path is None or not req_path.exists():
            skipped += 1
            continue

        req_raw = req_path.read_bytes()
        try:
            req_root = etree.fromstring(req_raw)
        except Exception:
            skipped += 1
            continue

        operation = _operation_name(req_root)
        if operation not in {"DISCOVER", "EXECUTE"} and not args.include_auth:
            skipped += 1
            continue

        replayed += 1
        conn_out = out_dir / f"connection_{conn_id}"
        conn_out.mkdir(parents=True, exist_ok=True)
        our_resp_path = conn_out / f"{exch_idx:04d}_our_response.xml"

        req_to_send, captured_sid = _rewrite_request_session(req_root, session_map, latest_new_session)
        status, _headers, our_resp_raw = _send_xmla(
            args.our_url,
            req_to_send,
            operation,
            request_timeout_seconds,
        )
        our_resp_path.write_bytes(our_resp_raw)

        note: str | None = None
        diff_preview: str | None = None
        matched: bool | None = None

        if status <= 0:
            matched = False
            note = "HTTP send failed"
        elif expected_resp_path is None or not expected_resp_path.exists():
            matched = None
            note = "No captured response pair for comparison"
        else:
            expected_raw = expected_resp_path.read_bytes()
            try:
                matched = _normalize_xml(expected_raw) == _normalize_xml(our_resp_raw)
            except Exception:
                matched = False
                note = "Normalization failed"
            if matched is False:
                diff_preview = _build_diff(expected_raw, our_resp_raw, args.max_diff_lines)

        # Map captured session id to our replay session id after BeginSession or Session response.
        try:
            our_root = etree.fromstring(our_resp_raw)
            new_sid = _extract_session_id(our_root)
        except Exception:
            new_sid = None
        if new_sid:
            latest_new_session = new_sid
            if captured_sid and captured_sid not in session_map:
                session_map[captured_sid] = new_sid
            elif _has_begin_session(req_root):
                # First post-begin-session request often carries the captured sid.
                pass

        results.append(
            ReplayResult(
                connection_id=conn_id,
                exchange_index=exch_idx,
                operation=operation,
                request_path=str(req_path),
                expected_response_path=str(expected_resp_path) if expected_resp_path else None,
                our_response_path=str(our_resp_path),
                http_status=status,
                matched=matched,
                note=note,
                diff_preview=diff_preview,
            )
        )

    summary = {
        "session_dir": str(session_dir),
        "our_url": args.our_url,
        "request_timeout_seconds": request_timeout_seconds,
        "max_runtime_seconds": max_runtime_seconds,
        "timed_out": timed_out,
        "replayed": replayed,
        "skipped": skipped,
        "matched": sum(1 for r in results if r.matched is True),
        "mismatched": sum(1 for r in results if r.matched is False),
        "uncompared": sum(1 for r in results if r.matched is None),
        "results": [r.__dict__ for r in results],
    }
    summary_path = out_dir / "summary.json"
    summary_path.write_text(json.dumps(summary, indent=2), encoding="utf-8")

    print(f"Replay output: {out_dir}")
    print(f"  replayed: {summary['replayed']}")
    print(f"  skipped: {summary['skipped']}")
    print(f"  matched: {summary['matched']}")
    print(f"  mismatched: {summary['mismatched']}")
    print(f"  uncompared: {summary['uncompared']}")
    if summary["timed_out"]:
        print(f"  stopped early: max runtime reached ({max_runtime_seconds:.1f}s)")
    print(f"  summary: {summary_path}")

    # Print short mismatch overview for quick triage.
    mismatches = [r for r in results if r.matched is False]
    if mismatches:
        print("\nMismatches:")
        for m in mismatches[:8]:
            print(f"  conn {m.connection_id} exchange {m.exchange_index} [{m.operation}] status={m.http_status}")
            if m.note:
                print(f"    note: {m.note}")
            if m.diff_preview:
                print("    diff preview:")
                for line in m.diff_preview.splitlines()[:12]:
                    print(f"      {line}")


if __name__ == "__main__":
    main()
