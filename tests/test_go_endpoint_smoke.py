from __future__ import annotations

import os
import urllib.request

import pytest


def _discover_xml(request_type: str) -> bytes:
    return (
        f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>{request_type}</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>"""
    ).encode("utf-8")


@pytest.mark.integration
def test_go_xmla_endpoint_smoke():
    url = os.getenv("PIV_SERVER_URL", "").strip()
    if not url:
        pytest.skip("PIV_SERVER_URL not set")

    req = urllib.request.Request(
        url=url,
        data=_discover_xml("DBSCHEMA_CATALOGS"),
        method="POST",
        headers={"Content-Type": "text/xml"},
    )
    with urllib.request.urlopen(req, timeout=30) as resp:
        body = resp.read().decode("utf-8", errors="replace")

    assert "DiscoverResponse" in body
    assert "DBSCHEMA_CATALOGS" in body or "CATALOG_NAME" in body
