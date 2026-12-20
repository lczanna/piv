// SQL text builders for the staged Data Limit pipeline: total, depth-count,
// depth-rows, per-parent, cross-axis, hidden-window, and legacy single-axis
// window statements.
package execute

import (
	"fmt"
	"strconv"
	"strings"

	sqlbackend "piv/internal/sql"
)

func buildStagedTotalSQL(translated *sqlbackend.TranslatedQuery, measureAliases []string) string {
	cols := make([]string, 0, len(measureAliases))
	for _, alias := range measureAliases {
		cols = append(cols, translated.MeasureSQL[alias]+" AS "+qIdent(alias))
	}
	parts := []string{
		"SELECT " + strings.Join(cols, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		parts = append(parts, "WHERE "+where)
	}
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		parts = append(parts, "HAVING "+having)
	}
	return strings.Join(parts, "\n")
}

func buildStagedDepthCountSQL(translated *sqlbackend.TranslatedQuery, aliases []string) string {
	cols := make([]string, 0, len(aliases))
	groupCols := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		cols = append(cols, translated.DimensionSQL[alias]+" AS "+qIdent(alias))
		groupCols = append(groupCols, qIdent(alias))
	}
	parts := []string{
		"SELECT " + strings.Join(cols, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		parts = append(parts, "WHERE "+where)
	}
	if len(groupCols) > 0 {
		parts = append(parts, "GROUP BY "+strings.Join(groupCols, ", "))
	}
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		parts = append(parts, "HAVING "+having)
	}
	inner := strings.Join(parts, "\n")
	return fmt.Sprintf("SELECT COUNT(*) AS %s FROM (\n%s\n) AS __piv_depth_groups", qIdent(dataLimitSQLCountColumn), inner)
}

func buildStagedDepthRowsSQL(translated *sqlbackend.TranslatedQuery, allAliases []string, depth int, limit int, measureAliases []string) string {
	return stagedDepthSQL(translated, allAliases, depth, limit, measureAliases, false)
}

func stagedDepthSQL(translated *sqlbackend.TranslatedQuery, allAliases []string, depth int, limit int, measureAliases []string, includeCount bool) string {
	cols := make([]string, 0, depth+1)
	groupCols := make([]string, 0, depth)
	orderCols := make([]string, 0, depth)
	for idx := 0; idx < depth && idx < len(allAliases); idx++ {
		alias := allAliases[idx]
		cols = append(cols, translated.DimensionSQL[alias]+" AS "+qIdent(alias))
		groupCols = append(groupCols, qIdent(alias))
		orderCols = append(orderCols, qIdent(alias)+" NULLS FIRST")
	}
	for _, measureAlias := range measureAliases {
		cols = append(cols, translated.MeasureSQL[measureAlias]+" AS "+qIdent(measureAlias))
	}

	parts := []string{
		"SELECT " + strings.Join(cols, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		parts = append(parts, "WHERE "+where)
	}
	if len(groupCols) > 0 {
		parts = append(parts, "GROUP BY "+strings.Join(groupCols, ", "))
	}
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		parts = append(parts, "HAVING "+having)
	}
	if len(orderCols) > 0 {
		if len(measureAliases) > 0 {
			orderCols = append([]string{qIdent(measureAliases[0]) + " DESC NULLS LAST"}, orderCols...)
		}
		order := "ORDER BY " + strings.Join(orderCols, ", ")
		if includeCount {
			// Materialize the groups once. The top-N can use a bounded heap,
			// and the exact count includes a group for NULL when present.
			// Keep the outer ordering explicit after the cross join.
			return fmt.Sprintf("WITH __piv_groups AS MATERIALIZED (\n%s\n)\nSELECT v.*, c.* FROM (SELECT * FROM __piv_groups %s LIMIT %d) v CROSS JOIN (SELECT COUNT(*) AS %s FROM __piv_groups) c %s",
				strings.Join(parts, "\n"), order, limit, qIdent(dataLimitSQLCountColumn), order)
		}
		parts = append(parts, order)
	}
	if limit > 0 {
		parts = append(parts, fmt.Sprintf("LIMIT %d", limit))
	}
	return strings.Join(parts, "\n")
}

func buildStagedPerParentDepthRowsSQL(translated *sqlbackend.TranslatedQuery, allAliases []string, depth int, limit int, measureAliases []string, parentKeys [][]any) string {
	depth = min(depth, len(allAliases))
	if translated == nil || depth <= 0 || limit <= 0 {
		return buildStagedDepthRowsSQL(translated, allAliases, depth, limit, measureAliases)
	}
	if depth > 1 && len(parentKeys) > 0 && len(parentKeys) <= stagedInlineParentMax() {
		return buildStagedPerParentInlineParentRowsSQL(translated, allAliases, depth, limit, measureAliases, parentKeys)
	}
	ctes := make([]string, 0, depth*3)
	for currentDepth := 1; currentDepth <= depth; currentDepth++ {
		aliases := allAliases[:currentDepth]
		cols := make([]string, 0, len(aliases)+len(measureAliases))
		groupCols := make([]string, 0, len(aliases))
		for _, alias := range aliases {
			cols = append(cols, translated.DimensionSQL[alias]+" AS "+qIdent(alias))
			groupCols = append(groupCols, translated.DimensionSQL[alias])
		}
		for _, measureAlias := range measureAliases {
			cols = append(cols, translated.MeasureSQL[measureAlias]+" AS "+qIdent(measureAlias))
		}
		groupParts := []string{
			"SELECT " + strings.Join(cols, ", "),
			"FROM " + translated.SourceSQL,
		}
		if currentDepth > 1 {
			parentAlias := fmt.Sprintf("__piv_d%d_visible", currentDepth-1)
			joinConds := make([]string, 0, currentDepth-1)
			for _, alias := range allAliases[:currentDepth-1] {
				joinConds = append(joinConds, "("+translated.DimensionSQL[alias]+") IS NOT DISTINCT FROM "+parentAlias+"."+qIdent(alias))
			}
			groupParts = append(groupParts, "JOIN "+parentAlias+" ON "+strings.Join(joinConds, " AND "))
		}
		if where := strings.TrimSpace(translated.WhereSQL); where != "" {
			groupParts = append(groupParts, "WHERE "+where)
		}
		groupParts = append(groupParts, "GROUP BY "+strings.Join(groupCols, ", "))
		if having := strings.TrimSpace(translated.HavingSQL); having != "" {
			groupParts = append(groupParts, "HAVING "+having)
		}
		groupName := fmt.Sprintf("__piv_d%d_groups", currentDepth)
		rankedName := fmt.Sprintf("__piv_d%d_ranked", currentDepth)
		ctes = append(ctes, groupName+" AS (\n"+strings.Join(groupParts, "\n")+"\n)")

		orderCols := make([]string, 0, 1+len(aliases))
		if len(measureAliases) > 0 {
			orderCols = append(orderCols, qIdent(measureAliases[0])+" DESC NULLS LAST")
		}
		for _, alias := range aliases {
			orderCols = append(orderCols, qIdent(alias)+" NULLS FIRST")
		}
		parentCols := quotedAliases(allAliases[:currentDepth-1])
		rowWindow := "ORDER BY " + strings.Join(orderCols, ", ")
		countWindow := ""
		if len(parentCols) > 0 {
			rowWindow = "PARTITION BY " + strings.Join(parentCols, ", ") + " " + rowWindow
			countWindow = "PARTITION BY " + strings.Join(parentCols, ", ")
		}
		ctes = append(ctes, fmt.Sprintf(`%s AS (
SELECT %s.*,
  ROW_NUMBER() OVER (%s) AS %s,
  COUNT(*) OVER (%s) AS %s
FROM %s
)`, rankedName, groupName, rowWindow, qIdent(dataLimitSQLRankColumn), countWindow, qIdent(dataLimitSQLChildCountColumn), groupName))
		if currentDepth < depth {
			visibleCols := quotedAliases(aliases)
			ctes = append(ctes, fmt.Sprintf(`__piv_d%d_visible AS (
SELECT %s
FROM %s
WHERE %s <= %d
)`, currentDepth, strings.Join(visibleCols, ", "), rankedName, qIdent(dataLimitSQLRankColumn), limit))
		}
	}

	finalRanked := fmt.Sprintf("__piv_d%d_ranked", depth)
	selectCols := make([]string, 0, depth+len(measureAliases)+2)
	for _, alias := range allAliases[:depth] {
		selectCols = append(selectCols, qIdent(alias))
	}
	for _, measureAlias := range measureAliases {
		selectCols = append(selectCols, qIdent(measureAlias))
	}
	selectCols = append(selectCols, qIdent(dataLimitSQLRankColumn), qIdent(dataLimitSQLChildCountColumn))
	orderCols := make([]string, 0, depth+1)
	for _, alias := range allAliases[:depth-1] {
		orderCols = append(orderCols, qIdent(alias)+" NULLS FIRST")
	}
	orderCols = append(orderCols, qIdent(dataLimitSQLRankColumn))
	return fmt.Sprintf(`WITH %s
SELECT %s
FROM %s
WHERE %s <= %d
ORDER BY %s`,
		strings.Join(ctes, ",\n"),
		strings.Join(selectCols, ", "),
		finalRanked,
		qIdent(dataLimitSQLRankColumn),
		limit+1,
		strings.Join(orderCols, ", "),
	)
}

func buildStagedPerParentInlineParentRowsSQL(translated *sqlbackend.TranslatedQuery, allAliases []string, depth int, limit int, measureAliases []string, parentKeys [][]any) string {
	parentDepth := depth - 1
	parentAliases := allAliases[:parentDepth]
	aliases := allAliases[:depth]
	parentCols := quotedAliases(parentAliases)
	parentRows := make([]string, 0, len(parentKeys))
	for _, key := range parentKeys {
		if len(key) < parentDepth {
			continue
		}
		values := make([]string, 0, parentDepth)
		for idx := 0; idx < parentDepth; idx++ {
			values = append(values, stagedSQLLiteral(key[idx]))
		}
		parentRows = append(parentRows, "("+strings.Join(values, ", ")+")")
	}
	if len(parentRows) == 0 {
		return buildStagedPerParentDepthRowsSQL(translated, allAliases, depth, limit, measureAliases, nil)
	}

	cols := make([]string, 0, len(aliases)+len(measureAliases))
	groupCols := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		cols = append(cols, translated.DimensionSQL[alias]+" AS "+qIdent(alias))
		groupCols = append(groupCols, translated.DimensionSQL[alias])
	}
	for _, measureAlias := range measureAliases {
		cols = append(cols, translated.MeasureSQL[measureAlias]+" AS "+qIdent(measureAlias))
	}
	joinConds := make([]string, 0, parentDepth)
	for _, alias := range parentAliases {
		joinConds = append(joinConds, "("+translated.DimensionSQL[alias]+") IS NOT DISTINCT FROM __piv_parent."+qIdent(alias))
	}

	groupParts := []string{
		"SELECT " + strings.Join(cols, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_parent ON " + strings.Join(joinConds, " AND "),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		groupParts = append(groupParts, "WHERE "+where)
	}
	groupParts = append(groupParts, "GROUP BY "+strings.Join(groupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		groupParts = append(groupParts, "HAVING "+having)
	}

	orderCols := make([]string, 0, 1+len(aliases))
	if len(measureAliases) > 0 {
		orderCols = append(orderCols, qIdent(measureAliases[0])+" DESC NULLS LAST")
	}
	for _, alias := range aliases {
		orderCols = append(orderCols, qIdent(alias)+" NULLS FIRST")
	}
	rowWindow := "PARTITION BY " + strings.Join(parentCols, ", ") + " ORDER BY " + strings.Join(orderCols, ", ")
	countWindow := "PARTITION BY " + strings.Join(parentCols, ", ")

	selectCols := make([]string, 0, depth+len(measureAliases)+2)
	for _, alias := range aliases {
		selectCols = append(selectCols, qIdent(alias))
	}
	for _, measureAlias := range measureAliases {
		selectCols = append(selectCols, qIdent(measureAlias))
	}
	selectCols = append(selectCols, qIdent(dataLimitSQLRankColumn), qIdent(dataLimitSQLChildCountColumn))
	finalOrderCols := make([]string, 0, depth+1)
	for _, alias := range parentAliases {
		finalOrderCols = append(finalOrderCols, qIdent(alias)+" NULLS FIRST")
	}
	finalOrderCols = append(finalOrderCols, qIdent(dataLimitSQLRankColumn))

	return fmt.Sprintf(`WITH __piv_parent(%s) AS (VALUES %s),
__piv_d%d_groups AS (
%s
),
__piv_d%d_ranked AS (
SELECT __piv_d%d_groups.*,
  ROW_NUMBER() OVER (%s) AS %s,
  COUNT(*) OVER (%s) AS %s
FROM __piv_d%d_groups
)
SELECT %s
FROM __piv_d%d_ranked
WHERE %s <= %d
ORDER BY %s`,
		strings.Join(parentCols, ", "),
		strings.Join(parentRows, ", "),
		depth,
		strings.Join(groupParts, "\n"),
		depth,
		depth,
		rowWindow,
		qIdent(dataLimitSQLRankColumn),
		countWindow,
		qIdent(dataLimitSQLChildCountColumn),
		depth,
		strings.Join(selectCols, ", "),
		depth,
		qIdent(dataLimitSQLRankColumn),
		limit+1,
		strings.Join(finalOrderCols, ", "),
	)
}

func buildStagedCrossAxisPrelimitedValuesSQL(translated *sqlbackend.TranslatedQuery, request prelimitedAxisRequest, visibleRows []stagedCrossAxisTupleRow, othersRows []stagedCrossAxisTupleRow) string {
	if len(othersRows) == 0 {
		return ""
	}
	if len(request.aliases) == 1 {
		if dataLimitAllMeasuresCanSubtract(request.measureAliases, translated) {
			if sqlText := buildStagedSingleLevelCrossAxisPrelimitedKnownRowsAdditiveValuesSQL(translated, request, visibleRows, othersRows[0]); sqlText != "" {
				return sqlText
			}
			if sqlText := buildStagedSingleLevelCrossAxisPrelimitedAdditiveValuesSQL(translated, request, visibleRows, othersRows[0]); sqlText != "" {
				return sqlText
			}
		}
		return buildStagedSingleLevelCrossAxisPrelimitedValuesSQL(translated, request, visibleRows, othersRows[0])
	}
	if len(request.aliases) == 2 {
		if dataLimitAllMeasuresCanSubtract(request.measureAliases, translated) {
			if sqlText := buildStagedTwoLevelCrossAxisPrelimitedAdditiveValuesSQL(translated, request, visibleRows, othersRows); sqlText != "" {
				return sqlText
			}
		}
		if sqlText := buildStagedTwoLevelCrossAxisPrelimitedValuesSQL(translated, request, visibleRows, othersRows); sqlText != "" {
			return sqlText
		}
	}

	visibleCols := append([]string{qIdent("__piv_order"), qIdent("__piv_depth")}, quotedAliases(request.aliases)...)
	valueRows := make([]string, 0, len(visibleRows))
	for _, row := range visibleRows {
		values := make([]string, 0, len(request.aliases)+2)
		values = append(values, strconv.Itoa(row.order), strconv.Itoa(row.depth))
		for _, value := range normalizeContextTuple(row.values, len(request.aliases)) {
			if value == "" || value == tupleNilSentinel {
				values = append(values, "NULL")
			} else {
				values = append(values, stagedSQLLiteral(value))
			}
		}
		valueRows = append(valueRows, "("+strings.Join(values, ", ")+")")
	}
	othersValueRows := make([]string, 0, len(othersRows))
	for _, row := range othersRows {
		values := make([]string, 0, len(request.aliases)+2)
		values = append(values, strconv.Itoa(row.order), strconv.Itoa(row.depth))
		for _, value := range normalizeContextTuple(row.values, len(request.aliases)) {
			if value == "" || value == tupleNilSentinel {
				values = append(values, "NULL")
			} else {
				values = append(values, stagedSQLLiteral(value))
			}
		}
		othersValueRows = append(othersValueRows, "("+strings.Join(values, ", ")+")")
	}

	rowSelects := make([]string, 0, len(request.aliases))
	for _, alias := range request.aliases {
		rowSelects = append(rowSelects, "v."+qIdent(alias)+" AS "+qIdent(alias))
	}
	hiddenRowSelects := make([]string, 0, len(request.aliases))
	for _, alias := range request.aliases {
		hiddenRowSelects = append(hiddenRowSelects, "o."+qIdent(alias)+" AS "+qIdent(alias))
	}
	colSelects := make([]string, 0, len(request.otherAliases))
	colGroupCols := make([]string, 0, len(request.otherAliases))
	colOrderCols := make([]string, 0, len(request.otherAliases))
	for _, alias := range request.otherAliases {
		colSelects = append(colSelects, translated.DimensionSQL[alias]+" AS "+qIdent(alias))
		colGroupCols = append(colGroupCols, qIdent(alias))
		colOrderCols = append(colOrderCols, qIdent(alias)+" NULLS FIRST")
	}
	measureSelects := make([]string, 0, len(request.measureAliases))
	for _, alias := range request.measureAliases {
		measureSelects = append(measureSelects, translated.MeasureSQL[alias]+" AS "+qIdent(alias))
	}

	visibleSelectCols := []string{"v." + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn)}
	visibleSelectCols = append(visibleSelectCols, rowSelects...)
	visibleSelectCols = append(visibleSelectCols, colSelects...)
	visibleSelectCols = append(visibleSelectCols, measureSelects...)

	hiddenSelectCols := []string{"o." + qIdent("__piv_order"), "TRUE AS " + qIdent(dataLimitSQLIsOthersColumn)}
	hiddenSelectCols = append(hiddenSelectCols, hiddenRowSelects...)
	hiddenSelectCols = append(hiddenSelectCols, colSelects...)
	hiddenSelectCols = append(hiddenSelectCols, measureSelects...)

	visibleGroupCols := []string{"v." + qIdent("__piv_order")}
	for _, alias := range request.aliases {
		visibleGroupCols = append(visibleGroupCols, "v."+qIdent(alias))
	}
	visibleGroupCols = append(visibleGroupCols, colGroupCols...)

	visibleParts := []string{
		"SELECT " + strings.Join(visibleSelectCols, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_visible v ON " + stagedCrossAxisVisibleJoinCondition(translated, request.aliases, "v"),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		visibleParts = append(visibleParts, "WHERE "+where)
	}
	visibleParts = append(visibleParts, "GROUP BY "+strings.Join(visibleGroupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		visibleParts = append(visibleParts, "HAVING "+having)
	}

	hiddenParts := []string{
		"SELECT " + strings.Join(hiddenSelectCols, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_others o ON " + stagedCrossAxisOthersParentJoinCondition(translated, request.aliases, "o"),
		"LEFT JOIN __piv_visible v ON " + stagedCrossAxisHiddenVisibleMatchCondition(translated, request.aliases, "v", "o"),
	}
	hiddenPredicates := make([]string, 0, 2)
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		hiddenPredicates = append(hiddenPredicates, "("+where+")")
	}
	hiddenPredicates = append(hiddenPredicates, "v."+qIdent("__piv_order")+" IS NULL")
	if len(hiddenPredicates) > 0 {
		hiddenParts = append(hiddenParts, "WHERE "+strings.Join(hiddenPredicates, " AND "))
	}
	hiddenGroupCols := []string{"o." + qIdent("__piv_order")}
	for _, alias := range request.aliases {
		hiddenGroupCols = append(hiddenGroupCols, "o."+qIdent(alias))
	}
	if len(colGroupCols) > 0 {
		hiddenGroupCols = append(hiddenGroupCols, colGroupCols...)
	}
	if len(hiddenGroupCols) > 0 {
		hiddenParts = append(hiddenParts, "GROUP BY "+strings.Join(hiddenGroupCols, ", "))
	}
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		hiddenParts = append(hiddenParts, "HAVING "+having)
	}

	orderCols := []string{qIdent("__piv_order")}
	orderCols = append(orderCols, colOrderCols...)
	return fmt.Sprintf(`WITH __piv_visible(%s) AS (VALUES %s),
__piv_others(%s) AS (VALUES %s),
__piv_visible_values AS (
%s
),
__piv_hidden_values AS (
%s
)
SELECT * FROM __piv_visible_values
UNION ALL
SELECT * FROM __piv_hidden_values
ORDER BY %s`,
		strings.Join(visibleCols, ", "),
		strings.Join(valueRows, ", "),
		strings.Join(visibleCols, ", "),
		strings.Join(othersValueRows, ", "),
		strings.Join(visibleParts, "\n"),
		strings.Join(hiddenParts, "\n"),
		strings.Join(orderCols, ", "),
	)
}

type stagedTwoLevelCrossAxisWindow struct {
	includeRoot     bool
	parentLimit     int
	childLimit      int
	includeD1Others bool
	includeD2Others bool
}

func stagedTwoLevelCrossAxisWindowFromRows(visibleRows []stagedCrossAxisTupleRow, othersRows []stagedCrossAxisTupleRow) (stagedTwoLevelCrossAxisWindow, bool) {
	window := stagedTwoLevelCrossAxisWindow{}
	childrenByParent := map[string]int{}
	for _, row := range visibleRows {
		values := normalizeContextTuple(row.values, 2)
		switch row.depth {
		case 0:
			window.includeRoot = true
		case 1:
			window.parentLimit++
		case 2:
			parent := values[0]
			childrenByParent[parent]++
			if childrenByParent[parent] > window.childLimit {
				window.childLimit = childrenByParent[parent]
			}
		}
	}
	for _, row := range othersRows {
		switch row.depth {
		case 1:
			window.includeD1Others = true
		case 2:
			window.includeD2Others = true
		}
	}
	if window.parentLimit <= 0 {
		return stagedTwoLevelCrossAxisWindow{}, false
	}
	return window, true
}

func buildStagedTwoLevelCrossAxisPrelimitedAdditiveValuesSQL(translated *sqlbackend.TranslatedQuery, request prelimitedAxisRequest, visibleRows []stagedCrossAxisTupleRow, othersRows []stagedCrossAxisTupleRow) string {
	window, ok := stagedTwoLevelCrossAxisWindowFromRows(visibleRows, othersRows)
	if !ok || len(request.aliases) != 2 || len(request.measureAliases) == 0 {
		return ""
	}
	row1Alias := request.aliases[0]
	row2Alias := request.aliases[1]
	row1Expr := translated.DimensionSQL[row1Alias]
	row2Expr := translated.DimensionSQL[row2Alias]
	if strings.TrimSpace(row1Expr) == "" || strings.TrimSpace(row2Expr) == "" {
		return ""
	}
	rankMeasureAlias := request.measureAliases[0]
	sortValueSelect := translated.MeasureSQL[rankMeasureAlias] + " AS " + qIdent("__piv_sort_value")

	colSelects := make([]string, 0, len(request.otherAliases))
	colGroupCols := make([]string, 0, len(request.otherAliases))
	colOrderCols := make([]string, 0, len(request.otherAliases))
	for _, alias := range request.otherAliases {
		colSelects = append(colSelects, translated.DimensionSQL[alias]+" AS "+qIdent(alias))
		colGroupCols = append(colGroupCols, qIdent(alias))
		colOrderCols = append(colOrderCols, qIdent(alias)+" NULLS FIRST")
	}
	sourceMeasureSelects := make([]string, 0, len(request.measureAliases))
	rollupMeasureSelects := make([]string, 0, len(request.measureAliases))
	leafMeasureSelects := make([]string, 0, len(request.measureAliases))
	hiddenMeasureSelects := make([]string, 0, len(request.measureAliases))
	for _, alias := range request.measureAliases {
		sourceMeasureSelects = append(sourceMeasureSelects, translated.MeasureSQL[alias]+" AS "+qIdent(alias))
		rollupMeasureSelects = append(rollupMeasureSelects, "SUM("+qIdent(alias)+") AS "+qIdent(alias))
		leafMeasureSelects = append(leafMeasureSelects, "l."+qIdent(alias)+" AS "+qIdent(alias))
		hiddenMeasureSelects = append(hiddenMeasureSelects, "(r."+qIdent(alias)+" - COALESCE(v."+qIdent(alias)+", 0)) AS "+qIdent(alias))
	}

	d1GroupParts := []string{
		"SELECT " + row1Expr + " AS " + qIdent(row1Alias) + ", " + sortValueSelect,
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		d1GroupParts = append(d1GroupParts, "WHERE "+where)
	}
	d1GroupParts = append(d1GroupParts, "GROUP BY "+qIdent(row1Alias))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		d1GroupParts = append(d1GroupParts, "HAVING "+having)
	}

	leafSelects := []string{
		"p." + qIdent(row1Alias) + " AS " + qIdent(row1Alias),
		"p." + qIdent(dataLimitSQLRankColumn) + " AS " + qIdent("__piv_parent_rn"),
		row2Expr + " AS " + qIdent(row2Alias),
	}
	leafSelects = append(leafSelects, colSelects...)
	leafSelects = append(leafSelects, sourceMeasureSelects...)
	leafParts := []string{
		"SELECT " + strings.Join(leafSelects, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_parent p ON (" + row1Expr + ") IS NOT DISTINCT FROM p." + qIdent(row1Alias),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		leafParts = append(leafParts, "WHERE "+where)
	}
	leafGroupCols := []string{"p." + qIdent(row1Alias), "p." + qIdent(dataLimitSQLRankColumn), qIdent(row2Alias)}
	leafGroupCols = append(leafGroupCols, colGroupCols...)
	leafParts = append(leafParts, "GROUP BY "+strings.Join(leafGroupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		leafParts = append(leafParts, "HAVING "+having)
	}

	d2GroupParts := []string{
		"SELECT " + qIdent(row1Alias) + ", " + qIdent("__piv_parent_rn") + ", " + qIdent(row2Alias) + ", SUM(" + qIdent(rankMeasureAlias) + ") AS " + qIdent("__piv_sort_value"),
		"FROM __piv_leaf_values",
		"GROUP BY " + qIdent(row1Alias) + ", " + qIdent("__piv_parent_rn") + ", " + qIdent(row2Alias),
	}

	nullString1 := "CAST(NULL AS VARCHAR) AS " + qIdent(dataLimitSQLStringColumn(row1Alias))
	nullString2 := "CAST(NULL AS VARCHAR) AS " + qIdent(dataLimitSQLStringColumn(row2Alias))
	baseOutputCols := []string{qIdent("__piv_order"), qIdent(dataLimitSQLIsOthersColumn), qIdent(row1Alias), qIdent(row2Alias), qIdent(dataLimitSQLStringColumn(row1Alias)), qIdent(dataLimitSQLStringColumn(row2Alias))}
	for _, alias := range request.otherAliases {
		baseOutputCols = append(baseOutputCols, qIdent(alias))
	}
	for _, alias := range request.measureAliases {
		baseOutputCols = append(baseOutputCols, qIdent(alias))
	}

	rootSelects := []string{"0 AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "NULL AS " + qIdent(row1Alias), "NULL AS " + qIdent(row2Alias), nullString1, nullString2}
	rootSelects = append(rootSelects, colSelects...)
	rootSelects = append(rootSelects, sourceMeasureSelects...)
	rootParts := []string{
		"SELECT " + strings.Join(rootSelects, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		rootParts = append(rootParts, "WHERE "+where)
	}
	if len(colGroupCols) > 0 {
		rootParts = append(rootParts, "GROUP BY "+strings.Join(colGroupCols, ", "))
	}
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		rootParts = append(rootParts, "HAVING "+having)
	}

	d1Selects := []string{"l." + qIdent("__piv_parent_rn") + " * 1000000 AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "l." + qIdent(row1Alias) + " AS " + qIdent(row1Alias), "NULL AS " + qIdent(row2Alias), nullString1, nullString2}
	for _, alias := range request.otherAliases {
		d1Selects = append(d1Selects, "l."+qIdent(alias)+" AS "+qIdent(alias))
	}
	d1Selects = append(d1Selects, rollupMeasureSelects...)
	d1GroupCols := []string{"l." + qIdent("__piv_parent_rn"), "l." + qIdent(row1Alias)}
	for _, alias := range request.otherAliases {
		d1GroupCols = append(d1GroupCols, "l."+qIdent(alias))
	}
	d1ValueParts := []string{
		"SELECT " + strings.Join(d1Selects, ", "),
		"FROM __piv_leaf_values l",
		"GROUP BY " + strings.Join(d1GroupCols, ", "),
	}

	d2Selects := []string{"r." + qIdent("__piv_parent_rn") + " * 1000000 + r." + qIdent(dataLimitSQLRankColumn) + " AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "r." + qIdent(row1Alias) + " AS " + qIdent(row1Alias), "r." + qIdent(row2Alias) + " AS " + qIdent(row2Alias), nullString1, nullString2}
	for _, alias := range request.otherAliases {
		d2Selects = append(d2Selects, "l."+qIdent(alias)+" AS "+qIdent(alias))
	}
	d2Selects = append(d2Selects, leafMeasureSelects...)
	d2ValueParts := []string{
		"SELECT " + strings.Join(d2Selects, ", "),
		"FROM __piv_leaf_values l",
		"JOIN __piv_d2_ranked r ON l." + qIdent("__piv_parent_rn") + " = r." + qIdent("__piv_parent_rn") + " AND l." + qIdent(row2Alias) + " IS NOT DISTINCT FROM r." + qIdent(row2Alias),
		"WHERE r." + qIdent(dataLimitSQLRankColumn) + " <= " + strconv.Itoa(window.childLimit),
	}

	d2HiddenCount := "r." + qIdent(dataLimitSQLChildCountColumn) + " - " + strconv.Itoa(window.childLimit)
	d2HiddenSelects := []string{"r." + qIdent("__piv_parent_rn") + " * 1000000 + " + strconv.Itoa(window.childLimit+1) + " AS " + qIdent("__piv_order"), "TRUE AS " + qIdent(dataLimitSQLIsOthersColumn), "r." + qIdent(row1Alias) + " AS " + qIdent(row1Alias), "NULL AS " + qIdent(row2Alias), nullString1, dataLimitSQLOthersCaptionExpr(d2HiddenCount) + " AS " + qIdent(dataLimitSQLStringColumn(row2Alias))}
	for _, alias := range request.otherAliases {
		d2HiddenSelects = append(d2HiddenSelects, "l."+qIdent(alias)+" AS "+qIdent(alias))
	}
	d2HiddenSelects = append(d2HiddenSelects, rollupMeasureSelects...)
	d2HiddenGroupCols := []string{"r." + qIdent("__piv_parent_rn"), "r." + qIdent(row1Alias), "r." + qIdent(dataLimitSQLChildCountColumn)}
	for _, alias := range request.otherAliases {
		d2HiddenGroupCols = append(d2HiddenGroupCols, "l."+qIdent(alias))
	}
	d2HiddenParts := []string{
		"SELECT " + strings.Join(d2HiddenSelects, ", "),
		"FROM __piv_leaf_values l",
		"JOIN __piv_d2_ranked r ON l." + qIdent("__piv_parent_rn") + " = r." + qIdent("__piv_parent_rn") + " AND l." + qIdent(row2Alias) + " IS NOT DISTINCT FROM r." + qIdent(row2Alias),
		"WHERE r." + qIdent(dataLimitSQLRankColumn) + " > " + strconv.Itoa(window.childLimit) + " AND r." + qIdent(dataLimitSQLChildCountColumn) + " > " + strconv.Itoa(window.childLimit),
		"GROUP BY " + strings.Join(d2HiddenGroupCols, ", "),
	}

	d1HiddenSelects := []string{strconv.Itoa(window.parentLimit+1) + " * 1000000 AS " + qIdent("__piv_order"), "TRUE AS " + qIdent(dataLimitSQLIsOthersColumn), "NULL AS " + qIdent(row1Alias), "NULL AS " + qIdent(row2Alias), dataLimitSQLOthersCaptionExpr("s."+qIdent(dataLimitSQLChildCountColumn)+" - "+strconv.Itoa(window.parentLimit)) + " AS " + qIdent(dataLimitSQLStringColumn(row1Alias)), nullString2}
	for _, alias := range request.otherAliases {
		d1HiddenSelects = append(d1HiddenSelects, "r."+qIdent(alias)+" AS "+qIdent(alias))
	}
	d1HiddenSelects = append(d1HiddenSelects, hiddenMeasureSelects...)
	visibleSumSelects := append([]string{}, colGroupCols...)
	visibleSumSelects = append(visibleSumSelects, rollupMeasureSelects...)
	visibleSumParts := []string{"SELECT " + strings.Join(visibleSumSelects, ", "), "FROM __piv_d1_values"}
	if len(colGroupCols) > 0 {
		visibleSumParts = append(visibleSumParts, "GROUP BY "+strings.Join(colGroupCols, ", "))
	}
	hiddenJoin := "TRUE"
	if len(request.otherAliases) > 0 {
		joinParts := make([]string, 0, len(request.otherAliases))
		for _, alias := range request.otherAliases {
			joinParts = append(joinParts, "r."+qIdent(alias)+" IS NOT DISTINCT FROM v."+qIdent(alias))
		}
		hiddenJoin = strings.Join(joinParts, " AND ")
	}
	d1HiddenParts := []string{
		"SELECT " + strings.Join(d1HiddenSelects, ", "),
		"FROM __piv_root_values r",
		"LEFT JOIN __piv_d1_visible_sums v ON " + hiddenJoin,
		"CROSS JOIN __piv_d1_summary s",
		"WHERE s." + qIdent(dataLimitSQLChildCountColumn) + " > " + strconv.Itoa(window.parentLimit),
	}

	valueCTEs := make([]string, 0, 7)
	selectParts := make([]string, 0, 5)
	if window.includeRoot {
		valueCTEs = append(valueCTEs, "__piv_root_values AS (\n"+strings.Join(rootParts, "\n")+"\n)")
		selectParts = append(selectParts, "SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_root_values")
	} else if window.includeD1Others {
		valueCTEs = append(valueCTEs, "__piv_root_values AS (\n"+strings.Join(rootParts, "\n")+"\n)")
	}
	valueCTEs = append(valueCTEs,
		"__piv_d1_values AS (\n"+strings.Join(d1ValueParts, "\n")+"\n)",
		"__piv_d2_values AS (\n"+strings.Join(d2ValueParts, "\n")+"\n)",
	)
	selectParts = append(selectParts,
		"SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_d1_values",
		"SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_d2_values",
	)
	if window.includeD1Others {
		valueCTEs = append(valueCTEs,
			"__piv_d1_visible_sums AS (\n"+strings.Join(visibleSumParts, "\n")+"\n)",
			"__piv_d1_hidden_values AS (\n"+strings.Join(d1HiddenParts, "\n")+"\n)",
		)
		selectParts = append(selectParts, "SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_d1_hidden_values")
	}
	if window.includeD2Others && window.childLimit > 0 {
		valueCTEs = append(valueCTEs, "__piv_d2_hidden_values AS (\n"+strings.Join(d2HiddenParts, "\n")+"\n)")
		selectParts = append(selectParts, "SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_d2_hidden_values")
	}

	orderCols := []string{qIdent("__piv_order")}
	orderCols = append(orderCols, colOrderCols...)
	return fmt.Sprintf(`WITH __piv_d1_groups AS (
%s
),
__piv_d1_ranked AS (
SELECT __piv_d1_groups.*,
  ROW_NUMBER() OVER (ORDER BY %s DESC NULLS LAST, %s NULLS FIRST) AS %s,
  COUNT(*) OVER () AS %s
FROM __piv_d1_groups
),
__piv_d1_summary AS (
SELECT COUNT(*) AS %s FROM __piv_d1_ranked
),
__piv_parent AS (
SELECT %s, %s
FROM __piv_d1_ranked
WHERE %s <= %d
),
__piv_leaf_values AS (
%s
),
__piv_d2_groups AS (
%s
),
__piv_d2_ranked AS (
SELECT __piv_d2_groups.*,
  ROW_NUMBER() OVER (PARTITION BY %s ORDER BY %s DESC NULLS LAST, %s NULLS FIRST) AS %s,
  COUNT(*) OVER (PARTITION BY %s) AS %s
FROM __piv_d2_groups
),
%s
%s
ORDER BY %s`,
		strings.Join(d1GroupParts, "\n"),
		qIdent("__piv_sort_value"),
		qIdent(row1Alias),
		qIdent(dataLimitSQLRankColumn),
		qIdent(dataLimitSQLChildCountColumn),
		qIdent(dataLimitSQLChildCountColumn),
		qIdent(row1Alias),
		qIdent(dataLimitSQLRankColumn),
		qIdent(dataLimitSQLRankColumn),
		window.parentLimit,
		strings.Join(leafParts, "\n"),
		strings.Join(d2GroupParts, "\n"),
		qIdent(row1Alias),
		qIdent("__piv_sort_value"),
		qIdent(row2Alias),
		qIdent(dataLimitSQLRankColumn),
		qIdent(row1Alias),
		qIdent(dataLimitSQLChildCountColumn),
		strings.Join(valueCTEs, ",\n"),
		strings.Join(selectParts, "\nUNION ALL\n"),
		strings.Join(orderCols, ", "),
	)
}

func buildStagedTwoLevelCrossAxisPrelimitedValuesSQL(translated *sqlbackend.TranslatedQuery, request prelimitedAxisRequest, visibleRows []stagedCrossAxisTupleRow, othersRows []stagedCrossAxisTupleRow) string {
	window, ok := stagedTwoLevelCrossAxisWindowFromRows(visibleRows, othersRows)
	if !ok || len(request.aliases) != 2 {
		return ""
	}
	row1Alias := request.aliases[0]
	row2Alias := request.aliases[1]
	row1Expr := translated.DimensionSQL[row1Alias]
	row2Expr := translated.DimensionSQL[row2Alias]
	if strings.TrimSpace(row1Expr) == "" || strings.TrimSpace(row2Expr) == "" || len(request.measureAliases) == 0 {
		return ""
	}

	colSelects := make([]string, 0, len(request.otherAliases))
	colGroupCols := make([]string, 0, len(request.otherAliases))
	colOrderCols := make([]string, 0, len(request.otherAliases))
	for _, alias := range request.otherAliases {
		colSelects = append(colSelects, translated.DimensionSQL[alias]+" AS "+qIdent(alias))
		colGroupCols = append(colGroupCols, qIdent(alias))
		colOrderCols = append(colOrderCols, qIdent(alias)+" NULLS FIRST")
	}
	measureSelects := make([]string, 0, len(request.measureAliases))
	for _, alias := range request.measureAliases {
		measureSelects = append(measureSelects, translated.MeasureSQL[alias]+" AS "+qIdent(alias))
	}
	rankMeasureAlias := request.measureAliases[0]
	sortValueSelect := translated.MeasureSQL[rankMeasureAlias] + " AS " + qIdent("__piv_sort_value")

	d1GroupParts := []string{
		"SELECT " + row1Expr + " AS " + qIdent(row1Alias) + ", " + sortValueSelect,
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		d1GroupParts = append(d1GroupParts, "WHERE "+where)
	}
	d1GroupParts = append(d1GroupParts, "GROUP BY "+qIdent(row1Alias))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		d1GroupParts = append(d1GroupParts, "HAVING "+having)
	}

	d2GroupParts := []string{
		"SELECT p." + qIdent(row1Alias) + " AS " + qIdent(row1Alias) + ", p." + qIdent(dataLimitSQLRankColumn) + " AS " + qIdent("__piv_parent_rn") + ", " + row2Expr + " AS " + qIdent(row2Alias) + ", " + sortValueSelect,
		"FROM " + translated.SourceSQL,
		"JOIN __piv_parent p ON (" + row1Expr + ") IS NOT DISTINCT FROM p." + qIdent(row1Alias),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		d2GroupParts = append(d2GroupParts, "WHERE "+where)
	}
	d2GroupParts = append(d2GroupParts, "GROUP BY p."+qIdent(row1Alias)+", p."+qIdent(dataLimitSQLRankColumn)+", "+qIdent(row2Alias))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		d2GroupParts = append(d2GroupParts, "HAVING "+having)
	}

	dimensionOutputCols := []string{qIdent(row1Alias), qIdent(row2Alias), qIdent(dataLimitSQLStringColumn(row1Alias)), qIdent(dataLimitSQLStringColumn(row2Alias))}
	baseOutputCols := []string{qIdent("__piv_order"), qIdent(dataLimitSQLIsOthersColumn)}
	baseOutputCols = append(baseOutputCols, dimensionOutputCols...)
	for _, alias := range request.otherAliases {
		baseOutputCols = append(baseOutputCols, qIdent(alias))
	}
	for _, alias := range request.measureAliases {
		baseOutputCols = append(baseOutputCols, qIdent(alias))
	}

	nullString1 := "CAST(NULL AS VARCHAR) AS " + qIdent(dataLimitSQLStringColumn(row1Alias))
	nullString2 := "CAST(NULL AS VARCHAR) AS " + qIdent(dataLimitSQLStringColumn(row2Alias))
	rootSelects := []string{"0 AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "NULL AS " + qIdent(row1Alias), "NULL AS " + qIdent(row2Alias), nullString1, nullString2}
	rootSelects = append(rootSelects, colSelects...)
	rootSelects = append(rootSelects, measureSelects...)

	d1Selects := []string{
		"p." + qIdent(dataLimitSQLRankColumn) + " * 1000000 AS " + qIdent("__piv_order"),
		"FALSE AS " + qIdent(dataLimitSQLIsOthersColumn),
		"p." + qIdent(row1Alias) + " AS " + qIdent(row1Alias),
		"NULL AS " + qIdent(row2Alias),
		nullString1,
		nullString2,
	}
	d1Selects = append(d1Selects, colSelects...)
	d1Selects = append(d1Selects, measureSelects...)

	d2Selects := []string{
		"r." + qIdent("__piv_parent_rn") + " * 1000000 + r." + qIdent(dataLimitSQLRankColumn) + " AS " + qIdent("__piv_order"),
		"FALSE AS " + qIdent(dataLimitSQLIsOthersColumn),
		"r." + qIdent(row1Alias) + " AS " + qIdent(row1Alias),
		"r." + qIdent(row2Alias) + " AS " + qIdent(row2Alias),
		nullString1,
		nullString2,
	}
	d2Selects = append(d2Selects, colSelects...)
	d2Selects = append(d2Selects, measureSelects...)

	d1HiddenCount := "s." + qIdent(dataLimitSQLChildCountColumn) + " - " + strconv.Itoa(window.parentLimit)
	d1HiddenSelects := []string{
		strconv.Itoa(window.parentLimit+1) + " * 1000000 AS " + qIdent("__piv_order"),
		"TRUE AS " + qIdent(dataLimitSQLIsOthersColumn),
		"NULL AS " + qIdent(row1Alias),
		"NULL AS " + qIdent(row2Alias),
		dataLimitSQLOthersCaptionExpr(d1HiddenCount) + " AS " + qIdent(dataLimitSQLStringColumn(row1Alias)),
		nullString2,
	}
	d1HiddenSelects = append(d1HiddenSelects, colSelects...)
	d1HiddenSelects = append(d1HiddenSelects, measureSelects...)

	d2HiddenCount := "r." + qIdent(dataLimitSQLChildCountColumn) + " - " + strconv.Itoa(window.childLimit)
	d2HiddenSelects := []string{
		"r." + qIdent("__piv_parent_rn") + " * 1000000 + " + strconv.Itoa(window.childLimit+1) + " AS " + qIdent("__piv_order"),
		"TRUE AS " + qIdent(dataLimitSQLIsOthersColumn),
		"r." + qIdent(row1Alias) + " AS " + qIdent(row1Alias),
		"NULL AS " + qIdent(row2Alias),
		nullString1,
		dataLimitSQLOthersCaptionExpr(d2HiddenCount) + " AS " + qIdent(dataLimitSQLStringColumn(row2Alias)),
	}
	d2HiddenSelects = append(d2HiddenSelects, colSelects...)
	d2HiddenSelects = append(d2HiddenSelects, measureSelects...)

	rootParts := []string{
		"SELECT " + strings.Join(rootSelects, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		rootParts = append(rootParts, "WHERE "+where)
	}
	if len(colGroupCols) > 0 {
		rootParts = append(rootParts, "GROUP BY "+strings.Join(colGroupCols, ", "))
	}
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		rootParts = append(rootParts, "HAVING "+having)
	}

	d1ValueParts := []string{
		"SELECT " + strings.Join(d1Selects, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_parent p ON (" + row1Expr + ") IS NOT DISTINCT FROM p." + qIdent(row1Alias),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		d1ValueParts = append(d1ValueParts, "WHERE "+where)
	}
	d1GroupCols := []string{"p." + qIdent(dataLimitSQLRankColumn), "p." + qIdent(row1Alias)}
	d1GroupCols = append(d1GroupCols, colGroupCols...)
	d1ValueParts = append(d1ValueParts, "GROUP BY "+strings.Join(d1GroupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		d1ValueParts = append(d1ValueParts, "HAVING "+having)
	}

	d2ValueParts := []string{
		"SELECT " + strings.Join(d2Selects, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_d2_ranked r ON (" + row1Expr + ") IS NOT DISTINCT FROM r." + qIdent(row1Alias) + " AND (" + row2Expr + ") IS NOT DISTINCT FROM r." + qIdent(row2Alias),
	}
	d2Predicates := []string{"r." + qIdent(dataLimitSQLRankColumn) + " <= " + strconv.Itoa(window.childLimit)}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		d2Predicates = append(d2Predicates, "("+where+")")
	}
	d2ValueParts = append(d2ValueParts, "WHERE "+strings.Join(d2Predicates, " AND "))
	d2GroupCols := []string{"r." + qIdent("__piv_parent_rn"), "r." + qIdent(dataLimitSQLRankColumn), "r." + qIdent(row1Alias), "r." + qIdent(row2Alias)}
	d2GroupCols = append(d2GroupCols, colGroupCols...)
	d2ValueParts = append(d2ValueParts, "GROUP BY "+strings.Join(d2GroupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		d2ValueParts = append(d2ValueParts, "HAVING "+having)
	}

	d1HiddenParts := []string{
		"SELECT " + strings.Join(d1HiddenSelects, ", "),
		"FROM " + translated.SourceSQL,
		"LEFT JOIN __piv_parent p ON (" + row1Expr + ") IS NOT DISTINCT FROM p." + qIdent(row1Alias),
		"CROSS JOIN __piv_d1_summary s",
	}
	d1HiddenPredicates := []string{
		"p." + qIdent(dataLimitSQLRankColumn) + " IS NULL",
		"s." + qIdent(dataLimitSQLChildCountColumn) + " > " + strconv.Itoa(window.parentLimit),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		d1HiddenPredicates = append(d1HiddenPredicates, "("+where+")")
	}
	d1HiddenParts = append(d1HiddenParts, "WHERE "+strings.Join(d1HiddenPredicates, " AND "))
	if len(colGroupCols) > 0 {
		d1HiddenParts = append(d1HiddenParts, "GROUP BY s."+qIdent(dataLimitSQLChildCountColumn)+", "+strings.Join(colGroupCols, ", "))
	} else {
		d1HiddenParts = append(d1HiddenParts, "GROUP BY s."+qIdent(dataLimitSQLChildCountColumn))
	}
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		d1HiddenParts = append(d1HiddenParts, "HAVING "+having)
	}

	d2HiddenParts := []string{
		"SELECT " + strings.Join(d2HiddenSelects, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_d2_ranked r ON (" + row1Expr + ") IS NOT DISTINCT FROM r." + qIdent(row1Alias) + " AND (" + row2Expr + ") IS NOT DISTINCT FROM r." + qIdent(row2Alias),
	}
	d2HiddenPredicates := []string{
		"r." + qIdent(dataLimitSQLRankColumn) + " > " + strconv.Itoa(window.childLimit),
		"r." + qIdent(dataLimitSQLChildCountColumn) + " > " + strconv.Itoa(window.childLimit),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		d2HiddenPredicates = append(d2HiddenPredicates, "("+where+")")
	}
	d2HiddenParts = append(d2HiddenParts, "WHERE "+strings.Join(d2HiddenPredicates, " AND "))
	d2HiddenGroupCols := []string{"r." + qIdent("__piv_parent_rn"), "r." + qIdent(row1Alias), "r." + qIdent(dataLimitSQLChildCountColumn)}
	d2HiddenGroupCols = append(d2HiddenGroupCols, colGroupCols...)
	d2HiddenParts = append(d2HiddenParts, "GROUP BY "+strings.Join(d2HiddenGroupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		d2HiddenParts = append(d2HiddenParts, "HAVING "+having)
	}

	valueCTEs := make([]string, 0, 5)
	selectParts := make([]string, 0, 5)
	if window.includeRoot {
		valueCTEs = append(valueCTEs, "__piv_root_values AS (\n"+strings.Join(rootParts, "\n")+"\n)")
		selectParts = append(selectParts, "SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_root_values")
	}
	valueCTEs = append(valueCTEs,
		"__piv_d1_values AS (\n"+strings.Join(d1ValueParts, "\n")+"\n)",
		"__piv_d2_values AS (\n"+strings.Join(d2ValueParts, "\n")+"\n)",
	)
	selectParts = append(selectParts,
		"SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_d1_values",
		"SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_d2_values",
	)
	if window.includeD1Others {
		valueCTEs = append(valueCTEs, "__piv_d1_hidden_values AS (\n"+strings.Join(d1HiddenParts, "\n")+"\n)")
		selectParts = append(selectParts, "SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_d1_hidden_values")
	}
	if window.includeD2Others && window.childLimit > 0 {
		valueCTEs = append(valueCTEs, "__piv_d2_hidden_values AS (\n"+strings.Join(d2HiddenParts, "\n")+"\n)")
		selectParts = append(selectParts, "SELECT "+strings.Join(baseOutputCols, ", ")+" FROM __piv_d2_hidden_values")
	}

	orderCols := []string{qIdent("__piv_order")}
	orderCols = append(orderCols, colOrderCols...)
	return fmt.Sprintf(`WITH __piv_d1_groups AS (
%s
),
__piv_d1_ranked AS (
SELECT __piv_d1_groups.*,
  ROW_NUMBER() OVER (ORDER BY %s DESC NULLS LAST, %s NULLS FIRST) AS %s,
  COUNT(*) OVER () AS %s
FROM __piv_d1_groups
),
__piv_d1_summary AS (
SELECT COUNT(*) AS %s FROM __piv_d1_ranked
),
__piv_parent AS (
SELECT %s, %s
FROM __piv_d1_ranked
WHERE %s <= %d
),
__piv_d2_groups AS (
%s
),
__piv_d2_ranked AS (
SELECT __piv_d2_groups.*,
  ROW_NUMBER() OVER (PARTITION BY %s ORDER BY %s DESC NULLS LAST, %s NULLS FIRST) AS %s,
  COUNT(*) OVER (PARTITION BY %s) AS %s
FROM __piv_d2_groups
),
%s
%s
ORDER BY %s`,
		strings.Join(d1GroupParts, "\n"),
		qIdent("__piv_sort_value"),
		qIdent(row1Alias),
		qIdent(dataLimitSQLRankColumn),
		qIdent(dataLimitSQLChildCountColumn),
		qIdent(dataLimitSQLChildCountColumn),
		qIdent(row1Alias),
		qIdent(dataLimitSQLRankColumn),
		qIdent(dataLimitSQLRankColumn),
		window.parentLimit,
		strings.Join(d2GroupParts, "\n"),
		qIdent(row1Alias),
		qIdent("__piv_sort_value"),
		qIdent(row2Alias),
		qIdent(dataLimitSQLRankColumn),
		qIdent(row1Alias),
		qIdent(dataLimitSQLChildCountColumn),
		strings.Join(valueCTEs, ",\n"),
		strings.Join(selectParts, "\nUNION ALL\n"),
		strings.Join(orderCols, ", "),
	)
}

func dataLimitSQLOthersCaptionExpr(hiddenExpr string) string {
	return "'Others (' || printf('%,d', CAST(" + hiddenExpr + " AS BIGINT)) || CASE WHEN " + hiddenExpr + " = 1 THEN ' more item)' ELSE ' more items)' END"
}

func buildStagedSingleLevelCrossAxisPrelimitedKnownRowsAdditiveValuesSQL(translated *sqlbackend.TranslatedQuery, request prelimitedAxisRequest, visibleRows []stagedCrossAxisTupleRow, othersRow stagedCrossAxisTupleRow) string {
	if translated == nil || len(request.aliases) != 1 || len(request.otherAliases) == 0 || len(request.measureAliases) == 0 {
		return ""
	}
	if !stagedHavingCanUseAdditiveRootSubtract(translated.HavingSQL) {
		return ""
	}
	rowAlias := request.aliases[0]
	rowExpr := strings.TrimSpace(translated.DimensionSQL[rowAlias])
	if rowExpr == "" {
		return ""
	}

	visibleValueRows := make([]string, 0, len(visibleRows))
	includeRoot := false
	for _, row := range visibleRows {
		if row.depth <= 0 {
			includeRoot = true
			continue
		}
		values := normalizeContextTuple(row.values, len(request.aliases))
		if len(values) == 0 {
			continue
		}
		value := values[0]
		literal := "NULL"
		if value != "" && value != tupleNilSentinel {
			literal = stagedSQLLiteral(value)
		}
		visibleValueRows = append(visibleValueRows, fmt.Sprintf("(%d, %s)", row.order, literal))
	}
	if len(visibleValueRows) == 0 {
		return ""
	}

	otherScanSelects := make([]string, 0, len(request.otherAliases))
	otherGroupCols := make([]string, 0, len(request.otherAliases))
	otherOrderCols := make([]string, 0, len(request.otherAliases))
	otherOutputSelects := make([]string, 0, len(request.otherAliases))
	otherRootSelects := make([]string, 0, len(request.otherAliases))
	otherJoinConds := make([]string, 0, len(request.otherAliases))
	for _, alias := range request.otherAliases {
		expr := strings.TrimSpace(translated.DimensionSQL[alias])
		if expr == "" {
			return ""
		}
		quoted := qIdent(alias)
		otherScanSelects = append(otherScanSelects, expr+" AS "+quoted)
		otherGroupCols = append(otherGroupCols, quoted)
		otherOrderCols = append(otherOrderCols, quoted+" NULLS FIRST")
		otherOutputSelects = append(otherOutputSelects, quoted)
		otherRootSelects = append(otherRootSelects, "r."+quoted)
		otherJoinConds = append(otherJoinConds, "r."+quoted+" IS NOT DISTINCT FROM v."+quoted)
	}

	measureScanSelects := make([]string, 0, len(request.measureAliases))
	rootMeasureSelects := make([]string, 0, len(request.measureAliases))
	visibleMeasureSelects := make([]string, 0, len(request.measureAliases))
	visibleTotalSelects := make([]string, 0, len(request.measureAliases))
	hiddenMeasureSelects := make([]string, 0, len(request.measureAliases))
	for _, alias := range request.measureAliases {
		expr := strings.TrimSpace(translated.MeasureSQL[alias])
		if expr == "" {
			return ""
		}
		quoted := qIdent(alias)
		measureScanSelects = append(measureScanSelects, expr+" AS "+quoted)
		rootMeasureSelects = append(rootMeasureSelects, expr+" AS "+quoted)
		visibleMeasureSelects = append(visibleMeasureSelects, expr+" AS "+quoted)
		visibleTotalSelects = append(visibleTotalSelects, "SUM("+quoted+") AS "+quoted)
		hiddenMeasureSelects = append(hiddenMeasureSelects, "r."+quoted+" - COALESCE(v."+quoted+", 0) AS "+quoted)
	}

	othersValue := tupleNilSentinel
	if len(othersRow.values) > 0 {
		othersValue = othersRow.values[0]
	}
	othersRowExpr := "NULL AS " + qIdent(rowAlias)
	if othersValue != "" && othersValue != tupleNilSentinel {
		othersRowExpr = stagedSQLLiteral(othersValue) + " AS " + qIdent(rowAlias)
	}

	rootSelects := []string{"0 AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "NULL AS " + qIdent(rowAlias)}
	rootSelects = append(rootSelects, otherScanSelects...)
	rootSelects = append(rootSelects, rootMeasureSelects...)

	visibleSelects := []string{"v." + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "v." + qIdent(rowAlias)}
	visibleSelects = append(visibleSelects, otherScanSelects...)
	visibleSelects = append(visibleSelects, visibleMeasureSelects...)

	hiddenSelects := []string{strconv.Itoa(othersRow.order) + " AS " + qIdent("__piv_order"), "TRUE AS " + qIdent(dataLimitSQLIsOthersColumn), othersRowExpr}
	hiddenSelects = append(hiddenSelects, otherRootSelects...)
	hiddenSelects = append(hiddenSelects, hiddenMeasureSelects...)

	rootParts := []string{
		"SELECT " + strings.Join(rootSelects, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		rootParts = append(rootParts, "WHERE "+where)
	}
	rootParts = append(rootParts, "GROUP BY "+strings.Join(otherGroupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		rootParts = append(rootParts, "HAVING "+having)
	}

	visibleParts := []string{
		"SELECT " + strings.Join(visibleSelects, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_visible_rows v ON " + rowExpr + " IS NOT DISTINCT FROM v." + qIdent(rowAlias),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		visibleParts = append(visibleParts, "WHERE "+where)
	}
	visibleGroupCols := []string{"v." + qIdent("__piv_order"), "v." + qIdent(rowAlias)}
	visibleGroupCols = append(visibleGroupCols, otherGroupCols...)
	visibleParts = append(visibleParts, "GROUP BY "+strings.Join(visibleGroupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		visibleParts = append(visibleParts, "HAVING "+having)
	}

	visibleTotalSelects = append(append([]string{}, otherOutputSelects...), visibleTotalSelects...)
	visibleTotalsParts := []string{
		"SELECT " + strings.Join(visibleTotalSelects, ", "),
		"FROM __piv_visible_values",
		"GROUP BY " + strings.Join(otherGroupCols, ", "),
	}

	hiddenParts := []string{
		"SELECT " + strings.Join(hiddenSelects, ", "),
		"FROM __piv_root_values r",
		"LEFT JOIN __piv_visible_totals v ON " + strings.Join(otherJoinConds, " AND "),
	}

	selectParts := make([]string, 0, 3)
	if includeRoot {
		selectParts = append(selectParts, "SELECT * FROM __piv_root_values")
	}
	selectParts = append(selectParts, "SELECT * FROM __piv_visible_values", "SELECT * FROM __piv_hidden_values")

	orderCols := []string{qIdent("__piv_order")}
	orderCols = append(orderCols, otherOrderCols...)
	return fmt.Sprintf(`WITH __piv_visible_rows(%s, %s) AS (VALUES %s),
__piv_root_values AS (
%s
),
__piv_visible_values AS (
%s
),
__piv_visible_totals AS (
%s
),
__piv_hidden_values AS (
%s
)
%s
ORDER BY %s`,
		qIdent("__piv_order"),
		qIdent(rowAlias),
		strings.Join(visibleValueRows, ", "),
		strings.Join(rootParts, "\n"),
		strings.Join(visibleParts, "\n"),
		strings.Join(visibleTotalsParts, "\n"),
		strings.Join(hiddenParts, "\n"),
		strings.Join(selectParts, "\nUNION ALL\n"),
		strings.Join(orderCols, ", "),
	)
}

func stagedHavingCanUseAdditiveRootSubtract(havingSQL string) bool {
	compact := strings.Join(strings.Fields(strings.TrimSpace(havingSQL)), " ")
	if compact == "" {
		return true
	}
	return strings.EqualFold(compact, "COUNT(*) IS NOT NULL")
}

func buildStagedSingleLevelCrossAxisPrelimitedAdditiveValuesSQL(translated *sqlbackend.TranslatedQuery, request prelimitedAxisRequest, visibleRows []stagedCrossAxisTupleRow, othersRow stagedCrossAxisTupleRow) string {
	if translated == nil || len(request.aliases) != 1 || len(request.otherAliases) == 0 || len(request.measureAliases) == 0 {
		return ""
	}
	rowAlias := request.aliases[0]
	rowExpr := strings.TrimSpace(translated.DimensionSQL[rowAlias])
	if rowExpr == "" {
		return ""
	}

	visibleLeafCount := 0
	includeRoot := false
	for _, row := range visibleRows {
		if row.depth <= 0 {
			includeRoot = true
			continue
		}
		visibleLeafCount++
	}
	if visibleLeafCount <= 0 {
		return ""
	}

	groupSelects := []string{rowExpr + " AS " + qIdent(rowAlias)}
	groupCols := []string{qIdent(rowAlias)}
	otherSelects := make([]string, 0, len(request.otherAliases))
	otherGroupCols := make([]string, 0, len(request.otherAliases))
	otherOrderCols := make([]string, 0, len(request.otherAliases))
	for _, alias := range request.otherAliases {
		expr := strings.TrimSpace(translated.DimensionSQL[alias])
		if expr == "" {
			return ""
		}
		groupSelects = append(groupSelects, expr+" AS "+qIdent(alias))
		groupCols = append(groupCols, qIdent(alias))
		otherSelects = append(otherSelects, qIdent(alias))
		otherGroupCols = append(otherGroupCols, qIdent(alias))
		otherOrderCols = append(otherOrderCols, qIdent(alias)+" NULLS FIRST")
	}
	for _, alias := range request.measureAliases {
		expr := strings.TrimSpace(translated.MeasureSQL[alias])
		if expr == "" {
			return ""
		}
		groupSelects = append(groupSelects, expr+" AS "+qIdent(alias))
	}

	groupParts := []string{
		"SELECT " + strings.Join(groupSelects, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		groupParts = append(groupParts, "WHERE "+where)
	}
	groupParts = append(groupParts, "GROUP BY "+strings.Join(groupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		groupParts = append(groupParts, "HAVING "+having)
	}

	rankMeasureAlias := request.measureAliases[0]
	targetTotalsSelects := []string{qIdent(rowAlias)}
	for _, alias := range request.measureAliases {
		targetTotalsSelects = append(targetTotalsSelects, "SUM("+qIdent(alias)+") AS "+qIdent(alias))
	}

	rootSelects := []string{"0 AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "NULL AS " + qIdent(rowAlias)}
	rootSelects = append(rootSelects, otherSelects...)
	visibleSelects := []string{"v." + qIdent(dataLimitSQLRankColumn) + " AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "g." + qIdent(rowAlias) + " AS " + qIdent(rowAlias)}
	visibleSelects = append(visibleSelects, prefixedSelects("g", otherSelects)...)
	othersValue := tupleNilSentinel
	if len(othersRow.values) > 0 {
		othersValue = othersRow.values[0]
	}
	othersRowExpr := "NULL AS " + qIdent(rowAlias)
	if othersValue != "" && othersValue != tupleNilSentinel {
		othersRowExpr = stagedSQLLiteral(othersValue) + " AS " + qIdent(rowAlias)
	}
	hiddenSelects := []string{strconv.Itoa(othersRow.order) + " AS " + qIdent("__piv_order"), "TRUE AS " + qIdent(dataLimitSQLIsOthersColumn), othersRowExpr}
	hiddenSelects = append(hiddenSelects, otherSelects...)
	for _, alias := range request.measureAliases {
		rootSelects = append(rootSelects, "SUM("+qIdent(alias)+") AS "+qIdent(alias))
		visibleSelects = append(visibleSelects, "g."+qIdent(alias)+" AS "+qIdent(alias))
		hiddenSelects = append(hiddenSelects, "SUM(g."+qIdent(alias)+") AS "+qIdent(alias))
	}

	valueCTEs := []string{}
	if includeRoot {
		rootParts := []string{
			"SELECT " + strings.Join(rootSelects, ", "),
			"FROM __piv_cell_groups",
		}
		if len(otherGroupCols) > 0 {
			rootParts = append(rootParts, "GROUP BY "+strings.Join(otherGroupCols, ", "))
		}
		valueCTEs = append(valueCTEs, "__piv_root_values AS (\n"+strings.Join(rootParts, "\n")+"\n)")
	}

	visibleParts := []string{
		"SELECT " + strings.Join(visibleSelects, ", "),
		"FROM __piv_cell_groups g",
		"JOIN __piv_visible_rows v ON g." + qIdent(rowAlias) + " IS NOT DISTINCT FROM v." + qIdent(rowAlias),
	}
	hiddenParts := []string{
		"SELECT " + strings.Join(hiddenSelects, ", "),
		"FROM __piv_cell_groups g",
		"LEFT JOIN __piv_visible_rows v ON g." + qIdent(rowAlias) + " IS NOT DISTINCT FROM v." + qIdent(rowAlias),
		"WHERE v." + qIdent(dataLimitSQLRankColumn) + " IS NULL",
	}
	if len(otherGroupCols) > 0 {
		hiddenParts = append(hiddenParts, "GROUP BY "+strings.Join(otherGroupCols, ", "))
	}
	valueCTEs = append(valueCTEs,
		"__piv_visible_values AS (\n"+strings.Join(visibleParts, "\n")+"\n)",
		"__piv_hidden_values AS (\n"+strings.Join(hiddenParts, "\n")+"\n)",
	)

	selectParts := make([]string, 0, len(valueCTEs))
	if includeRoot {
		selectParts = append(selectParts, "SELECT * FROM __piv_root_values")
	}
	selectParts = append(selectParts, "SELECT * FROM __piv_visible_values", "SELECT * FROM __piv_hidden_values")

	orderCols := []string{qIdent("__piv_order")}
	orderCols = append(orderCols, otherOrderCols...)
	return fmt.Sprintf(`WITH __piv_cell_groups AS (
%s
),
__piv_target_totals AS (
SELECT %s
FROM __piv_cell_groups
GROUP BY %s
),
__piv_ranked_rows AS (
SELECT %s, ROW_NUMBER() OVER (ORDER BY %s DESC NULLS LAST, %s NULLS FIRST) AS %s
FROM __piv_target_totals
),
__piv_visible_rows AS (
SELECT %s, %s
FROM __piv_ranked_rows
WHERE %s <= %d
),
%s
%s
ORDER BY %s`,
		strings.Join(groupParts, "\n"),
		strings.Join(targetTotalsSelects, ", "),
		qIdent(rowAlias),
		qIdent(rowAlias),
		qIdent(rankMeasureAlias),
		qIdent(rowAlias),
		qIdent(dataLimitSQLRankColumn),
		qIdent(rowAlias),
		qIdent(dataLimitSQLRankColumn),
		qIdent(dataLimitSQLRankColumn),
		visibleLeafCount,
		strings.Join(valueCTEs, ",\n"),
		strings.Join(selectParts, "\nUNION ALL\n"),
		strings.Join(orderCols, ", "),
	)
}

func prefixedSelects(prefix string, columns []string) []string {
	out := make([]string, 0, len(columns))
	prefix = strings.TrimSpace(prefix)
	for _, column := range columns {
		column = strings.TrimSpace(column)
		if column == "" {
			continue
		}
		if prefix == "" {
			out = append(out, column)
		} else {
			out = append(out, prefix+"."+column)
		}
	}
	return out
}

func buildStagedSingleLevelCrossAxisPrelimitedValuesSQL(translated *sqlbackend.TranslatedQuery, request prelimitedAxisRequest, visibleRows []stagedCrossAxisTupleRow, othersRow stagedCrossAxisTupleRow) string {
	rowAlias := request.aliases[0]
	rowExpr := translated.DimensionSQL[rowAlias]
	visibleLeafCount := 0
	includeRoot := false
	for _, row := range visibleRows {
		if row.depth <= 0 {
			includeRoot = true
			continue
		}
		visibleLeafCount++
	}

	rowGroupMeasureCols := make([]string, 0, len(request.measureAliases))
	for _, alias := range request.measureAliases {
		rowGroupMeasureCols = append(rowGroupMeasureCols, translated.MeasureSQL[alias]+" AS "+qIdent(alias))
	}
	rowGroupParts := []string{
		"SELECT " + rowExpr + " AS " + qIdent(rowAlias) + ", " + strings.Join(rowGroupMeasureCols, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		rowGroupParts = append(rowGroupParts, "WHERE "+where)
	}
	rowGroupParts = append(rowGroupParts, "GROUP BY "+qIdent(rowAlias))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		rowGroupParts = append(rowGroupParts, "HAVING "+having)
	}

	colSelects := make([]string, 0, len(request.otherAliases))
	colGroupCols := make([]string, 0, len(request.otherAliases))
	colOrderCols := make([]string, 0, len(request.otherAliases))
	for _, alias := range request.otherAliases {
		colSelects = append(colSelects, translated.DimensionSQL[alias]+" AS "+qIdent(alias))
		colGroupCols = append(colGroupCols, qIdent(alias))
		colOrderCols = append(colOrderCols, qIdent(alias)+" NULLS FIRST")
	}
	measureSelects := make([]string, 0, len(request.measureAliases))
	for _, alias := range request.measureAliases {
		measureSelects = append(measureSelects, translated.MeasureSQL[alias]+" AS "+qIdent(alias))
	}

	rootRowSelects := []string{"0 AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "FALSE AS " + qIdent(dataLimitSQLRowTotalColumn), "NULL AS " + qIdent(rowAlias)}
	rootRowSelects = append(rootRowSelects, colSelects...)
	rootRowSelects = append(rootRowSelects, measureSelects...)

	visibleRowSelects := []string{"v." + qIdent(dataLimitSQLRankColumn) + " AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "FALSE AS " + qIdent(dataLimitSQLRowTotalColumn), "v." + qIdent(rowAlias) + " AS " + qIdent(rowAlias)}
	visibleRowSelects = append(visibleRowSelects, colSelects...)
	visibleRowSelects = append(visibleRowSelects, measureSelects...)

	othersValue := tupleNilSentinel
	if len(othersRow.values) > 0 {
		othersValue = othersRow.values[0]
	}
	othersRowExpr := "NULL AS " + qIdent(rowAlias)
	if othersValue != "" && othersValue != tupleNilSentinel {
		othersRowExpr = stagedSQLLiteral(othersValue) + " AS " + qIdent(rowAlias)
	}
	hiddenRowSelects := []string{strconv.Itoa(othersRow.order) + " AS " + qIdent("__piv_order"), "TRUE AS " + qIdent(dataLimitSQLIsOthersColumn), "FALSE AS " + qIdent(dataLimitSQLRowTotalColumn), othersRowExpr}
	hiddenRowSelects = append(hiddenRowSelects, colSelects...)
	hiddenRowSelects = append(hiddenRowSelects, measureSelects...)

	groupByCols := append([]string{}, colGroupCols...)
	visibleGroupCols := []string{"v." + qIdent(dataLimitSQLRankColumn), "v." + qIdent(rowAlias)}
	visibleGroupCols = append(visibleGroupCols, colGroupCols...)

	visibleParts := []string{
		"SELECT " + strings.Join(visibleRowSelects, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_visible_rows v ON (" + rowExpr + ") IS NOT DISTINCT FROM v." + qIdent(rowAlias),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		visibleParts = append(visibleParts, "WHERE "+where)
	}
	visibleParts = append(visibleParts, "GROUP BY "+strings.Join(visibleGroupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		visibleParts = append(visibleParts, "HAVING "+having)
	}

	hiddenParts := []string{
		"SELECT " + strings.Join(hiddenRowSelects, ", "),
		"FROM " + translated.SourceSQL,
		"LEFT JOIN __piv_visible_rows v ON (" + rowExpr + ") IS NOT DISTINCT FROM v." + qIdent(rowAlias),
	}
	hiddenPredicates := make([]string, 0, 2)
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		hiddenPredicates = append(hiddenPredicates, "("+where+")")
	}
	hiddenPredicates = append(hiddenPredicates, "v."+qIdent(dataLimitSQLRankColumn)+" IS NULL")
	hiddenParts = append(hiddenParts, "WHERE "+strings.Join(hiddenPredicates, " AND "))
	if len(groupByCols) > 0 {
		hiddenParts = append(hiddenParts, "GROUP BY "+strings.Join(groupByCols, ", "))
	}
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		hiddenParts = append(hiddenParts, "HAVING "+having)
	}

	// Row-total (column-All) rows let the renderer serve the Grand Total
	// column for non-additive measures by exact lookup: AVG and DISTINCTCOUNT
	// cannot be rolled up from the per-column cells. Visible totals reuse the
	// per-row aggregates already computed in __piv_row_groups; the root and
	// hidden totals aggregate the source directly.
	nullColSelects := make([]string, 0, len(request.otherAliases))
	for _, alias := range request.otherAliases {
		nullColSelects = append(nullColSelects, "NULL AS "+qIdent(alias))
	}
	measureIdents := make([]string, 0, len(request.measureAliases))
	visibleMeasureIdents := make([]string, 0, len(request.measureAliases))
	for _, alias := range request.measureAliases {
		measureIdents = append(measureIdents, qIdent(alias))
		visibleMeasureIdents = append(visibleMeasureIdents, "v."+qIdent(alias))
	}

	rootTotalSelects := []string{"0 AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "TRUE AS " + qIdent(dataLimitSQLRowTotalColumn), "NULL AS " + qIdent(rowAlias)}
	rootTotalSelects = append(rootTotalSelects, nullColSelects...)
	rootTotalSelects = append(rootTotalSelects, measureSelects...)
	rootTotalParts := []string{
		"SELECT " + strings.Join(rootTotalSelects, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		rootTotalParts = append(rootTotalParts, "WHERE "+where)
	}

	visibleTotalSelects := []string{"v." + qIdent(dataLimitSQLRankColumn) + " AS " + qIdent("__piv_order"), "FALSE AS " + qIdent(dataLimitSQLIsOthersColumn), "TRUE AS " + qIdent(dataLimitSQLRowTotalColumn), "v." + qIdent(rowAlias) + " AS " + qIdent(rowAlias)}
	visibleTotalSelects = append(visibleTotalSelects, nullColSelects...)
	visibleTotalSelects = append(visibleTotalSelects, visibleMeasureIdents...)
	visibleTotalParts := []string{
		"SELECT " + strings.Join(visibleTotalSelects, ", "),
		"FROM __piv_visible_rows v",
	}

	hiddenTotalSelects := []string{strconv.Itoa(othersRow.order) + " AS " + qIdent("__piv_order"), "TRUE AS " + qIdent(dataLimitSQLIsOthersColumn), "TRUE AS " + qIdent(dataLimitSQLRowTotalColumn), othersRowExpr}
	hiddenTotalSelects = append(hiddenTotalSelects, nullColSelects...)
	hiddenTotalSelects = append(hiddenTotalSelects, measureSelects...)
	hiddenTotalParts := []string{
		"SELECT " + strings.Join(hiddenTotalSelects, ", "),
		"FROM " + translated.SourceSQL,
		"LEFT JOIN __piv_visible_rows v ON (" + rowExpr + ") IS NOT DISTINCT FROM v." + qIdent(rowAlias),
		"WHERE " + strings.Join(hiddenPredicates, " AND "),
	}

	valueCTEs := []string{}
	if includeRoot {
		rootParts := []string{
			"SELECT " + strings.Join(rootRowSelects, ", "),
			"FROM " + translated.SourceSQL,
		}
		if where := strings.TrimSpace(translated.WhereSQL); where != "" {
			rootParts = append(rootParts, "WHERE "+where)
		}
		if len(groupByCols) > 0 {
			rootParts = append(rootParts, "GROUP BY "+strings.Join(groupByCols, ", "))
		}
		if having := strings.TrimSpace(translated.HavingSQL); having != "" {
			rootParts = append(rootParts, "HAVING "+having)
		}
		valueCTEs = append(valueCTEs, "__piv_root_values AS (\n"+strings.Join(rootParts, "\n")+"\n)")
		valueCTEs = append(valueCTEs, "__piv_root_totals AS (\n"+strings.Join(rootTotalParts, "\n")+"\n)")
	}
	valueCTEs = append(valueCTEs,
		"__piv_visible_values AS (\n"+strings.Join(visibleParts, "\n")+"\n)",
		"__piv_visible_totals AS (\n"+strings.Join(visibleTotalParts, "\n")+"\n)",
		"__piv_hidden_values AS (\n"+strings.Join(hiddenParts, "\n")+"\n)",
		"__piv_hidden_totals AS (\n"+strings.Join(hiddenTotalParts, "\n")+"\n)",
	)

	selectParts := make([]string, 0, len(valueCTEs))
	if includeRoot {
		selectParts = append(selectParts, "SELECT * FROM __piv_root_values", "SELECT * FROM __piv_root_totals")
	}
	selectParts = append(selectParts,
		"SELECT * FROM __piv_visible_values",
		"SELECT * FROM __piv_visible_totals",
		"SELECT * FROM __piv_hidden_values",
		"SELECT * FROM __piv_hidden_totals",
	)

	orderCols := []string{qIdent("__piv_order")}
	orderCols = append(orderCols, colOrderCols...)
	rankMeasureAlias := request.measureAliases[0]
	return fmt.Sprintf(`WITH __piv_row_groups AS (
%s
),
__piv_ranked_rows AS (
SELECT *, ROW_NUMBER() OVER (ORDER BY %s DESC NULLS LAST, %s NULLS FIRST) AS %s
FROM __piv_row_groups
),
__piv_visible_rows AS (
SELECT %s, %s, %s
FROM __piv_ranked_rows
WHERE %s <= %d
),
%s
%s
ORDER BY %s`,
		strings.Join(rowGroupParts, "\n"),
		qIdent(rankMeasureAlias),
		qIdent(rowAlias),
		qIdent(dataLimitSQLRankColumn),
		qIdent(rowAlias),
		qIdent(dataLimitSQLRankColumn),
		strings.Join(measureIdents, ", "),
		qIdent(dataLimitSQLRankColumn),
		visibleLeafCount,
		strings.Join(valueCTEs, ",\n"),
		strings.Join(selectParts, "\nUNION ALL\n"),
		strings.Join(orderCols, ", "),
	)
}

func stagedCrossAxisVisibleJoinCondition(translated *sqlbackend.TranslatedQuery, aliases []string, visibleAlias string) string {
	parts := make([]string, 0, len(aliases)+1)
	parts = append(parts, visibleAlias+"."+qIdent("__piv_depth")+" = 0")
	for depth := 1; depth <= len(aliases); depth++ {
		prefix := []string{visibleAlias + "." + qIdent("__piv_depth") + " = " + strconv.Itoa(depth)}
		for idx := 0; idx < depth; idx++ {
			alias := aliases[idx]
			prefix = append(prefix, "CAST(("+translated.DimensionSQL[alias]+") AS VARCHAR) IS NOT DISTINCT FROM "+visibleAlias+"."+qIdent(alias))
		}
		parts = append(parts, "("+strings.Join(prefix, " AND ")+")")
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

func stagedCrossAxisOthersParentJoinCondition(translated *sqlbackend.TranslatedQuery, aliases []string, othersAlias string) string {
	parts := make([]string, 0, len(aliases))
	for depth := 1; depth <= len(aliases); depth++ {
		prefix := []string{othersAlias + "." + qIdent("__piv_depth") + " = " + strconv.Itoa(depth)}
		for idx := 0; idx < depth-1; idx++ {
			alias := aliases[idx]
			prefix = append(prefix, "CAST(("+translated.DimensionSQL[alias]+") AS VARCHAR) IS NOT DISTINCT FROM "+othersAlias+"."+qIdent(alias))
		}
		parts = append(parts, "("+strings.Join(prefix, " AND ")+")")
	}
	if len(parts) == 0 {
		return "FALSE"
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

func stagedCrossAxisHiddenVisibleMatchCondition(translated *sqlbackend.TranslatedQuery, aliases []string, visibleAlias string, othersAlias string) string {
	parts := make([]string, 0, len(aliases))
	for depth := 1; depth <= len(aliases); depth++ {
		prefix := []string{
			othersAlias + "." + qIdent("__piv_depth") + " = " + strconv.Itoa(depth),
			visibleAlias + "." + qIdent("__piv_depth") + " = " + strconv.Itoa(depth),
		}
		for idx := 0; idx < depth; idx++ {
			alias := aliases[idx]
			prefix = append(prefix, "CAST(("+translated.DimensionSQL[alias]+") AS VARCHAR) IS NOT DISTINCT FROM "+visibleAlias+"."+qIdent(alias))
		}
		parts = append(parts, "("+strings.Join(prefix, " AND ")+")")
	}
	if len(parts) == 0 {
		return "FALSE"
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// Reuse the exact keys chosen by the ranking query. For a single level,
// the complement of the visible keys describes the hidden source rows.
// AVG and distinct counts must still aggregate those facts. Restrict
// literals to lossless types and keep the ranked SQL for other shapes.
func stagedHiddenFromVisibleSQL(backend sqlbackend.Backend, translated *sqlbackend.TranslatedQuery, request prelimitedAxisRequest, visible *sqlbackend.ColumnarResult, take int) string {
	if len(request.aliases) != 1 || take < 1 || take > 2000 || visible.RowCount() <= take || strings.TrimSpace(translated.HavingSQL) != "" {
		return ""
	}
	resolver, ok := backend.(sqlbackend.ColumnTypeResolver)
	if !ok {
		return ""
	}
	alias := request.aliases[0]
	expr := translated.DimensionSQL[alias]
	col := simpleQuotedColumnName(expr)
	if col == "" || expr != qIdent(col) {
		return ""
	}
	typ, status := resolver.ResolveColumnType(translated.SourceSQL, col)
	if status != sqlbackend.SchemaColumnFound {
		return ""
	}
	switch typ {
	case "VARCHAR", "BOOLEAN", "TINYINT", "SMALLINT", "INTEGER", "BIGINT":
	default:
		return ""
	}
	var keys strings.Builder
	hasNull := false
	for i := 0; i < take; i++ {
		v, ok := visible.Value(i, alias)
		if !ok {
			return ""
		}
		switch val := v.(type) {
		case nil:
			hasNull = true
			continue
		case string:
			if strings.IndexByte(val, 0) >= 0 || len(val) > 65536 {
				return ""
			}
		case bool, int64:
		default:
			return ""
		}
		if keys.Len() > 0 {
			keys.WriteByte(',')
		}
		keys.WriteString(stagedSQLLiteral(v))
		if keys.Len() > 65536 {
			return ""
		}
	}
	// SQL NULL never belongs in a NOT IN list. Handle the blank group
	// explicitly, including the case where it is the only visible key.
	predicate := expr + " IS NOT NULL"
	if keys.Len() > 0 {
		predicate = expr + " NOT IN (" + keys.String() + ")"
		if !hasNull {
			predicate = "(" + expr + " IS NULL OR " + predicate + ")"
		}
	}
	q := *translated
	q.WhereSQL = predicate
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		q.WhereSQL = "(" + where + ") AND " + predicate
	}
	return buildStagedTotalSQL(&q, request.measureAliases)
}

func buildStagedHiddenValuesSQL(translated *sqlbackend.TranslatedQuery, allAliases []string, depth int, take int, measureAliases []string) string {
	measureCols := make([]string, 0, len(measureAliases))
	for _, measureAlias := range measureAliases {
		measureCols = append(measureCols, translated.MeasureSQL[measureAlias]+" AS "+qIdent(measureAlias))
	}
	if depth <= 0 {
		parts := []string{
			"SELECT " + strings.Join(measureCols, ", "),
			"FROM " + translated.SourceSQL,
		}
		if where := strings.TrimSpace(translated.WhereSQL); where != "" {
			parts = append(parts, "WHERE "+where)
		}
		return strings.Join(parts, "\n")
	}
	aliases := allAliases[:min(depth, len(allAliases))]
	groupSelects := make([]string, 0, len(aliases))
	groupCols := make([]string, 0, len(aliases))
	orderCols := make([]string, 0, len(aliases))
	joinConds := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		groupSelects = append(groupSelects, translated.DimensionSQL[alias]+" AS "+qIdent(alias))
		groupCols = append(groupCols, qIdent(alias))
		orderCols = append(orderCols, qIdent(alias)+" NULLS FIRST")
		joinConds = append(joinConds, "("+translated.DimensionSQL[alias]+") IS NOT DISTINCT FROM h."+qIdent(alias))
	}
	if len(measureAliases) > 0 {
		groupSelects = append(groupSelects, translated.MeasureSQL[measureAliases[0]]+" AS "+qIdent("__piv_sort_value"))
		orderCols = append([]string{qIdent("__piv_sort_value") + " DESC NULLS LAST"}, orderCols...)
	}
	groupParts := []string{
		"SELECT " + strings.Join(groupSelects, ", "),
		"FROM " + translated.SourceSQL,
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		groupParts = append(groupParts, "WHERE "+where)
	}
	groupParts = append(groupParts, "GROUP BY "+strings.Join(groupCols, ", "))
	if having := strings.TrimSpace(translated.HavingSQL); having != "" {
		groupParts = append(groupParts, "HAVING "+having)
	}
	finalParts := []string{
		"WITH __piv_depth_groups AS (",
		strings.Join(groupParts, "\n"),
		"),",
		"__piv_ranked_groups AS (",
		"SELECT __piv_depth_groups.*, ROW_NUMBER() OVER (ORDER BY " + strings.Join(orderCols, ", ") + ") AS " + qIdent("__piv_rn"),
		"FROM __piv_depth_groups",
		"),",
		"__piv_hidden_groups AS (",
		"SELECT " + strings.Join(groupCols, ", ") + " FROM __piv_ranked_groups WHERE " + qIdent("__piv_rn") + " > " + strconv.Itoa(take),
		")",
		"SELECT " + strings.Join(measureCols, ", "),
		"FROM " + translated.SourceSQL,
		"JOIN __piv_hidden_groups h ON " + strings.Join(joinConds, " AND "),
	}
	if where := strings.TrimSpace(translated.WhereSQL); where != "" {
		finalParts = append(finalParts, "WHERE "+where)
	}
	return strings.Join(finalParts, "\n")
}

func buildPrelimitedVisibleAxisSQL(baseSQL string, aliases []string, measureAlias string, limit int) string {
	baseSQL = stripOuterOrderBy(strings.TrimSpace(strings.TrimSuffix(baseSQL, ";")))
	visibleSlots := limit - 1
	if visibleSlots < 0 {
		visibleSlots = 0
	}
	dimCount := len(aliases)
	unionParts := make([]string, 0, dimCount+1)
	for depth := 0; depth <= dimCount; depth++ {
		unionParts = append(unionParts, prelimitedRollupSelect(depth, aliases, measureAlias))
	}
	orderExpr := strings.Join(quotedAliasesWithNulls(aliases), ", ")
	firstHiddenCols := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		firstHiddenCols = append(firstHiddenCols, "fh."+qIdent(alias))
	}
	finalVisibleCols := make([]string, 0, len(aliases)+8)
	finalOthersCols := make([]string, 0, len(aliases)+8)
	finalOthersSelectCols := make([]string, 0, len(aliases)+8)
	finalVisibleCols = append(finalVisibleCols, "v.__piv_order")
	finalOthersCols = append(finalOthersCols, fmt.Sprintf("%d AS __piv_order", limit))
	finalOthersSelectCols = append(finalOthersSelectCols, "o.__piv_order")
	for _, alias := range aliases {
		finalVisibleCols = append(finalVisibleCols, "v."+qIdent(alias))
		finalOthersCols = append(finalOthersCols, "fh."+qIdent(alias)+" AS "+qIdent(alias))
		finalOthersSelectCols = append(finalOthersSelectCols, "o."+qIdent(alias))
	}
	finalVisibleCols = append(finalVisibleCols,
		"v."+qIdent(measureAlias),
		"v."+qIdent(dataLimitSQLDepthColumn),
		"FALSE AS "+qIdent(dataLimitSQLIsOthersColumn),
		"s."+qIdent(dataLimitSQLHiddenCountColumn),
		"s."+qIdent(dataLimitSQLLeafCountColumn),
		"s."+qIdent(dataLimitSQLOverflowDepth),
		"s."+qIdent(dataLimitSQLTotalValueColumn),
	)
	finalOthersSelectCols = append(finalOthersSelectCols,
		"o."+qIdent(measureAlias),
		"o."+qIdent(dataLimitSQLDepthColumn),
		"o."+qIdent(dataLimitSQLIsOthersColumn),
		"o."+qIdent(dataLimitSQLHiddenCountColumn),
		"o."+qIdent(dataLimitSQLLeafCountColumn),
		"o."+qIdent(dataLimitSQLOverflowDepth),
		"o."+qIdent(dataLimitSQLTotalValueColumn),
	)
	finalOthersCols = append(finalOthersCols,
		"NULL AS "+qIdent(measureAlias),
		"od."+qIdent(dataLimitSQLDepthColumn),
		"TRUE AS "+qIdent(dataLimitSQLIsOthersColumn),
		"s."+qIdent(dataLimitSQLHiddenCountColumn),
		"s."+qIdent(dataLimitSQLLeafCountColumn),
		"s."+qIdent(dataLimitSQLOverflowDepth),
		"s."+qIdent(dataLimitSQLTotalValueColumn),
	)

	return fmt.Sprintf(`WITH base AS (
%s
),
rollup AS (
%s
),
ranked AS (
  SELECT rollup.*,
    ROW_NUMBER() OVER (PARTITION BY %s ORDER BY %s) AS __piv_rn,
    COUNT(*) OVER (PARTITION BY %s) AS __piv_depth_count
  FROM rollup
),
limits AS (
  SELECT %s,
    MAX(__piv_depth_count) AS __piv_depth_count,
    COALESCE(SUM(MAX(__piv_depth_count)) OVER (ORDER BY %s ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING), 0) AS __piv_prior_count
  FROM ranked
  GROUP BY %s
),
visible AS (
  SELECT r.*, l.__piv_prior_count + r.__piv_rn AS __piv_order
  FROM ranked r
  JOIN limits l USING (%s)
  WHERE l.__piv_prior_count + l.__piv_depth_count <= %d
     OR (l.__piv_prior_count < %d AND r.__piv_rn <= %d - l.__piv_prior_count)
),
overflow_depth AS (
  SELECT %s, __piv_prior_count, __piv_depth_count, CAST(%d - __piv_prior_count AS BIGINT) AS __piv_take
  FROM limits
  WHERE __piv_prior_count + __piv_depth_count > %d
  ORDER BY %s
  LIMIT 1
),
first_hidden AS (
  SELECT r.*
  FROM ranked r
  JOIN overflow_depth od ON r.%s = od.%s AND r.__piv_rn = od.__piv_take + 1
  LIMIT 1
),
summary AS (
  SELECT
    GREATEST(CAST(0 AS BIGINT), CAST((SELECT SUM(__piv_depth_count) FROM limits) - (SELECT COUNT(*) FROM visible) AS BIGINT)) AS %s,
    CAST((SELECT __piv_depth_count FROM limits WHERE %s = %d) AS BIGINT) AS %s,
    COALESCE((SELECT %s FROM overflow_depth), -1) AS %s,
    (SELECT %s FROM rollup WHERE %s = 0 LIMIT 1) AS %s
),
others AS (
  SELECT %s
  FROM overflow_depth od
  JOIN first_hidden fh ON TRUE
  CROSS JOIN summary s
  WHERE s.%s > 0
)
SELECT %s FROM visible v
CROSS JOIN summary s
UNION ALL
SELECT %s FROM others o
ORDER BY __piv_order`,
		baseSQL,
		strings.Join(unionParts, "\nUNION ALL\n"),
		qIdent(dataLimitSQLDepthColumn),
		orderExpr,
		qIdent(dataLimitSQLDepthColumn),
		qIdent(dataLimitSQLDepthColumn),
		qIdent(dataLimitSQLDepthColumn),
		qIdent(dataLimitSQLDepthColumn),
		qIdent(dataLimitSQLDepthColumn),
		visibleSlots,
		visibleSlots,
		visibleSlots,
		qIdent(dataLimitSQLDepthColumn),
		visibleSlots,
		visibleSlots,
		qIdent(dataLimitSQLDepthColumn),
		qIdent(dataLimitSQLDepthColumn),
		qIdent(dataLimitSQLDepthColumn),
		qIdent(dataLimitSQLHiddenCountColumn),
		qIdent(dataLimitSQLDepthColumn),
		dimCount,
		qIdent(dataLimitSQLLeafCountColumn),
		qIdent(dataLimitSQLDepthColumn),
		qIdent(dataLimitSQLOverflowDepth),
		qIdent(measureAlias),
		qIdent(dataLimitSQLDepthColumn),
		qIdent(dataLimitSQLTotalValueColumn),
		strings.Join(finalOthersCols, ", "),
		qIdent(dataLimitSQLHiddenCountColumn),
		strings.Join(finalVisibleCols, ", "),
		strings.Join(finalOthersSelectCols, ", "),
	)
}

func prelimitedRollupSelect(depth int, aliases []string, measureAlias string) string {
	cols := []string{
		fmt.Sprintf("%d AS %s", depth, qIdent(dataLimitSQLDepthColumn)),
	}
	for idx, alias := range aliases {
		if idx < depth {
			cols = append(cols, qIdent(alias))
		} else {
			cols = append(cols, "NULL AS "+qIdent(alias))
		}
	}
	if depth == len(aliases) {
		cols = append(cols, qIdent(measureAlias))
	} else {
		cols = append(cols, "SUM("+qIdent(measureAlias)+") AS "+qIdent(measureAlias))
	}
	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(strings.Join(cols, ", "))
	b.WriteString(" FROM base")
	if depth > 0 && depth < len(aliases) {
		groupCols := make([]string, 0, depth)
		for idx := 0; idx < depth; idx++ {
			groupCols = append(groupCols, qIdent(aliases[idx]))
		}
		b.WriteString(" GROUP BY ")
		b.WriteString(strings.Join(groupCols, ", "))
	}
	if depth == len(aliases) {
		// base is already grouped at leaf depth.
	}
	return b.String()
}
