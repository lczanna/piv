"""
TCP proxy recorder for MSOLAP <-> Analysis Services traffic.

This script is development tooling (not runtime product code).
It records raw chunks and best-effort SOAP envelopes for later inspection.

Usage examples:
  uv run --python 3.11 python lab/tcp_proxy.py --auto-detect-pbi
  uv run --python 3.11 python lab/tcp_proxy.py --target-port 54859 --listen-port 5555 --session rows_columns
"""

from __future__ import annotations

import argparse
import asyncio
import datetime as dt
import json
import os
import re
import sys
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any


BUFFER_READ_SIZE = 65536
MAX_BUFFER_BYTES = 2 * 1024 * 1024
DIME_HEADER_BYTES = 12
DEFAULT_CONNECT_TIMEOUT_SECONDS = 10.0
DEFAULT_CONNECTION_IDLE_TIMEOUT_SECONDS = 90.0
DEFAULT_MAX_RUNTIME_SECONDS = 300.0
# Clear all known DIME negotiation bits (including bit0).
# In practice, leaving bit0 enabled can keep traffic in opaque secured blobs
# even when media type flips to text/xml.
DEFAULT_DIME_NEGOTIATION_MASK = 0x1F


def _utc_now() -> str:
    return dt.datetime.now(dt.timezone.utc).isoformat()


def _session_slug(raw: str) -> str:
    out = re.sub(r"[^a-zA-Z0-9._-]+", "_", raw.strip())
    return out.strip("_") or "session"


def _find_envelopes(buffer: bytes) -> tuple[list[bytes], bytes]:
    """
    Extract complete SOAP envelopes from a byte buffer.
    Best effort only: we search for a start marker and a corresponding end marker.
    """
    docs: list[bytes] = []
    search_pos = 0
    while True:
        starts = []
        for marker in (b"<soap:Envelope", b"<SOAP-ENV:Envelope", b"<Envelope"):
            idx = buffer.find(marker, search_pos)
            if idx >= 0:
                starts.append(idx)
        if not starts:
            break

        start = min(starts)
        end_candidates = []
        for marker in (b"</soap:Envelope>", b"</SOAP-ENV:Envelope>", b"</Envelope>"):
            idx = buffer.find(marker, start)
            if idx >= 0:
                end_candidates.append((idx, marker))
        if not end_candidates:
            break

        end_idx, end_marker = min(end_candidates, key=lambda t: t[0])
        doc_end = end_idx + len(end_marker)
        docs.append(buffer[start:doc_end])
        buffer = buffer[doc_end:]
        search_pos = 0

    if len(buffer) > MAX_BUFFER_BYTES:
        # Keep trailing bytes only; avoid unbounded growth on malformed streams.
        buffer = buffer[-MAX_BUFFER_BYTES:]
    return docs, buffer


def _pad4(n: int) -> int:
    return (n + 3) & ~3


def _try_parse_dime_record(buf: bytes, start: int = 0) -> tuple[int, int, int, int, int] | None:
    """
    Parse a DIME record header and return tuple:
      (total_len, options_len, id_len, type_len, data_len)
    Returns None if there are not enough bytes yet or if header is implausible.
    """
    if len(buf) - start < DIME_HEADER_BYTES:
        return None

    options_len = int.from_bytes(buf[start + 2:start + 4], "big")
    id_len = int.from_bytes(buf[start + 4:start + 6], "big")
    type_len = int.from_bytes(buf[start + 6:start + 8], "big")
    data_len = int.from_bytes(buf[start + 8:start + 12], "big")

    total = (
        DIME_HEADER_BYTES
        + _pad4(options_len)
        + _pad4(id_len)
        + _pad4(type_len)
        + _pad4(data_len)
    )
    if total <= 0 or total > 64 * 1024 * 1024:
        return None
    if len(buf) - start < total:
        return None
    return total, options_len, id_len, type_len, data_len


def _extract_dime_xml_records(buffer: bytes) -> tuple[list[bytes], bytes]:
    """
    Extract text/xml SOAP payloads from complete DIME records in the buffer.
    Returns (xml_documents, remainder_bytes).
    """
    docs: list[bytes] = []
    pos = 0
    while True:
        parsed = _try_parse_dime_record(buffer, pos)
        if parsed is None:
            break
        total, options_len, id_len, type_len, data_len = parsed

        rec_start = pos
        options_start = rec_start + DIME_HEADER_BYTES
        id_start = options_start + _pad4(options_len)
        type_start = id_start + _pad4(id_len)
        data_start = type_start + _pad4(type_len)

        media_type = buffer[type_start:type_start + type_len].decode("ascii", errors="ignore").lower()
        payload = buffer[data_start:data_start + data_len]
        if "text/xml" in media_type:
            docs.append(payload)
        pos += total

    return docs, buffer[pos:]


class DimeOptionRewriter:
    """
    Stateful stream rewriter for DIME option bits.

    Used to clear SX/XPRESS negotiation flags so traffic can stay text/xml.
    """

    def __init__(self, mask: int) -> None:
        self._mask = int(mask) & 0xFF
        self._buffer = b""

    def feed(self, data: bytes) -> bytes:
        self._buffer += data
        out = bytearray()
        pos = 0

        while True:
            parsed = _try_parse_dime_record(self._buffer, pos)
            if parsed is None:
                break
            total, options_len, _id_len, _type_len, _data_len = parsed
            rec = bytearray(self._buffer[pos:pos + total])
            if options_len >= 1:
                opt_idx = DIME_HEADER_BYTES
                rec[opt_idx] = rec[opt_idx] & (~self._mask & 0xFF)
            out.extend(rec)
            pos += total

        if pos:
            self._buffer = self._buffer[pos:]
        return bytes(out)

    def flush(self) -> bytes:
        tail = self._buffer
        self._buffer = b""
        return tail


@dataclass
class ConnectionRecorder:
    connection_id: int
    base_dir: Path
    client_addr: str
    target_addr: str
    started_at: str = field(default_factory=_utc_now)
    ended_at: str | None = None
    chunk_count: dict[str, int] = field(default_factory=lambda: {"client_to_server": 0, "server_to_client": 0})
    envelope_count: dict[str, int] = field(default_factory=lambda: {"client_to_server": 0, "server_to_client": 0})
    bytes_count: dict[str, int] = field(default_factory=lambda: {"client_to_server": 0, "server_to_client": 0})
    _buffers: dict[str, bytes] = field(default_factory=lambda: {"client_to_server": b"", "server_to_client": b""})
    _dime_buffers: dict[str, bytes] = field(default_factory=lambda: {"client_to_server": b"", "server_to_client": b""})

    def __post_init__(self) -> None:
        self.dir = self.base_dir / f"connection_{self.connection_id}"
        self.dir.mkdir(parents=True, exist_ok=True)

    def record_chunk(self, direction: str, data: bytes) -> None:
        self.chunk_count[direction] += 1
        self.bytes_count[direction] += len(data)
        chunk_seq = self.chunk_count[direction] - 1
        chunk_file = self.dir / f"{chunk_seq:04d}_{direction}.bin"
        chunk_file.write_bytes(data)

        # 1) Prefer deterministic extraction from DIME text/xml records.
        dime_buf = self._dime_buffers[direction] + data
        dime_docs, dime_remainder = _extract_dime_xml_records(dime_buf)
        self._dime_buffers[direction] = dime_remainder
        for doc in dime_docs:
            env_seq = self.envelope_count[direction]
            self.envelope_count[direction] += 1
            xml_file = self.dir / f"{env_seq:04d}_{direction}.xml"
            xml_file.write_bytes(doc)

        # 2) Keep marker-based fallback as a safety net for non-DIME traffic.
        buf = self._buffers[direction] + data
        docs, remainder = _find_envelopes(buf)
        self._buffers[direction] = remainder
        for doc in docs:
            env_seq = self.envelope_count[direction]
            self.envelope_count[direction] += 1
            xml_file = self.dir / f"{env_seq:04d}_{direction}.xml"
            xml_file.write_bytes(doc)

    def close(self) -> None:
        self.ended_at = _utc_now()
        for direction in ("client_to_server", "server_to_client"):
            fallback_rem = self._buffers[direction]
            dime_rem = self._dime_buffers[direction]
            if fallback_rem:
                tail_file = self.dir / f"tail_{direction}.bin"
                tail_file.write_bytes(fallback_rem)
            if dime_rem:
                tail_file = self.dir / f"tail_dime_{direction}.bin"
                tail_file.write_bytes(dime_rem)
        self._buffers = {"client_to_server": b"", "server_to_client": b""}
        self._dime_buffers = {"client_to_server": b"", "server_to_client": b""}

    def to_metadata(self) -> dict[str, Any]:
        exchanges = min(self.envelope_count["client_to_server"], self.envelope_count["server_to_client"])
        return {
            "id": self.connection_id,
            "started": self.started_at,
            "ended": self.ended_at,
            "client_addr": self.client_addr,
            "target_addr": self.target_addr,
            "chunks": self.chunk_count,
            "envelopes": self.envelope_count,
            "bytes": self.bytes_count,
            "logical_exchanges": exchanges,
        }


class SessionRecorder:
    def __init__(self, listen_port: int, target_host: str, target_port: int, session_name: str | None) -> None:
        now = dt.datetime.now().strftime("%Y%m%d_%H%M%S")
        slug = _session_slug(session_name) if session_name else "session"
        root = Path(__file__).resolve().parent / "recordings"
        root.mkdir(parents=True, exist_ok=True)
        self.session_dir = root / f"{now}_{slug}"
        self.session_dir.mkdir(parents=True, exist_ok=True)
        self.meta_path = self.session_dir / "metadata.json"
        self.started = _utc_now()
        self.listen_port = listen_port
        self.target_host = target_host
        self.target_port = target_port
        self.connections: dict[int, ConnectionRecorder] = {}
        self._next_conn_id = 0
        self._meta_lock = asyncio.Lock()

    async def new_connection(self, client_addr: str, target_addr: str) -> ConnectionRecorder:
        async with self._meta_lock:
            conn_id = self._next_conn_id
            self._next_conn_id += 1
        rec = ConnectionRecorder(
            connection_id=conn_id,
            base_dir=self.session_dir,
            client_addr=client_addr,
            target_addr=target_addr,
        )
        self.connections[conn_id] = rec
        await self.flush_metadata()
        return rec

    async def close_connection(self, conn_id: int) -> None:
        rec = self.connections.get(conn_id)
        if rec is None:
            return
        rec.close()
        await self.flush_metadata()

    async def flush_metadata(self) -> None:
        async with self._meta_lock:
            payload = {
                "started": self.started,
                "updated": _utc_now(),
                "listen_port": self.listen_port,
                "target_host": self.target_host,
                "target_port": self.target_port,
                "session_dir": str(self.session_dir),
                "connections": [self.connections[k].to_metadata() for k in sorted(self.connections)],
            }
            self.meta_path.write_text(json.dumps(payload, indent=2), encoding="utf-8")


async def _pipe(
    src: asyncio.StreamReader,
    dst: asyncio.StreamWriter,
    recorder: ConnectionRecorder,
    direction: str,
    idle_timeout_seconds: float,
    rewriter: DimeOptionRewriter | None = None,
) -> None:
    try:
        while True:
            try:
                if idle_timeout_seconds > 0:
                    data = await asyncio.wait_for(src.read(BUFFER_READ_SIZE), timeout=idle_timeout_seconds)
                else:
                    data = await src.read(BUFFER_READ_SIZE)
            except asyncio.TimeoutError:
                print(
                    f"[conn {recorder.connection_id}] {direction} idle timeout "
                    f"after {idle_timeout_seconds:.1f}s"
                )
                break
            if not data:
                break
            out = rewriter.feed(data) if rewriter is not None else data
            if out:
                recorder.record_chunk(direction, out)
                dst.write(out)
                await dst.drain()
    finally:
        if rewriter is not None:
            tail = rewriter.flush()
            if tail:
                recorder.record_chunk(direction, tail)
                dst.write(tail)
                await dst.drain()
        try:
            dst.write_eof()
        except Exception:
            pass


async def _handle_client(
    reader: asyncio.StreamReader,
    writer: asyncio.StreamWriter,
    session: SessionRecorder,
    target_host: str,
    target_port: int,
    clear_dime_mask: int,
    connect_timeout_seconds: float,
    connection_idle_timeout_seconds: float,
) -> None:
    peer = writer.get_extra_info("peername")
    client_addr = f"{peer[0]}:{peer[1]}" if isinstance(peer, tuple) else str(peer)
    target_addr = f"{target_host}:{target_port}"

    conn = await session.new_connection(client_addr, target_addr)
    print(f"[conn {conn.connection_id}] open {client_addr} -> {target_addr}")

    try:
        if connect_timeout_seconds > 0:
            target_reader, target_writer = await asyncio.wait_for(
                asyncio.open_connection(target_host, target_port),
                timeout=connect_timeout_seconds,
            )
        else:
            target_reader, target_writer = await asyncio.open_connection(target_host, target_port)
    except Exception as exc:
        print(f"[conn {conn.connection_id}] target connect failed: {exc}")
        writer.close()
        await writer.wait_closed()
        await session.close_connection(conn.connection_id)
        return

    try:
        c2s_rewriter = DimeOptionRewriter(clear_dime_mask) if clear_dime_mask else None
        s2c_rewriter = DimeOptionRewriter(clear_dime_mask) if clear_dime_mask else None
        t1 = asyncio.create_task(
            _pipe(
                reader,
                target_writer,
                conn,
                "client_to_server",
                connection_idle_timeout_seconds,
                c2s_rewriter,
            )
        )
        t2 = asyncio.create_task(
            _pipe(
                target_reader,
                writer,
                conn,
                "server_to_client",
                connection_idle_timeout_seconds,
                s2c_rewriter,
            )
        )
        await asyncio.wait({t1, t2}, return_when=asyncio.FIRST_COMPLETED)
        for task in (t1, t2):
            task.cancel()
            try:
                await task
            except Exception:
                pass
    finally:
        writer.close()
        target_writer.close()
        try:
            await writer.wait_closed()
        except Exception:
            pass
        try:
            await target_writer.wait_closed()
        except Exception:
            pass
        await session.close_connection(conn.connection_id)
        print(f"[conn {conn.connection_id}] closed")


def _resolve_target_port(auto_detect: bool, target_port: int | None) -> int:
    if target_port is not None:
        return target_port
    if not auto_detect:
        raise SystemExit("Provide --target-port or use --auto-detect-pbi.")
    try:
        from find_pbi_port import find_latest_powerbi_port  # local lab module
    except Exception as exc:
        try:
            sys.path.insert(0, str(Path(__file__).resolve().parent))
            from find_pbi_port import find_latest_powerbi_port  # type: ignore[no-redef]
        except Exception as exc2:
            raise SystemExit(f"Could not import find_pbi_port helper: {exc2}") from exc2
    return find_latest_powerbi_port()


async def _run(args: argparse.Namespace) -> None:
    target_port = _resolve_target_port(args.auto_detect_pbi, args.target_port)
    connect_timeout_seconds = max(0.0, float(args.connect_timeout_seconds))
    connection_idle_timeout_seconds = max(0.0, float(args.connection_idle_timeout_seconds))
    max_runtime_seconds = max(0.0, float(args.max_runtime_seconds))
    session = SessionRecorder(
        listen_port=args.listen_port,
        target_host=args.target_host,
        target_port=target_port,
        session_name=args.session,
    )
    await session.flush_metadata()

    server = await asyncio.start_server(
        lambda r, w: _handle_client(
            r,
            w,
            session,
            args.target_host,
            target_port,
            args.clear_dime_mask if args.clear_dime_mask else (DEFAULT_DIME_NEGOTIATION_MASK if args.force_text_xml else 0),
            connect_timeout_seconds,
            connection_idle_timeout_seconds,
        ),
        host=args.listen_host,
        port=args.listen_port,
    )
    sockets = ", ".join(str(sock.getsockname()) for sock in (server.sockets or []))
    print("TCP proxy recorder started")
    print(f"  listen: {sockets}")
    print(f"  target: {args.target_host}:{target_port}")
    print(f"  recordings: {session.session_dir}")
    print(f"  connect timeout: {connect_timeout_seconds:.1f}s")
    if connection_idle_timeout_seconds > 0:
        print(f"  idle timeout: {connection_idle_timeout_seconds:.1f}s")
    else:
        print("  idle timeout: disabled")
    if max_runtime_seconds > 0:
        print(f"  max runtime: {max_runtime_seconds:.1f}s")
    else:
        print("  max runtime: disabled")
    if args.force_text_xml:
        print(f"  mode: force text/xml (clears DIME option mask 0x{DEFAULT_DIME_NEGOTIATION_MASK:02X})")
    elif args.clear_dime_mask:
        print(f"  mode: clear DIME option mask 0x{int(args.clear_dime_mask) & 0xFF:02X}")
    print("Press Ctrl+C to stop.")
    try:
        async with server:
            if max_runtime_seconds > 0:
                try:
                    await asyncio.wait_for(server.serve_forever(), timeout=max_runtime_seconds)
                except asyncio.TimeoutError:
                    print(f"Max runtime reached ({max_runtime_seconds:.1f}s). Stopping proxy.")
            else:
                await server.serve_forever()
    except asyncio.CancelledError:
        pass
    finally:
        await session.flush_metadata()


def main() -> None:
    parser = argparse.ArgumentParser(description="Record MSOLAP TCP traffic between Excel and Power BI AS.")
    parser.add_argument("--listen-host", default="127.0.0.1", help="Proxy listen host (default: 127.0.0.1)")
    parser.add_argument("--listen-port", type=int, default=5555, help="Proxy listen port (default: 5555)")
    parser.add_argument("--target-host", default="127.0.0.1", help="Target host (default: 127.0.0.1)")
    parser.add_argument("--target-port", type=int, help="Target Power BI AS port")
    parser.add_argument("--auto-detect-pbi", action="store_true", help="Auto-detect Power BI AS port")
    parser.add_argument("--session", default="", help="Optional session label for output directory name")
    parser.add_argument(
        "--connect-timeout-seconds",
        type=float,
        default=DEFAULT_CONNECT_TIMEOUT_SECONDS,
        help=f"Timeout for initial connect to target (default: {DEFAULT_CONNECT_TIMEOUT_SECONDS:.0f})",
    )
    parser.add_argument(
        "--connection-idle-timeout-seconds",
        type=float,
        default=DEFAULT_CONNECTION_IDLE_TIMEOUT_SECONDS,
        help=(
            "Timeout for no bytes received on either leg; 0 disables "
            f"(default: {DEFAULT_CONNECTION_IDLE_TIMEOUT_SECONDS:.0f})"
        ),
    )
    parser.add_argument(
        "--max-runtime-seconds",
        type=float,
        default=DEFAULT_MAX_RUNTIME_SECONDS,
        help=f"Auto-stop proxy after this many seconds; 0 disables (default: {DEFAULT_MAX_RUNTIME_SECONDS:.0f})",
    )
    parser.add_argument(
        "--force-text-xml",
        action="store_true",
        help="Clear SX/XPRESS DIME negotiation bits to keep payloads as text/xml when possible",
    )
    parser.add_argument(
        "--clear-dime-mask",
        type=lambda raw: int(raw, 0),
        default=0,
        help="Clear only the specified DIME option bitmask (for example 0x01)",
    )
    args = parser.parse_args()

    try:
        asyncio.run(_run(args))
    except KeyboardInterrupt:
        print("Stopped.")


if __name__ == "__main__":
    main()
