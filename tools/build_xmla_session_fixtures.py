"""
Build replay fixture corpus from captured XMLA session recordings.

Input layout is expected from lab recording captures:
  <session_dir>/connection_*/NNNN_client_to_server.xml
  <session_dir>/connection_*/NNNN_server_to_client.xml

Outputs:
  <out_dir>/requests/req_XXX_<op>.xml
  <out_dir>/expected/req_XXX_<op>.xml   (when paired response exists)
  <out_dir>/manifest.json
"""
from __future__ import annotations

import argparse
import json
from dataclasses import asdict, dataclass
from pathlib import Path

from lxml import etree


SOAP_NS = "http://schemas.xmlsoap.org/soap/envelope/"


@dataclass
class FixtureEntry:
    index: int
    connection_id: int
    exchange_index: int
    operation: str
    request_file: str
    expected_file: str | None
    source_request: str
    source_response: str | None


def _local_name(tag: str) -> str:
    if "}" in tag:
        return tag.split("}", 1)[1]
    return tag


def _operation_name(xml_bytes: bytes) -> str:
    try:
        root = etree.fromstring(xml_bytes)
    except Exception:
        return "unknown"
    body = root.find(f".//{{{SOAP_NS}}}Body")
    if body is None or len(body) == 0:
        return "unknown"
    return _local_name(body[0].tag).lower()


def _iter_pairs(session_dir: Path):
    for conn_dir in sorted(path for path in session_dir.glob("connection_*") if path.is_dir()):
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
            yield connection_id, idx, req, resp


def main() -> None:
    parser = argparse.ArgumentParser(description="Build replay fixtures from captured XMLA session recordings.")
    parser.add_argument("session_dir", help="Recording session dir (e.g. lab/recordings/<session>)")
    parser.add_argument(
        "--out-dir",
        help="Output directory for generated fixtures (default: <session_dir>/fixture_pack)",
    )
    parser.add_argument(
        "--include-auth",
        action="store_true",
        help="Include Authenticate* envelopes; default skips non Discover/Execute operations.",
    )
    args = parser.parse_args()

    session_dir = Path(args.session_dir)
    if not session_dir.exists():
        raise SystemExit(f"session dir not found: {session_dir}")

    out_dir = Path(args.out_dir) if args.out_dir else (session_dir / "fixture_pack")
    req_out = out_dir / "requests"
    exp_out = out_dir / "expected"
    req_out.mkdir(parents=True, exist_ok=True)
    exp_out.mkdir(parents=True, exist_ok=True)

    entries: list[FixtureEntry] = []
    seq = 1
    for connection_id, exchange_index, req_path, resp_path in _iter_pairs(session_dir):
        if req_path is None or not req_path.exists():
            continue
        req_bytes = req_path.read_bytes()
        op = _operation_name(req_bytes)
        if op not in {"discover", "execute"} and not args.include_auth:
            continue

        base_name = f"req_{seq:03d}_{op}.xml"
        req_file = req_out / base_name
        req_file.write_bytes(req_bytes)

        expected_file_name: str | None = None
        if resp_path is not None and resp_path.exists():
            expected_file_name = base_name
            (exp_out / expected_file_name).write_bytes(resp_path.read_bytes())

        entries.append(
            FixtureEntry(
                index=seq,
                connection_id=connection_id,
                exchange_index=exchange_index,
                operation=op,
                request_file=str(req_file.relative_to(out_dir)),
                expected_file=(str((exp_out / expected_file_name).relative_to(out_dir)) if expected_file_name else None),
                source_request=str(req_path),
                source_response=str(resp_path) if resp_path is not None else None,
            )
        )
        seq += 1

    manifest = {
        "session_dir": str(session_dir),
        "out_dir": str(out_dir),
        "entries": [asdict(entry) for entry in entries],
    }
    (out_dir / "manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")

    print(f"fixture pack written: {out_dir}")
    print(f"requests: {len(entries)}")
    print(f"with_expected: {sum(1 for e in entries if e.expected_file)}")


if __name__ == "__main__":
    main()

