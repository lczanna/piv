from __future__ import annotations

import os
from pathlib import Path
import urllib.request

import pytest


def _post_xml(url: str, payload: bytes) -> str:
    req = urllib.request.Request(
        url=url,
        data=payload,
        method="POST",
        headers={"Content-Type": "text/xml"},
    )
    with urllib.request.urlopen(req, timeout=30) as resp:
        return resp.read().decode("utf-8", errors="replace")


@pytest.mark.integration
def test_go_endpoint_replay_profiler_samplesales_pack():
    url = os.getenv("PIV_SERVER_URL", "").strip()
    if not url:
        pytest.skip("PIV_SERVER_URL not set")

    fixture_dir = Path(__file__).resolve().parents[1] / "testdata" / "replay_profiler_samplesales"
    fixtures = sorted(fixture_dir.glob("*.xml"))
    assert fixtures, f"no replay fixtures found in {fixture_dir}"

    expected_tokens = {
        "req_051_profiler_q051.xml": ("ExecuteResponse", "CellData"),
        "req_052_profiler_q052.xml": ("ExecuteResponse", 'Axis name="Axis1"'),
        "req_053_profiler_q053.xml": ("ExecuteResponse", 'Axis name="Axis1"'),
        "req_054_profiler_q054.xml": ("ExecuteResponse", "SlicerAxis"),
        "req_055_profiler_q055.xml": ("ExecuteResponse", "SlicerAxis"),
        "req_056_profiler_q056.xml": ("ExecuteResponse", 'Axis name="Axis1"'),
    }

    first, rest = fixtures[0], fixtures[1:]
    first_body = _post_xml(url, first.read_bytes())
    first_lower = first_body.lower()
    if "<soap:fault>" in first_lower and "unknown cube" in first_lower and "sample sales" in first_lower:
        pytest.skip("PIV_SERVER_URL is not configured with the Sample Sales cube")
    assert "<soap:Fault>" not in first_body, f"{first.name}: unexpected SOAP fault"
    first_tokens = expected_tokens.get(first.name)
    assert first_tokens is not None, f"missing assertions for fixture: {first.name}"
    for token in first_tokens:
        assert token in first_body, f"{first.name}: missing token {token!r}"

    for fixture in rest:
        body = _post_xml(url, fixture.read_bytes())
        assert "<soap:Fault>" not in body, f"{fixture.name}: unexpected SOAP fault"
        tokens = expected_tokens.get(fixture.name)
        assert tokens is not None, f"missing assertions for fixture: {fixture.name}"
        for token in tokens:
            assert token in body, f"{fixture.name}: missing token {token!r}"
