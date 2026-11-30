"""
Static data and loaders for XMLA Discover metadata.
"""

from __future__ import annotations

import json
import logging
from pathlib import Path

logger = logging.getLogger(__name__)
def _load_powerbi_restriction_masks() -> dict[str, int]:
    """
    Load RestrictionMask values from captured Power BI schema metadata.
    Falls back to computed masks if file is unavailable.
    """
    python_root = Path(__file__).resolve().parents[2]
    repo_root = python_root.parent
    candidates = [
        python_root / "piv_server" / "xmla" / "data" / "pbi_DISCOVER_SCHEMA_ROWSETS.json",
        repo_root / "var" / "log" / "pbi_DISCOVER_SCHEMA_ROWSETS.json",
    ]
    candidate = next((p for p in candidates if p.exists()), None)
    if candidate is None:
        return {}
    try:
        raw = json.loads(candidate.read_text(encoding="utf-8"))
        rows = raw.get("rows", [])
        out: dict[str, int] = {}
        for row in rows:
            name = row.get("SchemaName")
            mask = row.get("RestrictionsMask")
            if not name:
                continue
            try:
                out[name] = int(mask) if mask is not None else 0
            except Exception:
                out[name] = 0
        return out
    except Exception:
        return {}


_POWERBI_RESTRICTION_MASKS = _load_powerbi_restriction_masks()


def _load_powerbi_schema_restrictions() -> dict[str, list[tuple[str, str]]]:
    """
    Load full schema restriction definitions captured from Power BI.
    """
    python_root = Path(__file__).resolve().parents[2]
    repo_root = python_root.parent
    candidates = [
        python_root / "piv_server" / "xmla" / "data" / "pbi_schema_restrictions_map.json",
        repo_root / "var" / "log" / "pbi_schema_restrictions_map.json",
    ]
    candidate = next((p for p in candidates if p.exists()), None)
    if candidate is None:
        return {}
    try:
        raw = json.loads(candidate.read_text(encoding="utf-8"))
        out: dict[str, list[tuple[str, str]]] = {}
        for schema_name, items in raw.items():
            parsed: list[tuple[str, str]] = []
            if not isinstance(items, list):
                out[schema_name] = parsed
                continue
            for item in items:
                if not isinstance(item, dict):
                    continue
                rname = str(item.get("Name") or "").strip()
                rtype = str(item.get("Type") or "xsd:string").strip()
                if not rname:
                    continue
                parsed.append((rname, rtype or "xsd:string"))
            out[schema_name] = parsed
        return out
    except Exception:
        return {}


_POWERBI_SCHEMA_RESTRICTIONS = _load_powerbi_schema_restrictions()

# Some rowsets can legitimately return 0 rows, but MSOLAP still expects
# the column schema to be present.
_EMPTY_ROWSET_COLUMNS: dict[str, list[str]] = {
    "DISCOVER_LITERALS": [
        "LiteralName",
        "LiteralValue",
        "LiteralInvalidChars",
        "LiteralInvalidStartingChars",
        "LiteralMaxLength",
        "LiteralNameEnumValue",
    ],
    "MDSCHEMA_SETS": [
        "CATALOG_NAME",
        "SCHEMA_NAME",
        "CUBE_NAME",
        "SET_NAME",
        "SCOPE",
        "DESCRIPTION",
        "EXPRESSION",
        "DIMENSIONS",
        "SET_CAPTION",
        "SET_DISPLAY_FOLDER",
        "SET_EVALUATION_CONTEXT",
    ],
    "MDSCHEMA_KPIS": [
        "CATALOG_NAME",
        "SCHEMA_NAME",
        "CUBE_NAME",
        "MEASUREGROUP_NAME",
        "KPI_NAME",
        "KPI_CAPTION",
        "KPI_DESCRIPTION",
        "KPI_DISPLAY_FOLDER",
        "KPI_VALUE",
        "KPI_GOAL",
        "KPI_STATUS",
        "KPI_TREND",
        "KPI_STATUS_GRAPHIC",
        "KPI_TREND_GRAPHIC",
        "KPI_WEIGHT",
        "KPI_CURRENT_TIME_MEMBER",
        "KPI_PARENT_KPI_NAME",
        "ANNOTATIONS",
        "SCOPE",
    ],
    "MDSCHEMA_PROPERTIES": [
        "CATALOG_NAME",
        "SCHEMA_NAME",
        "CUBE_NAME",
        "DIMENSION_UNIQUE_NAME",
        "HIERARCHY_UNIQUE_NAME",
        "LEVEL_UNIQUE_NAME",
        "MEMBER_UNIQUE_NAME",
        "PROPERTY_TYPE",
        "PROPERTY_NAME",
        "PROPERTY_CAPTION",
        "DATA_TYPE",
        "CHARACTER_MAXIMUM_LENGTH",
        "CHARACTER_OCTET_LENGTH",
        "NUMERIC_PRECISION",
        "NUMERIC_SCALE",
        "DESCRIPTION",
        "PROPERTY_CONTENT_TYPE",
        "SQL_COLUMN_NAME",
        "LANGUAGE",
        "PROPERTY_ORIGIN",
        "PROPERTY_ATTRIBUTE_HIERARCHY_NAME",
        "PROPERTY_CARDINALITY",
        "MIME_TYPE",
        "PROPERTY_IS_VISIBLE",
    ],
    "MDSCHEMA_MEASUREGROUPS": [
        "CATALOG_NAME",
        "SCHEMA_NAME",
        "CUBE_NAME",
        "MEASUREGROUP_NAME",
        "DESCRIPTION",
        "IS_WRITE_ENABLED",
        "MEASUREGROUP_CAPTION",
    ],
    "MDSCHEMA_MEASUREGROUP_DIMENSIONS": [
        "CATALOG_NAME",
        "SCHEMA_NAME",
        "CUBE_NAME",
        "MEASUREGROUP_NAME",
        "MEASUREGROUP_CARDINALITY",
        "DIMENSION_UNIQUE_NAME",
        "DIMENSION_CARDINALITY",
        "DIMENSION_IS_VISIBLE",
        "DIMENSION_IS_FACT_DIMENSION",
        "DIMENSION_PATH",
        "DIMENSION_GRANULARITY",
    ],
}

_ROWSET_COLUMN_TYPES: dict[str, dict[str, str]] = {
    "MDSCHEMA_CUBES": {
        "CATALOG_NAME": "xsd:string",
        "SCHEMA_NAME": "xsd:string",
        "CUBE_NAME": "xsd:string",
        "CUBE_TYPE": "xsd:string",
        "CUBE_GUID": "xsd:string",
        "CREATED_ON": "xsd:dateTime",
        "LAST_SCHEMA_UPDATE": "xsd:dateTime",
        "SCHEMA_UPDATED_BY": "xsd:string",
        "LAST_DATA_UPDATE": "xsd:dateTime",
        "DATA_UPDATED_BY": "xsd:string",
        "DESCRIPTION": "xsd:string",
        "IS_DRILLTHROUGH_ENABLED": "xsd:boolean",
        "IS_LINKABLE": "xsd:boolean",
        "IS_WRITE_ENABLED": "xsd:boolean",
        "IS_SQL_ENABLED": "xsd:boolean",
        "CUBE_CAPTION": "xsd:string",
        "BASE_CUBE_NAME": "xsd:string",
        "CUBE_SOURCE": "xsd:int",
        "PREFERRED_QUERY_PATTERNS": "xsd:int",
    },
    "MDSCHEMA_DIMENSIONS": {
        "CATALOG_NAME": "xsd:string",
        "SCHEMA_NAME": "xsd:string",
        "CUBE_NAME": "xsd:string",
        "DIMENSION_NAME": "xsd:string",
        "DIMENSION_UNIQUE_NAME": "xsd:string",
        "DIMENSION_GUID": "xsd:string",
        "DIMENSION_CAPTION": "xsd:string",
        "DIMENSION_ORDINAL": "xsd:double",
        "DIMENSION_TYPE": "xsd:int",
        "DIMENSION_CARDINALITY": "xsd:double",
        "DEFAULT_HIERARCHY": "xsd:string",
        "DESCRIPTION": "xsd:string",
        "IS_VIRTUAL": "xsd:boolean",
        "IS_READWRITE": "xsd:boolean",
        "DIMENSION_UNIQUE_SETTINGS": "xsd:int",
        "DIMENSION_MASTER_NAME": "xsd:string",
        "DIMENSION_IS_VISIBLE": "xsd:boolean",
    },
    "MDSCHEMA_HIERARCHIES": {
        "CATALOG_NAME": "xsd:string",
        "SCHEMA_NAME": "xsd:string",
        "CUBE_NAME": "xsd:string",
        "DIMENSION_UNIQUE_NAME": "xsd:string",
        "HIERARCHY_NAME": "xsd:string",
        "HIERARCHY_UNIQUE_NAME": "xsd:string",
        "HIERARCHY_GUID": "xsd:string",
        "HIERARCHY_CAPTION": "xsd:string",
        "DIMENSION_TYPE": "xsd:int",
        "HIERARCHY_CARDINALITY": "xsd:double",
        "DEFAULT_MEMBER": "xsd:string",
        "ALL_MEMBER": "xsd:string",
        "DESCRIPTION": "xsd:string",
        "STRUCTURE": "xsd:int",
        "IS_VIRTUAL": "xsd:boolean",
        "IS_READWRITE": "xsd:boolean",
        "DIMENSION_UNIQUE_SETTINGS": "xsd:int",
        "DIMENSION_MASTER_UNIQUE_NAME": "xsd:string",
        "DIMENSION_IS_VISIBLE": "xsd:boolean",
        "HIERARCHY_ORDINAL": "xsd:double",
        "DIMENSION_IS_SHARED": "xsd:boolean",
        "HIERARCHY_IS_VISIBLE": "xsd:boolean",
        "HIERARCHY_ORIGIN": "xsd:int",
        "HIERARCHY_DISPLAY_FOLDER": "xsd:string",
        "INSTANCE_SELECTION": "xsd:int",
        "GROUPING_BEHAVIOR": "xsd:int",
        "STRUCTURE_TYPE": "xsd:string",
    },
    "MDSCHEMA_LEVELS": {
        "CATALOG_NAME": "xsd:string",
        "SCHEMA_NAME": "xsd:string",
        "CUBE_NAME": "xsd:string",
        "DIMENSION_UNIQUE_NAME": "xsd:string",
        "HIERARCHY_UNIQUE_NAME": "xsd:string",
        "LEVEL_NAME": "xsd:string",
        "LEVEL_UNIQUE_NAME": "xsd:string",
        "LEVEL_GUID": "xsd:string",
        "LEVEL_CAPTION": "xsd:string",
        "LEVEL_NUMBER": "xsd:double",
        "LEVEL_CARDINALITY": "xsd:double",
        "LEVEL_TYPE": "xsd:int",
        "DESCRIPTION": "xsd:string",
        "CUSTOM_ROLLUP_SETTINGS": "xsd:int",
        "LEVEL_UNIQUE_SETTINGS": "xsd:int",
        "LEVEL_IS_VISIBLE": "xsd:boolean",
        "LEVEL_ORDERING_PROPERTY": "xsd:string",
        "LEVEL_DBTYPE": "xsd:int",
        "LEVEL_MASTER_UNIQUE_NAME": "xsd:string",
        "LEVEL_NAME_SQL_COLUMN_NAME": "xsd:string",
        "LEVEL_KEY_SQL_COLUMN_NAME": "xsd:string",
        "LEVEL_UNIQUE_NAME_SQL_COLUMN_NAME": "xsd:string",
        "LEVEL_ATTRIBUTE_HIERARCHY_NAME": "xsd:string",
        "LEVEL_KEY_CARDINALITY": "xsd:int",
        "LEVEL_ORIGIN": "xsd:int",
    },
    "MDSCHEMA_MEASURES": {
        "CATALOG_NAME": "xsd:string",
        "SCHEMA_NAME": "xsd:string",
        "CUBE_NAME": "xsd:string",
        "MEASURE_NAME": "xsd:string",
        "MEASURE_UNIQUE_NAME": "xsd:string",
        "MEASURE_CAPTION": "xsd:string",
        "MEASURE_GUID": "xsd:string",
        "MEASURE_AGGREGATOR": "xsd:int",
        "DATA_TYPE": "xsd:int",
        "NUMERIC_PRECISION": "xsd:int",
        "NUMERIC_SCALE": "xsd:int",
        "MEASURE_UNITS": "xsd:string",
        "DESCRIPTION": "xsd:string",
        "EXPRESSION": "xsd:string",
        "MEASURE_IS_VISIBLE": "xsd:boolean",
        "LEVELS_LIST": "xsd:string",
        "MEASURE_NAME_SQL_COLUMN_NAME": "xsd:string",
        "MEASURE_UNQUALIFIED_CAPTION": "xsd:string",
        "MEASUREGROUP_NAME": "xsd:string",
        "MEASURE_DISPLAY_FOLDER": "xsd:string",
        "DEFAULT_FORMAT_STRING": "xsd:string",
    },
    "MDSCHEMA_MEMBERS": {
        "CATALOG_NAME": "xsd:string",
        "SCHEMA_NAME": "xsd:string",
        "CUBE_NAME": "xsd:string",
        "DIMENSION_UNIQUE_NAME": "xsd:string",
        "HIERARCHY_UNIQUE_NAME": "xsd:string",
        "LEVEL_UNIQUE_NAME": "xsd:string",
        "LEVEL_NUMBER": "xsd:unsignedInt",
        "MEMBER_ORDINAL": "xsd:unsignedInt",
        "MEMBER_NAME": "xsd:string",
        "MEMBER_UNIQUE_NAME": "xsd:string",
        "MEMBER_TYPE": "xsd:int",
        "MEMBER_GUID": "xsd:string",
        "MEMBER_CAPTION": "xsd:string",
        "CHILDREN_CARDINALITY": "xsd:unsignedInt",
        "PARENT_LEVEL": "xsd:unsignedInt",
        "PARENT_UNIQUE_NAME": "xsd:string",
        "PARENT_COUNT": "xsd:unsignedInt",
        "DESCRIPTION": "xsd:string",
        "EXPRESSION": "xsd:string",
        "MEMBER_KEY": "xsd:string",
        "IS_PLACEHOLDERMEMBER": "xsd:boolean",
        "IS_DATAMEMBER": "xsd:boolean",
        "SCOPE": "xsd:int",
    },
    "MDSCHEMA_PROPERTIES": {
        "CATALOG_NAME": "xsd:string",
        "SCHEMA_NAME": "xsd:string",
        "CUBE_NAME": "xsd:string",
        "DIMENSION_UNIQUE_NAME": "xsd:string",
        "HIERARCHY_UNIQUE_NAME": "xsd:string",
        "LEVEL_UNIQUE_NAME": "xsd:string",
        "MEMBER_UNIQUE_NAME": "xsd:string",
        "PROPERTY_TYPE": "xsd:short",
        "PROPERTY_NAME": "xsd:string",
        "PROPERTY_CAPTION": "xsd:string",
        "DATA_TYPE": "xsd:unsignedShort",
        "CHARACTER_MAXIMUM_LENGTH": "xsd:unsignedInt",
        "CHARACTER_OCTET_LENGTH": "xsd:unsignedInt",
        "NUMERIC_PRECISION": "xsd:unsignedShort",
        "NUMERIC_SCALE": "xsd:short",
        "DESCRIPTION": "xsd:string",
        "PROPERTY_CONTENT_TYPE": "xsd:short",
        "SQL_COLUMN_NAME": "xsd:string",
        "LANGUAGE": "xsd:unsignedShort",
        "PROPERTY_ORIGIN": "xsd:unsignedShort",
        "PROPERTY_ATTRIBUTE_HIERARCHY_NAME": "xsd:string",
        "PROPERTY_CARDINALITY": "xsd:string",
        "MIME_TYPE": "xsd:string",
        "PROPERTY_IS_VISIBLE": "xsd:boolean",
    },
    "MDSCHEMA_MEASUREGROUPS": {
        "CATALOG_NAME": "xsd:string",
        "SCHEMA_NAME": "xsd:string",
        "CUBE_NAME": "xsd:string",
        "MEASUREGROUP_NAME": "xsd:string",
        "DESCRIPTION": "xsd:string",
        "IS_WRITE_ENABLED": "xsd:boolean",
        "MEASUREGROUP_CAPTION": "xsd:string",
    },
    "MDSCHEMA_MEASUREGROUP_DIMENSIONS": {
        "CATALOG_NAME": "xsd:string",
        "SCHEMA_NAME": "xsd:string",
        "CUBE_NAME": "xsd:string",
        "MEASUREGROUP_NAME": "xsd:string",
        "MEASUREGROUP_CARDINALITY": "xsd:string",
        "DIMENSION_UNIQUE_NAME": "xsd:string",
        "DIMENSION_CARDINALITY": "xsd:string",
        "DIMENSION_IS_VISIBLE": "xsd:boolean",
        "DIMENSION_IS_FACT_DIMENSION": "xsd:boolean",
        "DIMENSION_PATH": "xsd:string",
        "DIMENSION_GRANULARITY": "xsd:string",
    },
}

# Schema definitions: name â†’ (guid, [(restriction_name, restriction_type), ...], description)
# GUIDs MUST be wrapped in {braces} â€” MSOLAP validates this format
# Full list matches Power BI / SSAS (142 schemas)
_SCHEMA_DEFS = {
    "DBSCHEMA_CATALOGS": ("{C8B52211-5CF3-11CE-ADE5-00AA0044773D}",
        [("CATALOG_NAME", "xsd:string")], ""),
    "DBSCHEMA_TABLES": ("{C8B52229-5CF3-11CE-ADE5-00AA0044773D}",
        [("TABLE_CATALOG", "xsd:string"), ("TABLE_NAME", "xsd:string"),
         ("TABLE_TYPE", "xsd:string")], ""),
    "DBSCHEMA_COLUMNS": ("{C8B52214-5CF3-11CE-ADE5-00AA0044773D}",
        [("TABLE_CATALOG", "xsd:string"), ("TABLE_NAME", "xsd:string"),
         ("COLUMN_NAME", "xsd:string")], ""),
    "DBSCHEMA_PROVIDER_TYPES": ("{C8B5222C-5CF3-11CE-ADE5-00AA0044773D}", [], ""),
    "MDSCHEMA_CUBES": ("{C8B522D8-5CF3-11CE-ADE5-00AA0044773D}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string")], ""),
    "MDSCHEMA_DIMENSIONS": ("{C8B522D9-5CF3-11CE-ADE5-00AA0044773D}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string"),
         ("DIMENSION_NAME", "xsd:string"), ("DIMENSION_UNIQUE_NAME", "xsd:string")], ""),
    "MDSCHEMA_HIERARCHIES": ("{C8B522DA-5CF3-11CE-ADE5-00AA0044773D}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string"),
         ("DIMENSION_UNIQUE_NAME", "xsd:string"), ("HIERARCHY_UNIQUE_NAME", "xsd:string")], ""),
    "MDSCHEMA_LEVELS": ("{C8B522DB-5CF3-11CE-ADE5-00AA0044773D}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string"),
         ("DIMENSION_UNIQUE_NAME", "xsd:string"), ("HIERARCHY_UNIQUE_NAME", "xsd:string"),
         ("LEVEL_UNIQUE_NAME", "xsd:string")], ""),
    "MDSCHEMA_MEASURES": ("{C8B522DC-5CF3-11CE-ADE5-00AA0044773D}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string"),
         ("MEASURE_UNIQUE_NAME", "xsd:string")], ""),
    "MDSCHEMA_PROPERTIES": ("{C8B522DD-5CF3-11CE-ADE5-00AA0044773D}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string")], ""),
    "MDSCHEMA_MEMBERS": ("{C8B522DE-5CF3-11CE-ADE5-00AA0044773D}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string"),
         ("DIMENSION_UNIQUE_NAME", "xsd:string"), ("HIERARCHY_UNIQUE_NAME", "xsd:string"),
         ("LEVEL_UNIQUE_NAME", "xsd:string"), ("MEMBER_UNIQUE_NAME", "xsd:string")], ""),
    "MDSCHEMA_FUNCTIONS": ("{A07CCD07-8148-11D0-87BB-00C04FC33942}", [], ""),
    "MDSCHEMA_ACTIONS": ("{A07CCD08-8148-11D0-87BB-00C04FC33942}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string")], ""),
    "MDSCHEMA_SETS": ("{A07CCD0B-8148-11D0-87BB-00C04FC33942}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string")], ""),
    "DISCOVER_INSTANCES": ("{20518699-2474-4C15-9885-0E947EC7A7E3}", [], ""),
    "MDSCHEMA_KPIS": ("{2AE44109-ED3D-4842-B16F-B694D1CB0E3F}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string")], ""),
    "MDSCHEMA_MEASUREGROUPS": ("{E1625EBF-FA96-42FD-BEA6-DB90ADAFD96B}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string")], ""),
    "MDSCHEMA_MEASUREGROUP_DIMENSIONS": ("{A07CCD33-8148-11D0-87BB-00C04FC33942}",
        [("CATALOG_NAME", "xsd:string"), ("CUBE_NAME", "xsd:string"),
         ("MEASUREGROUP_NAME", "xsd:string")], ""),
    "MDSCHEMA_INPUT_DATASOURCES": ("{A07CCD32-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DMSCHEMA_MINING_SERVICES": ("{3ADD8A95-D8B9-11D2-8D2A-00E029154FDE}", [], ""),
    "DMSCHEMA_MINING_SERVICE_PARAMETERS": ("{3ADD8A75-D8B9-11D2-8D2A-00E029154FDE}", [], ""),
    "DMSCHEMA_MINING_FUNCTIONS": ("{3ADD8A79-D8B9-11D2-8D2A-00E029154FDE}", [], ""),
    "DMSCHEMA_MINING_MODEL_CONTENT": ("{3ADD8A76-D8B9-11D2-8D2A-00E029154FDE}", [], ""),
    "DMSCHEMA_MINING_MODEL_XML": ("{4290B2D5-0E9C-4AA7-9369-98C95CFD9D13}", [], ""),
    "DMSCHEMA_MINING_MODEL_CONTENT_PMML": ("{4290B2D5-0E9C-4AA7-9369-98C95CFD9D13}", [], ""),
    "DMSCHEMA_MINING_MODELS": ("{3ADD8A77-D8B9-11D2-8D2A-00E029154FDE}", [], ""),
    "DMSCHEMA_MINING_COLUMNS": ("{3ADD8A78-D8B9-11D2-8D2A-00E029154FDE}", [], ""),
    "DMSCHEMA_MINING_STRUCTURES": ("{883269F3-0CAD-462F-B6F5-E88A72418C4B}", [], ""),
    "DMSCHEMA_MINING_STRUCTURE_COLUMNS": ("{9952E836-BFBF-4D1F-8535-9B67DBD9DDFE}", [], ""),
    "DISCOVER_DATASOURCES": ("{06C03D41-F66D-49F3-B1B8-987F7AF4CF18}", [], ""),
    "DISCOVER_PROPERTIES": ("{4B40ADFB-8B09-4758-97BB-636E8AE97BCF}",
        [("PropertyName", "xsd:string")], ""),
    "DISCOVER_SCHEMA_ROWSETS": ("{EEA0302B-7922-4992-8991-0E605D0E5593}",
        [("SchemaName", "xsd:string")], ""),
    "DISCOVER_ENUMERATORS": ("{55A9E78B-ACCB-45B4-95A6-94C5065617A7}", [], ""),
    "DISCOVER_KEYWORDS": ("{1426C443-4CDD-4A40-8F45-572FAB9BBAA1}", [], ""),
    "DISCOVER_LITERALS": ("{C3EF5ECB-0A07-4665-A140-B075722DBDC2}", [], ""),
    "DISCOVER_XML_METADATA": ("{3444B255-171E-4CB9-AD98-19E57888A75F}", [], ""),
    "DISCOVER_TRACES": ("{A07CCD1A-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_TRACE_DEFINITION_PROVIDERINFO": ("{A07CCD1B-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_XEVENT_PACKAGES": ("{A07CCD1C-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_XEVENT_OBJECTS": ("{A07CCD1D-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_XEVENT_OBJECT_COLUMNS": ("{A07CCD1E-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_XEVENT_SESSION_TARGETS": ("{A07CCD1F-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_XEVENT_SESSIONS": ("{A07CCD20-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_TRACE_COLUMNS": ("{A07CCD18-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_TRACE_EVENT_CATEGORIES": ("{A07CCD19-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_MEMORYUSAGE": ("{A07CCD21-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_MEMORYGRANT": ("{A07CCD23-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_LOCKS": ("{A07CCD24-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_CONNECTIONS": ("{A07CCD25-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_SESSIONS": ("{A07CCD26-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_JOBS": ("{A07CCD27-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_TRANSACTIONS": ("{A07CCD28-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_DB_CONNECTIONS": ("{A07CCD2A-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_MASTER_KEY": ("{A07CCD29-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_PERFORMANCE_COUNTERS": ("{A07CCD2E-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_LOCATIONS": ("{A07CCD92-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_POWERBI_ROLES": ("{A07CCD8B-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_POWERBI_DATASOURCES": ("{A07CCD8D-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_PARTITION_DIMENSION_STAT": ("{A07CCD8E-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_PARTITION_STAT": ("{A07CCD8F-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_DIMENSION_STAT": ("{A07CCD90-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_M_EXPRESSIONS": ("{A07CCD93-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_MODEL_SECURITY": ("{A07CCD88-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_OBJECT_COUNTERS": ("{A07CCD89-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_MEM_STATS": ("{A07CCD8A-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_DB_MEM_STATS": ("{A07CCD8C-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_COMMANDS": ("{A07CCD34-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_COMMAND_OBJECTS": ("{A07CCD35-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_OBJECT_ACTIVITY": ("{A07CCD36-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_OBJECT_MEMORY_USAGE": ("{A07CCD37-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_STORAGE_TABLES": ("{A07CCD43-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_STORAGE_TABLE_COLUMNS": ("{A07CCD44-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_STORAGE_TABLE_COLUMN_SEGMENTS": ("{A07CCD45-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_CALC_DEPENDENCY": ("{A07CCD46-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_CSDL_METADATA": ("{87B86062-21C3-460F-B4F8-5BE98394F13B}",
        [("CATALOG_NAME", "xsd:string"), ("PERSPECTIVE_NAME", "xsd:string"),
         ("DESCRIPTION", "xsd:string"), ("VERSION", "xsd:string"),
         ("CUBE_NAME", "xsd:string")], ""),
    "DISCOVER_RESOURCE_POOLS": ("{A07CCD47-8148-11D0-87BB-00C04FC33942}", [], ""),
    "DISCOVER_RING_BUFFERS": ("{A07CCD48-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_MODEL": ("{A07CCD49-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_DATA_SOURCES": ("{A07CCD4A-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_TABLES": ("{A07CCD4B-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_COLUMNS": ("{A07CCD4C-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_ATTRIBUTE_HIERARCHIES": ("{A07CCD4D-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_PARTITIONS": ("{A07CCD4E-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_RELATIONSHIPS": ("{A07CCD4F-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_MEASURES": ("{A07CCD50-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_HIERARCHIES": ("{A07CCD51-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_LEVELS": ("{A07CCD52-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_ANNOTATIONS": ("{A07CCD53-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_KPIS": ("{A07CCD5F-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_CULTURES": ("{A07CCD63-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_OBJECT_TRANSLATIONS": ("{A07CCD64-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_LINGUISTIC_METADATA": ("{A07CCD65-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_STORAGE_FOLDERS": ("{A07CCD60-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_STORAGE_FILES": ("{A07CCD61-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_TABLE_STORAGES": ("{A07CCD55-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_COLUMN_STORAGES": ("{A07CCD56-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_PARTITION_STORAGES": ("{A07CCD57-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_SEGMENT_MAP_STORAGES": ("{A07CCD58-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_DICTIONARY_STORAGES": ("{A07CCD59-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_COLUMN_PARTITION_STORAGES": ("{A07CCD5A-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_SEGMENT_STORAGES": ("{A07CCD62-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_RELATIONSHIP_STORAGES": ("{A07CCD5B-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_RELATIONSHIP_INDEX_STORAGES": ("{A07CCD5C-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_ATTRIBUTE_HIERARCHY_STORAGES": ("{A07CCD5D-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_HIERARCHY_STORAGES": ("{A07CCD5E-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_PERSPECTIVES": ("{A07CCD66-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_PERSPECTIVE_TABLES": ("{A07CCD67-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_PERSPECTIVE_COLUMNS": ("{A07CCD68-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_PERSPECTIVE_HIERARCHIES": ("{A07CCD69-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_PERSPECTIVE_MEASURES": ("{A07CCD6A-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_ROLES": ("{A07CCD6B-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_ROLE_MEMBERSHIPS": ("{A07CCD6C-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_TABLE_PERMISSIONS": ("{A07CCD6D-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_VARIATIONS": ("{A07CCD6E-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_SETS": ("{A07CCD6F-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_PERSPECTIVE_SETS": ("{A07CCD70-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_EXTENDED_PROPERTIES": ("{A07CCD71-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_EXPRESSIONS": ("{A07CCD72-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_COLUMN_PERMISSIONS": ("{A07CCD73-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_DETAIL_ROWS_DEFINITIONS": ("{A07CCD54-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_RELATED_COLUMN_DETAILS": ("{A07CCD74-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_GROUP_BY_COLUMNS": ("{A07CCD75-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_CALCULATION_GROUPS": ("{A07CCD76-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_CALCULATION_ITEMS": ("{A07CCD77-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_ALTERNATE_OF_DEFINITIONS": ("{A07CCD78-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_REFRESH_POLICIES": ("{A07CCD79-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_FORMAT_STRING_DEFINITIONS": ("{A07CCD7A-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_QUERY_GROUPS": ("{A07CCD7B-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_ANALYTICS_AIMETADATA": ("{A07CCD7C-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_CHANGED_PROPERTIES": ("{5B5F186B-E834-4E61-AF92-EB1E6BF3D21E}", [], ""),
    "TMSCHEMA_EXCLUDED_ARTIFACTS": ("{E0B79227-1F53-41B4-BAC8-5315E58F12F2}", [], ""),
    "TMSCHEMA_GENERAL_SEGMENT_MAP_SEGMENT_METADATA_STORAGES": ("{A07CCD7F-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_DELTA_TABLE_METADATA_STORAGES": ("{A07CCD80-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_PARQUET_FILE_STORAGES": ("{A07CCD81-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_DATA_COVERAGE_DEFINITIONS": ("{A07CCD82-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_CALCULATION_EXPRESSIONS": ("{A07CCD83-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_CALENDARS": ("{A07CCD84-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_CALENDAR_COLUMN_GROUPS": ("{A07CCD85-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_CALENDAR_COLUMN_REFERENCES": ("{A07CCD86-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_FUNCTIONS": ("{A07CCD7D-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_BINDING_INFO_COLLECTION": ("{A07CCD87-8148-11D0-87BB-00C04FC33942}", [], ""),
    "TMSCHEMA_DELTA_TABLE_COLUMN_STORAGES": ("{A07CCD97-8148-11D0-87BB-00C04FC33942}", [], ""),
}



