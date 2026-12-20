package discover

import (
	"fmt"
	"strconv"
	"strings"

	"piv/internal/xmla/soap"
)

func buildDiscoverRowsetResponse(requestType string, rows []map[string]string) []byte {
	return soap.BuildEnvelope(buildDiscoverRowsetResponseBody(requestType, rows), "")
}

func buildDiscoverRowsetResponseBody(requestType string, rows []map[string]string) []byte {
	return soap.BuildDiscoverResponseBody(buildDiscoverRowsetReturnPayload(requestType, rows))
}

func buildDiscoverRowsetReturnPayload(requestType string, rows []map[string]string) []byte {
	columns := orderedColumns(requestType, rows)

	var b strings.Builder
	b.WriteString(`<root xmlns="` + soap.RowsetNS + `" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:EX="urn:schemas-microsoft-com:xml-analysis:exception">`)
	b.WriteString(`<xsd:schema xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns="` + soap.RowsetNS + `" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:sql="urn:schemas-microsoft-com:xml-sql" targetNamespace="` + soap.RowsetNS + `" elementFormDefault="qualified">`)
	b.WriteString(`<xsd:element name="root"><xsd:complexType><xsd:sequence>`)
	b.WriteString(`<xsd:element name="row" type="row" minOccurs="0" maxOccurs="unbounded"/>`)
	b.WriteString(`</xsd:sequence></xsd:complexType></xsd:element>`)
	b.WriteString(`<xsd:simpleType name="uuid"><xsd:restriction base="xsd:string"><xsd:pattern value="[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}"/></xsd:restriction></xsd:simpleType>`)
	b.WriteString(`<xsd:complexType name="row"><xsd:sequence>`)
	requiredCols := requiredColumns[requestType]
	for _, col := range columns {
		colType := rowsetColumnType(requestType, col)
		tag := soap.XMLEscapeTag(col)
		minOcc := ` minOccurs="0"`
		if requiredCols[col] {
			minOcc = ""
		}
		b.WriteString(`<xsd:element name="` + tag + `" type="` + colType + `"` + minOcc + ` sql:field="` + col + `"/>`)
	}
	b.WriteString(`</xsd:sequence></xsd:complexType>`)
	b.WriteString(`</xsd:schema>`)

	for _, row := range rows {
		b.WriteString(`<row>`)
		for _, col := range columns {
			value, ok := row[col]
			if !ok {
				continue
			}
			tag := soap.XMLEscapeTag(col)
			typed := normalizeTypedValue(rowsetColumnType(requestType, col), value)
			b.WriteString(`<` + tag + `>` + soap.XMLEscape(typed) + `</` + tag + `>`)
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</root>`)
	return []byte(b.String())
}

func orderedColumns(requestType string, rows []map[string]string) []string {
	keys := []string{}
	seen := map[string]struct{}{}
	if cols := emptyRowsetColumns[requestType]; len(cols) > 0 {
		for _, col := range cols {
			if _, ok := seen[col]; ok {
				continue
			}
			seen[col] = struct{}{}
			keys = append(keys, col)
		}
	}
	for _, row := range rows {
		for k := range row {
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		return keys
	}
	if requestType == "" {
		return []string{}
	}

	inferred := inferRestrictionColumns(requestType)
	if len(inferred) > 0 {
		return inferred
	}

	return []string{"Name"}
}

func inferRestrictionColumns(requestType string) []string {
	staticData, err := loadStaticDiscoverData()
	if err != nil {
		return nil
	}
	restrictions, ok := staticData.RestrictionsByRS[requestType]
	if !ok || len(restrictions) == 0 {
		return nil
	}

	out := make([]string, 0, len(restrictions))
	seen := map[string]struct{}{}
	for _, restriction := range restrictions {
		name := strings.TrimSpace(restriction.Name)
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

func rowsetColumnType(requestType string, column string) string {
	if typed, ok := rowsetColumnTypes[requestType]; ok {
		if t, ok := typed[column]; ok {
			return t
		}
	}
	return "xsd:string"
}

func normalizeTypedValue(xsdType string, value string) string {
	value = strings.TrimSpace(value)
	switch xsdType {
	case "xsd:boolean":
		if strings.EqualFold(value, "true") || value == "1" {
			return "true"
		}
		return "false"
	case "xsd:int", "xsd:long", "xsd:short":
		return fmt.Sprintf("%d", atoiOrZero(value))
	case "xsd:unsignedInt", "xsd:unsignedLong", "xsd:unsignedShort":
		n := atoiOrZero(value)
		if n < 0 {
			return "0"
		}
		return fmt.Sprintf("%d", n)
	case "xsd:double":
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return "0.0"
		}
		text := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.ContainsAny(text, ".eE") {
			text += ".0"
		}
		return text
	default:
		return value
	}
}

func atoiOrZero(value string) int {
	f, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return 0
	}
	return int(f)
}

var requiredColumns = map[string]map[string]bool{
	"DISCOVER_PROPERTIES": {
		"PropertyName":       true,
		"PropertyAccessType": true,
	},
}

var emptyRowsetColumns = map[string][]string{
	"DISCOVER_DATASOURCES":             {"DataSourceName", "DataSourceDescription", "URL", "DataSourceInfo", "ProviderName", "ProviderType", "AuthenticationMode"},
	"DISCOVER_PROPERTIES":              {"PropertyName", "PropertyDescription", "PropertyType", "PropertyAccessType", "IsRequired", "Value"},
	"DISCOVER_LITERALS":                {"LiteralName", "LiteralValue", "LiteralInvalidChars", "LiteralInvalidStartingChars", "LiteralMaxLength", "LiteralNameEnumValue"},
	"DBSCHEMA_CATALOGS":                {"CATALOG_NAME"},
	"MDSCHEMA_CUBES":                   {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "CUBE_TYPE", "CUBE_GUID", "CREATED_ON", "LAST_SCHEMA_UPDATE", "SCHEMA_UPDATED_BY", "LAST_DATA_UPDATE", "DATA_UPDATED_BY", "DESCRIPTION", "IS_DRILLTHROUGH_ENABLED", "IS_LINKABLE", "IS_WRITE_ENABLED", "IS_SQL_ENABLED", "CUBE_CAPTION", "BASE_CUBE_NAME", "CUBE_SOURCE", "PREFERRED_QUERY_PATTERNS"},
	"MDSCHEMA_DIMENSIONS":              {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "DIMENSION_NAME", "DIMENSION_UNIQUE_NAME", "DIMENSION_GUID", "DIMENSION_CAPTION", "DIMENSION_ORDINAL", "DIMENSION_TYPE", "DIMENSION_CARDINALITY", "DEFAULT_HIERARCHY", "DESCRIPTION", "IS_VIRTUAL", "IS_READWRITE", "DIMENSION_UNIQUE_SETTINGS", "DIMENSION_MASTER_NAME", "DIMENSION_IS_VISIBLE"},
	"MDSCHEMA_HIERARCHIES":             {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "DIMENSION_UNIQUE_NAME", "HIERARCHY_NAME", "HIERARCHY_UNIQUE_NAME", "HIERARCHY_GUID", "HIERARCHY_CAPTION", "DIMENSION_TYPE", "HIERARCHY_CARDINALITY", "DEFAULT_MEMBER", "ALL_MEMBER", "DESCRIPTION", "STRUCTURE", "IS_VIRTUAL", "IS_READWRITE", "DIMENSION_UNIQUE_SETTINGS", "DIMENSION_MASTER_UNIQUE_NAME", "DIMENSION_IS_VISIBLE", "HIERARCHY_ORDINAL", "DIMENSION_IS_SHARED", "HIERARCHY_IS_VISIBLE", "HIERARCHY_ORIGIN", "HIERARCHY_DISPLAY_FOLDER", "INSTANCE_SELECTION", "GROUPING_BEHAVIOR", "STRUCTURE_TYPE"},
	"MDSCHEMA_LEVELS":                  {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "DIMENSION_UNIQUE_NAME", "HIERARCHY_UNIQUE_NAME", "LEVEL_NAME", "LEVEL_UNIQUE_NAME", "LEVEL_GUID", "LEVEL_CAPTION", "LEVEL_NUMBER", "LEVEL_TYPE", "LEVEL_CARDINALITY", "DESCRIPTION", "CUSTOM_ROLLUP_SETTINGS", "LEVEL_UNIQUE_SETTINGS", "LEVEL_IS_VISIBLE", "LEVEL_ORDERING_PROPERTY", "LEVEL_DBTYPE", "LEVEL_MASTER_UNIQUE_NAME", "LEVEL_NAME_SQL_COLUMN_NAME", "LEVEL_KEY_SQL_COLUMN_NAME", "LEVEL_UNIQUE_NAME_SQL_COLUMN_NAME", "LEVEL_ATTRIBUTE_HIERARCHY_NAME", "LEVEL_KEY_CARDINALITY", "LEVEL_ORIGIN"},
	"MDSCHEMA_MEASURES":                {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "MEASURE_NAME", "MEASURE_UNIQUE_NAME", "MEASURE_CAPTION", "MEASURE_GUID", "MEASURE_AGGREGATOR", "DATA_TYPE", "NUMERIC_PRECISION", "NUMERIC_SCALE", "MEASURE_UNITS", "DESCRIPTION", "EXPRESSION", "MEASURE_IS_VISIBLE", "LEVELS_LIST", "MEASURE_NAME_SQL_COLUMN_NAME", "MEASURE_UNQUALIFIED_CAPTION", "MEASUREGROUP_NAME", "MEASURE_DISPLAY_FOLDER", "DEFAULT_FORMAT_STRING"},
	"MDSCHEMA_MEMBERS":                 {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "DIMENSION_UNIQUE_NAME", "HIERARCHY_UNIQUE_NAME", "LEVEL_UNIQUE_NAME", "LEVEL_NUMBER", "MEMBER_ORDINAL", "MEMBER_NAME", "MEMBER_UNIQUE_NAME", "MEMBER_TYPE", "MEMBER_GUID", "MEMBER_CAPTION", "CHILDREN_CARDINALITY", "PARENT_LEVEL", "PARENT_UNIQUE_NAME", "PARENT_COUNT", "DESCRIPTION", "EXPRESSION", "MEMBER_KEY", "IS_PLACEHOLDERMEMBER", "IS_DATAMEMBER", "SCOPE"},
	"MDSCHEMA_SETS":                    {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "SET_NAME", "SCOPE", "DESCRIPTION", "EXPRESSION", "DIMENSIONS", "SET_CAPTION", "SET_DISPLAY_FOLDER", "SET_EVALUATION_CONTEXT"},
	"MDSCHEMA_KPIS":                    {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "MEASUREGROUP_NAME", "KPI_NAME", "KPI_CAPTION", "KPI_DESCRIPTION", "KPI_DISPLAY_FOLDER", "KPI_VALUE", "KPI_GOAL", "KPI_STATUS", "KPI_TREND", "KPI_STATUS_GRAPHIC", "KPI_TREND_GRAPHIC", "KPI_WEIGHT", "KPI_CURRENT_TIME_MEMBER", "KPI_PARENT_KPI_NAME", "ANNOTATIONS", "SCOPE"},
	"MDSCHEMA_PROPERTIES":              {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "DIMENSION_UNIQUE_NAME", "HIERARCHY_UNIQUE_NAME", "LEVEL_UNIQUE_NAME", "MEMBER_UNIQUE_NAME", "PROPERTY_TYPE", "PROPERTY_NAME", "PROPERTY_CAPTION", "DATA_TYPE", "CHARACTER_MAXIMUM_LENGTH", "CHARACTER_OCTET_LENGTH", "NUMERIC_PRECISION", "NUMERIC_SCALE", "DESCRIPTION", "PROPERTY_CONTENT_TYPE", "SQL_COLUMN_NAME", "LANGUAGE", "PROPERTY_ORIGIN", "PROPERTY_ATTRIBUTE_HIERARCHY_NAME", "PROPERTY_CARDINALITY", "MIME_TYPE", "PROPERTY_IS_VISIBLE"},
	"MDSCHEMA_MEASUREGROUPS":           {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "MEASUREGROUP_NAME", "MEASUREGROUP_CAPTION", "IS_WRITE_ENABLED", "DESCRIPTION"},
	"MDSCHEMA_MEASUREGROUP_DIMENSIONS": {"CATALOG_NAME", "SCHEMA_NAME", "CUBE_NAME", "MEASUREGROUP_NAME", "MEASUREGROUP_CARDINALITY", "DIMENSION_UNIQUE_NAME", "DIMENSION_CARDINALITY", "DIMENSION_IS_VISIBLE", "DIMENSION_GRANULARITY", "DIMENSION_IS_FACT_DIMENSION", "DIMENSION_PATH"},
}

var rowsetColumnTypes = map[string]map[string]string{
	"DISCOVER_PROPERTIES": {
		"IsRequired": "xsd:boolean",
	},
	"MDSCHEMA_MEMBERS": {
		"LEVEL_NUMBER":         "xsd:unsignedInt",
		"MEMBER_ORDINAL":       "xsd:unsignedInt",
		"MEMBER_TYPE":          "xsd:int",
		"CHILDREN_CARDINALITY": "xsd:unsignedInt",
		"PARENT_LEVEL":         "xsd:unsignedInt",
		"PARENT_COUNT":         "xsd:unsignedInt",
		"IS_PLACEHOLDERMEMBER": "xsd:boolean",
		"IS_DATAMEMBER":        "xsd:boolean",
		"SCOPE":                "xsd:int",
	},
	"MDSCHEMA_PROPERTIES": {
		"PROPERTY_TYPE":            "xsd:short",
		"DATA_TYPE":                "xsd:unsignedShort",
		"CHARACTER_MAXIMUM_LENGTH": "xsd:unsignedInt",
		"CHARACTER_OCTET_LENGTH":   "xsd:unsignedInt",
		"NUMERIC_PRECISION":        "xsd:unsignedShort",
		"NUMERIC_SCALE":            "xsd:short",
		"PROPERTY_CONTENT_TYPE":    "xsd:short",
		"LANGUAGE":                 "xsd:unsignedShort",
		"PROPERTY_ORIGIN":          "xsd:unsignedShort",
		"PROPERTY_IS_VISIBLE":      "xsd:boolean",
	},
	"MDSCHEMA_MEASUREGROUPS": {
		"IS_WRITE_ENABLED": "xsd:boolean",
	},
	"MDSCHEMA_MEASUREGROUP_DIMENSIONS": {
		"DIMENSION_IS_VISIBLE":        "xsd:boolean",
		"DIMENSION_IS_FACT_DIMENSION": "xsd:boolean",
	},
	"MDSCHEMA_CUBES": {
		"CUBE_SOURCE":              "xsd:int",
		"PREFERRED_QUERY_PATTERNS": "xsd:int",
		"IS_DRILLTHROUGH_ENABLED":  "xsd:boolean",
		"IS_LINKABLE":              "xsd:boolean",
		"IS_WRITE_ENABLED":         "xsd:boolean",
		"IS_SQL_ENABLED":           "xsd:boolean",
		"CREATED_ON":               "xsd:dateTime",
		"LAST_SCHEMA_UPDATE":       "xsd:dateTime",
		"LAST_DATA_UPDATE":         "xsd:dateTime",
	},
	"MDSCHEMA_DIMENSIONS": {
		"DIMENSION_ORDINAL":         "xsd:double",
		"DIMENSION_TYPE":            "xsd:int",
		"DIMENSION_CARDINALITY":     "xsd:double",
		"IS_VIRTUAL":                "xsd:boolean",
		"IS_READWRITE":              "xsd:boolean",
		"DIMENSION_UNIQUE_SETTINGS": "xsd:int",
		"DIMENSION_IS_VISIBLE":      "xsd:boolean",
	},
	"MDSCHEMA_HIERARCHIES": {
		"DIMENSION_TYPE":            "xsd:int",
		"HIERARCHY_CARDINALITY":     "xsd:double",
		"STRUCTURE":                 "xsd:int",
		"IS_VIRTUAL":                "xsd:boolean",
		"IS_READWRITE":              "xsd:boolean",
		"DIMENSION_UNIQUE_SETTINGS": "xsd:int",
		"DIMENSION_IS_VISIBLE":      "xsd:boolean",
		"HIERARCHY_ORDINAL":         "xsd:double",
		"DIMENSION_IS_SHARED":       "xsd:boolean",
		"HIERARCHY_IS_VISIBLE":      "xsd:boolean",
		"HIERARCHY_ORIGIN":          "xsd:int",
		"INSTANCE_SELECTION":        "xsd:int",
		"GROUPING_BEHAVIOR":         "xsd:int",
	},
	"MDSCHEMA_LEVELS": {
		"LEVEL_NUMBER":           "xsd:double",
		"LEVEL_CARDINALITY":      "xsd:double",
		"LEVEL_TYPE":             "xsd:int",
		"CUSTOM_ROLLUP_SETTINGS": "xsd:int",
		"LEVEL_UNIQUE_SETTINGS":  "xsd:int",
		"LEVEL_IS_VISIBLE":       "xsd:boolean",
		"LEVEL_DBTYPE":           "xsd:int",
		"LEVEL_KEY_CARDINALITY":  "xsd:int",
		"LEVEL_ORIGIN":           "xsd:int",
	},
	"MDSCHEMA_MEASURES": {
		"MEASURE_AGGREGATOR": "xsd:int",
		"DATA_TYPE":          "xsd:int",
		"NUMERIC_PRECISION":  "xsd:int",
		"NUMERIC_SCALE":      "xsd:int",
		"MEASURE_IS_VISIBLE": "xsd:boolean",
	},
}
