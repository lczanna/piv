package execute

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
)

var (
	aggSQLExprKeywordsRE    = regexp.MustCompile(`(?i)\bEXTRACT\b|\bCASE\b|\bCAST\b|\bSTRFTIME\b|\bDATE_TRUNC\b`)
	aggNumericMemberTokenRE = regexp.MustCompile(`[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?`)
)

func stringInSlice(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

type matrixValueKey struct {
	MeasureAlias string
	RowKey       string
	ColKey       string
}

type rowValueKey struct {
	MeasureAlias string
	RowKey       string
}

type aggSpec struct {
	MeasureAlias string
	AggKind      string
	AggAlias     string
	AggExpr      string
}

// MeasureContextEvaluator computes measure values for row/column tuple contexts.
// It mirrors the Python GROUPING SETS strategy used for distinctcount/count parity.
type MeasureContextEvaluator struct {
	backend     sql.Backend
	backendType string
	translated  *sql.TranslatedQuery
	cube        *model.CubeConfig
	mdxAST      *mdx.MdxQuery
	rowDims     []dimDef
	colDims     []dimDef

	contextCache     map[string]any
	slicerWhereParts []string
	rowLevelColumns  []string
	colLevelColumns  []string
}

func newMeasureContextEvaluator(
	backend sql.Backend,
	backendType string,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	mdxAST *mdx.MdxQuery,
	rowDims []dimDef,
	colDims []dimDef,
) *MeasureContextEvaluator {
	e := &MeasureContextEvaluator{
		backend:         backend,
		backendType:     backendType,
		translated:      translated,
		cube:            cube,
		mdxAST:          mdxAST,
		rowDims:         append([]dimDef{}, rowDims...),
		colDims:         append([]dimDef{}, colDims...),
		contextCache:    map[string]any{},
		rowLevelColumns: make([]string, 0, len(rowDims)),
		colLevelColumns: make([]string, 0, len(colDims)),
	}
	for _, d := range e.rowDims {
		col := ""
		if e.cube != nil {
			if _, level := e.cube.FindLevel(d.Dimension, d.Level); level != nil {
				col = level.Column
			}
		}
		e.rowLevelColumns = append(e.rowLevelColumns, col)
	}
	for _, d := range e.colDims {
		col := ""
		if e.cube != nil {
			if _, level := e.cube.FindLevel(d.Dimension, d.Level); level != nil {
				col = level.Column
			}
		}
		e.colLevelColumns = append(e.colLevelColumns, col)
	}
	e.slicerWhereParts = e.buildSlicerWhereParts()
	return e
}

func (e *MeasureContextEvaluator) enabled() bool {
	return e != nil && e.backend != nil && e.cube != nil
}

func (e *MeasureContextEvaluator) qi(identifier string) string {
	safe := strings.ReplaceAll(identifier, `"`, `""`)
	return `"` + safe + `"`
}

func (e *MeasureContextEvaluator) qv(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}

func (e *MeasureContextEvaluator) sqlColumnExpr(column string) string {
	col := strings.TrimSpace(column)
	if col == "" {
		return col
	}
	if aggSQLExprKeywordsRE.MatchString(col) {
		return col
	}
	if strings.Contains(col, "(") || strings.Contains(col, ")") {
		return col
	}
	if strings.Contains(col, ".") && !strings.HasPrefix(col, `"`) {
		parts := strings.Split(col, ".")
		quoted := make([]string, 0, len(parts))
		for _, part := range parts {
			part = strings.TrimSpace(part)
			part = strings.Trim(part, `"`)
			if part == "" {
				continue
			}
			quoted = append(quoted, e.qi(part))
		}
		return strings.Join(quoted, ".")
	}
	return e.qi(strings.Trim(col, `"`))
}

func (e *MeasureContextEvaluator) buildSlicerWhereParts() []string {
	if e == nil || e.cube == nil || e.mdxAST == nil {
		return nil
	}
	grouped := map[string][]string{}
	keys := []string{}
	for _, ref := range e.mdxAST.Slicer {
		if strings.EqualFold(strings.TrimSpace(ref.Dimension), "Measures") {
			continue
		}
		if strings.TrimSpace(ref.Member) == "" {
			continue
		}
		dim := e.cube.FindDimension(ref.Dimension)
		if dim == nil {
			continue
		}
		levelName := strings.TrimSpace(ref.Level)
		if levelName == "" {
			levelName = strings.TrimSpace(ref.Hierarchy)
		}
		if levelName == "" {
			continue
		}
		for _, level := range dim.Hierarchy {
			if level.Name != levelName {
				continue
			}
			colExpr := e.sqlColumnExpr(level.Column)
			if _, ok := grouped[colExpr]; !ok {
				grouped[colExpr] = []string{}
				keys = append(keys, colExpr)
			}
			member := ref.Member
			if !stringInSlice(grouped[colExpr], member) {
				grouped[colExpr] = append(grouped[colExpr], member)
			}
			break
		}
	}

	out := make([]string, 0, len(keys))
	for _, colExpr := range keys {
		out = append(out, e.buildMemberFilterCondition(colExpr, grouped[colExpr]))
	}
	return out
}

func aggIsNumericMemberToken(value string) bool {
	text := strings.TrimSpace(value)
	if text == "" {
		return false
	}
	return aggNumericMemberTokenRE.MatchString(text) && aggNumericMemberTokenRE.FindString(text) == text
}

func aggIsNullMemberToken(value string) bool {
	return strings.TrimSpace(value) == "None"
}

func (e *MeasureContextEvaluator) buildMemberFilterCondition(colExpr string, members []string) string {
	deduped := []string{}
	seen := map[string]struct{}{}
	for _, member := range members {
		if _, ok := seen[member]; ok {
			continue
		}
		seen[member] = struct{}{}
		deduped = append(deduped, member)
	}

	numericTokens := []string{}
	textTokens := []string{}
	includeNull := false
	for _, token := range deduped {
		if aggIsNullMemberToken(token) {
			includeNull = true
			textTokens = append(textTokens, token)
			continue
		}
		if aggIsNumericMemberToken(token) {
			numericTokens = append(numericTokens, token)
		} else {
			textTokens = append(textTokens, token)
		}
	}

	predicates := []string{}
	if len(numericTokens) == 1 {
		predicates = append(predicates, fmt.Sprintf("%s = %s", colExpr, e.qv(numericTokens[0])))
	} else if len(numericTokens) > 1 {
		quoted := make([]string, 0, len(numericTokens))
		for _, token := range numericTokens {
			quoted = append(quoted, e.qv(token))
		}
		predicates = append(predicates, fmt.Sprintf("%s IN (%s)", colExpr, strings.Join(quoted, ", ")))
	}

	if len(textTokens) > 0 {
		textExpr := colExpr
		if len(numericTokens) > 0 || includeNull {
			textExpr = fmt.Sprintf("CAST(%s AS VARCHAR)", colExpr)
		}
		if len(textTokens) == 1 {
			predicates = append(predicates, fmt.Sprintf("%s = %s", textExpr, e.qv(textTokens[0])))
		} else {
			quoted := make([]string, 0, len(textTokens))
			for _, token := range textTokens {
				quoted = append(quoted, e.qv(token))
			}
			predicates = append(predicates, fmt.Sprintf("%s IN (%s)", textExpr, strings.Join(quoted, ", ")))
		}
	}
	if includeNull {
		predicates = append(predicates, fmt.Sprintf("%s IS NULL", colExpr))
	}

	if len(predicates) == 0 {
		return "1=1"
	}
	if len(predicates) == 1 {
		return predicates[0]
	}
	return "(" + strings.Join(predicates, " OR ") + ")"
}

func (e *MeasureContextEvaluator) singleMemberMatchCondition(colExpr string, memberValue string) string {
	token := memberValue
	if aggIsNullMemberToken(token) {
		return "(CAST(" + colExpr + " AS VARCHAR) = " + e.qv(token) + " OR " + colExpr + " IS NULL)"
	}
	if aggIsNumericMemberToken(token) {
		quoted := e.qv(token)
		return "(" + colExpr + " = " + quoted + " OR CAST(" + colExpr + " AS VARCHAR) = " + quoted + ")"
	}
	quoted := e.qv(token)
	return "(" + colExpr + " = " + quoted + " OR CAST(" + colExpr + " AS VARCHAR) = " + quoted + ")"
}

func (e *MeasureContextEvaluator) aggExprForMeasure(measureAlias string) string {
	if e == nil || e.cube == nil {
		return ""
	}
	agg := ""
	sourceCol := ""
	if m := e.cube.FindMeasure(measureAlias); m != nil {
		agg = strings.ToLower(strings.TrimSpace(m.Aggregation))
		sourceCol = m.Column
	} else if e.translated != nil {
		if def, ok := e.translated.MeasureDefinitions[measureAlias]; ok {
			agg = strings.ToLower(strings.TrimSpace(def.Agg))
			sourceCol = def.Column
		}
	}
	if agg == "" || strings.TrimSpace(sourceCol) == "" {
		return ""
	}

	if agg == "count" && sourceCol == "*" {
		return "COUNT(*)"
	}
	col := e.sqlColumnExpr(sourceCol)
	switch agg {
	case "sum":
		return "SUM(" + col + ")"
	case "count":
		return "COUNT(" + col + ")"
	case "distinctcount":
		return "COUNT(DISTINCT " + col + ")"
	case "min":
		return "MIN(" + col + ")"
	case "max":
		return "MAX(" + col + ")"
	case "avg", "average":
		return "AVG(" + col + ")"
	case "product":
		return "PRODUCT(" + col + ")"
	default:
		return "SUM(" + col + ")"
	}
}

func (e *MeasureContextEvaluator) aggKindForMeasure(measureAlias string) string {
	if e == nil || e.cube == nil {
		return ""
	}
	if m := e.cube.FindMeasure(measureAlias); m != nil {
		return strings.ToLower(strings.TrimSpace(m.Aggregation))
	}
	if e.translated != nil {
		if def, ok := e.translated.MeasureDefinitions[measureAlias]; ok {
			return strings.ToLower(strings.TrimSpace(def.Agg))
		}
	}
	return ""
}

func normalizeContextTuple(parts []string, expectedLen int) []string {
	if expectedLen < 0 {
		expectedLen = 0
	}
	out := make([]string, expectedLen)
	for idx := 0; idx < expectedLen; idx++ {
		if idx >= len(parts) {
			out[idx] = tupleNilSentinel
			continue
		}
		out[idx] = parts[idx]
	}
	return out
}

func tupleFromGrouping(raw any, grouped any) string {
	if intFromAny(grouped) == 1 {
		return tupleNilSentinel
	}
	if raw == nil {
		return "None"
	}
	return stringifyValue(raw)
}

func intFromAny(value any) int {
	switch v := value.(type) {
	case nil:
		return 0
	case int:
		return v
	case int8:
		return int(v)
	case int16:
		return int(v)
	case int32:
		return int(v)
	case int64:
		return int(v)
	case uint:
		return int(v)
	case uint8:
		return int(v)
	case uint16:
		return int(v)
	case uint32:
		return int(v)
	case uint64:
		return int(v)
	case float32:
		return int(v)
	case float64:
		return int(v)
	case bool:
		if v {
			return 1
		}
		return 0
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0
		}
		return i
	default:
		return 0
	}
}

func orderedUniqueStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func orderedUniqueTuples(values [][]string) [][]string {
	out := make([][]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		key := encodeTuple(value)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, value)
	}
	return out
}

func tuplePatternKey(values []string) string {
	if len(values) == 0 {
		return ""
	}
	var b strings.Builder
	for _, value := range values {
		if value == tupleNilSentinel {
			b.WriteByte('0')
		} else {
			b.WriteByte('1')
		}
	}
	return b.String()
}

func indicesPatternKey(indices []int) string {
	if len(indices) == 0 {
		return "()"
	}
	parts := make([]string, len(indices))
	for i, idx := range indices {
		parts[i] = strconv.Itoa(idx)
	}
	return strings.Join(parts, ",")
}

func (e *MeasureContextEvaluator) normalizeUniqueContexts(tuples [][]string, expectedLen int) [][]string {
	normed := make([][]string, 0, len(tuples))
	seen := map[string]struct{}{}
	for _, item := range tuples {
		norm := normalizeContextTuple(item, expectedLen)
		key := encodeTuple(norm)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		normed = append(normed, norm)
	}
	return normed
}

func (e *MeasureContextEvaluator) matrixKey(measureAlias string, rowTuple []string, colTuple []string) matrixValueKey {
	rowKey := encodeTuple(normalizeContextTuple(rowTuple, len(e.rowLevelColumns)))
	colKey := encodeTuple(normalizeContextTuple(colTuple, len(e.colLevelColumns)))
	return matrixValueKey{MeasureAlias: measureAlias, RowKey: rowKey, ColKey: colKey}
}

func (e *MeasureContextEvaluator) rowKey(measureAlias string, rowTuple []string) rowValueKey {
	rowKey := encodeTuple(normalizeContextTuple(rowTuple, len(e.rowLevelColumns)))
	return rowValueKey{MeasureAlias: measureAlias, RowKey: rowKey}
}

func isCountLikeAggExpr(expr string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(expr)), "COUNT(")
}

func (e *MeasureContextEvaluator) valueFromArrowPayload(payload *sql.ColumnarResult) (any, bool) {
	if payload == nil {
		return nil, false
	}
	if payload.RowCount() == 0 {
		return nil, true
	}
	value, ok := payload.Value(0, "__v")
	return value, ok
}

// Value computes one exact measure value for a row/column context.
func (e *MeasureContextEvaluator) Value(measureAlias string, rowTuple []string, colTuple []string) any {
	if !e.enabled() {
		return nil
	}
	cacheKey := measureAlias + "\x1f" + encodeTuple(normalizeContextTuple(rowTuple, len(e.rowLevelColumns))) + "\x1f" + encodeTuple(normalizeContextTuple(colTuple, len(e.colLevelColumns)))
	if value, ok := e.contextCache[cacheKey]; ok {
		return value
	}

	aggExpr := e.aggExprForMeasure(measureAlias)
	if aggExpr == "" {
		e.contextCache[cacheKey] = nil
		return nil
	}

	whereParts := append([]string{}, e.slicerWhereParts...)
	normRow := normalizeContextTuple(rowTuple, len(e.rowLevelColumns))
	normCol := normalizeContextTuple(colTuple, len(e.colLevelColumns))

	for idx, value := range normRow {
		if value == tupleNilSentinel {
			continue
		}
		if idx >= len(e.rowLevelColumns) {
			continue
		}
		colName := strings.TrimSpace(e.rowLevelColumns[idx])
		if colName == "" {
			continue
		}
		whereParts = append(whereParts, e.singleMemberMatchCondition(e.sqlColumnExpr(colName), value))
	}
	for idx, value := range normCol {
		if value == tupleNilSentinel {
			continue
		}
		if idx >= len(e.colLevelColumns) {
			continue
		}
		colName := strings.TrimSpace(e.colLevelColumns[idx])
		if colName == "" {
			continue
		}
		whereParts = append(whereParts, e.singleMemberMatchCondition(e.sqlColumnExpr(colName), value))
	}

	table, err := e.cube.GetTable(e.backendType)
	if err != nil {
		e.contextCache[cacheKey] = nil
		return nil
	}
	sqlText := "SELECT " + aggExpr + " AS __v FROM " + table
	if len(whereParts) > 0 {
		sqlText += " WHERE " + strings.Join(whereParts, " AND ")
	}

	if payload, err := e.backend.ExecuteArrow(sqlText); err == nil {
		if value, ok := e.valueFromArrowPayload(payload); ok {
			if value == nil {
				if isCountLikeAggExpr(aggExpr) {
					e.contextCache[cacheKey] = 0
				} else {
					e.contextCache[cacheKey] = nil
				}
				return e.contextCache[cacheKey]
			}
			e.contextCache[cacheKey] = value
			return value
		}
	}

	rows, err := e.backend.Execute(sqlText)
	if err != nil {
		e.contextCache[cacheKey] = nil
		return nil
	}
	if len(rows) == 0 {
		if isCountLikeAggExpr(aggExpr) {
			e.contextCache[cacheKey] = 0
		} else {
			e.contextCache[cacheKey] = nil
		}
		return e.contextCache[cacheKey]
	}
	value := rows[0]["__v"]
	if value == nil && isCountLikeAggExpr(aggExpr) {
		value = 0
	}
	e.contextCache[cacheKey] = value
	return value
}

func columnsFromRows(rows []sql.Row, columns []string) (*sql.ColumnarResult, int) {
	out := make(map[string][]any, len(columns))
	for _, col := range columns {
		out[col] = make([]any, 0, len(rows))
	}
	for _, row := range rows {
		for _, col := range columns {
			out[col] = append(out[col], row[col])
		}
	}
	return sql.NewColumnarResultFromAnyColumns(out), len(rows)
}

func columnResultValue(result *sql.ColumnarResult, name string, rowIdx int) any {
	if result == nil {
		return nil
	}
	value, _ := result.Value(rowIdx, name)
	return value
}

func (e *MeasureContextEvaluator) executeGroupingSetsColumns(sqlText string, columns []string) (*sql.ColumnarResult, int, bool) {
	if !e.enabled() {
		return nil, 0, false
	}
	if colValues, err := e.backend.ExecuteArrowColumns(sqlText, columns); err == nil && colValues != nil {
		return colValues, colValues.RowCount(), true
	}
	payload, err := e.backend.ExecuteArrow(sqlText)
	if err != nil || payload == nil {
		return nil, 0, false
	}
	return payload.Project(columns), payload.RowCount(), true
}

func (e *MeasureContextEvaluator) batchValuesForMatrixOverlapping(
	aggSpecs []aggSpec,
	rowCols []string,
	colCols []string,
	normRows [][]string,
	normCols [][]string,
) map[matrixValueKey]any {
	allCols := []string{}
	colIdxByName := map[string]int{}
	for _, colName := range append(append([]string{}, rowCols...), colCols...) {
		if _, ok := colIdxByName[colName]; ok {
			continue
		}
		colIdxByName[colName] = len(allCols)
		allCols = append(allCols, colName)
	}
	allColExprs := make([]string, 0, len(allCols))
	for _, colName := range allCols {
		allColExprs = append(allColExprs, e.sqlColumnExpr(colName))
	}

	type pairKey struct {
		Row string
		Col string
	}
	pairToCombined := map[pairKey]string{}
	combinedContexts := [][]string{}
	combinedSeen := map[string]struct{}{}

	for _, rowKey := range normRows {
		for _, colKey := range normCols {
			combined := make([]string, len(allCols))
			for idx := range combined {
				combined[idx] = tupleNilSentinel
			}
			conflict := false

			for idx, value := range rowKey {
				if value == tupleNilSentinel {
					continue
				}
				colName := rowCols[idx]
				pos := colIdxByName[colName]
				prev := combined[pos]
				if prev != tupleNilSentinel && prev != value {
					conflict = true
					break
				}
				combined[pos] = value
			}
			if conflict {
				continue
			}
			for idx, value := range colKey {
				if value == tupleNilSentinel {
					continue
				}
				colName := colCols[idx]
				pos := colIdxByName[colName]
				prev := combined[pos]
				if prev != tupleNilSentinel && prev != value {
					conflict = true
					break
				}
				combined[pos] = value
			}
			if conflict {
				continue
			}

			combinedKey := encodeTuple(combined)
			pairToCombined[pairKey{Row: encodeTuple(rowKey), Col: encodeTuple(colKey)}] = combinedKey
			if _, ok := combinedSeen[combinedKey]; !ok {
				combinedSeen[combinedKey] = struct{}{}
				combinedContexts = append(combinedContexts, combined)
			}
		}
	}

	groupingSets := map[string][]int{}
	for _, combinedKey := range combinedContexts {
		indices := []int{}
		for idx, part := range combinedKey {
			if part != tupleNilSentinel {
				indices = append(indices, idx)
			}
		}
		groupingSets[indicesPatternKey(indices)] = indices
	}
	if len(groupingSets) == 0 {
		groupingSets[indicesPatternKey(nil)] = nil
	}
	included := map[int]struct{}{}
	for _, indices := range groupingSets {
		for _, idx := range indices {
			included[idx] = struct{}{}
		}
	}

	selectParts := []string{}
	for idx, colExpr := range allColExprs {
		if _, ok := included[idx]; ok {
			selectParts = append(selectParts, colExpr+" AS "+e.qi(fmt.Sprintf("__uk%d", idx)))
			selectParts = append(selectParts, "GROUPING("+colExpr+") AS "+e.qi(fmt.Sprintf("__guk%d", idx)))
			continue
		}
		selectParts = append(selectParts, "NULL AS "+e.qi(fmt.Sprintf("__uk%d", idx)))
		selectParts = append(selectParts, "1 AS "+e.qi(fmt.Sprintf("__guk%d", idx)))
	}
	for _, spec := range aggSpecs {
		selectParts = append(selectParts, spec.AggExpr+" AS "+e.qi(spec.AggAlias))
	}

	table, err := e.cube.GetTable(e.backendType)
	if err != nil {
		return nil
	}
	sqlText := "SELECT " + strings.Join(selectParts, ", ") + " FROM " + table
	if len(e.slicerWhereParts) > 0 {
		sqlText += " WHERE " + strings.Join(e.slicerWhereParts, " AND ")
	}

	groupingSetSQL := make([]string, 0, len(groupingSets))
	keys := make([]string, 0, len(groupingSets))
	for key := range groupingSets {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		ai := groupingSets[keys[i]]
		aj := groupingSets[keys[j]]
		if len(ai) != len(aj) {
			return len(ai) > len(aj)
		}
		return keys[i] < keys[j]
	})
	for _, key := range keys {
		indices := groupingSets[key]
		if len(indices) == 0 {
			groupingSetSQL = append(groupingSetSQL, "()")
			continue
		}
		parts := make([]string, 0, len(indices))
		for _, idx := range indices {
			parts = append(parts, allColExprs[idx])
		}
		groupingSetSQL = append(groupingSetSQL, "("+strings.Join(parts, ", ")+")")
	}
	sqlText += " GROUP BY GROUPING SETS (" + strings.Join(groupingSetSQL, ", ") + ")"
	orderParts := make([]string, 0, len(allCols)*2)
	for idx := range allCols {
		orderParts = append(orderParts, e.qi(fmt.Sprintf("__uk%d", idx))+" NULLS LAST")
		orderParts = append(orderParts, e.qi(fmt.Sprintf("__guk%d", idx))+" ASC")
	}
	if len(orderParts) > 0 {
		sqlText += " ORDER BY " + strings.Join(orderParts, ", ")
	}

	combinedSet := map[string]struct{}{}
	for _, c := range combinedContexts {
		combinedSet[encodeTuple(c)] = struct{}{}
	}

	combinedValues := map[string]any{}
	projectedColumns := []string{}
	for idx := range allCols {
		projectedColumns = append(projectedColumns, fmt.Sprintf("__uk%d", idx))
	}
	for idx := range allCols {
		projectedColumns = append(projectedColumns, fmt.Sprintf("__guk%d", idx))
	}
	for _, spec := range aggSpecs {
		projectedColumns = append(projectedColumns, spec.AggAlias)
	}

	if columnValues, rowCount, ok := e.executeGroupingSetsColumns(sqlText, projectedColumns); ok {
		for rowIdx := 0; rowIdx < rowCount; rowIdx++ {
			combined := make([]string, len(allCols))
			for idx := range allCols {
				combined[idx] = tupleFromGrouping(columnResultValue(columnValues, fmt.Sprintf("__uk%d", idx), rowIdx), columnResultValue(columnValues, fmt.Sprintf("__guk%d", idx), rowIdx))
			}
			combinedKey := encodeTuple(combined)
			if _, wanted := combinedSet[combinedKey]; !wanted {
				continue
			}
			for _, spec := range aggSpecs {
				value := columnResultValue(columnValues, spec.AggAlias, rowIdx)
				if value == nil {
					continue
				}
				cacheKey := spec.MeasureAlias + "\x1f" + combinedKey
				combinedValues[cacheKey] = value
			}
		}
	} else {
		resultRows, err := e.backend.Execute(sqlText)
		if err != nil {
			return nil
		}
		for _, row := range resultRows {
			combined := make([]string, len(allCols))
			for idx := range allCols {
				combined[idx] = tupleFromGrouping(row[fmt.Sprintf("__uk%d", idx)], row[fmt.Sprintf("__guk%d", idx)])
			}
			combinedKey := encodeTuple(combined)
			if _, wanted := combinedSet[combinedKey]; !wanted {
				continue
			}
			for _, spec := range aggSpecs {
				value := row[spec.AggAlias]
				if value == nil {
					continue
				}
				cacheKey := spec.MeasureAlias + "\x1f" + combinedKey
				combinedValues[cacheKey] = value
			}
		}
	}

	out := map[matrixValueKey]any{}
	for _, rowKey := range normRows {
		for _, colKey := range normCols {
			pair := pairKey{Row: encodeTuple(rowKey), Col: encodeTuple(colKey)}
			combinedKey, ok := pairToCombined[pair]
			for _, spec := range aggSpecs {
				key := matrixValueKey{
					MeasureAlias: spec.MeasureAlias,
					RowKey:       pair.Row,
					ColKey:       pair.Col,
				}
				if !ok {
					continue
				}
				value, has := combinedValues[spec.MeasureAlias+"\x1f"+combinedKey]
				if !has {
					continue
				}
				out[key] = value
			}
		}
	}
	return out
}

// BatchValuesForMatrix computes values for a row/column matrix in one query.
// It returns nil when batch execution cannot be performed.
func (e *MeasureContextEvaluator) BatchValuesForMatrix(measureAliases []string, rowTuples [][]string, colTuples [][]string) map[matrixValueKey]any {
	if !e.enabled() {
		return nil
	}
	if len(measureAliases) == 0 || len(rowTuples) == 0 || len(colTuples) == 0 {
		return map[matrixValueKey]any{}
	}

	rowLenFull := len(e.rowLevelColumns)
	colLenFull := len(e.colLevelColumns)

	normRowsFull := e.normalizeUniqueContexts(rowTuples, rowLenFull)
	normColsFull := e.normalizeUniqueContexts(colTuples, colLenFull)
	if len(normRowsFull) == 0 || len(normColsFull) == 0 {
		return map[matrixValueKey]any{}
	}

	rowIndices := []int{}
	rowCols := []string{}
	for idx, col := range e.rowLevelColumns {
		if strings.TrimSpace(col) == "" {
			continue
		}
		rowIndices = append(rowIndices, idx)
		rowCols = append(rowCols, col)
	}
	colIndices := []int{}
	colCols := []string{}
	for idx, col := range e.colLevelColumns {
		if strings.TrimSpace(col) == "" {
			continue
		}
		colIndices = append(colIndices, idx)
		colCols = append(colCols, col)
	}

	projectContext := func(parts []string, indices []int) []string {
		if len(indices) == 0 {
			return []string{}
		}
		out := make([]string, 0, len(indices))
		for _, idx := range indices {
			if idx >= 0 && idx < len(parts) {
				out = append(out, parts[idx])
			} else {
				out = append(out, tupleNilSentinel)
			}
		}
		return out
	}

	normRows := make([][]string, 0, len(normRowsFull))
	for _, row := range normRowsFull {
		normRows = append(normRows, projectContext(row, rowIndices))
	}
	normRows = orderedUniqueTuples(normRows)
	normCols := make([][]string, 0, len(normColsFull))
	for _, col := range normColsFull {
		normCols = append(normCols, projectContext(col, colIndices))
	}
	normCols = orderedUniqueTuples(normCols)
	if len(normRows) == 0 || len(normCols) == 0 {
		return map[matrixValueKey]any{}
	}

	uniqueMeasures := orderedUniqueStrings(measureAliases)
	aggSpecs := []aggSpec{}
	for idx, measureAlias := range uniqueMeasures {
		aggExpr := e.aggExprForMeasure(measureAlias)
		aggKind := e.aggKindForMeasure(measureAlias)
		if aggExpr == "" || aggKind == "" {
			continue
		}
		aggSpecs = append(aggSpecs, aggSpec{
			MeasureAlias: measureAlias,
			AggKind:      aggKind,
			AggAlias:     fmt.Sprintf("__m%d", idx),
			AggExpr:      aggExpr,
		})
	}
	if len(aggSpecs) == 0 {
		return nil
	}

	rowSet := map[string]struct{}{}
	for _, row := range normRows {
		rowSet[encodeTuple(row)] = struct{}{}
	}
	colSet := map[string]struct{}{}
	for _, col := range normCols {
		colSet[encodeTuple(col)] = struct{}{}
	}

	rowLen := len(rowCols)
	colLen := len(colCols)

	overlap := false
	colSetNames := map[string]struct{}{}
	for _, c := range colCols {
		colSetNames[c] = struct{}{}
	}
	for _, c := range rowCols {
		if _, ok := colSetNames[c]; ok {
			overlap = true
			break
		}
	}
	projectedValues := map[matrixValueKey]any{}
	if overlap {
		projected := e.batchValuesForMatrixOverlapping(aggSpecs, rowCols, colCols, normRows, normCols)
		if projected == nil {
			return nil
		}
		projectedValues = projected
	} else {
		rowPatterns := map[string][]bool{}
		for _, row := range normRows {
			p := make([]bool, len(row))
			for idx, value := range row {
				p[idx] = value != tupleNilSentinel
			}
			rowPatterns[tuplePatternKey(row)] = p
		}
		colPatterns := map[string][]bool{}
		for _, col := range normCols {
			p := make([]bool, len(col))
			for idx, value := range col {
				p[idx] = value != tupleNilSentinel
			}
			colPatterns[tuplePatternKey(col)] = p
		}

		allCols := append(append([]string{}, rowCols...), colCols...)
		allColExprs := make([]string, 0, len(allCols))
		for _, col := range allCols {
			allColExprs = append(allColExprs, e.sqlColumnExpr(col))
		}
		groupingSets := map[string][]int{}
		for _, rowPattern := range rowPatterns {
			for _, colPattern := range colPatterns {
				indices := []int{}
				for idx, include := range rowPattern {
					if include {
						indices = append(indices, idx)
					}
				}
				for idx, include := range colPattern {
					if include {
						indices = append(indices, rowLen+idx)
					}
				}
				groupingSets[indicesPatternKey(indices)] = indices
			}
		}
		if len(groupingSets) == 0 {
			groupingSets[indicesPatternKey(nil)] = nil
		}
		included := map[int]struct{}{}
		for _, indices := range groupingSets {
			for _, idx := range indices {
				included[idx] = struct{}{}
			}
		}

		selectParts := []string{}
		for idx, col := range rowCols {
			colExpr := e.sqlColumnExpr(col)
			if _, ok := included[idx]; ok {
				selectParts = append(selectParts, colExpr+" AS "+e.qi(fmt.Sprintf("__rk%d", idx)))
				selectParts = append(selectParts, "GROUPING("+colExpr+") AS "+e.qi(fmt.Sprintf("__grk%d", idx)))
			} else {
				selectParts = append(selectParts, "NULL AS "+e.qi(fmt.Sprintf("__rk%d", idx)))
				selectParts = append(selectParts, "1 AS "+e.qi(fmt.Sprintf("__grk%d", idx)))
			}
		}
		for idx, col := range colCols {
			colExpr := e.sqlColumnExpr(col)
			pos := rowLen + idx
			if _, ok := included[pos]; ok {
				selectParts = append(selectParts, colExpr+" AS "+e.qi(fmt.Sprintf("__ck%d", idx)))
				selectParts = append(selectParts, "GROUPING("+colExpr+") AS "+e.qi(fmt.Sprintf("__gck%d", idx)))
			} else {
				selectParts = append(selectParts, "NULL AS "+e.qi(fmt.Sprintf("__ck%d", idx)))
				selectParts = append(selectParts, "1 AS "+e.qi(fmt.Sprintf("__gck%d", idx)))
			}
		}
		for _, spec := range aggSpecs {
			selectParts = append(selectParts, spec.AggExpr+" AS "+e.qi(spec.AggAlias))
		}

		table, err := e.cube.GetTable(e.backendType)
		if err != nil {
			return nil
		}
		sqlText := "SELECT " + strings.Join(selectParts, ", ") + " FROM " + table
		if len(e.slicerWhereParts) > 0 {
			sqlText += " WHERE " + strings.Join(e.slicerWhereParts, " AND ")
		}

		groupingSetSQL := make([]string, 0, len(groupingSets))
		keys := make([]string, 0, len(groupingSets))
		for key := range groupingSets {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			ai := groupingSets[keys[i]]
			aj := groupingSets[keys[j]]
			if len(ai) != len(aj) {
				return len(ai) > len(aj)
			}
			return keys[i] < keys[j]
		})
		for _, key := range keys {
			indices := groupingSets[key]
			if len(indices) == 0 {
				groupingSetSQL = append(groupingSetSQL, "()")
				continue
			}
			parts := make([]string, 0, len(indices))
			for _, idx := range indices {
				parts = append(parts, allColExprs[idx])
			}
			groupingSetSQL = append(groupingSetSQL, "("+strings.Join(parts, ", ")+")")
		}
		sqlText += " GROUP BY GROUPING SETS (" + strings.Join(groupingSetSQL, ", ") + ")"
		orderParts := make([]string, 0, (rowLen+colLen)*2)
		for idx := 0; idx < rowLen; idx++ {
			orderParts = append(orderParts, e.qi(fmt.Sprintf("__rk%d", idx))+" NULLS LAST")
			orderParts = append(orderParts, e.qi(fmt.Sprintf("__grk%d", idx))+" ASC")
		}
		for idx := 0; idx < colLen; idx++ {
			orderParts = append(orderParts, e.qi(fmt.Sprintf("__ck%d", idx))+" NULLS LAST")
			orderParts = append(orderParts, e.qi(fmt.Sprintf("__gck%d", idx))+" ASC")
		}
		if len(orderParts) > 0 {
			sqlText += " ORDER BY " + strings.Join(orderParts, ", ")
		}

		projectedColumns := []string{}
		for idx := 0; idx < rowLen; idx++ {
			projectedColumns = append(projectedColumns, fmt.Sprintf("__rk%d", idx))
		}
		for idx := 0; idx < rowLen; idx++ {
			projectedColumns = append(projectedColumns, fmt.Sprintf("__grk%d", idx))
		}
		for idx := 0; idx < colLen; idx++ {
			projectedColumns = append(projectedColumns, fmt.Sprintf("__ck%d", idx))
		}
		for idx := 0; idx < colLen; idx++ {
			projectedColumns = append(projectedColumns, fmt.Sprintf("__gck%d", idx))
		}
		for _, spec := range aggSpecs {
			projectedColumns = append(projectedColumns, spec.AggAlias)
		}

		if columnValues, rowCount, ok := e.executeGroupingSetsColumns(sqlText, projectedColumns); ok {
			for rowIdx := 0; rowIdx < rowCount; rowIdx++ {
				rowKey := make([]string, rowLen)
				for idx := 0; idx < rowLen; idx++ {
					rowKey[idx] = tupleFromGrouping(columnResultValue(columnValues, fmt.Sprintf("__rk%d", idx), rowIdx), columnResultValue(columnValues, fmt.Sprintf("__grk%d", idx), rowIdx))
				}
				colKey := make([]string, colLen)
				for idx := 0; idx < colLen; idx++ {
					colKey[idx] = tupleFromGrouping(columnResultValue(columnValues, fmt.Sprintf("__ck%d", idx), rowIdx), columnResultValue(columnValues, fmt.Sprintf("__gck%d", idx), rowIdx))
				}
				encodedRow := encodeTuple(rowKey)
				encodedCol := encodeTuple(colKey)
				if _, ok := rowSet[encodedRow]; !ok {
					continue
				}
				if _, ok := colSet[encodedCol]; !ok {
					continue
				}
				for _, spec := range aggSpecs {
					value := columnResultValue(columnValues, spec.AggAlias, rowIdx)
					if value == nil {
						continue
					}
					projectedValues[matrixValueKey{
						MeasureAlias: spec.MeasureAlias,
						RowKey:       encodedRow,
						ColKey:       encodedCol,
					}] = value
				}
			}
		} else {
			resultRows, err := e.backend.Execute(sqlText)
			if err != nil {
				return nil
			}
			for _, row := range resultRows {
				rowKey := make([]string, rowLen)
				for idx := 0; idx < rowLen; idx++ {
					rowKey[idx] = tupleFromGrouping(row[fmt.Sprintf("__rk%d", idx)], row[fmt.Sprintf("__grk%d", idx)])
				}
				colKey := make([]string, colLen)
				for idx := 0; idx < colLen; idx++ {
					colKey[idx] = tupleFromGrouping(row[fmt.Sprintf("__ck%d", idx)], row[fmt.Sprintf("__gck%d", idx)])
				}
				encodedRow := encodeTuple(rowKey)
				encodedCol := encodeTuple(colKey)
				if _, ok := rowSet[encodedRow]; !ok {
					continue
				}
				if _, ok := colSet[encodedCol]; !ok {
					continue
				}
				for _, spec := range aggSpecs {
					value := row[spec.AggAlias]
					if value == nil {
						continue
					}
					projectedValues[matrixValueKey{
						MeasureAlias: spec.MeasureAlias,
						RowKey:       encodedRow,
						ColKey:       encodedCol,
					}] = value
				}
			}
		}
	}

	if len(rowIndices) == rowLenFull && len(colIndices) == colLenFull {
		return projectedValues
	}

	out := map[matrixValueKey]any{}
	for _, spec := range aggSpecs {
		for _, fullRow := range normRowsFull {
			projectedRow := projectContext(fullRow, rowIndices)
			encodedProjectedRow := encodeTuple(projectedRow)
			encodedFullRow := encodeTuple(fullRow)
			for _, fullCol := range normColsFull {
				projectedCol := projectContext(fullCol, colIndices)
				encodedProjectedCol := encodeTuple(projectedCol)
				encodedFullCol := encodeTuple(fullCol)
				sourceKey := matrixValueKey{
					MeasureAlias: spec.MeasureAlias,
					RowKey:       encodedProjectedRow,
					ColKey:       encodedProjectedCol,
				}
				targetKey := matrixValueKey{
					MeasureAlias: spec.MeasureAlias,
					RowKey:       encodedFullRow,
					ColKey:       encodedFullCol,
				}
				value, ok := projectedValues[sourceKey]
				if !ok {
					continue
				}
				out[targetKey] = value
			}
		}
	}
	return out
}

// BatchValuesForRows is a row-only wrapper around BatchValuesForMatrix.
func (e *MeasureContextEvaluator) BatchValuesForRows(measureAliases []string, rowTuples [][]string, colTuple []string) map[rowValueKey]any {
	matrix := e.BatchValuesForMatrix(measureAliases, rowTuples, [][]string{colTuple})
	if matrix == nil {
		return map[rowValueKey]any{}
	}
	normColKey := encodeTuple(normalizeContextTuple(colTuple, len(e.colLevelColumns)))
	out := map[rowValueKey]any{}
	for key, value := range matrix {
		if key.ColKey != normColKey {
			continue
		}
		out[rowValueKey{
			MeasureAlias: key.MeasureAlias,
			RowKey:       key.RowKey,
		}] = value
	}
	return out
}
