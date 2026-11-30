from __future__ import annotations

import json
import subprocess
import sys
from pathlib import Path


DISCOVER_REQUEST = (
    '<?xml version="1.0" encoding="UTF-8"?>'
    '<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" '
    'xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">'
    "<soap:Body><xmla:Discover/></soap:Body></soap:Envelope>"
)

DISCOVER_RESPONSE = (
    '<?xml version="1.0" encoding="UTF-8"?>'
    '<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" '
    'xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">'
    "<soap:Body><xmla:DiscoverResponse/></soap:Body></soap:Envelope>"
)

AUTH_REQUEST = (
    '<?xml version="1.0" encoding="UTF-8"?>'
    '<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" '
    'xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">'
    "<soap:Body><xmla:Authenticate/></soap:Body></soap:Envelope>"
)

AUTH_RESPONSE = (
    '<?xml version="1.0" encoding="UTF-8"?>'
    '<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" '
    'xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">'
    "<soap:Body><xmla:AuthenticateResponse/></soap:Body></soap:Envelope>"
)


def _write_exchange(
    session_dir: Path,
    *,
    connection_id: int,
    exchange_id: int,
    req_xml: str,
    resp_xml: str,
) -> None:
    conn = session_dir / f"connection_{connection_id}"
    conn.mkdir(parents=True, exist_ok=True)
    req = conn / f"{exchange_id:04d}_client_to_server.xml"
    resp = conn / f"{exchange_id:04d}_server_to_client.xml"
    req.write_text(req_xml, encoding="utf-8")
    resp.write_text(resp_xml, encoding="utf-8")


def _run_builder(session_dir: Path, out_dir: Path, *, include_auth: bool) -> None:
    cmd = [
        sys.executable,
        "tools/build_xmla_session_fixtures.py",
        str(session_dir),
        "--out-dir",
        str(out_dir),
    ]
    if include_auth:
        cmd.append("--include-auth")
    result = subprocess.run(cmd, text=True, capture_output=True, check=False)
    assert result.returncode == 0, result.stdout + result.stderr


def test_build_session_fixtures_skips_non_discover_execute_by_default(tmp_path: Path) -> None:
    session_dir = tmp_path / "session"
    out_dir = tmp_path / "pack"
    _write_exchange(
        session_dir,
        connection_id=1,
        exchange_id=1,
        req_xml=DISCOVER_REQUEST,
        resp_xml=DISCOVER_RESPONSE,
    )
    _write_exchange(
        session_dir,
        connection_id=1,
        exchange_id=2,
        req_xml=AUTH_REQUEST,
        resp_xml=AUTH_RESPONSE,
    )

    _run_builder(session_dir, out_dir, include_auth=False)

    manifest = json.loads((out_dir / "manifest.json").read_text(encoding="utf-8"))
    entries = manifest["entries"]
    assert len(entries) == 1
    assert entries[0]["operation"] == "discover"
    assert (out_dir / "requests" / "req_001_discover.xml").exists()
    assert (out_dir / "expected" / "req_001_discover.xml").exists()
    assert not (out_dir / "requests" / "req_002_authenticate.xml").exists()


def test_build_session_fixtures_can_include_auth_requests(tmp_path: Path) -> None:
    session_dir = tmp_path / "session"
    out_dir = tmp_path / "pack"
    _write_exchange(
        session_dir,
        connection_id=1,
        exchange_id=1,
        req_xml=DISCOVER_REQUEST,
        resp_xml=DISCOVER_RESPONSE,
    )
    _write_exchange(
        session_dir,
        connection_id=1,
        exchange_id=2,
        req_xml=AUTH_REQUEST,
        resp_xml=AUTH_RESPONSE,
    )

    _run_builder(session_dir, out_dir, include_auth=True)

    manifest = json.loads((out_dir / "manifest.json").read_text(encoding="utf-8"))
    entries = manifest["entries"]
    assert len(entries) == 2
    assert [entry["operation"] for entry in entries] == ["discover", "authenticate"]
    assert (out_dir / "requests" / "req_002_authenticate.xml").exists()
    assert (out_dir / "expected" / "req_002_authenticate.xml").exists()
