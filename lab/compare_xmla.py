"""
Compare XMLA responses from our server vs Power BI.

Sends the exact MSOLAP handshake SOAP requests to our HTTP server,
captures the raw XML responses, then queries Power BI via ADOMD for comparison.

Usage:
    uv run --python 3.11 python lab/compare_xmla.py [--our-port 5000] [--pbi-port 54859]
"""
import argparse
import json
import os
import sys
import urllib.request
import urllib.error
from xml.dom import minidom

LOG_DIR = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "var", "log")
os.makedirs(LOG_DIR, exist_ok=True)


def pretty_xml(data: bytes) -> str:
    try:
        return minidom.parseString(data).toprettyxml(indent="  ")
    except Exception:
        return data.decode("utf-8", errors="replace")


def send_soap(url: str, soap_xml: str, extra_headers: dict = None) -> tuple[int, dict, bytes]:
    """Send a SOAP request and return (status, headers, body)."""
    headers = {
        "Content-Type": "text/xml; charset=utf-8",
        "SOAPAction": "urn:schemas-microsoft-com:xml-analysis:Discover",
        "x-transport-caps-negotiation-flags": "0,1,0,1,1",
    }
    if extra_headers:
        headers.update(extra_headers)

    try:
        req = urllib.request.Request(url, data=soap_xml.encode("utf-8"), headers=headers, method="POST")
        with urllib.request.urlopen(req, timeout=10) as resp:
            return resp.status, dict(resp.headers), resp.read()
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read()
    except Exception as e:
        return 0, {}, str(e).encode()


def query_pbi_adomd(port: int, request_type: str, restrictions: dict = None):
    """Query Power BI via ADOMD COM and return rows as dicts."""
    import win32com.client
    conn = win32com.client.Dispatch("ADODB.Connection")
    conn.Open(f"Provider=MSOLAP;Data Source=localhost:{port};")

    adodb_conn = win32com.client.Dispatch("ADODB.Connection")
    adodb_conn.Open(f"Provider=MSOLAP;Data Source=localhost:{port};")

    # Use ADOMD for schema queries
    adomd = win32com.client.Dispatch("ADOMD.Catalog")
    adomd.ActiveConnection = conn

    # Map request types to ADOMD schema constants
    # We'll use ADODB Recordset with OpenSchema
    schema_map = {
        "DISCOVER_PROPERTIES": None,  # Special handling
        "DISCOVER_SCHEMA_ROWSETS": None,  # Special handling
    }

    # Use direct XMLA for everything
    try:
        from xml.etree import ElementTree as ET

        # Build XMLA discover request
        ns = "urn:schemas-microsoft-com:xml-analysis"
        soap = f'''<?xml version="1.0" encoding="utf-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="{ns}">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>{request_type}</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>'''

        # Execute via ADO recordset (returns parsed data)
        rs = win32com.client.Dispatch("ADODB.Recordset")
        rs.Open(f"call Discover(\"{request_type}\")", conn)

        rows = []
        while not rs.EOF:
            row = {}
            for i in range(rs.Fields.Count):
                field = rs.Fields(i)
                row[field.Name] = str(field.Value) if field.Value is not None else None
            rows.append(row)
            rs.MoveNext()
        rs.Close()
        return rows
    except Exception as e:
        print(f"  ADOMD error for {request_type}: {e}")
        return None
    finally:
        try:
            conn.Close()
        except:
            pass


# The exact SOAP requests MSOLAP sends during handshake
HANDSHAKE_REQUESTS = {
    "1_discover_properties_initial": {
        "description": "Step 1: Initial DISCOVER_PROPERTIES (no session)",
        "soap": '''<?xml version="1.0" encoding="utf-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DISCOVER_PROPERTIES</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>''',
        "caps": "0,1,0,1,1",
    },
    "2_execute_begin_session": {
        "description": "Step 2: Empty EXECUTE with BeginSession",
        "soap": '''<?xml version="1.0" encoding="utf-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header>
    <xmla:BeginSession soap:mustUnderstand="1"/>
  </soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command><xmla:Statement/></xmla:Command>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>''',
        "caps": "0,1,0,1,1",
    },
    "3_discover_properties_catalog": {
        "description": "Step 3: DISCOVER_PROPERTIES filtered by Catalog (needs session)",
        "soap_template": '''<?xml version="1.0" encoding="utf-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header>
    <xmla:Session soap:mustUnderstand="1" SessionId="{session_id}"/>
  </soap:Header>
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DISCOVER_PROPERTIES</xmla:RequestType>
      <xmla:Restrictions>
        <xmla:RestrictionList>
          <PropertyName>Catalog</PropertyName>
        </xmla:RestrictionList>
      </xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>''',
        "caps": "1,1,0,1,1",
    },
    "4_discover_properties_multi": {
        "description": "Step 4: DISCOVER_PROPERTIES with multiple property names (needs session)",
        "soap_template": '''<?xml version="1.0" encoding="utf-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header>
    <xmla:Session soap:mustUnderstand="1" SessionId="{session_id}"/>
  </soap:Header>
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DISCOVER_PROPERTIES</xmla:RequestType>
      <xmla:Restrictions>
        <xmla:RestrictionList>
          <PropertyName>
            <Value>ServerName</Value>
            <Value>ProviderVersion</Value>
            <Value>ProviderType</Value>
            <Value>DBMSVersion</Value>
            <Value>ProviderName</Value>
            <Value>StateSupport</Value>
            <Value>SQLSupport</Value>
          </PropertyName>
        </xmla:RestrictionList>
      </xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>''',
        "caps": "1,1,0,1,1",
    },
    "5_discover_schema_rowsets": {
        "description": "Step 5: DISCOVER_SCHEMA_ROWSETS (needs session)",
        "soap_template": '''<?xml version="1.0" encoding="utf-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header>
    <xmla:Session soap:mustUnderstand="1" SessionId="{session_id}"/>
  </soap:Header>
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DISCOVER_SCHEMA_ROWSETS</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>''',
        "caps": "1,1,0,1,1",
    },
    "6_mdschema_cubes": {
        "description": "Step 6: MDSCHEMA_CUBES (needs session)",
        "soap_template": '''<?xml version="1.0" encoding="utf-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header>
    <xmla:Session soap:mustUnderstand="1" SessionId="{session_id}"/>
  </soap:Header>
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>MDSCHEMA_CUBES</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>''',
        "caps": "1,1,0,1,1",
    },
}


HANDSHAKE_SESSION_ID = "ABC-123"

# Versioned replay-fixture coverage for the exact MSOLAP/Python handshake requests above.
HANDSHAKE_REPLAY_FIXTURE_MAP = {
    "1_discover_properties_initial": "req_019_discover_properties.xml",
    "2_execute_begin_session": "req_062_execute_begin_session.xml",
    "3_discover_properties_catalog": "req_063_discover_properties_catalog.xml",
    "4_discover_properties_multi": "req_064_discover_properties_multi.xml",
    "5_discover_schema_rowsets": "req_065_discover_schema_rowsets_session.xml",
    "6_mdschema_cubes": "req_066_mdschema_cubes_session.xml",
}


def render_handshake_request(step_name: str, *, session_id: str = HANDSHAKE_SESSION_ID) -> str:
    """Render a concrete SOAP envelope for one handshake request."""
    step = HANDSHAKE_REQUESTS[step_name]
    if "soap" in step:
        return step["soap"]
    return step["soap_template"].format(session_id=session_id)


def run_handshake(url: str):
    """Run the full MSOLAP handshake sequence against our server."""
    print(f"\n{'='*60}")
    print(f"Running MSOLAP handshake against {url}")
    print(f"{'='*60}\n")

    session_id = None
    results = {}

    for step_name, step in HANDSHAKE_REQUESTS.items():
        print(f"\n--- {step['description']} ---")

        if "soap" in step:
            soap = step["soap"]
        else:
            if session_id is None:
                print("  SKIP (no session)")
                continue
            soap = step["soap_template"].format(session_id=session_id)

        headers = {"x-transport-caps-negotiation-flags": step["caps"]}
        status, resp_headers, body = send_soap(url, soap, headers)

        print(f"  Status: {status}")
        print(f"  Response caps: {resp_headers.get('x-transport-caps-negotiation-flags', 'MISSING')}")
        print(f"  Content-Type: {resp_headers.get('Content-Type', 'MISSING')}")
        print(f"  Body size: {len(body)} bytes")

        # Extract session ID from BeginSession response
        if "begin_session" in step_name and body:
            import re
            m = re.search(rb'SessionId="([^"]+)"', body)
            if m:
                session_id = m.group(1).decode()
                print(f"  Session ID: {session_id}")

        # Save response
        resp_file = os.path.join(LOG_DIR, f"our_{step_name}_response.xml")
        with open(resp_file, "wb") as f:
            f.write(body)
        print(f"  Saved to: {resp_file}")

        # Show first part of XML
        if body:
            xml_str = pretty_xml(body)
            # Show first 50 lines
            lines = xml_str.split("\n")[:50]
            print(f"  Response XML (first 50 lines):")
            for line in lines:
                print(f"    {line}")
            if len(xml_str.split("\n")) > 50:
                print(f"    ... ({len(xml_str.split(chr(10)))} total lines)")

        results[step_name] = {
            "status": status,
            "headers": {k: v for k, v in resp_headers.items()},
            "body_size": len(body),
        }

    return results


def run_pbi_comparison(pbi_port: int):
    """Query Power BI for the same data and save for comparison."""
    print(f"\n{'='*60}")
    print(f"Querying Power BI on port {pbi_port}")
    print(f"{'='*60}\n")

    try:
        import win32com.client
    except ImportError:
        print("win32com not available, skipping Power BI comparison")
        return

    conn = win32com.client.Dispatch("ADODB.Connection")
    try:
        conn.Open(f"Provider=MSOLAP;Data Source=localhost:{pbi_port};")
    except Exception as e:
        print(f"Cannot connect to Power BI: {e}")
        return

    for request_type in ["DISCOVER_PROPERTIES", "DISCOVER_SCHEMA_ROWSETS",
                         "MDSCHEMA_CUBES", "MDSCHEMA_DIMENSIONS",
                         "MDSCHEMA_HIERARCHIES", "MDSCHEMA_LEVELS",
                         "MDSCHEMA_MEASURES"]:
        print(f"\n--- Power BI: {request_type} ---")
        try:
            rs = win32com.client.Dispatch("ADODB.Recordset")
            rs.Open(f"SELECT * FROM $system.{request_type}", conn)

            rows = []
            fields = [rs.Fields(i).Name for i in range(rs.Fields.Count)]
            while not rs.EOF:
                row = {}
                for i, fname in enumerate(fields):
                    val = rs.Fields(i).Value
                    row[fname] = str(val) if val is not None else None
                rows.append(row)
                rs.MoveNext()
            rs.Close()

            print(f"  {len(rows)} rows, {len(fields)} fields")
            print(f"  Fields: {fields}")
            if rows:
                print(f"  First row sample: {json.dumps(rows[0], indent=2)[:500]}")

            # Save
            pbi_file = os.path.join(LOG_DIR, f"pbi_{request_type}.json")
            with open(pbi_file, "w") as f:
                json.dump({"fields": fields, "rows": rows}, f, indent=2)
            print(f"  Saved to: {pbi_file}")

        except Exception as e:
            print(f"  Error: {e}")

    conn.Close()


def main():
    parser = argparse.ArgumentParser(description="Compare XMLA responses")
    parser.add_argument("--our-port", type=int, default=5000, help="Our server port (default: 5000)")
    parser.add_argument("--pbi-port", type=int, default=54859, help="Power BI port (default: 54859)")
    parser.add_argument("--skip-pbi", action="store_true", help="Skip Power BI comparison")
    args = parser.parse_args()

    our_url = f"http://localhost:{args.our_port}/xmla"
    run_handshake(our_url)

    if not args.skip_pbi:
        run_pbi_comparison(args.pbi_port)

    print(f"\n\nAll results saved to: {LOG_DIR}")
    print("Compare our_*.xml files with pbi_*.json files to find differences")


if __name__ == "__main__":
    main()
