"""
DISCOVER_PROPERTIES payload builder.
"""

from __future__ import annotations

from typing import Mapping


def _p(name: str, ptype: str, access: str, value: str) -> dict[str, str]:
    return {
        "PropertyName": name,
        "PropertyDescription": name,
        "PropertyType": ptype,
        "PropertyAccessType": access,
        "IsRequired": "false",
        "Value": value,
    }


_DISCOVER_PROPERTY_DEFS: tuple[tuple[str, str, str, str], ...] = (
    ("Catalog", "string", "ReadWrite", "__CATALOG__"),
    ("Timeout", "int", "ReadWrite", "0"),
    ("Content", "string", "Write", "SchemaData"),
    ("DiscoverAmbiguity", "boolean", "Write", "false"),
    ("Format", "string", "Write", "Tabular"),
    ("AxisFormat", "string", "Write", "TupleFormat"),
    ("BeginRange", "int", "Write", "-1"),
    ("EndRange", "int", "Write", "-1"),
    ("ShowHiddenCubes", "boolean", "ReadWrite", "false"),
    ("MaximumRows", "int", "Write", ""),
    ("VisualMode", "int", "ReadWrite", "0"),
    ("DbpropMsmdCachePolicy", "int", "ReadWrite", ""),
    ("DbpropMsmdCacheRatio", "double", "ReadWrite", ""),
    ("DbpropMsmdCacheMode", "int", "ReadWrite", ""),
    ("DbpropMsmdFlattened2", "boolean", "ReadWrite", "false"),
    ("DbpropInitMode", "int", "ReadWrite", ""),
    ("SspropInitAppName", "string", "ReadWrite", ""),
    ("SecuredCellValue", "int", "ReadWrite", "0"),
    ("NonEmptyThreshold", "int", "ReadWrite", ""),
    ("SafetyOptions", "int", "ReadWrite", ""),
    ("DbpropMsmdCacheRatio2", "double", "ReadWrite", ""),
    ("DbpropMsmdUseFormulaCache", "string", "ReadWrite", ""),
    ("DbpropMsmdDynamicDebugLimit", "int", "ReadWrite", ""),
    ("DbpropMsmdDebugMode", "string", "ReadWrite", ""),
    ("Dialect", "string", "ReadWrite", ""),
    ("ImpactAnalysis", "boolean", "Write", "false"),
    ("SQLQueryMode", "string", "ReadWrite", "Calculated"),
    ("ClientProcessID", "int", "ReadWrite", ""),
    ("Cube", "string", "Write", ""),
    ("ReturnCellProperties", "boolean", "ReadWrite", "false"),
    ("CommitTimeout", "int", "Write", "0"),
    ("ForceCommitTimeout", "int", "Write", "0"),
    ("ExecutionMode", "string", "Write", "Execute"),
    ("RealTimeOlap", "boolean", "ReadWrite", "false"),
    ("MdxMissingMemberMode", "string", "Write", "Default"),
    ("DisablePrefetchFacts", "boolean", "ReadWrite", "false"),
    ("UpdateIsolationLevel", "int", "ReadWrite", "2"),
    ("DbpropMsmdOptimizeResponse", "long", "ReadWrite", "9"),
    ("ResponseEncoding", "string", "ReadWrite", "Default"),
    ("DirectQueryMode", "string", "ReadWrite", "Default"),
    ("DbpropMsmdActivityID", "string", "ReadWrite", ""),
    ("DbpropMsmdRequestID", "string", "ReadWrite", ""),
    ("DbpropMsmdCurrentActivityID", "string", "ReadWrite", ""),
    ("DbpropMsmdRequestMemoryLimit", "int", "ReadWrite", ""),
    ("DbpropMsmdExecutionMetrics", "int", "ReadWrite", ""),
    ("ApplicationContext", "string", "ReadWrite", ""),
    ("DataSourceInfo", "string", "ReadWrite", "__CATALOG__"),
    ("LocaleIdentifier", "int", "ReadWrite", "1033"),
    ("Roles", "string", "ReadWrite", ""),
    ("EffectiveRoles", "string", "Write", ""),
    ("EffectiveUserName", "string", "Write", ""),
    ("DbpropMsmdMDXCompatibility", "int", "ReadWrite", "0"),
    ("DbpropMsmdSQLCompatibility", "int", "ReadWrite", "0"),
    ("DbpropMsmdMDXUniqueNameStyle", "int", "ReadWrite", "0"),
    ("DbpropMsmdCompareCaseSensitiveStringFlags", "int", "ReadWrite", ""),
    ("DbpropMsmdCompareCaseNotSensitiveStringFlags", "int", "ReadWrite", ""),
    ("SspropInitWsid", "string", "ReadWrite", ""),
    ("SspropInitPacketsize", "int", "ReadWrite", ""),
    ("ReadOnlySession", "int", "ReadWrite", ""),
    ("CustomData", "string", "Write", ""),
    ("DbpropMsmdErrorMessageMode", "int", "Write", ""),
    ("DbpropMsmdSubqueries", "int", "ReadWrite", "0"),
    ("DbpropMsmdAutoExists", "int", "ReadWrite", "0"),
    ("DbpropMsmdCellErrorMode", "string", "ReadWrite", "Default"),
    ("StateSupport", "string", "Read", "Sessions"),
    ("MDXSupport", "string", "Read", "Core"),
    ("MemoryLockingMode", "int", "Read", "0"),
    ("ProviderName", "string", "Read", "OLAP Server"),
    ("ProviderVersion", "string", "Read", "16.0.0"),
    ("DBMSVersion", "string", "Read", "16.0.0"),
    ("ProviderType", "int", "Read", "6"),
    ("SQLSupport", "int", "Read", "512"),
    ("TransactionDDL", "int", "Read", "0"),
    ("ServerName", "string", "Read", "piv-server"),
    ("CatalogLocation", "int", "Read", "1"),
    ("DbpropCatalogTerm", "string", "Read", "Database"),
    ("DbpropCatalogUsage", "int", "Read", "0"),
    ("DbpropColumnDefinition", "int", "Read", "0"),
    ("DbpropConcatNullBehavior", "int", "Read", "1"),
    ("DbpropDataSourceReadOnly", "boolean", "Read", "false"),
    ("DbpropGroupBy", "int", "Read", "2"),
    ("DbpropHeterogeneousTables", "int", "Read", "0"),
    ("DbpropIdentifierCase", "int", "Read", "8"),
    ("DbpropMaxIndexSize", "int", "Read", "0"),
    ("DbpropMaxOpenChapters", "int", "Read", "0"),
    ("DbpropMaxRowSize", "int", "Read", "0"),
    ("DbpropMaxRowSizeIncludeBlob", "boolean", "Read", "true"),
    ("DbpropMaxTablesInSelect", "int", "Read", "1"),
    ("DbpropMultiTableUpdate", "boolean", "Read", "false"),
    ("DbpropNullCollation", "int", "Read", "4"),
    ("DbpropOrderByColumnsInSelect", "boolean", "Read", "false"),
    ("DbpropOutputParameterAvailable", "int", "Read", "1"),
    ("DbpropPersistentIdType", "int", "Read", "4"),
    ("DbpropPrepareAbortBehavior", "int", "Read", "1"),
    ("DbpropPrepareCommitBehavior", "int", "Read", "1"),
    ("DbpropProcedureTerm", "string", "Read", "Calculated member"),
    ("DbpropQuotedIdentifierCase", "int", "Read", "8"),
    ("DbpropSchemaUsage", "int", "Read", "0"),
    ("DbpropSqlSupport", "int", "Read", "512"),
    ("DbpropSubqueries", "int", "Read", "0"),
    ("DbpropSupportedTxnDdl", "int", "Read", "0"),
    ("DbpropSupportedTxnIsoLevels", "int", "Read", "4096"),
    ("DbpropSupportedTxnIsoRetain", "int", "Read", "292"),
    ("DbpropTableTerm", "string", "Read", "Cube"),
    ("MdpropAggregateCellUpdate", "int", "Read", "4"),
    ("MdpropAxes", "int", "Read", "2147483647"),
    ("MdpropFlatteningSupport", "int", "Read", "1"),
    ("MdpropMdxCaseSupport", "int", "Read", "3"),
    ("MdpropMdxDescFlags", "int", "Read", "7"),
    ("MdpropMdxDrillFunctions", "int", "Read", "7"),
    ("MdpropMdxFormulas", "int", "Read", "63"),
    ("MdpropMdxJoinCubes", "int", "Read", "1"),
    ("MdpropMdxMemberFunctions", "int", "Read", "15"),
    ("MdpropMdxNonMeasureExpressions", "int", "Read", "0"),
    ("MdpropMdxNumericFunctions", "int", "Read", "2047"),
    ("MdpropMdxObjQualification", "int", "Read", "496"),
    ("MdpropMdxOuterReference", "int", "Read", "0"),
    ("MdpropMdxQueryByProperty", "boolean", "Read", "true"),
    ("MdpropMdxRangeRowset", "int", "Read", "4"),
    ("MdpropMdxSetFunctions", "int", "Read", "524287"),
    ("MdpropMdxSlicer", "int", "Read", "2"),
    ("MdpropMdxStringCompop", "int", "Read", "15"),
    ("MdpropNamedLevels", "int", "Read", "3"),
    ("MdpropMdxSubqueries", "int", "Read", "63"),
    ("MdpropMdxNamedSets", "int", "Read", "15"),
    ("MdpropMdxDdlExtensions", "int", "Read", "23"),
    ("DefaultCompatibilityLevel", "int", "Read", "1600"),
    (
        "SupportedCompatibilityLevels",
        "string",
        "Read",
        "1200,1400,1450,1455,1460,1465,1470,1475,1480,1500,1510,1520,1600",
    ),
)


def _build_discover_properties(catalog: str) -> list[dict[str, str]]:
    rows: list[dict[str, str]] = []
    for name, ptype, access, value in _DISCOVER_PROPERTY_DEFS:
        row_value = catalog if value == "__CATALOG__" else value
        rows.append(_p(name, ptype, access, row_value))
    return rows


def build_discover_properties(
    catalog: str, restrictions: Mapping[str, str | list[str] | None]
) -> list[dict[str, str]]:
    """Build DISCOVER_PROPERTIES rows with optional PropertyName filtering."""
    all_props = _build_discover_properties(catalog)

    name_filter = restrictions.get("PropertyName")
    if name_filter:
        if isinstance(name_filter, list):
            all_props = [p for p in all_props if p["PropertyName"] in name_filter]
        else:
            all_props = [p for p in all_props if p["PropertyName"] == name_filter]
    return all_props
