package discover

import (
	"fmt"
	"os"
	"piv/internal/sql"
	"strconv"
	"strings"

	"piv/internal/model"
	"piv/internal/xmla/membername"
)

func parseTreeOpFlags(treeOp string) (bool, bool, bool, bool) {
	treeOp = strings.TrimSpace(treeOp)
	if treeOp == "" {
		return true, true, false, false
	}
	mask, err := strconv.Atoi(treeOp)
	if err != nil {
		return true, true, false, false
	}
	wantSelf := (mask & (8 | 64 | 256 | 512 | 1024)) != 0
	wantChildren := (mask & (1 | 16 | 64 | 512)) != 0
	wantSiblings := (mask & (2 | 128)) != 0
	wantParent := (mask & (4 | 32 | 256 | 1024)) != 0
	return wantSelf, wantChildren, wantSiblings, wantParent
}

func normalizeIdentifier(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = strings.ReplaceAll(value, "].[", ".")
	value = strings.ReplaceAll(value, "[", "")
	value = strings.ReplaceAll(value, "]", "")
	return strings.ToLower(value)
}

func matchesIdentifier(filter string, candidates ...string) bool {
	values := restrictionValues(filter)
	if len(values) == 0 {
		return true
	}
	for _, value := range values {
		wanted := normalizeIdentifier(value)
		for _, candidate := range candidates {
			if normalizeIdentifier(candidate) == wanted {
				return true
			}
		}
	}
	return false
}

func matchesInt(value string, candidate int) bool {
	values := restrictionValues(value)
	if len(values) == 0 {
		return true
	}
	for _, value := range values {
		parsed, err := strconv.Atoi(value)
		if err == nil && parsed == candidate {
			return true
		}
	}
	return false
}

func matchesBitmask(value string, requiredBit int) bool {
	values := restrictionValues(value)
	if len(values) == 0 {
		return true
	}
	for _, value := range values {
		parsed, err := strconv.Atoi(value)
		if err == nil && parsed&requiredBit != 0 {
			return true
		}
	}
	return false
}

func restrictionValues(value string) []string {
	parts := strings.Split(value, "\n")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			values = append(values, part)
		}
	}
	return values
}

func visibleMeasures(cube model.CubeConfig) []model.MeasureConfig {
	out := []model.MeasureConfig{}
	explicitVisibility := false
	for _, measure := range cube.Measures {
		if measure.Visible {
			explicitVisibility = true
			break
		}
	}
	for _, measure := range cube.Measures {
		if isMeasureVisibleInCube(measure, explicitVisibility) {
			out = append(out, measure)
		}
	}
	return out
}

func isMeasureVisibleInCube(measure model.MeasureConfig, explicitVisibility bool) bool {
	if measure.Visible {
		return true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(measure.Name)), "__default") {
		return false
	}
	// Backwards-compat: configs that never set visibility flags should keep non-default measures visible.
	return !explicitVisibility
}

func isLevelVisible(dim model.DimensionConfig, level model.LevelConfig) bool {
	if level.Visible {
		return true
	}
	for _, candidate := range dim.Hierarchy {
		if candidate.Visible {
			return false
		}
	}
	// Backwards-compat: configs without explicit level visibility keep levels visible.
	return true
}

func measureGroupName(cube model.CubeConfig) string {
	if len(cube.Dimensions) == 0 {
		return "default"
	}
	return cube.Dimensions[0].Name
}

func memberLiteral(value string) string {
	return membername.Literal(value)
}

func extractMemberKey(memberUniqueName string) (string, bool) {
	memberUniqueName = strings.TrimSpace(memberUniqueName)
	if memberUniqueName == "" {
		return "", false
	}
	ix := strings.LastIndex(memberUniqueName, ".&[")
	if ix < 0 {
		return "", false
	}
	key := memberUniqueName[ix+3:]
	key = strings.TrimPrefix(key, "[")
	key = strings.TrimSuffix(key, "]")
	return strings.ReplaceAll(key, "]]", "]"), true
}

func memberMatches(memberFilter string, searchText string, uniqueName string, caption string) bool {
	if strings.TrimSpace(memberFilter) != "" && !matchesIdentifier(memberFilter, uniqueName, caption) {
		return false
	}
	searchText = strings.TrimSpace(searchText)
	if searchText == "" {
		return true
	}
	return strings.Contains(strings.ToLower(caption), strings.ToLower(searchText))
}

func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func escapeLiteral(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}

func (h *Handler) levelValues(table string, column string, memberFilter string, searchText string) []string {
	if h.Backend == nil {
		return []string{}
	}
	exactValue, hasExactValue := extractMemberKey(memberFilter)
	if hasExactValue {
		out, err := h.Backend.SearchDistinctValues(table, column, exactValue, 1, "exact")
		if err != nil {
			return []string{}
		}
		return out
	}
	searchText = strings.TrimSpace(searchText)
	if searchText != "" {
		out, err := h.Backend.SearchDistinctValues(table, column, searchText, memberSearchLimit(), "prefix")
		if err != nil {
			return []string{}
		}
		return out
	}

	approxDistinct, err := h.approxDistinct(table, column)
	if err == nil && approxDistinct > 0 {
		lowMax := memberLowCardinalityMax()
		highMax := memberHighCardinalityMax()
		if highMax < lowMax {
			highMax = lowMax
		}
		if approxDistinct > highMax {
			// High-cardinality levels default to search-driven exploration.
			return []string{}
		}
		if approxDistinct > lowMax {
			limit := memberMidCardinalityTopLimit()
			cacheKey := distinctValueCacheKey(table, column, "top", limit)
			if cached, ok := h.getCachedDistinctValues(cacheKey); ok {
				return cached
			}

			out, topErr := h.Backend.GetTopDistinctValues(table, column, limit)
			if topErr == nil {
				h.setCachedDistinctValues(cacheKey, out)
				return out
			}
		}
	}

	cacheKey := distinctValueCacheKey(table, column, "full", 0)
	if cached, ok := h.getCachedDistinctValues(cacheKey); ok {
		return cached
	}

	out, err := h.Backend.GetDistinctValues(table, column, nil)
	if err != nil {
		return []string{}
	}
	h.setCachedDistinctValues(cacheKey, out)
	return out
}

func memberSearchLimit() int {
	return envPositiveInt("PIV_MEMBER_SEARCH_LIMIT", 200)
}

func memberLowCardinalityMax() int {
	return envPositiveInt("PIV_MEMBER_LOW_CARDINALITY_MAX", 1000)
}

func memberHighCardinalityMax() int {
	return envPositiveInt("PIV_MEMBER_HIGH_CARDINALITY_MAX", 20000)
}

func memberMidCardinalityTopLimit() int {
	return envPositiveInt("PIV_MEMBER_MID_CARDINALITY_TOP_LIMIT", 200)
}

func envPositiveInt(name string, defaultValue int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultValue
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultValue
	}
	return n
}

func (h *Handler) levelDBType(cube model.CubeConfig, column string) string {
	table, err := cube.GetTable("duckdb")
	if err != nil || h.Backend == nil {
		return "130"
	}
	sqlType, ok := h.columnSQLType(table, column)
	if !ok {
		return "130"
	}
	return oleDBType(sqlType)
}

// columnSQLType returns the physical SQL type of table.column. File-backed
// sources answer from their published schema snapshot (no query); other
// backends, model-defined tables, and incomplete schemas use the catalog
// query. ok=false is a catalog miss: callers apply their default type.
func (h *Handler) columnSQLType(table string, column string) (string, bool) {
	if resolver, ok := h.Backend.(sql.ColumnTypeResolver); ok {
		switch sqlType, status := resolver.ResolveColumnType(table, column); status {
		case sql.SchemaColumnFound:
			return sqlType, true
		case sql.SchemaColumnMissing:
			return "", false
		}
	}
	rows, err := h.Backend.Execute(
		fmt.Sprintf(
			"SELECT data_type FROM information_schema.columns WHERE table_name = '%s' AND column_name = '%s' LIMIT 1",
			escapeLiteral(table),
			escapeLiteral(column),
		),
	)
	if err != nil || len(rows) == 0 {
		return "", false
	}
	return fmt.Sprintf("%v", rows[0]["data_type"]), true
}

func oleDBType(sqlType string) string {
	t := strings.ToUpper(strings.TrimSpace(sqlType))
	if t == "" {
		return "130"
	}
	if strings.Contains(t, "DATE") || strings.Contains(t, "TIME") || strings.Contains(t, "TIMESTAMP") {
		return "7"
	}
	if containsAny(t, "INT", "BIGINT", "SMALLINT", "TINYINT", "HUGEINT", "UBIGINT", "UINTEGER", "USMALLINT", "UTINYINT") {
		return "20"
	}
	if containsAny(t, "DECIMAL", "NUMERIC", "DOUBLE", "FLOAT", "REAL") {
		return "5"
	}
	if strings.Contains(t, "BOOL") {
		return "11"
	}
	return "130"
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func distinctValueCacheKey(table string, column string, mode string, limit int) string {
	return strings.ToLower(strings.TrimSpace(table)) + "|" +
		strings.ToLower(strings.TrimSpace(column)) + "|" +
		strings.ToLower(strings.TrimSpace(mode)) + "|" +
		strconv.Itoa(limit)
}

func cardinalityCacheKey(table string, column string) string {
	return strings.ToLower(strings.TrimSpace(table)) + "|" +
		strings.ToLower(strings.TrimSpace(column))
}
