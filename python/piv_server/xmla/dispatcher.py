"""
XMLA Dispatcher — Routes SOAP requests to Discover or Execute handlers.

Handles SOAP session management (BeginSession/Session) that MSOLAP requires.
"""
import logging
import re
import uuid
from xml.sax.saxutils import escape as xml_escape
from lxml import etree

from piv_server.models.cube_config import CatalogConfig
from piv_server.xmla.discover import DiscoverHandler
from piv_server.xmla.execute import ExecuteHandler
from piv_server.xmla.namespaces import NSMAP, SOAP_NS, XMLA_NS

logger = logging.getLogger(__name__)


class XmlaDispatcher:
    def __init__(self, config: CatalogConfig, backend_type: str = "duckdb", conn=None):
        self.config = config
        self._distinct_values_cache: dict[tuple[str, str, str, str, int], list[str]] = {}
        self._cardinality_cache: dict[tuple[str, str, str], int] = {}
        self.execute_handler = ExecuteHandler(
            config,
            backend_type,
            conn=conn,
            distinct_values_cache=self._distinct_values_cache,
            cardinality_cache=self._cardinality_cache,
        )
        self.discover_handler = DiscoverHandler(
            config,
            backend_type=backend_type,
            conn=conn,
            distinct_values_cache=self._distinct_values_cache,
            cardinality_cache=self._cardinality_cache,
        )
        self._sessions: dict[str, bool] = {}

    def preload_static_caches(self) -> None:
        self.discover_handler.preload_distinct_values()

    def handle(self, soap_request: etree._Element, user: str = None) -> etree._Element | bytes:
        body = soap_request.find(f".//{{{SOAP_NS}}}Body")
        if body is None:
            raise ValueError("Missing SOAP Body")

        # Parse session info from SOAP Header
        session_id = self._parse_session(soap_request)

        discover = body.find(f"{{{XMLA_NS}}}Discover")
        if discover is not None:
            request_type = discover.findtext(f"{{{XMLA_NS}}}RequestType", "")
            logger.info(f"DISCOVER: {request_type}")
            response = self.discover_handler.handle(discover, request_type)
            self._add_session_header(response, session_id)
            return response

        execute = body.find(f"{{{XMLA_NS}}}Execute")
        if execute is not None:
            command = execute.find(f"{{{XMLA_NS}}}Command")
            statement = command.findtext(f"{{{XMLA_NS}}}Statement", "") if command is not None else ""
            logger.info(f"EXECUTE: {statement[:200]}")

            # MSOLAP frequently issues DMV rowset queries via Execute:
            #   SELECT * FROM $system.<ROWSET_NAME>
            # Route these to Discover handlers and wrap as ExecuteResponse.
            dmv_match = re.match(
                r"^\s*SELECT\s+\*\s+FROM\s+\$system\.([A-Za-z0-9_]+)(?:\s+WHERE\s+(.+))?\s*$",
                statement,
                re.IGNORECASE,
            )
            if dmv_match:
                request_type = dmv_match.group(1).upper()
                where_clause = dmv_match.group(2)
                logger.info(f"EXECUTE DMV => DISCOVER: {request_type}")
                response = self._handle_execute_dmv(request_type, where_clause)
                self._add_session_header(response, session_id)
                return response

            response = self.execute_handler.handle(execute, statement)
            if isinstance(response, (bytes, bytearray)):
                if session_id is not None:
                    return self._add_session_header_bytes(bytes(response), session_id)
                return bytes(response)
            self._add_session_header(response, session_id)
            return response

        raise ValueError("Unknown XMLA request (expected Discover or Execute)")

    def _parse_session(self, soap_request: etree._Element) -> str | None:
        """Extract or create session from SOAP Header."""
        header = soap_request.find(f"{{{SOAP_NS}}}Header")
        if header is None:
            header = soap_request.find(f".//{{{SOAP_NS}}}Header")

        if header is not None:
            existing_sid: str | None = None
            for child in header:
                local = etree.QName(child).localname
                if local in ("BeginSession", "BeginGetSessionToken"):
                    sid = str(uuid.uuid4()).upper()
                    self._sessions[sid] = True
                    logger.info(f"New session (from {local}): {sid}")
                    return sid
                if local == "Session" and existing_sid is None:
                    sid = child.get("SessionId", "")
                    if sid:
                        existing_sid = sid
            if existing_sid:
                return existing_sid

        return None

    def _add_session_header(self, envelope: etree._Element, session_id: str | None):
        """Add Session header to SOAP response envelope."""
        if session_id is None:
            return
        # Insert Header before Body
        body = envelope.find(f"{{{SOAP_NS}}}Body")
        header = etree.Element(f"{{{SOAP_NS}}}Header")
        session_el = etree.SubElement(header, f"{{{XMLA_NS}}}Session")
        session_el.set("SessionId", session_id)
        if body is not None:
            envelope.insert(list(envelope).index(body), header)
        else:
            envelope.insert(0, header)

    @staticmethod
    def _add_session_header_bytes(payload: bytes, session_id: str) -> bytes:
        if not session_id:
            return payload
        body_idx = payload.find(b"<soap:Body")
        if body_idx <= 0:
            return payload
        if b"<soap:Header>" in payload[:body_idx]:
            return payload
        header = (
            f'<soap:Header><xmla:Session SessionId="{xml_escape(session_id)}"/></soap:Header>'
        ).encode("utf-8")
        return payload[:body_idx] + header + payload[body_idx:]

    def build_soap_fault(self, message: str) -> etree._Element:
        envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
        body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
        fault = etree.SubElement(body, f"{{{SOAP_NS}}}Fault")
        faultcode = etree.SubElement(fault, "faultcode")
        faultcode.text = "soap:Server"
        faultstring = etree.SubElement(fault, "faultstring")
        faultstring.text = message
        return envelope

    def _handle_execute_dmv(self, request_type: str, where_clause: str | None) -> etree._Element:
        """Handle SELECT * FROM $system.<rowset> style queries."""
        discover = etree.Element(f"{{{XMLA_NS}}}Discover")
        rt = etree.SubElement(discover, f"{{{XMLA_NS}}}RequestType")
        rt.text = request_type

        restrictions = etree.SubElement(discover, f"{{{XMLA_NS}}}Restrictions")
        rl = etree.SubElement(restrictions, f"{{{XMLA_NS}}}RestrictionList")

        # Minimal WHERE parser for common DMV filters like:
        #   WHERE PropertyName = 'ProviderName'
        #   WHERE [CATALOG_NAME] = 'auto'
        if where_clause:
            m = re.match(
                r"\[?([A-Za-z0-9_]+)\]?\s*=\s*'([^']*)'",
                where_clause.strip(),
                re.IGNORECASE,
            )
            if m:
                key, value = m.group(1), m.group(2)
                re_el = etree.SubElement(rl, key)
                re_el.text = value

        props = etree.SubElement(discover, f"{{{XMLA_NS}}}Properties")
        etree.SubElement(props, f"{{{XMLA_NS}}}PropertyList")

        response = self.discover_handler.handle(discover, request_type)
        body = response.find(f"{{{SOAP_NS}}}Body")
        if body is not None:
            dr = body.find(f"{{{XMLA_NS}}}DiscoverResponse")
            if dr is not None:
                dr.tag = f"{{{XMLA_NS}}}ExecuteResponse"
        return response
