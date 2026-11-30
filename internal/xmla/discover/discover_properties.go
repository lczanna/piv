package discover

import "strings"

type discoverPropertyDef struct {
	Name        string
	Type        string
	Access      string
	Value       string
	Description string
}

var discoverPropertyDefs = []discoverPropertyDef{
	{Name: "Catalog", Type: "xsd:string", Access: "ReadWrite", Value: "__CATALOG__"},
	{Name: "Timeout", Type: "xsd:int", Access: "ReadWrite", Value: "0"},
	{Name: "Content", Type: "xsd:string", Access: "Write", Value: "SchemaData"},
	{Name: "DiscoverAmbiguity", Type: "xsd:boolean", Access: "Write", Value: "false"},
	{Name: "Format", Type: "xsd:string", Access: "Write", Value: "Tabular"},
	{Name: "AxisFormat", Type: "xsd:string", Access: "Write", Value: "TupleFormat"},
	{Name: "BeginRange", Type: "xsd:int", Access: "Write", Value: "-1"},
	{Name: "EndRange", Type: "xsd:int", Access: "Write", Value: "-1"},
	{Name: "ShowHiddenCubes", Type: "xsd:boolean", Access: "ReadWrite", Value: "false"},
	{Name: "MaximumRows", Type: "xsd:int", Access: "Write", Value: ""},
	{Name: "VisualMode", Type: "xsd:int", Access: "ReadWrite", Value: "0"},
	{Name: "DbpropMsmdCachePolicy", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdCacheRatio", Type: "xsd:double", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdCacheMode", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdFlattened2", Type: "xsd:boolean", Access: "ReadWrite", Value: "false"},
	{Name: "DbpropInitMode", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "SspropInitAppName", Type: "xsd:string", Access: "ReadWrite", Value: ""},
	{Name: "SecuredCellValue", Type: "xsd:int", Access: "ReadWrite", Value: "0"},
	{Name: "NonEmptyThreshold", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "SafetyOptions", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdCacheRatio2", Type: "xsd:double", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdUseFormulaCache", Type: "xsd:string", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdDynamicDebugLimit", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdDebugMode", Type: "xsd:string", Access: "ReadWrite", Value: ""},
	{Name: "Dialect", Type: "xsd:string", Access: "ReadWrite", Value: ""},
	{Name: "ImpactAnalysis", Type: "xsd:boolean", Access: "Write", Value: "false"},
	{Name: "SQLQueryMode", Type: "xsd:string", Access: "ReadWrite", Value: "Calculated"},
	{Name: "ClientProcessID", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "Cube", Type: "xsd:string", Access: "Write", Value: ""},
	{Name: "ReturnCellProperties", Type: "xsd:boolean", Access: "ReadWrite", Value: "false"},
	{Name: "CommitTimeout", Type: "xsd:int", Access: "Write", Value: "0"},
	{Name: "ForceCommitTimeout", Type: "xsd:int", Access: "Write", Value: "0"},
	{Name: "ExecutionMode", Type: "xsd:string", Access: "Write", Value: "Execute"},
	{Name: "RealTimeOlap", Type: "xsd:boolean", Access: "ReadWrite", Value: "false"},
	{Name: "MdxMissingMemberMode", Type: "xsd:string", Access: "Write", Value: "Default"},
	{Name: "DisablePrefetchFacts", Type: "xsd:boolean", Access: "ReadWrite", Value: "false"},
	{Name: "UpdateIsolationLevel", Type: "xsd:int", Access: "ReadWrite", Value: "2"},
	{Name: "DbpropMsmdOptimizeResponse", Type: "xsd:long", Access: "ReadWrite", Value: "9", Description: "Determines which response optimizations are applied"},
	{Name: "ResponseEncoding", Type: "xsd:string", Access: "ReadWrite", Value: "Default"},
	{Name: "DirectQueryMode", Type: "xsd:string", Access: "ReadWrite", Value: "Default"},
	{Name: "DbpropMsmdActivityID", Type: "xsd:string", Access: "ReadWrite", Value: "", Description: "The activity ID for the current session"},
	{Name: "DbpropMsmdRequestID", Type: "xsd:string", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdCurrentActivityID", Type: "xsd:string", Access: "ReadWrite", Value: "", Description: "The current activity ID"},
	{Name: "DbpropMsmdRequestMemoryLimit", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdExecutionMetrics", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "ApplicationContext", Type: "xsd:string", Access: "ReadWrite", Value: "", Description: "The application context for the current session"},
	{Name: "DataSourceInfo", Type: "xsd:string", Access: "ReadWrite", Value: "__CATALOG__"},
	{Name: "LocaleIdentifier", Type: "xsd:int", Access: "ReadWrite", Value: "1033"},
	{Name: "Roles", Type: "xsd:string", Access: "ReadWrite", Value: ""},
	{Name: "EffectiveRoles", Type: "xsd:string", Access: "Write", Value: ""},
	{Name: "EffectiveUserName", Type: "xsd:string", Access: "Write", Value: ""},
	{Name: "DbpropMsmdMDXCompatibility", Type: "xsd:int", Access: "ReadWrite", Value: "0"},
	{Name: "DbpropMsmdSQLCompatibility", Type: "xsd:int", Access: "ReadWrite", Value: "0"},
	{Name: "DbpropMsmdMDXUniqueNameStyle", Type: "xsd:int", Access: "ReadWrite", Value: "0"},
	{Name: "DbpropMsmdCompareCaseSensitiveStringFlags", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "DbpropMsmdCompareCaseNotSensitiveStringFlags", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "SspropInitWsid", Type: "xsd:string", Access: "ReadWrite", Value: ""},
	{Name: "SspropInitPacketsize", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "ReadOnlySession", Type: "xsd:int", Access: "ReadWrite", Value: ""},
	{Name: "CustomData", Type: "xsd:string", Access: "Write", Value: ""},
	{Name: "DbpropMsmdErrorMessageMode", Type: "xsd:int", Access: "Write", Value: ""},
	{Name: "DbpropMsmdSubQueries", Type: "xsd:int", Access: "ReadWrite", Value: "0", Description: "Determines the behavior of subqueries"},
	{Name: "DbpropMsmdAutoExists", Type: "xsd:int", Access: "ReadWrite", Value: "0"},
	{Name: "DbpropMsmdCellErrorMode", Type: "xsd:string", Access: "ReadWrite", Value: "Default"},
	{Name: "StateSupport", Type: "xsd:string", Access: "Read", Value: "Sessions"},
	{Name: "MDXSupport", Type: "xsd:string", Access: "Read", Value: "Core"},
	{Name: "MemoryLockingMode", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "ProviderName", Type: "xsd:string", Access: "Read", Value: "OLAP Server"},
	{Name: "ProviderVersion", Type: "xsd:string", Access: "Read", Value: "16.0.0"},
	{Name: "DBMSVersion", Type: "xsd:string", Access: "Read", Value: "16.0.0"},
	{Name: "ProviderType", Type: "xsd:int", Access: "Read", Value: "6"},
	{Name: "SQLSupport", Type: "xsd:int", Access: "Read", Value: "512"},
	{Name: "TransactionDDL", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "ServerName", Type: "xsd:string", Access: "Read", Value: "piv-server"},
	{Name: "CatalogLocation", Type: "xsd:int", Access: "Read", Value: "1"},
	{Name: "DbpropCatalogTerm", Type: "xsd:string", Access: "Read", Value: "Database"},
	{Name: "DbpropCatalogUsage", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "DbpropColumnDefinition", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "DbpropConcatNullBehavior", Type: "xsd:int", Access: "Read", Value: "1"},
	{Name: "DbpropDataSourceReadOnly", Type: "xsd:boolean", Access: "Read", Value: "false"},
	{Name: "DbpropGroupBy", Type: "xsd:int", Access: "Read", Value: "2"},
	{Name: "DbpropHeterogeneousTables", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "DbpropIdentifierCase", Type: "xsd:int", Access: "Read", Value: "8"},
	{Name: "DbpropMaxIndexSize", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "DbpropMaxOpenChapters", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "DbpropMaxRowSize", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "DbpropMaxRowSizeIncludeBlob", Type: "xsd:boolean", Access: "Read", Value: "true"},
	{Name: "DbpropMaxTablesInSelect", Type: "xsd:int", Access: "Read", Value: "1"},
	{Name: "DbpropMultiTableUpdate", Type: "xsd:boolean", Access: "Read", Value: "false"},
	{Name: "DbpropNullCollation", Type: "xsd:int", Access: "Read", Value: "4"},
	{Name: "DbpropOrderByColumnsInSelect", Type: "xsd:boolean", Access: "Read", Value: "false"},
	{Name: "DbpropOutputParameterAvailable", Type: "xsd:int", Access: "Read", Value: "1"},
	{Name: "DbpropPersistentIdType", Type: "xsd:int", Access: "Read", Value: "4"},
	{Name: "DbpropPrepareAbortBehavior", Type: "xsd:int", Access: "Read", Value: "1"},
	{Name: "DbpropPrepareCommitBehavior", Type: "xsd:int", Access: "Read", Value: "1"},
	{Name: "DbpropProcedureTerm", Type: "xsd:string", Access: "Read", Value: "Calculated member"},
	{Name: "DbpropQuotedIdentifierCase", Type: "xsd:int", Access: "Read", Value: "8"},
	{Name: "DbpropSchemaUsage", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "DbpropSqlSupport", Type: "xsd:int", Access: "Read", Value: "512"},
	{Name: "DbpropSubqueries", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "DbpropSupportedTxnDdl", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "DbpropSupportedTxnIsoLevels", Type: "xsd:int", Access: "Read", Value: "4096"},
	{Name: "DbpropSupportedTxnIsoRetain", Type: "xsd:int", Access: "Read", Value: "292"},
	{Name: "DbpropTableTerm", Type: "xsd:string", Access: "Read", Value: "Cube"},
	{Name: "MdpropAggregateCellUpdate", Type: "xsd:int", Access: "Read", Value: "4"},
	{Name: "MdpropAxes", Type: "xsd:int", Access: "Read", Value: "2147483647"},
	{Name: "MdpropFlatteningSupport", Type: "xsd:int", Access: "Read", Value: "1"},
	{Name: "MdpropMdxCaseSupport", Type: "xsd:int", Access: "Read", Value: "3"},
	{Name: "MdpropMdxDescFlags", Type: "xsd:int", Access: "Read", Value: "7"},
	{Name: "MdpropMdxDrillFunctions", Type: "xsd:int", Access: "Read", Value: "7"},
	{Name: "MdpropMdxFormulas", Type: "xsd:int", Access: "Read", Value: "63"},
	{Name: "MdpropMdxJoinCubes", Type: "xsd:int", Access: "Read", Value: "1"},
	{Name: "MdpropMdxMemberFunctions", Type: "xsd:int", Access: "Read", Value: "15"},
	{Name: "MdpropMdxNonMeasureExpressions", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "MdpropMdxNumericFunctions", Type: "xsd:int", Access: "Read", Value: "2047"},
	{Name: "MdpropMdxObjQualification", Type: "xsd:int", Access: "Read", Value: "496"},
	{Name: "MdpropMdxOuterReference", Type: "xsd:int", Access: "Read", Value: "0"},
	{Name: "MdpropMdxQueryByProperty", Type: "xsd:boolean", Access: "Read", Value: "true"},
	{Name: "MdpropMdxRangeRowset", Type: "xsd:int", Access: "Read", Value: "4"},
	{Name: "MdpropMdxSetFunctions", Type: "xsd:int", Access: "Read", Value: "524287"},
	{Name: "MdpropMdxSlicer", Type: "xsd:int", Access: "Read", Value: "2"},
	{Name: "MdpropMdxStringCompop", Type: "xsd:int", Access: "Read", Value: "15"},
	{Name: "MdpropNamedLevels", Type: "xsd:int", Access: "Read", Value: "3"},
	{Name: "MdpropMdxSubqueries", Type: "xsd:int", Access: "Read", Value: "63"},
	{Name: "MdpropMdxNamedSets", Type: "xsd:int", Access: "Read", Value: "15"},
	{Name: "MdpropMdxDdlExtensions", Type: "xsd:int", Access: "Read", Value: "23"},
	{Name: "DefaultCompatibilityLevel", Type: "xsd:int", Access: "Read", Value: "1600"},
	{
		Name:   "SupportedCompatibilityLevels",
		Type:   "string",
		Access: "Read",
		Value:  "1200,1400,1450,1455,1460,1465,1470,1475,1480,1500,1510,1520,1600",
	},
}

func (h *Handler) discoverProperties(req Request) []map[string]string {
	filterRaw := strings.TrimSpace(req.Restrictions["PropertyName"])
	if filterRaw == "" {
		filterRaw = strings.TrimSpace(req.Restrictions["PROPERTY_NAME"])
	}
	// Support multi-value filter (values joined by \n from SOAP parser).
	var filters []string
	if filterRaw != "" {
		for _, part := range strings.Split(filterRaw, "\n") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				filters = append(filters, trimmed)
			}
		}
	}
	rows := make([]map[string]string, 0, len(discoverPropertyDefs))
	for _, def := range discoverPropertyDefs {
		if len(filters) > 0 {
			matched := false
			for _, f := range filters {
				if strings.EqualFold(def.Name, f) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		value := def.Value
		if value == "__CATALOG__" {
			value = h.catalogName()
		}
		desc := def.Description
		if desc == "" {
			desc = def.Name
		}
		rows = append(rows, map[string]string{
			"PropertyName":        def.Name,
			"PropertyDescription": desc,
			"PropertyType":        def.Type,
			"PropertyAccessType":  def.Access,
			"IsRequired":          "false",
			"Value":               value,
		})
	}
	return rows
}
