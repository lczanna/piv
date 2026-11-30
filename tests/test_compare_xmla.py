from __future__ import annotations

from pathlib import Path
import xml.etree.ElementTree as ET

from lab.compare_xmla import (
    HANDSHAKE_REPLAY_FIXTURE_MAP,
    HANDSHAKE_REQUESTS,
    HANDSHAKE_SESSION_ID,
    render_handshake_request,
)


SOAP_NS = "http://schemas.xmlsoap.org/soap/envelope/"
XMLA_NS = "urn:schemas-microsoft-com:xml-analysis"


def _local_name(tag: str) -> str:
    if "}" in tag:
        return tag.split("}", 1)[1]
    return tag


def _request_shape(xml_text: str) -> dict[str, object]:
    root = ET.fromstring(xml_text)
    header = root.find(f"{{{SOAP_NS}}}Header")
    body = root.find(f"{{{SOAP_NS}}}Body")
    assert body is not None and len(body) == 1

    header_tags: list[str] = []
    session_id = ""
    if header is not None:
        for node in list(header):
            header_tags.append(_local_name(node.tag))
            if _local_name(node.tag) == "Session":
                session_id = node.attrib.get("SessionId", "")

    request = body[0]
    request_type = root.findtext(f".//{{{XMLA_NS}}}RequestType", default="")
    restriction_values = [
        (_local_name(node.tag), (node.text or "").strip())
        for node in root.findall(f".//{{{XMLA_NS}}}RestrictionList//*")
        if (node.text or "").strip()
    ]

    return {
        "headers": header_tags,
        "session_id": session_id,
        "operation": _local_name(request.tag),
        "request_type": request_type.strip(),
        "restriction_values": restriction_values,
    }


def test_handshake_replay_fixture_map_covers_all_handshake_steps() -> None:
    assert set(HANDSHAKE_REPLAY_FIXTURE_MAP) == set(HANDSHAKE_REQUESTS)


def test_handshake_requests_are_promoted_to_replay_fixtures() -> None:
    fixture_dir = Path(__file__).resolve().parents[1] / "testdata" / "replay_fixtures"

    for step_name, fixture_name in HANDSHAKE_REPLAY_FIXTURE_MAP.items():
        fixture_path = fixture_dir / fixture_name
        assert fixture_path.exists(), f"missing replay fixture for {step_name}: {fixture_path}"

        expected = render_handshake_request(step_name, session_id=HANDSHAKE_SESSION_ID)
        actual = fixture_path.read_text(encoding="utf-8-sig")
        assert _request_shape(actual) == _request_shape(expected), step_name