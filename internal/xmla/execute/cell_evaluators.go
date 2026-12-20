// Cell evaluation: capped visible-limit evaluators, the cross-axis payload
// evaluator, hidden-window aggregation for Others rows, and the generic
// layout evaluator with its value coercion helpers.
package execute

import (
	"math"
	"strconv"
	"strings"
	"time"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
)

func evaluateCellsForVisibleLimit(
	backend sql.Backend,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rowDims []dimDef,
	colDims []dimDef,
	source renderResultSource,
	axis0FullTuples []axisRenderTuple,
	axis1FullTuples []axisRenderTuple,
	axis0Tuples []axisRenderTuple,
	axis1Tuples []axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAliases []string,
	renderOpts renderOptions,
	limit visibleAxisLimit,
) ([]any, bool) {
	if !limit.applied() {
		return nil, false
	}
	if prelimited, ok := source.(prelimitedAxisSource); ok {
		if values, handled := prelimited.prelimitedCellValues(limit.axis, measureAliases); handled {
			return values, true
		}
	}
	if cross, ok := source.(*prelimitedCrossAxisRenderSource); ok {
		colTuples := axis0FullTuples
		if limit.axis == visibleAxisLimitAxis0 {
			colTuples = axis0Tuples
		}
		if values, handled := crossAxisCellValuesFromSource(source, axis1Tuples, colTuples, rowAliases, colAliases, measureAliases, translated); handled {
			cross.fillGrandTotals(values, axis1Tuples, colTuples, measureAliases)
			return values, true
		}
	}
	switch limit.axis {
	case visibleAxisLimitAxis1:
		return evaluateCellsForAxis1VisibleLimit(
			backend,
			translated,
			cube,
			query,
			rowDims,
			colDims,
			source,
			axis0FullTuples,
			axis1FullTuples,
			axis1Tuples,
			rowAliases,
			colAliases,
			measureAliases,
			renderOpts,
			limit,
		)
	case visibleAxisLimitAxis0:
		return evaluateCellsForAxis0VisibleLimit(
			backend,
			translated,
			cube,
			query,
			rowDims,
			colDims,
			source,
			axis0FullTuples,
			axis0Tuples,
			rowAliases,
			colAliases,
			measureAliases,
			renderOpts,
			limit,
		)
	default:
		return nil, false
	}
}

func evaluateCellsForAxis1VisibleLimit(
	backend sql.Backend,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rowDims []dimDef,
	colDims []dimDef,
	source renderResultSource,
	axis0FullTuples []axisRenderTuple,
	axis1FullTuples []axisRenderTuple,
	axis1Tuples []axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAliases []string,
	renderOpts renderOptions,
	limit visibleAxisLimit,
) ([]any, bool) {
	if len(axis0FullTuples) == 0 || len(rowAliases) == 0 {
		return nil, false
	}
	visibleRows := min(limit.visibleCount, len(axis1FullTuples))
	if visibleRows+1 != len(axis1Tuples) {
		return nil, false
	}
	visibleEvalStarted := time.Now()
	visibleTuples := axis1FullTuples[:visibleRows]
	var out []any
	var directOK bool
	if limit.visibleContextKeys != nil {
		visibleTuples = axis1Tuples[:visibleRows]
		out, directOK = aggregateAxis1CellValuesFromSource(source, visibleTuples, axis0FullTuples, rowAliases, colAliases, measureAliases, translated)
	} else {
		out, directOK = axis1CellValuesFromSource(source, visibleTuples, axis0FullTuples, rowAliases, colAliases, measureAliases)
		// Exact context lookup cannot resolve subtotal/grand-total tuples
		// against a leaf-only source: their contexts have no matching rows, so
		// they come back nil and the PivotTable would show empty totals. Fall
		// back to the layout evaluator, which rolls subtotals up from leaves
		// exactly like the uncapped path does.
		if directOK && anyNilValue(out) && !axisTuplesAtFullContextDepth(visibleTuples, len(rowAliases)) {
			directOK = false
		}
	}
	if !directOK {
		out = evaluateCellsForLayout(
			backend,
			translated,
			cube,
			query,
			rowDims,
			colDims,
			source,
			axis0FullTuples,
			visibleTuples,
			rowAliases,
			colAliases,
			measureAliases,
			renderOpts,
		)
	}
	if renderOpts.Timing != nil {
		renderOpts.Timing.VisibleCellEval += time.Since(visibleEvalStarted)
	}

	hiddenRows := axis1FullTuples[visibleRows:]
	othersTuple := axis1Tuples[len(axis1Tuples)-1]
	othersStarted := time.Now()
	for _, colTuple := range axis0FullTuples {
		alias := resolveCellMeasureAlias(colTuple, othersTuple, measureAliases)
		var value any
		var ok bool
		if !measureHiddenRollupSafe(alias, translated) {
			// AVG and DISTINCTCOUNT cannot be derived from the per-group
			// values in the source: a sum of group distinct counts or an
			// average of group averages is simply a different number. Run a
			// direct hidden-window aggregate against the fact source instead,
			// and prefer a blank cell over a wrong one if that is not
			// possible.
			value, ok = sqlHiddenAxis1Value(backend, translated, hiddenRows, colTuple, rowAliases, colAliases, alias)
			if !ok {
				value = nil
			}
		} else if limit.visibleContextKeys != nil {
			value, ok = aggregateHiddenAxis1ValuesExcludingVisibleKeysFromSource(source, limit.visibleContextKeys, limit.visibleContextDepth, colTuple, rowAliases, colAliases, alias, translated)
			if !ok {
				return nil, false
			}
		} else {
			value, ok = aggregateHiddenAxis1ValuesFromSource(source, hiddenRows, colTuple, rowAliases, colAliases, alias, translated)
			if !ok {
				return nil, false
			}
		}
		out = append(out, value)
	}
	if renderOpts.Timing != nil {
		renderOpts.Timing.OthersAggregate += time.Since(othersStarted)
	}
	return out, true
}

// measureHiddenRollupSafe reports whether a measure's hidden-window (Others)
// value can be derived by aggregating the per-group values already in the
// source. COUNT and SUM add, MIN and MAX nest; AVG and DISTINCTCOUNT do not.
func measureHiddenRollupSafe(measureAlias string, translated *sql.TranslatedQuery) bool {
	switch strings.ToLower(strings.TrimSpace(measureAggregationKind(measureAlias, translated))) {
	case "", "count", "sum", "min", "max", "literal":
		return true
	default:
		return false
	}
}

const sqlHiddenContextLimit = 5000

// sqlHiddenAxis1Value computes one Others cell for a capped row axis; see
// sqlHiddenWindowValue.
func sqlHiddenAxis1Value(
	backend sql.Backend,
	translated *sql.TranslatedQuery,
	hiddenRows []axisRenderTuple,
	colTuple axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAlias string,
) (any, bool) {
	return sqlHiddenWindowValue(backend, translated, hiddenRows, rowAliases, colTuple, colAliases, measureAlias)
}

// sqlHiddenWindowValue computes one Others cell with a direct aggregate over
// the fact source, restricted to the hidden tuples' leaf contexts on the
// capped axis and the fixed tuple's context on the other axis. This is the
// only sound way to obtain AVG or DISTINCTCOUNT for a hidden window.
func sqlHiddenWindowValue(
	backend sql.Backend,
	translated *sql.TranslatedQuery,
	hiddenTuples []axisRenderTuple,
	hiddenAliases []string,
	fixedTuple axisRenderTuple,
	fixedAliases []string,
	measureAlias string,
) (any, bool) {
	if backend == nil || translated == nil || strings.TrimSpace(translated.SourceSQL) == "" {
		return nil, false
	}
	measureSQL := strings.TrimSpace(translated.MeasureSQL[measureAlias])
	if measureSQL == "" {
		return nil, false
	}
	leafContexts := make([][]string, 0, len(hiddenTuples))
	for _, tuple := range hiddenTuples {
		if tupleContextDepth(tuple.DimValues, len(hiddenAliases)) != len(hiddenAliases) {
			continue
		}
		leafContexts = append(leafContexts, normalizeContextTuple(tuple.DimValues, len(hiddenAliases)))
	}
	if len(leafContexts) == 0 || len(leafContexts) > sqlHiddenContextLimit {
		return nil, false
	}
	predicates := make([]string, 0, len(leafContexts))
	for _, ctx := range leafContexts {
		parts := make([]string, 0, len(hiddenAliases))
		for idx, alias := range hiddenAliases {
			dimSQL := strings.TrimSpace(translated.DimensionSQL[alias])
			if dimSQL == "" {
				return nil, false
			}
			parts = append(parts, "CAST(("+dimSQL+") AS VARCHAR) IS NOT DISTINCT FROM '"+strings.ReplaceAll(ctx[idx], "'", "''")+"'")
		}
		predicates = append(predicates, "("+strings.Join(parts, " AND ")+")")
	}
	where := []string{"(" + strings.Join(predicates, " OR ") + ")"}
	fixedCtx := normalizeContextTuple(fixedTuple.DimValues, len(fixedAliases))
	fixedDepth := tupleContextDepth(fixedTuple.DimValues, len(fixedAliases))
	for idx := 0; idx < fixedDepth; idx++ {
		dimSQL := strings.TrimSpace(translated.DimensionSQL[fixedAliases[idx]])
		if dimSQL == "" {
			return nil, false
		}
		where = append(where, "CAST(("+dimSQL+") AS VARCHAR) IS NOT DISTINCT FROM '"+strings.ReplaceAll(fixedCtx[idx], "'", "''")+"'")
	}
	if base := strings.TrimSpace(translated.WhereSQL); base != "" {
		where = append(where, "("+base+")")
	}
	sqlText := "SELECT " + measureSQL + " AS " + qIdent(measureAlias) + "\nFROM " + translated.SourceSQL + "\nWHERE " + strings.Join(where, " AND ")
	rows, err := backend.Execute(sqlText)
	if err != nil || len(rows) == 0 {
		return nil, false
	}
	value, ok := rows[0][measureAlias]
	return value, ok
}

func evaluateCellsForAxis0VisibleLimit(
	backend sql.Backend,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rowDims []dimDef,
	colDims []dimDef,
	source renderResultSource,
	axis0FullTuples []axisRenderTuple,
	axis0Tuples []axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAliases []string,
	renderOpts renderOptions,
	limit visibleAxisLimit,
) ([]any, bool) {
	if len(axis0FullTuples) == 0 || len(colAliases) == 0 {
		return nil, false
	}
	visibleCols := min(limit.visibleCount, len(axis0FullTuples))
	if visibleCols+1 != len(axis0Tuples) {
		return nil, false
	}
	visibleEvalStarted := time.Now()
	visibleTuples := axis0FullTuples[:visibleCols]
	var out []any
	var directOK bool
	if limit.visibleContextKeys != nil {
		visibleTuples = axis0Tuples[:visibleCols]
		out, directOK = aggregateAxis0CellValuesFromSource(source, visibleTuples, colAliases, measureAliases, translated)
	} else {
		out, directOK = axis0CellValuesFromSource(source, visibleTuples, colAliases, measureAliases)
		// See the axis1 evaluator: subtotal column tuples cannot be resolved by
		// exact context lookup against leaf-only sources.
		if directOK && anyNilValue(out) && !axisTuplesAtFullContextDepth(visibleTuples, len(colAliases)) {
			directOK = false
		}
	}
	if !directOK {
		out = evaluateCellsForLayout(
			backend,
			translated,
			cube,
			query,
			rowDims,
			colDims,
			source,
			visibleTuples,
			nil,
			rowAliases,
			colAliases,
			measureAliases,
			renderOpts,
		)
	}
	if renderOpts.Timing != nil {
		renderOpts.Timing.VisibleCellEval += time.Since(visibleEvalStarted)
	}

	hiddenCols := axis0FullTuples[visibleCols:]
	othersStarted := time.Now()
	alias := ""
	if len(axis0Tuples) > 0 {
		alias = resolveCellMeasureAlias(axis0Tuples[len(axis0Tuples)-1], axisRenderTuple{}, measureAliases)
	}
	if !measureHiddenRollupSafe(alias, translated) {
		// See the axis1 evaluator: AVG/DISTINCTCOUNT hidden windows need a
		// direct source aggregate; a blank cell beats a wrong one.
		value, valueOK := sqlHiddenWindowValue(backend, translated, hiddenCols, colAliases, axisRenderTuple{}, nil, alias)
		if !valueOK {
			value = nil
		}
		out = append(out, value)
		if renderOpts.Timing != nil {
			renderOpts.Timing.OthersAggregate += time.Since(othersStarted)
		}
		return out, true
	}
	var values []any
	var ok bool
	if limit.visibleContextKeys != nil {
		value, valueOK := aggregateHiddenAxis0ValuesExcludingVisibleKeysFromSource(source, limit.visibleContextKeys, limit.visibleContextDepth, colAliases, alias, translated)
		if !valueOK {
			return nil, false
		}
		out = append(out, value)
		if renderOpts.Timing != nil {
			renderOpts.Timing.OthersAggregate += time.Since(othersStarted)
		}
		return out, true
	} else {
		values, ok = hiddenAxis0ValuesFromSource(source, hiddenCols, colAliases, measureAliases)
	}
	if !ok {
		return nil, false
	}
	out = append(out, aggregateDataLimitOthersValues(values, alias, translated))
	if renderOpts.Timing != nil {
		renderOpts.Timing.OthersAggregate += time.Since(othersStarted)
	}
	return out, true
}

func axis0CellValuesFromSource(
	source renderResultSource,
	axis0Tuples []axisRenderTuple,
	colAliases []string,
	measureAliases []string,
) ([]any, bool) {
	if source == nil || source.RowCount() == 0 || len(colAliases) == 0 {
		return nil, false
	}
	rowByColKey, unique := sourceRowIndexByContext(source, nil, colAliases)
	if !unique {
		return nil, false
	}
	out := make([]any, 0, len(axis0Tuples))
	for _, tuple := range axis0Tuples {
		alias := resolveCellMeasureAlias(tuple, axisRenderTuple{}, measureAliases)
		if strings.TrimSpace(alias) == "" {
			return nil, false
		}
		key := contextPairKey(nil, normalizeContextTuple(tuple.DimValues, len(colAliases)))
		rowIdx, ok := rowByColKey[key]
		if !ok {
			out = append(out, nil)
			continue
		}
		value, valueOK := source.Value(rowIdx, alias)
		if !valueOK {
			out = append(out, nil)
			continue
		}
		out = append(out, value)
	}
	return out, true
}

func axis1CellValuesFromSource(
	source renderResultSource,
	axis1Tuples []axisRenderTuple,
	axis0Tuples []axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAliases []string,
) ([]any, bool) {
	if source == nil || source.RowCount() == 0 || len(rowAliases) == 0 {
		return nil, false
	}
	rowByContext, unique := sourceRowIndexByContext(source, rowAliases, colAliases)
	if !unique {
		return nil, false
	}
	out := make([]any, 0, len(axis1Tuples)*len(axis0Tuples))
	for _, rowTuple := range axis1Tuples {
		rowCtx := normalizeContextTuple(rowTuple.DimValues, len(rowAliases))
		for _, colTuple := range axis0Tuples {
			alias := resolveCellMeasureAlias(colTuple, rowTuple, measureAliases)
			if strings.TrimSpace(alias) == "" {
				return nil, false
			}
			colCtx := normalizeContextTuple(colTuple.DimValues, len(colAliases))
			rowIdx, ok := rowByContext[contextPairKey(rowCtx, colCtx)]
			if !ok {
				out = append(out, nil)
				continue
			}
			value, valueOK := source.Value(rowIdx, alias)
			if !valueOK {
				out = append(out, nil)
				continue
			}
			out = append(out, value)
		}
	}
	return out, true
}

type aggregateAccumulator struct {
	alias    string
	agg      string
	seen     bool
	first    any
	numSeen  bool
	numCount int
	sum      float64
	min      float64
	max      float64
}

func newAggregateAccumulator(measureAlias string, translated *sql.TranslatedQuery) aggregateAccumulator {
	return aggregateAccumulator{
		alias: measureAlias,
		agg:   measureAggregationKind(measureAlias, translated),
	}
}

func (acc *aggregateAccumulator) Add(value any) {
	if acc == nil || value == nil {
		return
	}
	if !acc.seen {
		acc.seen = true
		acc.first = value
	}
	n, ok := floatValue(value)
	if !ok {
		return
	}
	if !acc.numSeen {
		acc.min = n
		acc.max = n
		acc.numSeen = true
	} else {
		if n < acc.min {
			acc.min = n
		}
		if n > acc.max {
			acc.max = n
		}
	}
	acc.numCount++
	acc.sum += n
}

func (acc aggregateAccumulator) Value() any {
	if !acc.seen {
		return nil
	}
	if !acc.numSeen {
		return acc.first
	}
	switch strings.ToLower(strings.TrimSpace(acc.agg)) {
	case "literal":
		return acc.first
	case "min":
		return numericAggregateResult(acc.min)
	case "max":
		return numericAggregateResult(acc.max)
	case "avg", "average":
		if acc.numCount == 0 {
			return nil
		}
		return acc.sum / float64(acc.numCount)
	default:
		return numericAggregateResult(acc.sum)
	}
}

func numericAggregateResult(value float64) any {
	if math.Trunc(value) == value {
		return int64(value)
	}
	return value
}

func anyNilValue(values []any) bool {
	for _, value := range values {
		if value == nil {
			return true
		}
	}
	return false
}

func axisTuplesAtFullContextDepth(tuples []axisRenderTuple, width int) bool {
	for _, tuple := range tuples {
		if tupleContextDepth(tuple.DimValues, width) != width {
			return false
		}
	}
	return true
}

func tupleContextDepth(values []string, width int) int {
	depth := 0
	for idx := 0; idx < width && idx < len(values); idx++ {
		value := values[idx]
		if value == "" || value == tupleNilSentinel {
			continue
		}
		depth = idx + 1
	}
	return depth
}

func tupleContextPrefixKey(values []string, width int, depth int) string {
	ctx := normalizeContextTuple(values, width)
	if depth < 0 {
		depth = 0
	}
	if depth > len(ctx) {
		depth = len(ctx)
	}
	return encodeTuple(ctx[:depth])
}

func aggregateAxis0CellValuesFromSource(
	source renderResultSource,
	axis0Tuples []axisRenderTuple,
	colAliases []string,
	measureAliases []string,
	translated *sql.TranslatedQuery,
) ([]any, bool) {
	if source == nil || source.RowCount() == 0 || len(colAliases) == 0 {
		return nil, false
	}
	out := make([]any, len(axis0Tuples))
	states := make([]aggregateAccumulator, len(axis0Tuples))
	groups := map[int]map[string][]int{}
	for idx, colTuple := range axis0Tuples {
		alias := resolveCellMeasureAlias(colTuple, axisRenderTuple{}, measureAliases)
		if strings.TrimSpace(alias) == "" {
			return nil, false
		}
		states[idx] = newAggregateAccumulator(alias, translated)
		depth := tupleContextDepth(colTuple.DimValues, len(colAliases))
		key := tupleContextPrefixKey(colTuple.DimValues, len(colAliases), depth)
		byKey := groups[depth]
		if byKey == nil {
			byKey = map[string][]int{}
			groups[depth] = byKey
		}
		byKey[key] = append(byKey[key], idx)
	}
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		colParts := sourceContextParts(source, rowIdx, colAliases)
		for depth, byKey := range groups {
			key := encodeTuple(colParts[:min(depth, len(colParts))])
			for _, idx := range byKey[key] {
				if value, ok := source.Value(rowIdx, states[idx].alias); ok {
					states[idx].Add(value)
				}
			}
		}
	}
	for idx := range states {
		out[idx] = states[idx].Value()
	}
	return out, true
}

func aggregateAxis1CellValuesFromSource(
	source renderResultSource,
	axis1Tuples []axisRenderTuple,
	axis0Tuples []axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAliases []string,
	translated *sql.TranslatedQuery,
) ([]any, bool) {
	if source == nil || source.RowCount() == 0 || len(rowAliases) == 0 {
		return nil, false
	}
	out := make([]any, len(axis1Tuples)*len(axis0Tuples))
	states := make([]aggregateAccumulator, len(out))
	type depthPair struct {
		rowDepth int
		colDepth int
	}
	groups := map[depthPair]map[string][]int{}
	for rowIdx, rowTuple := range axis1Tuples {
		rowDepth := tupleContextDepth(rowTuple.DimValues, len(rowAliases))
		rowKey := tupleContextPrefixKey(rowTuple.DimValues, len(rowAliases), rowDepth)
		for colIdx, colTuple := range axis0Tuples {
			alias := resolveCellMeasureAlias(colTuple, rowTuple, measureAliases)
			if strings.TrimSpace(alias) == "" {
				return nil, false
			}
			idx := rowIdx*len(axis0Tuples) + colIdx
			states[idx] = newAggregateAccumulator(alias, translated)
			colDepth := tupleContextDepth(colTuple.DimValues, len(colAliases))
			colKey := tupleContextPrefixKey(colTuple.DimValues, len(colAliases), colDepth)
			pair := depthPair{rowDepth: rowDepth, colDepth: colDepth}
			byKey := groups[pair]
			if byKey == nil {
				byKey = map[string][]int{}
				groups[pair] = byKey
			}
			key := encodeTuple([]string{rowKey, colKey})
			byKey[key] = append(byKey[key], idx)
		}
	}
	for sourceRowIdx := 0; sourceRowIdx < source.RowCount(); sourceRowIdx++ {
		rowParts := sourceContextParts(source, sourceRowIdx, rowAliases)
		colParts := sourceContextParts(source, sourceRowIdx, colAliases)
		for pair, byKey := range groups {
			rowKey := encodeTuple(rowParts[:min(pair.rowDepth, len(rowParts))])
			colKey := encodeTuple(colParts[:min(pair.colDepth, len(colParts))])
			key := encodeTuple([]string{rowKey, colKey})
			for _, idx := range byKey[key] {
				if value, ok := source.Value(sourceRowIdx, states[idx].alias); ok {
					states[idx].Add(value)
				}
			}
		}
	}
	for idx := range states {
		out[idx] = states[idx].Value()
	}
	return out, true
}

// crossAxisCellValuesFromSource evaluates cells against a staged cross-axis
// payload. The payload carries one row per (row-tuple, column-member)
// combination but no column subtotals, so cells whose column tuple sits above
// leaf depth (the Grand Total column and any column All members) are derived
// by aggregating that exact row context across the matching column prefix.
// The aggregation only mirrors SQL semantics for count/sum/min/max measures;
// other measure kinds fall back to the generic evaluator.
func crossAxisCellValuesFromSource(
	source renderResultSource,
	axis1Tuples []axisRenderTuple,
	axis0Tuples []axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAliases []string,
	translated *sql.TranslatedQuery,
) ([]any, bool) {
	if source == nil || source.RowCount() == 0 || len(rowAliases) == 0 || len(colAliases) == 0 {
		return nil, false
	}
	rowByContext, unique := sourceRowIndexByContext(source, rowAliases, colAliases)
	if !unique {
		return nil, false
	}
	out := make([]any, 0, len(axis1Tuples)*len(axis0Tuples))
	for _, rowTuple := range axis1Tuples {
		rowCtx := normalizeContextTuple(rowTuple.DimValues, len(rowAliases))
		rowKey := encodeTuple(rowCtx)
		for _, colTuple := range axis0Tuples {
			alias := resolveCellMeasureAlias(colTuple, rowTuple, measureAliases)
			if strings.TrimSpace(alias) == "" {
				return nil, false
			}
			colCtx := normalizeContextTuple(colTuple.DimValues, len(colAliases))
			if rowIdx, ok := rowByContext[contextPairKey(rowCtx, colCtx)]; ok {
				value, _ := source.Value(rowIdx, alias)
				out = append(out, value)
				continue
			}
			colDepth := tupleContextDepth(colTuple.DimValues, len(colAliases))
			if colDepth >= len(colAliases) {
				out = append(out, nil)
				continue
			}
			// Column-rollup cells absent from the payload can only be derived
			// by aggregation for kinds where that is sound; non-additive
			// builders emit real row-total rows instead, and anything else
			// renders blank rather than wrong.
			if !measureHiddenRollupSafe(alias, translated) {
				out = append(out, nil)
				continue
			}
			colPrefix := encodeTuple(colCtx[:colDepth])
			acc := newAggregateAccumulator(alias, translated)
			for sourceRowIdx := 0; sourceRowIdx < source.RowCount(); sourceRowIdx++ {
				if encodeTuple(sourceContextParts(source, sourceRowIdx, rowAliases)) != rowKey {
					continue
				}
				sourceColParts := sourceContextParts(source, sourceRowIdx, colAliases)
				if encodeTuple(sourceColParts[:min(colDepth, len(sourceColParts))]) != colPrefix {
					continue
				}
				if value, ok := source.Value(sourceRowIdx, alias); ok {
					acc.Add(value)
				}
			}
			out = append(out, acc.Value())
		}
	}
	return out, true
}

func sourceRowIndexByContext(source renderResultSource, rowAliases []string, colAliases []string) (map[string]int, bool) {
	out := make(map[string]int, source.RowCount())
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		rowKey := sourceContextParts(source, rowIdx, rowAliases)
		colKey := sourceContextParts(source, rowIdx, colAliases)
		key := contextPairKey(rowKey, colKey)
		if _, exists := out[key]; !exists {
			out[key] = rowIdx
			continue
		}
		return nil, false
	}
	return out, true
}

func contextPairKey(rowCtx []string, colCtx []string) string {
	return encodeTuple([]string{encodeTuple(rowCtx), encodeTuple(colCtx)})
}

func hiddenAxis0ValuesFromSource(
	source renderResultSource,
	hiddenTuples []axisRenderTuple,
	colAliases []string,
	measureAliases []string,
) ([]any, bool) {
	if source == nil || source.RowCount() == 0 || len(hiddenTuples) == 0 || len(colAliases) == 0 {
		return nil, false
	}
	hiddenByKey := make(map[string]axisRenderTuple, len(hiddenTuples))
	for _, tuple := range hiddenTuples {
		key := encodeTuple(normalizeContextTuple(tuple.DimValues, len(colAliases)))
		hiddenByKey[key] = tuple
	}

	values := make([]any, 0, len(hiddenTuples))
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		key := encodeTuple(sourceContextParts(source, rowIdx, colAliases))
		tuple, ok := hiddenByKey[key]
		if !ok {
			continue
		}
		alias := resolveCellMeasureAlias(tuple, axisRenderTuple{}, measureAliases)
		if strings.TrimSpace(alias) == "" {
			return nil, false
		}
		value, valueOK := source.Value(rowIdx, alias)
		if valueOK {
			values = append(values, value)
		}
	}
	return values, true
}

func aggregateHiddenAxis0ValuesExcludingVisibleKeysFromSource(
	source renderResultSource,
	visibleKeys map[string]struct{},
	visibleDepth int,
	colAliases []string,
	measureAlias string,
	translated *sql.TranslatedQuery,
) (any, bool) {
	if source == nil || source.RowCount() == 0 || len(colAliases) == 0 || strings.TrimSpace(measureAlias) == "" {
		return nil, false
	}
	acc := newAggregateAccumulator(measureAlias, translated)
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		if visibleDepth > 0 {
			key := encodeTuple(sourceContextParts(source, rowIdx, colAliases)[:min(visibleDepth, len(colAliases))])
			if _, visible := visibleKeys[key]; visible {
				continue
			}
		}
		if value, ok := source.Value(rowIdx, measureAlias); ok {
			acc.Add(value)
		}
	}
	return acc.Value(), true
}

func aggregateHiddenAxis1ValuesFromSource(
	source renderResultSource,
	hiddenTuples []axisRenderTuple,
	colTuple axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAlias string,
	translated *sql.TranslatedQuery,
) (any, bool) {
	if source == nil || source.RowCount() == 0 || len(hiddenTuples) == 0 || len(rowAliases) == 0 || strings.TrimSpace(measureAlias) == "" {
		return nil, false
	}
	hiddenRows := make(map[string]struct{}, len(hiddenTuples))
	for _, tuple := range hiddenTuples {
		key := encodeTuple(normalizeContextTuple(tuple.DimValues, len(rowAliases)))
		hiddenRows[key] = struct{}{}
	}

	colCtx := normalizeContextTuple(colTuple.DimValues, len(colAliases))
	values := make([]any, 0, len(hiddenTuples))
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		rowKey := encodeTuple(sourceContextParts(source, rowIdx, rowAliases))
		if _, ok := hiddenRows[rowKey]; !ok {
			continue
		}
		if !contextMatchesSource(source, rowIdx, colAliases, colCtx) {
			continue
		}
		value, valueOK := source.Value(rowIdx, measureAlias)
		if valueOK {
			values = append(values, value)
		}
	}
	return aggregateDataLimitOthersValues(values, measureAlias, translated), true
}

func aggregateHiddenAxis1ValuesExcludingVisibleKeysFromSource(
	source renderResultSource,
	visibleKeys map[string]struct{},
	visibleDepth int,
	colTuple axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAlias string,
	translated *sql.TranslatedQuery,
) (any, bool) {
	if source == nil || source.RowCount() == 0 || len(rowAliases) == 0 || strings.TrimSpace(measureAlias) == "" {
		return nil, false
	}
	colCtx := normalizeContextTuple(colTuple.DimValues, len(colAliases))
	acc := newAggregateAccumulator(measureAlias, translated)
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		if visibleDepth > 0 {
			rowKey := encodeTuple(sourceContextParts(source, rowIdx, rowAliases)[:min(visibleDepth, len(rowAliases))])
			if _, visible := visibleKeys[rowKey]; visible {
				continue
			}
		}
		if !contextMatchesSource(source, rowIdx, colAliases, colCtx) {
			continue
		}
		if value, ok := source.Value(rowIdx, measureAlias); ok {
			acc.Add(value)
		}
	}
	return acc.Value(), true
}

func sourceContextParts(source renderResultSource, rowIdx int, aliases []string) []string {
	key := make([]string, len(aliases))
	for idx, alias := range aliases {
		value := source.StringValue(rowIdx, alias)
		if value == "" {
			value = tupleNilSentinel
		}
		key[idx] = value
	}
	return key
}

func collapseCellValuesForVisibleLimit(
	fullValues []any,
	axis0FullTuples []axisRenderTuple,
	axis1FullTuples []axisRenderTuple,
	axis0Tuples []axisRenderTuple,
	axis1Tuples []axisRenderTuple,
	limit visibleAxisLimit,
	measureAliases []string,
	translated *sql.TranslatedQuery,
) []any {
	if !limit.applied() {
		return fullValues
	}
	switch limit.axis {
	case visibleAxisLimitAxis1:
		return collapseAxis1CellValuesForVisibleLimit(fullValues, axis0FullTuples, axis1FullTuples, axis1Tuples, limit, measureAliases, translated)
	case visibleAxisLimitAxis0:
		return collapseAxis0CellValuesForVisibleLimit(fullValues, axis0FullTuples, axis0Tuples, limit, measureAliases, translated)
	default:
		return fullValues
	}
}

func collapseAxis1CellValuesForVisibleLimit(
	fullValues []any,
	axis0FullTuples []axisRenderTuple,
	axis1FullTuples []axisRenderTuple,
	axis1Tuples []axisRenderTuple,
	limit visibleAxisLimit,
	measureAliases []string,
	translated *sql.TranslatedQuery,
) []any {
	axis0Width := len(axis0FullTuples)
	if axis0Width == 0 {
		return nil
	}
	visibleRows := limit.visibleCount
	if visibleRows > len(axis1FullTuples) {
		visibleRows = len(axis1FullTuples)
	}
	out := make([]any, 0, axis0Width*(visibleRows+1))
	for rowIdx := 0; rowIdx < visibleRows; rowIdx++ {
		base := rowIdx * axis0Width
		for colIdx := 0; colIdx < axis0Width; colIdx++ {
			out = append(out, cellValueAt(fullValues, base+colIdx))
		}
	}

	othersTuple := axisRenderTuple{}
	if len(axis1Tuples) > 0 {
		othersTuple = axis1Tuples[len(axis1Tuples)-1]
	}
	for colIdx, colTuple := range axis0FullTuples {
		hiddenValues := make([]any, 0, limit.hiddenCount)
		for rowIdx := visibleRows; rowIdx < len(axis1FullTuples); rowIdx++ {
			hiddenValues = append(hiddenValues, cellValueAt(fullValues, rowIdx*axis0Width+colIdx))
		}
		alias := resolveCellMeasureAlias(colTuple, othersTuple, measureAliases)
		out = append(out, aggregateDataLimitOthersValues(hiddenValues, alias, translated))
	}
	return out
}

func collapseAxis0CellValuesForVisibleLimit(
	fullValues []any,
	axis0FullTuples []axisRenderTuple,
	axis0Tuples []axisRenderTuple,
	limit visibleAxisLimit,
	measureAliases []string,
	translated *sql.TranslatedQuery,
) []any {
	visibleCols := limit.visibleCount
	if visibleCols > len(axis0FullTuples) {
		visibleCols = len(axis0FullTuples)
	}
	out := make([]any, 0, visibleCols+1)
	for colIdx := 0; colIdx < visibleCols; colIdx++ {
		out = append(out, cellValueAt(fullValues, colIdx))
	}

	hiddenValues := make([]any, 0, limit.hiddenCount)
	for colIdx := visibleCols; colIdx < len(axis0FullTuples); colIdx++ {
		hiddenValues = append(hiddenValues, cellValueAt(fullValues, colIdx))
	}
	othersTuple := axisRenderTuple{}
	if len(axis0Tuples) > 0 {
		othersTuple = axis0Tuples[len(axis0Tuples)-1]
	}
	alias := resolveCellMeasureAlias(othersTuple, axisRenderTuple{}, measureAliases)
	out = append(out, aggregateDataLimitOthersValues(hiddenValues, alias, translated))
	return out
}

func cellValueAt(values []any, idx int) any {
	if idx < 0 || idx >= len(values) {
		return nil
	}
	return values[idx]
}

func aggregateDataLimitOthersValues(values []any, measureAlias string, translated *sql.TranslatedQuery) any {
	nonNil := make([]any, 0, len(values))
	for _, value := range values {
		if value != nil {
			nonNil = append(nonNil, value)
		}
	}
	if len(nonNil) == 0 {
		return nil
	}
	return aggregateValues(nonNil, measureAggregationKind(measureAlias, translated))
}

func measureAggregationKind(measureAlias string, translated *sql.TranslatedQuery) string {
	if translated == nil || translated.MeasureDefinitions == nil {
		return ""
	}
	if def, ok := translated.MeasureDefinitions[measureAlias]; ok {
		return strings.ToLower(strings.TrimSpace(def.Agg))
	}
	return ""
}

func evaluateCellsForLayout(
	backend sql.Backend,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rowDims []dimDef,
	colDims []dimDef,
	source renderResultSource,
	axis0Tuples []axisRenderTuple,
	axis1Tuples []axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAliases []string,
	renderOpts renderOptions,
) []any {
	if len(axis0Tuples) == 0 {
		return nil
	}
	if source == nil {
		source = newRowRenderResultSource(nil)
	}
	cellRowTuples := rowCellTuplesWithSource(axis0Tuples, axis1Tuples, source, rowAliases)
	if translated != nil && translated.PresenceMode &&
		len(axis0Tuples) > 0 &&
		source.RowCount() > 0 &&
		len(rowAliases) == 0 &&
		len(colAliases) == 0 &&
		axisTuplesContainMeasures(axis0Tuples) &&
		(len(axis1Tuples) == 0 || !axisTuplesHaveNonMeasureMembers(axis1Tuples)) {
		out := make([]any, 0, source.RowCount()*len(axis0Tuples))
		rowTuple := axisRenderTuple{}
		if len(axis1Tuples) > 0 {
			rowTuple = axis1Tuples[0]
		}
		for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
			for _, colTuple := range axis0Tuples {
				alias := resolveCellMeasureAlias(colTuple, rowTuple, measureAliases)
				value, _ := source.Value(rowIdx, alias)
				out = append(out, value)
			}
		}
		return out
	}
	if len(axis1Tuples) == 0 && len(rowAliases) == 0 && len(colAliases) == 0 {
		out := make([]any, 0, source.RowCount()*len(axis0Tuples))
		for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
			for _, colTuple := range axis0Tuples {
				alias := resolveCellMeasureAlias(colTuple, axisRenderTuple{}, measureAliases)
				value, _ := source.Value(rowIdx, alias)
				out = append(out, value)
			}
		}
		return out
	}
	if values, ok := directAlignedCellValuesFromSource(source, axis0Tuples, axis1Tuples, rowAliases, colAliases, measureAliases); ok {
		return values
	}
	if len(rowDims) == 1 && len(colDims) == 0 && len(rowAliases) == 1 && len(colAliases) == 0 &&
		len(cellRowTuples) == source.RowCount()+1 && renderOpts.OrderAlignedLookup {
		if values, ok := fileParentCells(backend, translated, cube, query, source, axis0Tuples, cellRowTuples, rowAliases[0], measureAliases, renderOpts); ok {
			return values
		}
	}
	if values, ok := evaluateCellsForLayoutWithContextEvaluator(
		backend,
		translated,
		cube,
		query,
		rowDims,
		colDims,
		axis0Tuples,
		cellRowTuples,
		measureAliases,
		renderOpts,
	); ok {
		return values
	}
	rowTuples := cellRowTuples
	if len(rowTuples) == 0 {
		if len(rowAliases) == 0 {
			rowTuples = []axisRenderTuple{{}}
		} else {
			return []any{}
		}
	}
	out := make([]any, 0, len(axis0Tuples)*len(rowTuples))
	for _, rowTuple := range rowTuples {
		for _, colTuple := range axis0Tuples {
			alias := resolveCellMeasureAlias(colTuple, rowTuple, measureAliases)
			out = append(out, evaluateCellValueFromSource(translated, alias, rowTuple.DimValues, colTuple.DimValues, source, rowAliases, colAliases))
		}
	}
	return out
}

func directAlignedCellValuesFromSource(
	source renderResultSource,
	axis0Tuples []axisRenderTuple,
	axis1Tuples []axisRenderTuple,
	rowAliases []string,
	colAliases []string,
	measureAliases []string,
) ([]any, bool) {
	if source == nil || source.RowCount() == 0 {
		return nil, false
	}
	if len(colAliases) != 0 || len(rowAliases) == 0 {
		return nil, false
	}
	if len(axis1Tuples) == 0 || !axisTuplesHaveNonMeasureMembers(axis1Tuples) {
		return nil, false
	}
	if len(axis1Tuples) != source.RowCount() {
		return nil, false
	}
	out := make([]any, 0, len(axis0Tuples)*len(axis1Tuples))
	for rowIdx, rowTuple := range axis1Tuples {
		if !contextMatchesSource(source, rowIdx, rowAliases, rowTuple.DimValues) {
			return nil, false
		}
		for _, colTuple := range axis0Tuples {
			alias := resolveCellMeasureAlias(colTuple, rowTuple, measureAliases)
			value, _ := source.Value(rowIdx, alias)
			out = append(out, value)
		}
	}
	return out, true
}
func evaluateCellsForLayoutWithContextEvaluator(
	backend sql.Backend,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rowDims []dimDef,
	colDims []dimDef,
	axis0Tuples []axisRenderTuple,
	axis1Tuples []axisRenderTuple,
	measureAliases []string,
	renderOpts renderOptions,
) ([]any, bool) {
	if backend == nil || translated == nil || cube == nil || translated.PresenceMode {
		return nil, false
	}
	if !renderOpts.OrderAlignedLookup {
		return nil, false
	}
	uniqueMeasures := uniqueOrdered(measureAliases)
	if len(uniqueMeasures) == 0 {
		return nil, false
	}

	evaluator := newMeasureContextEvaluator(backend, "duckdb", translated, cube, query, rowDims, colDims)
	if !evaluator.enabled() {
		return nil, false
	}
	for _, measureAlias := range uniqueMeasures {
		if strings.EqualFold(evaluator.aggKindForMeasure(measureAlias), "cchildren") {
			return nil, false
		}
	}

	rowTuples := axis1Tuples
	if len(rowTuples) == 0 {
		if len(rowDims) == 0 {
			rowTuples = []axisRenderTuple{{}}
		} else {
			return []any{}, true
		}
	}
	rowWidth := len(rowDims)
	colWidth := len(colDims)

	batchRows := uniqueNormalizedAxisContexts(rowTuples, rowWidth)
	batchCols := uniqueNormalizedAxisContexts(axis0Tuples, colWidth)
	batch := evaluator.BatchValuesForMatrix(uniqueMeasures, batchRows, batchCols)

	out := make([]any, 0, len(axis0Tuples)*len(rowTuples))
	for _, rowTuple := range rowTuples {
		rowCtx := normalizeContextTuple(rowTuple.DimValues, rowWidth)
		for _, colTuple := range axis0Tuples {
			alias := resolveCellMeasureAlias(colTuple, rowTuple, measureAliases)
			if alias == "" {
				out = append(out, nil)
				continue
			}
			colCtx := normalizeContextTuple(colTuple.DimValues, colWidth)
			value := any(nil)
			if batch != nil {
				if v, ok := batch[evaluator.matrixKey(alias, rowCtx, colCtx)]; ok {
					value = v
				}
			} else {
				value = evaluator.Value(alias, rowCtx, colCtx)
			}
			if aggKind := strings.ToLower(strings.TrimSpace(evaluator.aggKindForMeasure(alias))); (aggKind == "count" || aggKind == "distinctcount") && isZeroNumeric(value) && contextHasConcreteMember(rowCtx, colCtx) {
				value = nil
			}
			out = append(out, value)
		}
	}
	return out, true
}

func uniqueNormalizedAxisContexts(tuples []axisRenderTuple, width int) [][]string {
	if width == 0 {
		return [][]string{{}}
	}
	if len(tuples) == 0 {
		return [][]string{normalizeContextTuple(nil, width)}
	}
	out := make([][]string, 0, len(tuples))
	seen := map[string]struct{}{}
	for _, tuple := range tuples {
		ctx := normalizeContextTuple(tuple.DimValues, width)
		key := encodeTuple(ctx)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, ctx)
	}
	if len(out) == 0 {
		return [][]string{normalizeContextTuple(nil, width)}
	}
	return out
}

func axisTuplesContainMeasures(tuples []axisRenderTuple) bool {
	for _, tuple := range tuples {
		if strings.TrimSpace(tuple.MeasureAlias) != "" {
			return true
		}
		for _, member := range tuple.Members {
			if member.IsMeasure || strings.EqualFold(member.Hierarchy, "[Measures]") {
				return true
			}
		}
	}
	return false
}

func rowCellTuples(
	axis0Tuples []axisRenderTuple,
	axis1Tuples []axisRenderTuple,
	stringRows []map[string]string,
	rowAliases []string,
) []axisRenderTuple {
	return rowCellTuplesWithSource(axis0Tuples, axis1Tuples, newRowRenderResultSourceWithStrings(nil, stringRows), rowAliases)
}

func rowCellTuplesWithSource(
	axis0Tuples []axisRenderTuple,
	axis1Tuples []axisRenderTuple,
	source renderResultSource,
	rowAliases []string,
) []axisRenderTuple {
	if len(rowAliases) == 0 {
		return axis1Tuples
	}
	if axisTuplesHaveNonMeasureMembers(axis1Tuples) {
		return axis1Tuples
	}
	keys := source.DistinctKeys(rowAliases, true)
	out := make([]axisRenderTuple, 0, len(keys))
	for _, key := range keys {
		out = append(out, axisRenderTuple{
			DimValues: append([]string{}, key...),
		})
	}
	return out
}

func axisTuplesHaveNonMeasureMembers(tuples []axisRenderTuple) bool {
	for _, tuple := range tuples {
		for _, member := range tuple.Members {
			if member.IsMeasure || strings.EqualFold(member.Hierarchy, "[Measures]") {
				continue
			}
			return true
		}
	}
	return false
}

func prependAllTuple(keys [][]string, width int) [][]string {
	all := noneSuffix(width)
	out := make([][]string, 0, len(keys)+1)
	out = append(out, all)
	for _, key := range keys {
		if len(key) == len(all) && encodeTuple(key) == encodeTuple(all) {
			continue
		}
		out = append(out, key)
	}
	return out
}

func filteredMembersForAscendants(query *mdx.MdxQuery, dim dimDef) []string {
	if query == nil {
		return nil
	}
	statement := strings.TrimSpace(query.RawStatement)
	if statement == "" {
		return nil
	}
	match := filteredMembersSetRE.FindStringSubmatch(statement)
	if len(match) < 2 {
		return nil
	}
	items := splitMemberList(match[1])
	out := make([]string, 0, len(items))
	seen := map[string]struct{}{}
	for _, item := range items {
		token := strings.TrimSpace(item)
		if token == "" {
			continue
		}
		parts := filteredMemberRefRE.FindStringSubmatch(token)
		if len(parts) < 4 {
			parts = filteredMemberAllRE.FindStringSubmatch(token)
		}
		if len(parts) < 4 {
			continue
		}
		dimName := strings.TrimSpace(parts[1])
		hierarchy := strings.TrimSpace(parts[2])
		member := normalizeAscendantsMemberToken(parts[3])
		if !strings.EqualFold(dimName, strings.TrimSpace(dim.Dimension)) {
			continue
		}
		levelName := strings.TrimSpace(dim.Level)
		if levelName != "" && !strings.EqualFold(hierarchy, levelName) {
			continue
		}
		if member == "" {
			continue
		}
		if _, ok := seen[member]; ok {
			continue
		}
		seen[member] = struct{}{}
		out = append(out, member)
	}
	return out
}

func normalizeAscendantsMemberToken(raw string) string {
	member := strings.TrimSpace(raw)
	switch strings.ToLower(member) {
	case "all", "(all)":
		return tupleNilSentinel
	default:
		return member
	}
}

func splitMemberList(text string) []string {
	out := []string{}
	start := 0
	bracketDepth := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case ',':
			if bracketDepth == 0 {
				out = append(out, strings.TrimSpace(text[start:i]))
				start = i + 1
			}
		}
	}
	if start <= len(text) {
		out = append(out, strings.TrimSpace(text[start:]))
	}
	return out
}

func resolveCellMeasureAlias(colTuple axisRenderTuple, rowTuple axisRenderTuple, measureAliases []string) string {
	alias := strings.TrimSpace(colTuple.MeasureAlias)
	if alias == "" {
		alias = strings.TrimSpace(rowTuple.MeasureAlias)
	}
	if alias == "" && len(measureAliases) > 0 {
		alias = measureAliases[0]
	}
	return alias
}

func evaluateCellValue(
	translated *sql.TranslatedQuery,
	measureAlias string,
	rowCtx []string,
	colCtx []string,
	rawRows []sql.Row,
	stringRows []map[string]string,
	rowAliases []string,
	colAliases []string,
) any {
	return evaluateCellValueFromSource(
		translated,
		measureAlias,
		rowCtx,
		colCtx,
		newRowRenderResultSourceWithStrings(rawRows, stringRows),
		rowAliases,
		colAliases,
	)
}

func evaluateCellValueFromSource(
	translated *sql.TranslatedQuery,
	measureAlias string,
	rowCtx []string,
	colCtx []string,
	source renderResultSource,
	rowAliases []string,
	colAliases []string,
) any {
	if strings.TrimSpace(measureAlias) == "" {
		return nil
	}
	agg := ""
	if translated != nil {
		if def, ok := translated.MeasureDefinitions[measureAlias]; ok {
			agg = strings.ToLower(strings.TrimSpace(def.Agg))
		}
	}
	if agg == "cchildren" && contextHasConcreteMember(rowCtx, colCtx) {
		return 0
	}
	values := make([]any, 0)
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		if !contextMatchesSource(source, rowIdx, rowAliases, rowCtx) {
			continue
		}
		if !contextMatchesSource(source, rowIdx, colAliases, colCtx) {
			continue
		}
		value, ok := source.Value(rowIdx, measureAlias)
		if !ok {
			continue
		}
		values = append(values, value)
	}
	if len(values) == 0 {
		return nil
	}
	if agg == "cchildren" {
		return len(values)
	}
	if translated != nil && translated.PresenceMode {
		return 1
	}
	value := aggregateValues(values, agg)
	if (agg == "count" || agg == "distinctcount") && isZeroNumeric(value) && contextHasConcreteMember(rowCtx, colCtx) {
		return nil
	}
	return value
}

func contextHasConcreteMember(rowCtx []string, colCtx []string) bool {
	for _, value := range rowCtx {
		if value != tupleNilSentinel && value != "" {
			return true
		}
	}
	for _, value := range colCtx {
		if value != tupleNilSentinel && value != "" {
			return true
		}
	}
	return false
}

func contextMatches(row map[string]string, aliases []string, ctx []string) bool {
	if len(aliases) == 0 || len(ctx) == 0 {
		return true
	}
	for idx, alias := range aliases {
		if idx >= len(ctx) {
			break
		}
		want := ctx[idx]
		if want == tupleNilSentinel {
			continue
		}
		got := row[alias]
		if got == "" {
			got = tupleNilSentinel
		}
		if got != want {
			return false
		}
	}
	return true
}

func contextMatchesSource(source renderResultSource, rowIdx int, aliases []string, ctx []string) bool {
	if len(aliases) == 0 || len(ctx) == 0 {
		return true
	}
	for idx, alias := range aliases {
		if idx >= len(ctx) {
			break
		}
		want := ctx[idx]
		if want == tupleNilSentinel {
			continue
		}
		got := source.StringValue(rowIdx, alias)
		if got == "" {
			got = tupleNilSentinel
		}
		if got != want {
			return false
		}
	}
	return true
}

func aggregateValues(values []any, agg string) any {
	if len(values) == 0 {
		return nil
	}
	agg = strings.ToLower(strings.TrimSpace(agg))
	if agg == "literal" {
		return values[0]
	}

	nums := make([]float64, 0, len(values))
	for _, value := range values {
		if n, ok := floatValue(value); ok {
			nums = append(nums, n)
		}
	}
	if len(nums) == 0 {
		return values[0]
	}
	switch agg {
	case "count", "distinctcount":
		sum := 0.0
		for _, n := range nums {
			sum += n
		}
		if math.Trunc(sum) == sum {
			return int64(sum)
		}
		return sum
	case "min":
		best := nums[0]
		for _, n := range nums[1:] {
			if n < best {
				best = n
			}
		}
		return best
	case "max":
		best := nums[0]
		for _, n := range nums[1:] {
			if n > best {
				best = n
			}
		}
		return best
	case "avg", "average":
		sum := 0.0
		for _, n := range nums {
			sum += n
		}
		return sum / float64(len(nums))
	default:
		sum := 0.0
		for _, n := range nums {
			sum += n
		}
		return sum
	}
}

func floatValue(value any) (float64, bool) {
	switch v := value.(type) {
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint8:
		return float64(v), true
	case uint16:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func isZeroNumeric(value any) bool {
	number, ok := floatValue(value)
	if !ok {
		return false
	}
	return number == 0
}
