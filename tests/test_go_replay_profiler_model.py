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
def test_go_endpoint_replay_profiler_model_pack():
    url = os.getenv("PIV_SERVER_URL", "").strip()
    if not url:
        pytest.skip("PIV_SERVER_URL not set")

    fixture_dir = Path(__file__).resolve().parents[1] / "testdata" / "replay_profiler_model"
    fixtures = sorted(fixture_dir.glob("*.xml"))
    assert fixtures, f"no replay fixtures found in {fixture_dir}"

    expected_names = {f"req_{idx:03d}_profiler_q{idx:03d}.xml" for idx in range(51)}
    fixture_names = {fixture.name for fixture in fixtures}
    assert fixture_names == expected_names, "unexpected profiler model fixture set"

    expected_tokens = (
        "ExecuteResponse",
        'Axis name="Axis0"',
        'Axis name="SlicerAxis"',
        "CellData",
    )
    first, rest = fixtures[0], fixtures[1:]
    first_body = _post_xml(url, first.read_bytes())
    first_lower = first_body.lower()
    if "<soap:fault>" in first_lower and "unknown cube" in first_lower and "model" in first_lower:
        pytest.skip("PIV_SERVER_URL is not configured with the Model cube")
    assert "<soap:Fault>" not in first_body, f"{first.name}: unexpected SOAP fault"
    for token in expected_tokens:
        assert token in first_body, f"{first.name}: missing token {token!r}"

    for fixture in rest:
        body = _post_xml(url, fixture.read_bytes())
        assert "<soap:Fault>" not in body, f"{fixture.name}: unexpected SOAP fault"
        for token in expected_tokens:
            assert token in body, f"{fixture.name}: missing token {token!r}"
