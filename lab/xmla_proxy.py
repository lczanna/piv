"""
XMLA proxy - captures all SOAP traffic between Excel and a real XMLA server.

Usage:
    uv run --python 3.11 python lab/xmla_proxy.py <target_url> [--port 9090]

Example:
    uv run --python 3.11 python lab/xmla_proxy.py "https://analysis.windows.net/powerbi/asazure/..." --port 9090

Then point Excel at http://localhost:9090/xmla instead of the real server.
All request/response XML is logged to xmla_traffic.log (pretty-printed).
"""
import argparse
import datetime
import os
import sys
import threading
import socket

from http.server import HTTPServer, BaseHTTPRequestHandler
import urllib.request
import urllib.error
from xml.dom import minidom

LOG_DIR = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "var", "log")
os.makedirs(LOG_DIR, exist_ok=True)
LOG_FILE = os.path.join(LOG_DIR, "xmla_traffic.log")
DEFAULT_MAX_RUNTIME_SECONDS = 300.0

_counter = 0
_lock = threading.Lock()


def pretty_xml(data: bytes) -> str:
    """Try to pretty-print XML; fall back to raw string."""
    try:
        return minidom.parseString(data).toprettyxml(indent="  ")
    except Exception:
        return data.decode("utf-8", errors="replace")


def log_exchange(req_num: int, method: str, path: str, req_headers: dict,
                 req_body: bytes, status: int, resp_headers: dict, resp_body: bytes):
    """Append a full request/response exchange to the log file."""
    ts = datetime.datetime.now().isoformat()
    sep = "=" * 80
    with open(LOG_FILE, "a", encoding="utf-8") as f:
        f.write(f"\n{sep}\n")
        f.write(f"[{ts}]  Exchange #{req_num}  {method} {path}\n")
        f.write(f"{sep}\n\n")

        f.write(f"--- REQUEST HEADERS ---\n")
        for k, v in req_headers.items():
            f.write(f"  {k}: {v}\n")
        f.write(f"\n--- REQUEST BODY ({len(req_body)} bytes) ---\n")
        f.write(pretty_xml(req_body) if req_body else "(empty)\n")
        f.write(f"\n\n--- RESPONSE STATUS: {status} ---\n")
        f.write(f"--- RESPONSE HEADERS ---\n")
        for k, v in resp_headers.items():
            f.write(f"  {k}: {v}\n")
        f.write(f"\n--- RESPONSE BODY ({len(resp_body)} bytes) ---\n")
        f.write(pretty_xml(resp_body) if resp_body else "(empty)\n")
        f.write(f"\n")


class ProxyHandler(BaseHTTPRequestHandler):
    target_url = None
    upstream_timeout_seconds = 60.0
    client_read_timeout_seconds = 90.0

    def do_OPTIONS(self):
        self._proxy()

    def do_GET(self):
        self._proxy()

    def do_POST(self):
        self._proxy()

    def _proxy(self):
        global _counter
        with _lock:
            _counter += 1
            req_num = _counter

        # Read request body
        try:
            self.connection.settimeout(self.client_read_timeout_seconds)
        except Exception:
            pass
        content_length = int(self.headers.get("Content-Length", 0))
        try:
            req_body = self.rfile.read(content_length) if content_length > 0 else b""
        except socket.timeout:
            self.send_error(408, "Timed out reading request body from client")
            return

        # Build target URL
        target = self.target_url.rstrip("/") + self.path

        # Forward request
        req_headers = {}
        for key in self.headers:
            val = self.headers[key]
            # Skip hop-by-hop headers
            if key.lower() in ("host", "transfer-encoding"):
                continue
            req_headers[key] = val

        print(f"[#{req_num}] {self.command} {self.path} -> {target} ({len(req_body)} bytes)")

        try:
            req = urllib.request.Request(
                target,
                data=req_body if req_body else None,
                headers=req_headers,
                method=self.command,
            )
            with urllib.request.urlopen(req, timeout=self.upstream_timeout_seconds) as resp:
                status = resp.status
                resp_headers = dict(resp.headers)
                resp_body = resp.read()
        except urllib.error.HTTPError as e:
            status = e.code
            resp_headers = dict(e.headers)
            resp_body = e.read()
        except Exception as e:
            print(f"  Proxy error: {e}")
            self.send_error(502, str(e))
            return

        # Log the exchange
        log_exchange(req_num, self.command, self.path,
                     req_headers, req_body, status, resp_headers, resp_body)

        # Send response back to client
        self.send_response(status)
        for k, v in resp_headers.items():
            if k.lower() in ("transfer-encoding", "connection"):
                continue
            self.send_header(k, v)
        # CORS headers so Excel/MSOLAP can connect
        self.send_header("Access-Control-Allow-Origin", "*")
        self.send_header("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
        self.send_header("Access-Control-Allow-Headers", "*")
        self.end_headers()
        self.wfile.write(resp_body)

        print(f"  [{req_num}] <- {status} ({len(resp_body)} bytes)")

    def log_message(self, fmt, *args):
        pass  # Suppress default logging


def main():
    parser = argparse.ArgumentParser(description="XMLA proxy for traffic capture")
    parser.add_argument("target_url", help="Target XMLA server URL")
    parser.add_argument("--port", type=int, default=9090, help="Local port (default: 9090)")
    parser.add_argument(
        "--upstream-timeout-seconds",
        type=float,
        default=60.0,
        help="Timeout when forwarding request to target XMLA server (default: 60)",
    )
    parser.add_argument(
        "--client-read-timeout-seconds",
        type=float,
        default=90.0,
        help="Timeout while reading request body from Excel/client (default: 90)",
    )
    parser.add_argument(
        "--max-runtime-seconds",
        type=float,
        default=DEFAULT_MAX_RUNTIME_SECONDS,
        help=f"Auto-stop proxy after this many seconds; 0 disables (default: {DEFAULT_MAX_RUNTIME_SECONDS:.0f})",
    )
    args = parser.parse_args()

    ProxyHandler.target_url = args.target_url
    ProxyHandler.upstream_timeout_seconds = max(0.1, float(args.upstream_timeout_seconds))
    ProxyHandler.client_read_timeout_seconds = max(0.1, float(args.client_read_timeout_seconds))

    # Clear previous log
    with open(LOG_FILE, "w", encoding="utf-8") as f:
        f.write(f"XMLA Traffic Capture\n")
        f.write(f"Target: {args.target_url}\n")
        f.write(f"Started: {datetime.datetime.now().isoformat()}\n")

    server = HTTPServer(("0.0.0.0", args.port), ProxyHandler)
    print(f"XMLA Proxy listening on http://localhost:{args.port}/xmla")
    print(f"Forwarding to: {args.target_url}")
    print(f"Upstream timeout: {ProxyHandler.upstream_timeout_seconds:.1f}s")
    print(f"Client read timeout: {ProxyHandler.client_read_timeout_seconds:.1f}s")
    if args.max_runtime_seconds > 0:
        print(f"Max runtime: {float(args.max_runtime_seconds):.1f}s")
    else:
        print("Max runtime: disabled")
    print(f"Traffic log: {LOG_FILE}")
    print(f"Press Ctrl+C to stop")
    print()

    stop_timer = None
    if args.max_runtime_seconds > 0:
        stop_timer = threading.Timer(float(args.max_runtime_seconds), server.shutdown)
        stop_timer.daemon = True
        stop_timer.start()

    try:
        server.serve_forever(poll_interval=0.5)
    except KeyboardInterrupt:
        print("\nStopped.")
    finally:
        if stop_timer is not None:
            stop_timer.cancel()
        server.server_close()


if __name__ == "__main__":
    main()
