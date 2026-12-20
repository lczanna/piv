// Prelimited render sources for Data Limit: the row/cell containers the
// staged builders produce, plus the leaf-payload fallbacks that derive a
// capped axis directly from an already-materialized result.
package execute

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"piv/internal/datalimit"
	"piv/internal/mdx"
	sqlbackend "piv/internal/sql"
)

const (
	dataLimitSQLDepthColumn       = "__piv_depth"
	dataLimitSQLIsOthersColumn    = "__piv_is_others"
	dataLimitSQLHiddenCountColumn = "__piv_hidden_count"
	dataLimitSQLLeafCountColumn   = "__piv_leaf_count"
	dataLimitSQLOverflowDepth     = "__piv_overflow_depth"
	dataLimitSQLTotalValueColumn  = "__piv_total_value"
	dataLimitSQLCountColumn       = "__piv_count"
	dataLimitSQLTotalQueryColumn  = "__piv_total"
	dataLimitSQLRankColumn        = "__piv_rn"
	dataLimitSQLChildCountColumn  = "__piv_child_count"
	dataLimitSQLRowTotalColumn    = "__piv_row_total"
)

func dataLimitSQLStringColumn(alias string) string {
	return "__piv_string_" + alias
}

type prelimitedAxisSource interface {
	prelimitedAxis(axis visibleAxisLimitKind, aliases []string) ([]axisRenderTuple, visibleAxisLimit, bool)
	prelimitedCellValues(axis visibleAxisLimitKind, measureAliases []string) ([]any, bool)
}

type prelimitedAxisRenderSource struct {
	axis           visibleAxisLimitKind
	aliases        []string
	measureAliases []string
	tuples         []axisRenderTuple
	valuesByAlias  map[string][]any
	rows           []sqlbackend.Row
	stringRows     []map[string]string
	limit          visibleAxisLimit
}

type prelimitedAxisRequest struct {
	axis           visibleAxisLimitKind
	dims           []dimDef
	aliases        []string
	otherDims      []dimDef
	otherAliases   []string
	measureAliases []string
	targetAxis     *mdx.AxisExpression
}

type prelimitedCrossAxisRenderSource struct {
	*prelimitedAxisRenderSource
	otherAliases []string
	// rowTotals marks synthetic row-total payload rows (column dimensions
	// NULL) that serve Grand Total column lookups but are not column members.
	rowTotals []bool
}

func (s *prelimitedCrossAxisRenderSource) Columns() []string {
	if s == nil || s.prelimitedAxisRenderSource == nil {
		return nil
	}
	cols := make([]string, 0, len(s.aliases)+len(s.otherAliases)+len(s.measureAliases))
	cols = append(cols, s.aliases...)
	cols = append(cols, s.otherAliases...)
	cols = append(cols, s.measureAliases...)
	return cols
}

func (s *prelimitedCrossAxisRenderSource) prelimitedCellValues(axis visibleAxisLimitKind, measureAliases []string) ([]any, bool) {
	return nil, false
}

// The staged axis query already evaluated each tuple across the entire
// opposite axis, including Others and non-additive measures. Use those
// values for the opposite All member even when the payload has only leaves.
func (s *prelimitedCrossAxisRenderSource) fillGrandTotals(values []any, rows, cols []axisRenderTuple, measures []string) {
	if len(s.valuesByAlias) == 0 || len(values) != len(rows)*len(cols) {
		return
	}
	capped, opposite := cols, rows
	if s.axis == visibleAxisLimitAxis1 {
		capped, opposite = rows, cols
	}
	positions := make(map[string]int, len(s.tuples))
	for i, t := range s.tuples {
		positions[dimensionMemberKey(t)] = i
	}
	for j, t := range opposite {
		all, hasDimension := true, false
		for _, m := range t.Members {
			if !m.IsMeasure {
				hasDimension = true
				all = all && strings.HasSuffix(m.UName, ".[All]")
			}
		}
		if !all || !hasDimension {
			continue
		}
		for i, target := range capped {
			pos, ok := positions[dimensionMemberKey(target)]
			row, col := j, i
			if s.axis == visibleAxisLimitAxis1 {
				row, col = i, j
			}
			alias := resolveCellMeasureAlias(cols[col], rows[row], measures)
			if totals := s.valuesByAlias[alias]; ok && pos < len(totals) {
				values[row*len(cols)+col] = totals[pos]
			}
		}
	}
}

func dimensionMemberKey(tuple axisRenderTuple) string {
	names := make([]string, 0, len(tuple.Members))
	for _, m := range tuple.Members {
		if !m.IsMeasure {
			names = append(names, m.UName)
		}
	}
	return encodeTuple(names)
}

func (s *prelimitedAxisRenderSource) RowCount() int {
	if s == nil {
		return 0
	}
	return len(s.rows)
}

func (s *prelimitedAxisRenderSource) Columns() []string {
	if s == nil {
		return nil
	}
	cols := make([]string, 0, len(s.aliases)+1)
	cols = append(cols, s.aliases...)
	cols = append(cols, s.measureAliases...)
	return cols
}

func (s *prelimitedAxisRenderSource) DistinctKeys(aliases []string, sortFallback bool) [][]string {
	if s == nil {
		return nil
	}
	if sameStringSlice(aliases, s.aliases) {
		out := make([][]string, 0, len(s.tuples))
		for _, tuple := range s.tuples {
			out = append(out, append([]string(nil), tuple.DimValues...))
		}
		return out
	}
	return newRowRenderResultSourceWithStrings(s.rows, s.stringRows).DistinctKeys(aliases, sortFallback)
}

// DistinctKeys on a cross-axis source must hide the synthetic row-total rows
// (column dimensions NULL) that non-additive builders emit for the Grand
// Total column: the axis builder adds its own All tuple, so surfacing them
// would duplicate it.
func (s *prelimitedCrossAxisRenderSource) DistinctKeys(aliases []string, sortFallback bool) [][]string {
	if s == nil || s.prelimitedAxisRenderSource == nil {
		return nil
	}
	if !sameStringSlice(aliases, s.otherAliases) || len(s.rowTotals) != len(s.rows) {
		return s.prelimitedAxisRenderSource.DistinctKeys(aliases, sortFallback)
	}
	rows := make([]sqlbackend.Row, 0, len(s.rows))
	stringRows := make([]map[string]string, 0, len(s.stringRows))
	for idx := range s.rows {
		if s.rowTotals[idx] {
			continue
		}
		rows = append(rows, s.rows[idx])
		stringRows = append(stringRows, s.stringRows[idx])
	}
	return newRowRenderResultSourceWithStrings(rows, stringRows).DistinctKeys(aliases, sortFallback)
}

func (s *prelimitedAxisRenderSource) Value(rowIdx int, alias string) (any, bool) {
	if s == nil || rowIdx < 0 || rowIdx >= len(s.rows) {
		return nil, false
	}
	value, ok := s.rows[rowIdx][alias]
	return value, ok
}

func (s *prelimitedAxisRenderSource) StringValue(rowIdx int, alias string) string {
	if s != nil && s.stringRows == nil {
		value, ok := s.Value(rowIdx, alias)
		if ok && value == nil {
			for _, dim := range s.aliases {
				if alias == dim {
					return tupleNilSentinel
				}
			}
		}
		return stringifyValue(value)
	}
	if s == nil || rowIdx < 0 || rowIdx >= len(s.stringRows) {
		return ""
	}
	return s.stringRows[rowIdx][alias]
}

func (s *prelimitedAxisRenderSource) prelimitedAxis(axis visibleAxisLimitKind, aliases []string) ([]axisRenderTuple, visibleAxisLimit, bool) {
	if s == nil || s.axis != axis || !sameStringSlice(aliases, s.aliases) || len(s.tuples) == 0 {
		return nil, visibleAxisLimit{}, false
	}
	return append([]axisRenderTuple(nil), s.tuples...), s.limit, true
}

func (s *prelimitedAxisRenderSource) prelimitedCellValues(axis visibleAxisLimitKind, measureAliases []string) ([]any, bool) {
	if s == nil || s.axis != axis || len(s.tuples) == 0 || len(measureAliases) == 0 {
		return nil, false
	}
	out := make([]any, 0, len(s.tuples)*len(measureAliases))
	for tupleIdx := range s.tuples {
		for _, alias := range measureAliases {
			values := s.valuesByAlias[alias]
			if len(values) != len(s.tuples) {
				return nil, false
			}
			out = append(out, values[tupleIdx])
		}
	}
	return out, true
}

func buildPrelimitedAxisSourceFromLeafPayload(
	payload *sqlbackend.ColumnarResult,
	translated *sqlbackend.TranslatedQuery,
	request prelimitedAxisRequest,
	limit int,
) *prelimitedAxisRenderSource {
	if payload == nil || payload.RowCount() == 0 || limit <= 0 || len(request.aliases) == 0 {
		return nil
	}
	if len(request.measureAliases) != 1 {
		return nil
	}
	measureAlias := request.measureAliases[0]
	measureCol := payload.Columns[measureAlias]
	if measureCol == nil {
		return nil
	}
	stringCols := make([][]string, len(request.aliases))
	for aliasIdx, alias := range request.aliases {
		col := payload.Columns[alias]
		if col == nil {
			return nil
		}
		values := make([]string, payload.RowCount())
		for rowIdx := 0; rowIdx < payload.RowCount(); rowIdx++ {
			value := stringifyValue(col.Value(rowIdx))
			if value == "" {
				value = tupleNilSentinel
			}
			values[rowIdx] = value
		}
		stringCols[aliasIdx] = values
	}

	dimCount := len(request.aliases)
	maxKeysPerDepth := limit
	if maxKeysPerDepth < 1 {
		maxKeysPerDepth = 1
	}
	counts := make([]int, dimCount+1)
	keysByDepth := make([][][]string, dimCount+1)
	accsByDepth := make([][]aggregateAccumulator, dimCount+1)
	currentKeptIdx := make([]int, dimCount+1)
	for idx := range currentKeptIdx {
		currentKeptIdx[idx] = -1
	}
	counts[0] = 1
	keysByDepth[0] = [][]string{noneSuffix(dimCount)}
	accsByDepth[0] = []aggregateAccumulator{newAggregateAccumulator(measureAlias, translated)}
	currentKeptIdx[0] = 0

	rules := drilldownPrefixRulesForDims(
		request.dims,
		collectDrilldowns(axisExpressionValue(request.targetAxis)),
		keepTargetDepthForAxis(request.targetAxis),
	)
	prevByDepth := make([]string, dimCount+1)
	leaf := make([]string, dimCount)
	prevLeaf := make([]string, dimCount)
	for rowIdx := 0; rowIdx < payload.RowCount(); rowIdx++ {
		for aliasIdx := range request.aliases {
			leaf[aliasIdx] = stringCols[aliasIdx][rowIdx]
		}
		if rowIdx > 0 && compareTupleStrings(prevLeaf, leaf) > 0 {
			return nil
		}
		copy(prevLeaf, leaf)
		value := measureCol.Value(rowIdx)
		accsByDepth[0][0].Add(value)
		for depth := 1; depth <= dimCount; depth++ {
			if rules.skip(leaf, depth) {
				currentKeptIdx[depth] = -1
				continue
			}
			encoded := encodeTuple(leaf[:depth])
			if encoded != prevByDepth[depth] {
				prevByDepth[depth] = encoded
				counts[depth]++
				if len(keysByDepth[depth]) < maxKeysPerDepth {
					keysByDepth[depth] = append(keysByDepth[depth], prelimitedPrefixKey(leaf, depth, dimCount))
					accsByDepth[depth] = append(accsByDepth[depth], newAggregateAccumulator(measureAlias, translated))
					currentKeptIdx[depth] = len(accsByDepth[depth]) - 1
				} else {
					currentKeptIdx[depth] = -1
				}
			}
			if keptIdx := currentKeptIdx[depth]; keptIdx >= 0 {
				accsByDepth[depth][keptIdx].Add(value)
			}
		}
	}

	fullCount := 0
	for _, count := range counts {
		fullCount += count
	}
	if fullCount <= limit {
		return nil
	}

	rows := make([]sqlbackend.Row, 0, limit)
	stringRows := make([]map[string]string, 0, limit)
	tuples := make([]axisRenderTuple, 0, limit)
	valuesByAlias := newPrelimitedValuesMap(request.measureAliases, limit)
	leafCount := counts[dimCount]
	visibleSlots := limit - 1
	if visibleSlots < 0 {
		visibleSlots = 0
	}
	used := 0
	hiddenCount := 0
	for depth, count := range counts {
		remaining := visibleSlots - used
		if remaining < 0 {
			remaining = 0
		}
		take := count
		overflow := false
		if count > remaining {
			take = remaining
			overflow = true
		}
		for idx := 0; idx < take && idx < len(keysByDepth[depth]); idx++ {
			appendPrelimitedAxisEntry(&rows, &stringRows, &tuples, valuesByAlias, request.dims, request.aliases, request.measureAliases, keysByDepth[depth][idx], map[string]any{measureAlias: accsByDepth[depth][idx].Value()}, leafCount, 0, true, false)
		}
		used += take
		if !overflow {
			continue
		}
		hiddenCount = fullCount - used
		firstHiddenKey := noneSuffix(dimCount)
		if take < len(keysByDepth[depth]) {
			firstHiddenKey = keysByDepth[depth][take]
		} else if take > 0 && take-1 < len(keysByDepth[depth]) {
			firstHiddenKey = keysByDepth[depth][take-1]
		}
		visibleOverflowSum, ok := sumAggregateValues(accsByDepth[depth][:min(take, len(accsByDepth[depth]))])
		othersValue := any(nil)
		if ok {
			othersValue = subtractAggregateValue(accsByDepth[0][0].Value(), visibleOverflowSum)
		}
		appendPrelimitedAxisEntry(&rows, &stringRows, &tuples, valuesByAlias, request.dims, request.aliases, request.measureAliases, firstHiddenKey, map[string]any{measureAlias: othersValue}, leafCount, hiddenCount, true, true)
		break
	}
	if hiddenCount <= 0 {
		return nil
	}
	return &prelimitedAxisRenderSource{
		axis:           request.axis,
		aliases:        append([]string(nil), request.aliases...),
		measureAliases: append([]string(nil), request.measureAliases...),
		tuples:         tuples,
		valuesByAlias:  clonePrelimitedValuesMap(valuesByAlias),
		rows:           rows,
		stringRows:     stringRows,
		limit: visibleAxisLimit{
			axis:         request.axis,
			visibleCount: used,
			hiddenCount:  hiddenCount,
		},
	}
}

func prelimitedPrefixKey(leaf []string, depth int, dimCount int) []string {
	key := make([]string, 0, dimCount)
	key = append(key, leaf[:min(depth, len(leaf))]...)
	key = append(key, noneSuffix(dimCount-len(key))...)
	return key
}

func appendPrelimitedAxisEntry(
	rows *[]sqlbackend.Row,
	stringRows *[]map[string]string,
	tuples *[]axisRenderTuple,
	valuesByAlias map[string][]any,
	dims []dimDef,
	aliases []string,
	measureAliases []string,
	key []string,
	measureValues map[string]any,
	leafCount int,
	hiddenCount int,
	hiddenExact bool,
	isOthers bool,
) {
	tuple := makeEarlyLimitDimensionTuple(dims, key, leafCount)
	if isOthers {
		caption := dataLimitOthersCaption(hiddenCount)
		if !hiddenExact {
			caption = dataLimitOthersCaptionApprox(hiddenCount)
		}
		tuple = makeDataLimitOthersTuple([]axisRenderTuple{tuple}, 0, caption)
	}
	row := sqlbackend.Row{}
	stringRow := map[string]string{}
	for idx, alias := range aliases {
		value := tupleNilSentinel
		if idx < len(tuple.DimValues) {
			value = tuple.DimValues[idx]
		}
		if value == "" || value == tupleNilSentinel {
			row[alias] = nil
			stringRow[alias] = tupleNilSentinel
		} else {
			row[alias] = value
			stringRow[alias] = value
		}
	}
	for _, measureAlias := range measureAliases {
		measureValue := measureValues[measureAlias]
		row[measureAlias] = measureValue
		stringRow[measureAlias] = stringifyValue(measureValue)
		valuesByAlias[measureAlias] = append(valuesByAlias[measureAlias], measureValue)
	}
	*tuples = append(*tuples, tuple)
	*rows = append(*rows, row)
	*stringRows = append(*stringRows, stringRow)
}

func newPrelimitedValuesMap(measureAliases []string, capacity int) map[string][]any {
	out := make(map[string][]any, len(measureAliases))
	for _, alias := range measureAliases {
		out[alias] = make([]any, 0, capacity)
	}
	return out
}

func clonePrelimitedValuesMap(values map[string][]any) map[string][]any {
	out := make(map[string][]any, len(values))
	for alias, items := range values {
		out[alias] = append([]any(nil), items...)
	}
	return out
}

func sumAggregateValues(accs []aggregateAccumulator) (float64, bool) {
	sum := 0.0
	for _, acc := range accs {
		value, ok := floatValue(acc.Value())
		if !ok {
			return 0, false
		}
		sum += value
	}
	return sum, true
}

func compareTupleStrings(a []string, b []string) int {
	limit := min(len(a), len(b))
	for idx := 0; idx < limit; idx++ {
		if a[idx] < b[idx] {
			return -1
		}
		if a[idx] > b[idx] {
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	default:
		return 0
	}
}

func buildPrelimitedAxisSourceFromPayload(payload *sqlbackend.ColumnarResult, axis visibleAxisLimitKind, dims []dimDef, aliases []string, measureAlias string) *prelimitedAxisRenderSource {
	if payload == nil || payload.RowCount() == 0 {
		return nil
	}
	measureAliases := []string{measureAlias}
	rows := make([]sqlbackend.Row, 0, payload.RowCount())
	stringRows := make([]map[string]string, 0, payload.RowCount())
	tuples := make([]axisRenderTuple, 0, payload.RowCount())
	valuesByAlias := newPrelimitedValuesMap(measureAliases, payload.RowCount())
	leafCount := 0
	visibleCount := 0
	hiddenCount := 0
	overflowDepth := -1
	totalValue := any(nil)
	visibleOverflowSum := 0.0
	visibleOverflowSumValid := true
	othersRows := []int{}
	for rowIdx := 0; rowIdx < payload.RowCount(); rowIdx++ {
		depth := intColumnValue(payload, rowIdx, dataLimitSQLDepthColumn)
		isOthers := boolColumnValue(payload, rowIdx, dataLimitSQLIsOthersColumn)
		if got := intColumnValue(payload, rowIdx, dataLimitSQLLeafCountColumn); got > 0 {
			leafCount = got
		}
		if got := intColumnValue(payload, rowIdx, dataLimitSQLHiddenCountColumn); got > hiddenCount {
			hiddenCount = got
		}
		if got := intColumnValue(payload, rowIdx, dataLimitSQLOverflowDepth); got >= 0 {
			overflowDepth = got
		}
		if got, ok := payload.Value(rowIdx, dataLimitSQLTotalValueColumn); ok && got != nil {
			totalValue = got
		}
		key := make([]string, len(aliases))
		row := sqlbackend.Row{}
		stringRow := map[string]string{}
		for idx, alias := range aliases {
			value := tupleNilSentinel
			if idx < depth {
				raw, _ := payload.Value(rowIdx, alias)
				value = stringifyValue(raw)
				if value == "" {
					value = tupleNilSentinel
				}
			}
			key[idx] = value
			if value == tupleNilSentinel {
				row[alias] = nil
				stringRow[alias] = tupleNilSentinel
			} else {
				row[alias] = value
				stringRow[alias] = value
			}
		}
		value, _ := payload.Value(rowIdx, measureAlias)
		row[measureAlias] = value
		stringRow[measureAlias] = stringifyValue(value)
		var tuple axisRenderTuple
		if isOthers {
			firstHidden := makeEarlyLimitDimensionTuple(dims, key, leafCount)
			tuple = makeDataLimitOthersTuple([]axisRenderTuple{firstHidden}, 0, dataLimitOthersCaption(hiddenCount))
			othersRows = append(othersRows, len(rows))
		} else {
			if depth == overflowDepth {
				if n, ok := additiveSubtractionValue(value, measureAlias, nil); ok {
					visibleOverflowSum += n
				} else {
					visibleOverflowSumValid = false
				}
			}
			tuple = makeEarlyLimitDimensionTuple(dims, key, leafCount)
			visibleCount++
		}
		tuples = append(tuples, tuple)
		valuesByAlias[measureAlias] = append(valuesByAlias[measureAlias], value)
		rows = append(rows, row)
		stringRows = append(stringRows, stringRow)
	}
	if hiddenCount > 0 && len(othersRows) > 0 && visibleOverflowSumValid {
		othersValue := subtractAggregateValue(totalValue, visibleOverflowSum)
		for _, idx := range othersRows {
			valuesByAlias[measureAlias][idx] = othersValue
			rows[idx][measureAlias] = othersValue
			stringRows[idx][measureAlias] = stringifyValue(othersValue)
		}
	}
	return &prelimitedAxisRenderSource{
		axis:           axis,
		aliases:        append([]string(nil), aliases...),
		measureAliases: measureAliases,
		tuples:         tuples,
		valuesByAlias:  clonePrelimitedValuesMap(valuesByAlias),
		rows:           rows,
		stringRows:     stringRows,
		limit: visibleAxisLimit{
			axis:         axis,
			visibleCount: visibleCount,
			hiddenCount:  hiddenCount,
		},
	}
}

func subtractAggregateValue(total any, subtract float64) any {
	totalValue, ok := floatValue(total)
	if !ok {
		return nil
	}
	result := totalValue - subtract
	if math.Abs(result) < 1e-9 {
		result = 0
	}
	if math.Trunc(result) == result {
		return int64(result)
	}
	return result
}

func additiveSubtractionValue(value any, measureAlias string, translated *sqlbackend.TranslatedQuery) (float64, bool) {
	if value == nil {
		switch strings.ToLower(strings.TrimSpace(measureAggregationKind(measureAlias, translated))) {
		case "", "sum", "count":
			return 0, true
		}
		return 0, false
	}
	return floatValue(value)
}

func stripOuterOrderBy(sqlText string) string {
	upper := strings.ToUpper(sqlText)
	idx := strings.LastIndex(upper, "\nORDER BY ")
	if idx < 0 {
		return sqlText
	}
	return strings.TrimSpace(sqlText[:idx])
}

func quotedAliasesWithNulls(aliases []string) []string {
	out := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		out = append(out, qIdent(alias)+" NULLS FIRST")
	}
	return out
}

func quotedAliases(aliases []string) []string {
	out := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		out = append(out, qIdent(alias))
	}
	return out
}

func qIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func stagedInlineParentMax() int {
	return 5000
}

func stagedPerParentDepthVisibleLimit(depth int, requestedLimit int, parentCount int) int {
	if depth <= 1 || requestedLimit <= 0 || parentCount <= 0 {
		return requestedLimit
	}
	budget := envInt("PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES", 5000, 0)
	if budget <= 0 {
		return requestedLimit
	}
	perParent := budget / parentCount
	if perParent < 1 {
		perParent = 1
	}
	if perParent < requestedLimit {
		return perParent
	}
	return requestedLimit
}

func promotedStagedDepthRowsFetchLimit(depth int, fetchLimit int) int {
	if depth != 1 || fetchLimit <= 0 || !envBool("PIV_DATA_LIMIT_PROMOTE_TOPN_CACHE", false) {
		return fetchLimit
	}
	promotedVisible := promotedTopNVisibleLimit()
	if promotedVisible <= 0 {
		return fetchLimit
	}
	promotedFetch := promotedVisible + 1
	if promotedFetch > fetchLimit {
		return promotedFetch
	}
	return fetchLimit
}

func promotedStagedPerParentVisibleLimit(depth int, visibleLimit int) int {
	if depth != 1 || visibleLimit <= 0 || !envBool("PIV_DATA_LIMIT_PROMOTE_TOPN_CACHE", false) {
		return visibleLimit
	}
	promotedVisible := promotedTopNVisibleLimit()
	if promotedVisible > visibleLimit {
		return promotedVisible
	}
	return visibleLimit
}

func promotedTopNVisibleLimit() int {
	defaultLimit := 0
	for _, limit := range datalimit.LimitChoices {
		if limit > defaultLimit {
			defaultLimit = limit
		}
	}
	return envInt("PIV_DATA_LIMIT_PROMOTED_TOPN_LIMIT", defaultLimit, 0)
}

func stagedSQLLiteral(value any) string {
	if value == nil {
		return "NULL"
	}
	switch v := value.(type) {
	case string:
		return "'" + strings.ReplaceAll(v, "'", "''") + "'"
	case []byte:
		return "'" + strings.ReplaceAll(string(v), "'", "''") + "'"
	case bool:
		if v {
			return "TRUE"
		}
		return "FALSE"
	case int:
		return strconv.FormatInt(int64(v), 10)
	case int8:
		return strconv.FormatInt(int64(v), 10)
	case int16:
		return strconv.FormatInt(int64(v), 10)
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint:
		return strconv.FormatUint(uint64(v), 10)
	case uint8:
		return strconv.FormatUint(uint64(v), 10)
	case uint16:
		return strconv.FormatUint(uint64(v), 10)
	case uint32:
		return strconv.FormatUint(uint64(v), 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case float32:
		return strconv.FormatFloat(float64(v), 'g', -1, 32)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case time.Time:
		return "TIMESTAMP '" + strings.ReplaceAll(v.UTC().Format("2006-01-02 15:04:05.999999999"), "'", "''") + "'"
	default:
		return "'" + strings.ReplaceAll(fmt.Sprintf("%v", value), "'", "''") + "'"
	}
}

func sameStringSlice(a []string, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for idx := range a {
		if a[idx] != b[idx] {
			return false
		}
	}
	return true
}

func intColumnValue(result *sqlbackend.ColumnarResult, rowIdx int, name string) int {
	value, ok := result.Value(rowIdx, name)
	if !ok || value == nil {
		return 0
	}
	switch v := value.(type) {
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
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	default:
		text := strings.TrimSpace(fmt.Sprint(value))
		if text != "" && text != "<nil>" {
			if n, err := strconv.ParseFloat(text, 64); err == nil {
				return int(n)
			}
		}
		return 0
	}
}

func boolColumnValue(result *sqlbackend.ColumnarResult, rowIdx int, name string) bool {
	value, ok := result.Value(rowIdx, name)
	if !ok || value == nil {
		return false
	}
	switch v := value.(type) {
	case bool:
		return v
	case int8:
		return v != 0
	case int16:
		return v != 0
	case int32:
		return v != 0
	case int64:
		return v != 0
	case string:
		return strings.EqualFold(v, "true") || v == "1"
	default:
		return false
	}
}
