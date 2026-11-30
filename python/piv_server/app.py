"""
piv-server FastAPI application.

Can be started two ways:
1. From CLI: create_app(config, conn) with pre-loaded config and DuckDB connection
2. Standalone: loads config from YAML and uses DuckDB backend
"""
from __future__ import annotations

import hashlib
import logging
import os
import threading
import time
from collections import OrderedDict
from concurrent.futures import ThreadPoolExecutor

from fastapi import FastAPI, Request, Response
from fastapi.responses import StreamingResponse
from lxml import etree

from piv_server.mdx.parser import collapse_mdx_whitespace
from piv_server.models.cube_config import CatalogConfig, load_cube_config
from piv_server.xmla.dispatcher import XmlaDispatcher
from piv_server.xmla.namespaces import SOAP_NS, XMLA_NS

logger = logging.getLogger(__name__)


def _env_flag(name: str, default: bool) -> bool:
    raw = os.getenv(name, "1" if default else "0").strip().lower()
    return raw in {"1", "true", "yes", "on"}


def _extract_execute_cache_metadata(
    soap_request: etree._Element,
) -> tuple[tuple[str, str, str], str, str] | None:
    """Return ((session_id, format, statement_digest), normalized_statement, format)."""
    body = soap_request.find(f".//{{{SOAP_NS}}}Body")
    if body is None:
        return None
    execute = body.find(f"{{{XMLA_NS}}}Execute")
    if execute is None:
        return None

    command = execute.find(f"{{{XMLA_NS}}}Command")
    statement = command.findtext(f"{{{XMLA_NS}}}Statement", "") if command is not None else ""
    statement = collapse_mdx_whitespace((statement or "").strip())
    if not statement:
        return None

    fmt = ""
    for el in execute.xpath(".//*[local-name()='PropertyList']/*"):
        if etree.QName(el).localname.lower() == "format":
            fmt = (el.text or "").strip().lower()
            break

    session_id = ""
    header = soap_request.find(f".//{{{SOAP_NS}}}Header")
    if header is not None:
        for child in header:
            if etree.QName(child).localname == "Session":
                session_id = child.get("SessionId", "") or ""
                break

    digest = hashlib.sha1(statement.encode("utf-8")).hexdigest()
    return (session_id, fmt, digest), statement, fmt


def _set_execute_statement(soap_request: etree._Element, statement: str) -> None:
    body = soap_request.find(f".//{{{SOAP_NS}}}Body")
    if body is None:
        return
    execute = body.find(f"{{{XMLA_NS}}}Execute")
    if execute is None:
        return
    command = execute.find(f"{{{XMLA_NS}}}Command")
    if command is None:
        command = etree.SubElement(execute, f"{{{XMLA_NS}}}Command")
    statement_el = command.find(f"{{{XMLA_NS}}}Statement")
    if statement_el is None:
        statement_el = etree.SubElement(command, f"{{{XMLA_NS}}}Statement")
    statement_el.text = statement


def _is_base_collapsed_statement(statement: str) -> bool:
    text = (statement or "").upper()
    return "DRILLDOWNMEMBER(" not in text and "DRILLDOWNLEVEL(" not in text


def _cache_lookup(app: FastAPI, cache_key: tuple[str, str, str]) -> tuple[bytes | None, str]:
    pinned: dict[tuple[str, str, str], bytes] = app.state.execute_response_cache_pinned
    cached = pinned.get(cache_key)
    if cached is not None:
        return cached, "pinned"

    lru_cache: OrderedDict = app.state.execute_response_cache
    cached = lru_cache.get(cache_key)
    if cached is not None:
        lru_cache.move_to_end(cache_key)
        return cached, "lru"

    # Allow session-agnostic cache fallback for startup/global prewarm entries.
    if cache_key[0]:
        global_key = ("", cache_key[1], cache_key[2])
        cached = pinned.get(global_key)
        if cached is not None:
            return cached, "pinned-global"
        cached = lru_cache.get(global_key)
        if cached is not None:
            lru_cache.move_to_end(global_key)
            return cached, "lru-global"
    return None, ""


def _cache_store(
    app: FastAPI,
    *,
    cache_key: tuple[str, str, str],
    statement: str,
    payload: bytes,
) -> None:
    if app.state.execute_response_cache_size <= 0:
        return
    if app.state.execute_cache_pin_base and _is_base_collapsed_statement(statement):
        app.state.execute_response_cache_pinned[cache_key] = payload
        return

    lru_cache: OrderedDict = app.state.execute_response_cache
    lru_cache[cache_key] = payload
    lru_cache.move_to_end(cache_key)
    while len(lru_cache) > app.state.execute_response_cache_size:
        lru_cache.popitem(last=False)


def _run_execute_prewarm(app: FastAPI, request_body: bytes, statement: str) -> None:
    try:
        soap_request = etree.fromstring(request_body)
    except Exception:
        return
    _set_execute_statement(soap_request, statement)
    metadata = _extract_execute_cache_metadata(soap_request)
    if metadata is None:
        return
    cache_key, normalized_statement, _fmt = metadata

    cached, _source = _cache_lookup(app, cache_key)
    if cached is not None:
        return

    with app.state.dispatcher_lock:
        dispatcher: XmlaDispatcher = app.state.dispatcher
        response_payload = dispatcher.handle(soap_request)
    if isinstance(response_payload, (bytes, bytearray)):
        response_bytes = bytes(response_payload)
    else:
        response_bytes = etree.tostring(response_payload, xml_declaration=True, encoding="UTF-8")
    _cache_store(app, cache_key=cache_key, statement=normalized_statement, payload=response_bytes)


def _schedule_execute_prewarm(
    app: FastAPI,
    *,
    request_body: bytes,
    statement: str,
) -> None:
    if not app.state.execute_prewarm_enabled:
        return

    dispatcher: XmlaDispatcher = app.state.dispatcher
    predictor = getattr(dispatcher.execute_handler, "predictive_prewarm_statements", None)
    if not callable(predictor):
        return
    candidates = predictor(statement, max_members=app.state.execute_prewarm_members_per_axis)
    if not candidates:
        return

    max_candidates = app.state.execute_prewarm_max_candidates
    selected = candidates[:max_candidates]
    inflight: set[str] = app.state.execute_prewarm_inflight
    executor: ThreadPoolExecutor = app.state.execute_prewarm_executor
    lock: threading.Lock = app.state.execute_prewarm_lock
    for candidate in selected:
        candidate_digest = hashlib.sha1(candidate.encode("utf-8")).hexdigest()
        with lock:
            if candidate_digest in inflight:
                continue
            inflight.add(candidate_digest)

        def _task(digest: str, mdx_text: str) -> None:
            try:
                _run_execute_prewarm(app, request_body, mdx_text)
            except Exception:
                logger.debug("Execute prewarm failed", exc_info=True)
            finally:
                with lock:
                    inflight.discard(digest)

        executor.submit(_task, candidate_digest, candidate)


def _build_execute_request_body(statement: str, *, fmt: str = "Native") -> bytes:
    statement_escaped = (statement or "").replace("&", "&amp;")
    fmt_value = (fmt or "Native").strip() or "Native"
    return (
        f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>{statement_escaped}</xmla:Statement>
      </xmla:Command>
      <xmla:Properties>
        <xmla:PropertyList>
          <xmla:Format>{fmt_value}</xmla:Format>
        </xmla:PropertyList>
      </xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>"""
    ).encode("utf-8")


def _initial_collapsed_statements(config: CatalogConfig) -> list[str]:
    statements: list[str] = []
    for cube in config.cubes:
        if not cube.measures:
            continue
        measure_name = cube.measures[0].name
        cube_name = cube.name
        statements.append(
            collapse_mdx_whitespace(
                f"SELECT {{[Measures].[{measure_name}]}} ON COLUMNS "
                f"FROM [{cube_name}] "
                "CELL PROPERTIES VALUE, FORMATTED_VALUE, FORMAT_STRING"
            )
        )
        if cube.dimensions and cube.dimensions[0].hierarchy:
            dim = cube.dimensions[0]
            level = dim.hierarchy[0]
            statements.append(
                collapse_mdx_whitespace(
                    f"SELECT NON EMPTY Hierarchize(AddCalculatedMembers({{[Measures].[{measure_name}]}})) ON COLUMNS, "
                    f"NON EMPTY Hierarchize(AddCalculatedMembers({{[{dim.name}].[{level.name}].[All]}})) ON ROWS "
                    f"FROM [{cube_name}] "
                    "CELL PROPERTIES VALUE, FORMATTED_VALUE, FORMAT_STRING"
                )
            )
    return list(dict.fromkeys(statements))


def _schedule_initial_execute_prewarm(app: FastAPI, config: CatalogConfig) -> None:
    if not app.state.execute_initial_prewarm_enabled:
        return
    statements = _initial_collapsed_statements(config)
    if not statements:
        return

    limit = max(0, int(app.state.execute_initial_prewarm_max_statements))
    if limit <= 0:
        return
    executor: ThreadPoolExecutor = app.state.execute_prewarm_executor
    inflight: set[str] = app.state.execute_prewarm_inflight
    lock: threading.Lock = app.state.execute_prewarm_lock
    for statement in statements[:limit]:
        digest = hashlib.sha1(statement.encode("utf-8")).hexdigest()
        with lock:
            if digest in inflight:
                continue
            inflight.add(digest)

        request_body = _build_execute_request_body(statement, fmt="Native")

        def _task(stmt_digest: str, mdx_statement: str, body: bytes) -> None:
            try:
                _run_execute_prewarm(app, body, mdx_statement)
            except Exception:
                logger.debug("Initial execute prewarm failed", exc_info=True)
            finally:
                with lock:
                    inflight.discard(stmt_digest)

        executor.submit(_task, digest, statement, request_body)


def create_app(config: CatalogConfig = None, conn=None, backend_type: str = "duckdb") -> FastAPI:
    """
    Create FastAPI app.

    Args:
        config: Pre-built CatalogConfig (from CLI auto-infer)
        conn: Pre-loaded DuckDB connection (from CLI)
        backend_type: backend name (currently "duckdb")
    """
    app = FastAPI(title="piv-server", docs_url=None, redoc_url=None)
    cache_size_raw = os.getenv("PIV_EXECUTE_CACHE_SIZE", "8").strip()
    try:
        execute_cache_size = max(0, int(cache_size_raw))
    except ValueError:
        execute_cache_size = 8
    app.state.execute_response_cache = OrderedDict()
    app.state.execute_response_cache_pinned = {}
    app.state.execute_response_cache_size = execute_cache_size
    app.state.execute_cache_pin_base = _env_flag("PIV_EXECUTE_CACHE_PIN_BASE", True)
    app.state.execute_prewarm_enabled = _env_flag("PIV_EXECUTE_PREWARM_ENABLED", True)
    prewarm_candidates_raw = os.getenv("PIV_EXECUTE_PREWARM_MAX_CANDIDATES", "6").strip()
    prewarm_members_raw = os.getenv("PIV_EXECUTE_PREWARM_MEMBERS_PER_AXIS", "3").strip()
    prewarm_threads_raw = os.getenv("PIV_EXECUTE_PREWARM_THREADS", "2").strip()
    try:
        app.state.execute_prewarm_max_candidates = max(0, int(prewarm_candidates_raw))
    except ValueError:
        app.state.execute_prewarm_max_candidates = 6
    try:
        app.state.execute_prewarm_members_per_axis = max(1, int(prewarm_members_raw))
    except ValueError:
        app.state.execute_prewarm_members_per_axis = 3
    try:
        prewarm_threads = max(1, int(prewarm_threads_raw))
    except ValueError:
        prewarm_threads = 2
    app.state.execute_prewarm_executor = ThreadPoolExecutor(
        max_workers=prewarm_threads,
        thread_name_prefix="piv-prewarm",
    )
    app.state.execute_prewarm_inflight: set[str] = set()
    app.state.execute_prewarm_lock = threading.Lock()
    app.state.dispatcher_lock = threading.Lock()
    app.state.precache_distinct_values = _env_flag("PIV_PRECACHE_DISTINCT_VALUES", False)
    app.state.execute_initial_prewarm_enabled = _env_flag("PIV_EXECUTE_INITIAL_PREWARM_ENABLED", True)
    initial_prewarm_limit_raw = os.getenv("PIV_EXECUTE_INITIAL_PREWARM_MAX_STATEMENTS", "4").strip()
    try:
        app.state.execute_initial_prewarm_max_statements = max(0, int(initial_prewarm_limit_raw))
    except ValueError:
        app.state.execute_initial_prewarm_max_statements = 4
    app.state.xmla_streaming_enabled = _env_flag("PIV_XMLA_STREAMING_ENABLED", True)
    stream_threshold_raw = os.getenv("PIV_XMLA_STREAMING_MIN_BYTES", "262144").strip()
    try:
        app.state.xmla_streaming_min_bytes = max(0, int(stream_threshold_raw))
    except ValueError:
        app.state.xmla_streaming_min_bytes = 262144
    app.state.execute_stream_cache_enabled = _env_flag("PIV_EXECUTE_STREAM_CACHE", False)

    def _init_dispatcher(init_config: CatalogConfig, init_conn, init_backend: str) -> None:
        dispatcher = XmlaDispatcher(config=init_config, backend_type=init_backend, conn=init_conn)
        app.state.dispatcher = dispatcher
        if app.state.precache_distinct_values:
            started = time.perf_counter()
            dispatcher.preload_static_caches()
            logger.info(
                "Preloaded low-cardinality level members in %.2f ms",
                (time.perf_counter() - started) * 1000.0,
            )
        _schedule_initial_execute_prewarm(app, init_config)

    if config:
        _init_dispatcher(config, conn, backend_type)
    else:
        # Standalone mode: load from config file
        @app.on_event("startup")
        async def startup():
            cfg_path = os.getenv("CUBE_CONFIG", "examples/cubes.yaml")
            cfg = load_cube_config(cfg_path)
            _init_dispatcher(cfg, None, "duckdb")
            logger.info("Server started: backend=duckdb")

    @app.on_event("shutdown")
    async def shutdown():
        executor: ThreadPoolExecutor = app.state.execute_prewarm_executor
        executor.shutdown(wait=False, cancel_futures=True)

    @app.middleware("http")
    async def log_all_requests(request: Request, call_next):
        logger.debug(
            "HTTP %s %s headers=%s",
            request.method,
            request.url.path,
            dict(request.headers),
        )
        response = await call_next(request)
        return response

    @app.api_route("/xmla", methods=["POST", "OPTIONS", "GET"])
    async def xmla_endpoint(request: Request):
        request_started = time.perf_counter()
        # Handle CORS preflight / OPTIONS
        if request.method == "OPTIONS":
            return Response(
                status_code=200,
                headers={
                    "Access-Control-Allow-Origin": "*",
                    "Access-Control-Allow-Methods": "POST, GET, OPTIONS",
                    "Access-Control-Allow-Headers": "*",
                },
            )

        body = await request.body()
        logger.debug("XMLA request: method=%s bytes=%d", request.method, len(body))
        if body and logger.isEnabledFor(logging.DEBUG):
            logger.debug("XMLA body (first 2000): %s", body[:2000])

        # Transport caps negotiation: parse client flags and respond correctly
        # Format: flag0,flag1,flag2,flag3,flag4
        # flag0=0 means "still negotiating", flag0=1 means "negotiation over"
        # flag3=binary XML, flag4=binary compression
        # We only support plain text XML, so all capability flags are 0
        client_caps = request.headers.get("x-transport-caps-negotiation-flags", "")
        if client_caps:
            logger.debug("Client transport caps: %s", client_caps)
        # Mirror flag0 from client: if they say "done negotiating", we confirm
        try:
            client_flag0 = client_caps.split(",")[0].strip() if client_caps else "0"
        except Exception:
            client_flag0 = "0"
        transport_caps = f"{client_flag0},0,0,0,0"

        if not body:
            # Empty HTTP body â€” keep-alive ping or dropped request; ignore gracefully.
            return Response(content=b"", status_code=200, media_type="text/xml")

        try:
            dispatcher: XmlaDispatcher = request.app.state.dispatcher
            parse_started = time.perf_counter()
            soap_request = etree.fromstring(body)
            metadata = _extract_execute_cache_metadata(soap_request)
            parse_ms = (time.perf_counter() - parse_started) * 1000.0

            if metadata is not None:
                execute_cache_key, statement, _fmt = metadata
                cached_response, cache_source = _cache_lookup(request.app, execute_cache_key)
                if cached_response is not None:
                    logger.info("EXECUTE cache hit (%s): %s", cache_source, execute_cache_key[2][:12])
                    return Response(
                        content=cached_response,
                        media_type="text/xml",
                        headers={
                            "Access-Control-Allow-Origin": "*",
                            "x-transport-caps-negotiation-flags": transport_caps,
                        },
                    )

            dispatch_started = time.perf_counter()
            with request.app.state.dispatcher_lock:
                response_payload = dispatcher.handle(soap_request)
            dispatch_ms = (time.perf_counter() - dispatch_started) * 1000.0

            serialize_started = time.perf_counter()
            if isinstance(response_payload, (bytes, bytearray)):
                response_bytes = bytes(response_payload)
            else:
                response_bytes = etree.tostring(response_payload, xml_declaration=True, encoding="UTF-8")
            serialized_size = len(response_bytes)
            serialize_ms = (time.perf_counter() - serialize_started) * 1000.0

            stream_response = (
                request.app.state.xmla_streaming_enabled
                and serialized_size >= request.app.state.xmla_streaming_min_bytes
            )
            cacheable_bytes = (
                response_bytes
                if (not stream_response) or (metadata is not None and request.app.state.execute_stream_cache_enabled)
                else None
            )

            if metadata is not None:
                execute_cache_key, statement, _fmt = metadata
                if cacheable_bytes is not None:
                    _cache_store(
                        request.app,
                        cache_key=execute_cache_key,
                        statement=statement,
                        payload=cacheable_bytes,
                    )
                _schedule_execute_prewarm(
                    request.app,
                    request_body=body,
                    statement=statement,
                )

            logger.info(
                "XMLA request timings parse_ms=%.2f dispatch_ms=%.2f serialize_ms=%.2f total_ms=%.2f",
                parse_ms,
                dispatch_ms,
                serialize_ms,
                (time.perf_counter() - request_started) * 1000.0,
            )
            if stream_response:
                if logger.isEnabledFor(logging.DEBUG):
                    logger.debug("XMLA streaming response bytes=%d", serialized_size)
                return StreamingResponse(
                    iter((response_bytes,)),
                    media_type="text/xml",
                    headers={
                        "Access-Control-Allow-Origin": "*",
                        "x-transport-caps-negotiation-flags": transport_caps,
                    },
                )

            if logger.isEnabledFor(logging.DEBUG):
                logger.debug("XMLA response bytes=%d first1000=%s", len(response_bytes), response_bytes[:1000])

            return Response(
                content=response_bytes,
                media_type="text/xml",
                headers={
                    "Access-Control-Allow-Origin": "*",
                    "x-transport-caps-negotiation-flags": transport_caps,
                },
            )
        except Exception as e:
            logger.exception(f"XMLA error: {e}")
            dispatcher: XmlaDispatcher = request.app.state.dispatcher
            fault = dispatcher.build_soap_fault(str(e))
            return Response(
                content=etree.tostring(fault, xml_declaration=True, encoding="UTF-8"),
                media_type="text/xml",
                status_code=500,
            )

    @app.get("/health")
    async def health():
        dispatcher: XmlaDispatcher = app.state.dispatcher
        return {"status": "ok", "cubes": [c.name for c in dispatcher.config.cubes]}

    return app
