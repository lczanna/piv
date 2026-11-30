package discover

import "strings"

func (h *Handler) discoverSchemaRowsets(req Request) []map[string]string {
	staticData, err := loadStaticDiscoverData()
	if err != nil || len(staticData.SchemaRowsets) == 0 {
		return fallbackClassicSchemaRowsets()
	}

	filter := schemaRowsetNameRestriction(req.Restrictions)
	if filter == "" {
		return classicSchemaRowsets(staticData.SchemaRowsets)
	}

	filtered := make([]map[string]string, 0, 1)
	for _, row := range staticData.SchemaRowsets {
		if row["SchemaName"] == filter {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func schemaRowsetNameRestriction(restrictions map[string]string) string {
	if restrictions == nil {
		return ""
	}
	if value := strings.TrimSpace(restrictions["SCHEMA_NAME"]); value != "" {
		return value
	}
	return strings.TrimSpace(restrictions["SchemaName"])
}

func classicSchemaRowsets(rows []map[string]string) []map[string]string {
	byName := make(map[string]map[string]string, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(row["SchemaName"])
		if name != "" {
			byName[name] = row
		}
	}

	out := make([]map[string]string, 0, len(classicSchemaRowsetOrder))
	for _, name := range classicSchemaRowsetOrder {
		if row, ok := byName[name]; ok {
			out = append(out, row)
		}
	}
	if len(out) > 0 {
		return out
	}
	return fallbackClassicSchemaRowsets()
}

func fallbackClassicSchemaRowsets() []map[string]string {
	return []map[string]string{
		{"SchemaName": "DISCOVER_DATASOURCES", "SchemaGuid": "", "RestrictionsMask": "0"},
		{"SchemaName": "DISCOVER_PROPERTIES", "SchemaGuid": "", "RestrictionsMask": "0"},
		{"SchemaName": "DISCOVER_SCHEMA_ROWSETS", "SchemaGuid": "", "RestrictionsMask": "0"},
		{"SchemaName": "DBSCHEMA_CATALOGS", "SchemaGuid": "", "RestrictionsMask": "1"},
		{"SchemaName": "MDSCHEMA_CUBES", "SchemaGuid": "", "RestrictionsMask": "3"},
		{"SchemaName": "MDSCHEMA_DIMENSIONS", "SchemaGuid": "", "RestrictionsMask": "15"},
		{"SchemaName": "MDSCHEMA_HIERARCHIES", "SchemaGuid": "", "RestrictionsMask": "15"},
		{"SchemaName": "MDSCHEMA_LEVELS", "SchemaGuid": "", "RestrictionsMask": "31"},
		{"SchemaName": "MDSCHEMA_MEASURES", "SchemaGuid": "", "RestrictionsMask": "7"},
		{"SchemaName": "MDSCHEMA_MEMBERS", "SchemaGuid": "", "RestrictionsMask": "63"},
	}
}

var classicSchemaRowsetOrder = []string{
	"DBSCHEMA_CATALOGS",
	"DBSCHEMA_TABLES",
	"MDSCHEMA_CUBES",
	"MDSCHEMA_DIMENSIONS",
	"MDSCHEMA_HIERARCHIES",
	"MDSCHEMA_LEVELS",
	"MDSCHEMA_MEASURES",
	"MDSCHEMA_PROPERTIES",
	"MDSCHEMA_MEMBERS",
	"MDSCHEMA_FUNCTIONS",
	"MDSCHEMA_ACTIONS",
	"MDSCHEMA_SETS",
	"MDSCHEMA_KPIS",
	"MDSCHEMA_MEASUREGROUPS",
	"MDSCHEMA_MEASUREGROUP_DIMENSIONS",
	"DISCOVER_DATASOURCES",
	"DISCOVER_PROPERTIES",
	"DISCOVER_SCHEMA_ROWSETS",
	"DISCOVER_ENUMERATORS",
	"DISCOVER_KEYWORDS",
	"DISCOVER_LITERALS",
}
