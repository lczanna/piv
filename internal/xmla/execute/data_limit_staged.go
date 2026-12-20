// Staged Data Limit executors: orchestrate the per-depth, per-parent, and
// cross-axis SQL stages that materialize a capped visible window without
// returning the full leaf result.
package execute

import (
	"strings"

	"piv/internal/mdx"
	"piv/internal/model"
	sqlbackend "piv/internal/sql"
)

func tryExecutePrelimitedVisibleAxisSQL(
	backend sqlbackend.Backend,
	cube *model.CubeConfig,
	translated *sqlbackend.TranslatedQuery,
	plan LayoutPlan,
	query *mdx.MdxQuery,
	renderOpts renderOptions,
) (renderResultSource, bool, sqlbackend.QueryProfile, error) {
	limit, active := dataLimitActiveLimit(query, renderOpts)
	if backend == nil || translated == nil || !active {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	if !envBool("PIV_DATA_LIMIT_SQL_PUSH", true) {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	request, ok := resolvePrelimitedAxisRequest(cube, translated, plan, query, renderOpts)
	if !ok {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	limit, _ = dataLimitActiveLimitForAxis(query, renderOpts, request.axis, len(request.otherAliases) > 0)
	if envBool("PIV_DATA_LIMIT_SQL_STAGED", true) {
		runner := &stagedPrelimitRunner{backend: backend, cachePrefix: cubeSourceSignature(cube), drill: renderOpts.drill, ctx: renderOpts.Context}
		if source, handled, profile, err := runner.tryStagedWindow(cube, translated, request, limit); handled || err != nil {
			return source, handled, profile, err
		}
		// A supported single-field query that fits proceeds directly
		// to the regular layout. The old fallback groups the same file
		// again to find a cap we already checked.
		if len(request.otherAliases) == 0 && runner.axisFits {
			return nil, false, sqlbackend.QueryProfile{}, nil
		}
		// Cardinalities can be unavailable on first open. A row axis that
		// fits says nothing about the size of the column axis (and vice versa).
		if len(request.otherAliases) > 0 {
			axis := visibleAxisLimitAxis0
			if request.axis == axis {
				axis = visibleAxisLimitAxis1
			}
			if other, ok := buildPrelimitedAxisRequestCandidate(plan, translated, query, axis); ok {
				otherLimit, _ := dataLimitActiveLimitForAxis(query, renderOpts, axis, true)
				return tryExecuteStagedPrelimitedVisibleAxisSQL(backend, cube, translated, other, otherLimit)
			}
		}
	}
	// The legacy window below wraps the full translated GROUPING SETS payload
	// and is only meaningful when the request covers every dimension in that
	// payload. Cross-axis layouts are served by the staged cross-axis builder
	// above; when it declines they must fall back to the generic layout (which
	// caps visible tuples in memory), not to a single-axis window that would
	// emit duplicate members from the multi-dimension payload.
	if len(request.otherAliases) > 0 {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	if len(request.measureAliases) != 1 || !dataLimitAllMeasuresCanSubtract(request.measureAliases, translated) {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	measureAlias := request.measureAliases[0]

	sqlText := buildPrelimitedVisibleAxisSQL(translated.SQL, request.aliases, measureAlias, limit)
	payload, err := backend.ExecuteArrow(sqlText)
	if err != nil {
		return nil, true, sqlbackend.QueryProfile{}, err
	}
	source := buildPrelimitedAxisSourceFromPayload(payload, request.axis, request.dims, request.aliases, measureAlias)
	if source == nil || source.RowCount() == 0 || !source.limit.applied() {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	return source, true, sqlbackend.QueryProfile{}, nil
}

func tryBuildPrelimitedVisibleAxisSourceFromPayload(
	payload *sqlbackend.ColumnarResult,
	translated *sqlbackend.TranslatedQuery,
	plan LayoutPlan,
	query *mdx.MdxQuery,
	renderOpts renderOptions,
) (renderResultSource, bool) {
	if payload == nil || payload.RowCount() == 0 {
		return nil, false
	}
	request, ok := resolvePrelimitedAxisRequest(nil, translated, plan, query, renderOpts)
	if !ok {
		return nil, false
	}
	// The leaf payload is grouped over every layout dimension; deriving a
	// single-axis window from it is only sound when the request covers all of
	// them. Cross-axis layouts keep the generic in-memory cap.
	if len(request.otherAliases) > 0 {
		return nil, false
	}
	if !dataLimitAllMeasuresCanSubtract(request.measureAliases, translated) {
		return nil, false
	}
	limit, active := dataLimitActiveLimit(query, renderOpts)
	if !active {
		return nil, false
	}
	source := buildPrelimitedAxisSourceFromLeafPayload(payload, translated, request, limit)
	if source == nil || source.RowCount() == 0 || !source.limit.applied() {
		return nil, false
	}
	return source, true
}

func resolvePrelimitedAxisRequest(
	cube *model.CubeConfig,
	translated *sqlbackend.TranslatedQuery,
	plan LayoutPlan,
	query *mdx.MdxQuery,
	renderOpts renderOptions,
) (prelimitedAxisRequest, bool) {
	if translated == nil {
		return prelimitedAxisRequest{}, false
	}
	if _, active := dataLimitActiveLimit(query, renderOpts); !active {
		return prelimitedAxisRequest{}, false
	}
	if len(plan.MeasureAliases) == 0 || len(plan.ColumnLevels)+len(plan.RowLevels) == 0 {
		return prelimitedAxisRequest{}, false
	}
	if !dataLimitSQLSupportsMeasures(plan.MeasureAliases, translated) {
		return prelimitedAxisRequest{}, false
	}

	rowRequest, rowOK := buildPrelimitedAxisRequestCandidate(plan, translated, query, visibleAxisLimitAxis1)
	colRequest, colOK := buildPrelimitedAxisRequestCandidate(plan, translated, query, visibleAxisLimitAxis0)
	if rowOK && colOK {
		if preferColumnPrelimitedAxis(cube, translated, rowRequest, colRequest) {
			return colRequest, true
		}
		return rowRequest, true
	}
	if rowOK {
		return rowRequest, true
	}
	if colOK {
		return colRequest, true
	}
	return prelimitedAxisRequest{}, false
}

func buildPrelimitedAxisRequestCandidate(
	plan LayoutPlan,
	translated *sqlbackend.TranslatedQuery,
	query *mdx.MdxQuery,
	axis visibleAxisLimitKind,
) (prelimitedAxisRequest, bool) {
	request := prelimitedAxisRequest{axis: axis, measureAliases: append([]string(nil), plan.MeasureAliases...)}
	switch axis {
	case visibleAxisLimitAxis1:
		if len(plan.RowLevels) == 0 {
			return prelimitedAxisRequest{}, false
		}
		request.dims = zipDimDefs(plan.RowLevels, plan.RowDims)
		request.aliases = append([]string(nil), translated.RowDimensions...)
		request.targetAxis = axisExpression(query, true)
		if len(plan.ColumnLevels) > 0 {
			request.otherDims = zipDimDefs(plan.ColumnLevels, plan.ColumnDims)
			request.otherAliases = append([]string(nil), translated.ColumnDimensions...)
		}
	case visibleAxisLimitAxis0:
		if len(plan.ColumnLevels) == 0 {
			return prelimitedAxisRequest{}, false
		}
		request.dims = zipDimDefs(plan.ColumnLevels, plan.ColumnDims)
		request.aliases = append([]string(nil), translated.ColumnDimensions...)
		request.targetAxis = axisExpression(query, false)
		if len(plan.RowLevels) > 0 {
			request.otherDims = zipDimDefs(plan.RowLevels, plan.RowDims)
			request.otherAliases = append([]string(nil), translated.RowDimensions...)
		}
	default:
		return prelimitedAxisRequest{}, false
	}
	if len(request.dims) == 0 || len(request.aliases) != len(request.dims) {
		return prelimitedAxisRequest{}, false
	}
	if len(request.otherAliases) != len(request.otherDims) {
		return prelimitedAxisRequest{}, false
	}
	analysis := analyzeAxisExpression(request.targetAxis)
	if analysis.hasMeasures || (!analysis.hasDrill && len(collectDrilldownLevels(axisExpressionValue(request.targetAxis))) == 0) {
		return prelimitedAxisRequest{}, false
	}
	if request.axis == visibleAxisLimitAxis1 {
		if groups := rowDimGroupsForAxis(request.targetAxis, request.dims); len(groups) > 1 {
			return prelimitedAxisRequest{}, false
		}
	}
	if len(request.aliases) > 6 {
		return prelimitedAxisRequest{}, false
	}
	return request, true
}

func preferColumnPrelimitedAxis(cube *model.CubeConfig, translated *sqlbackend.TranslatedQuery, rowRequest prelimitedAxisRequest, colRequest prelimitedAxisRequest) bool {
	rowCount, rowOK := stagedMetadataDepthCount(cube, translated, rowRequest.aliases)
	colCount, colOK := stagedMetadataDepthCount(cube, translated, colRequest.aliases)
	if colOK && (!rowOK || colCount.Count > rowCount.Count) {
		return true
	}
	return false
}

func dataLimitSQLSupportsMeasure(measureAlias string, translated *sqlbackend.TranslatedQuery) bool {
	kind := strings.ToLower(strings.TrimSpace(measureAggregationKind(measureAlias, translated)))
	switch kind {
	case "", "count", "sum", "avg", "average", "min", "max", "distinctcount":
		return true
	default:
		return false
	}
}

func dataLimitSQLSupportsMeasures(measureAliases []string, translated *sqlbackend.TranslatedQuery) bool {
	if len(measureAliases) == 0 {
		return false
	}
	for _, alias := range measureAliases {
		if !dataLimitSQLSupportsMeasure(alias, translated) {
			return false
		}
	}
	return true
}

// An upper bound is sufficient to skip ranking when every key fits. It
// must never be stored as a level count or used to compute Others.
func previewFieldFits(backend sqlbackend.Backend, cube *model.CubeConfig, translated *sqlbackend.TranslatedQuery, alias string, limit int) bool {
	if stagedFieldFits(cube, translated, alias, limit) {
		return true
	}
	hints, ok := backend.(interface {
		PreviewGroupBound(table, generation, column string) (int64, bool)
	})
	expr := translated.DimensionSQL[alias]
	column := simpleQuotedColumnName(expr)
	if !ok || column == "" || qIdent(column) != expr {
		return false
	}
	n, valid := hints.PreviewGroupBound(translated.SourceSQL, cubeSourceGeneration(cube), column)
	return valid && n > 0 && n <= int64(limit)
}

func sharedGroupWindow(cube *model.CubeConfig, request prelimitedAxisRequest, limit int) bool {
	if len(request.aliases) != 1 || limit <= 0 || limit > 10000 || cubeSourceGeneration(cube) == "" || !envBool("PIV_DATA_LIMIT_SHARED_GROUPS", true) {
		return false
	}
	if strings.EqualFold(request.aliases[0], dataLimitSQLCountColumn) {
		return false
	}
	for _, name := range request.measureAliases {
		if strings.EqualFold(name, dataLimitSQLCountColumn) {
			return false
		}
	}
	return true
}

func tryExecuteStagedPrelimitedVisibleAxisSQL(
	backend sqlbackend.Backend,
	cube *model.CubeConfig,
	translated *sqlbackend.TranslatedQuery,
	request prelimitedAxisRequest,
	limit int,
) (renderResultSource, bool, sqlbackend.QueryProfile, error) {
	runner := &stagedPrelimitRunner{backend: backend, cachePrefix: cubeSourceSignature(cube)}
	return runner.tryStagedWindow(cube, translated, request, limit)
}

func (runner *stagedPrelimitRunner) tryStagedWindow(cube *model.CubeConfig, translated *sqlbackend.TranslatedQuery, request prelimitedAxisRequest, limit int) (renderResultSource, bool, sqlbackend.QueryProfile, error) {
	if runner.backend == nil || translated == nil || limit <= 0 || len(request.aliases) == 0 {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	if !translatedSupportsStagedPrelimit(translated, request.aliases, request.measureAliases) {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}

	if len(request.otherAliases) > 0 {
		return tryExecuteStagedCrossAxisPrelimitedVisibleAxisSQL(runner, cube, translated, request, limit)
	}
	dimCount := len(request.aliases)
	var firstCount stagedLevelCount
	var firstRows *sqlbackend.ColumnarResult
	single := sharedGroupWindow(cube, request, limit)
	if single {
		// Do not compute a total for a staged window that will be discarded.
		if limit > 2 && previewFieldFits(runner.backend, cube, translated, request.aliases[0], limit-2) {
			runner.axisFits = true
			return nil, false, sqlbackend.QueryProfile{}, nil
		}
		var err error
		firstCount, firstRows, err = firstLevelWindow(runner, cube, translated, request, limit)
		if err != nil {
			return nil, true, runner.profileWithRows(0), err
		}
		if firstCount.Count <= limit {
			runner.axisFits = firstCount.Exact && firstCount.Count+1 < limit
			return nil, false, sqlbackend.QueryProfile{}, nil
		}
	}
	totalValues, totalOK, err := executeStagedTotalValues(runner, translated, request.measureAliases)
	if err != nil {
		return nil, true, runner.profileWithRows(0), err
	}
	if !totalOK {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	if source, ok := buildStagedMetadataCountPrelimitedAxisSource(cube, translated, request, limit, totalValues); ok {
		return source, true, runner.profileWithRows(source.RowCount()), nil
	}

	drillRows, leaves := runner.drillWindow(cube, translated, request, limit)
	counts := make([]int, dimCount+1)
	counts[0] = 1
	fullCount := 1
	fullCountExact := true
	for depth := 1; depth <= dimCount; depth++ {
		count := firstCount
		if drillRows != nil {
			count = stagedLevelCount{Count: leaves, Exact: true}
			if depth == 1 {
				count.Count = drillRows[0].RowCount()
			}
		} else if !single {
			var err error
			count, err = executeStagedDepthCount(runner, cube, translated, request.aliases[:depth])
			if err != nil {
				return nil, true, runner.profileWithRows(0), err
			}
		}
		counts[depth] = count.Count
		fullCount += count.Count
		if !count.Exact {
			fullCountExact = false
		}
	}
	overflowDepth := -1
	for depth, count := range counts {
		if depth == 0 {
			continue
		}
		if count > limit {
			overflowDepth = depth
			break
		}
	}
	if overflowDepth < 0 {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	if dimCount > 1 && dataLimitAllMeasuresCanSubtract(request.measureAliases, translated) {
		if source, handled, profile, err := tryExecuteStagedPerParentPrelimitedVisibleAxisSQL(runner, translated, request, limit, totalValues, counts, fullCount, drillRows); handled {
			return source, handled, profile, err
		}
	}
	takeAtOverflow := limit
	if takeAtOverflow < 0 {
		takeAtOverflow = 0
	}
	if counts[overflowDepth] < takeAtOverflow {
		takeAtOverflow = counts[overflowDepth]
	}
	used := 0
	for depth := 0; depth < overflowDepth; depth++ {
		used += counts[depth]
	}
	used += takeAtOverflow
	if fullCount <= used {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}

	capacity := used + 1
	rows := make([]sqlbackend.Row, 0, capacity)
	stringRows := make([]map[string]string, 0, capacity)
	tuples := make([]axisRenderTuple, 0, capacity)
	valuesByAlias := newPrelimitedValuesMap(request.measureAliases, capacity)
	leafCount := counts[dimCount]
	visibleCount := 0
	visibleOverflowSums := map[string]float64{}
	visibleOverflowSumValid := map[string]bool{}
	for _, alias := range request.measureAliases {
		visibleOverflowSumValid[alias] = dataLimitMeasureCanSubtract(alias, translated)
	}
	var overflowPayload *sqlbackend.ColumnarResult

	appendEntry := func(depth int, key []string, measureValues map[string]any, hiddenCount int, isOthers bool) {
		appendPrelimitedAxisEntry(&rows, &stringRows, &tuples, valuesByAlias, request.dims, request.aliases, request.measureAliases, key, measureValues, leafCount, hiddenCount, fullCountExact, isOthers)
		if !isOthers {
			visibleCount++
		}
		if !isOthers && depth == overflowDepth {
			for _, alias := range request.measureAliases {
				if !visibleOverflowSumValid[alias] {
					continue
				}
				value := measureValues[alias]
				if n, ok := additiveSubtractionValue(value, alias, translated); ok {
					visibleOverflowSums[alias] += n
				} else {
					visibleOverflowSumValid[alias] = false
				}
			}
		}
	}

	for depth := 0; depth <= dimCount; depth++ {
		switch {
		case depth == 0:
			appendEntry(depth, noneSuffix(dimCount), totalValues, 0, false)
		case depth < overflowDepth:
			payload, err := executeStagedDepthRows(runner, translated, request.aliases, depth, 0, request.measureAliases)
			if err != nil {
				return nil, true, runner.profileWithRows(len(rows)), err
			}
			if err := appendStagedDepthRows(payload, request, depth, counts[depth], appendEntry); err != nil {
				return nil, true, runner.profileWithRows(len(rows)), err
			}
		case depth == overflowDepth:
			fetchLimit := takeAtOverflow + 1
			if fetchLimit < 1 {
				fetchLimit = 1
			}
			payload := firstRows
			if payload == nil {
				var err error
				payload, err = executeStagedDepthRows(runner, translated, request.aliases, depth, fetchLimit, request.measureAliases)
				if err != nil {
					return nil, true, runner.profileWithRows(len(rows)), err
				}
			}
			overflowPayload = payload
			if err := appendStagedDepthRows(payload, request, depth, takeAtOverflow, appendEntry); err != nil {
				return nil, true, runner.profileWithRows(len(rows)), err
			}
		}
		if depth >= overflowDepth {
			break
		}
	}

	hiddenCount := fullCount - visibleCount
	if hiddenCount <= 0 {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	firstHiddenKey := noneSuffix(dimCount)
	if overflowDepth > 0 {
		payload := overflowPayload
		if payload == nil {
			var err error
			payload, err = executeStagedDepthRows(runner, translated, request.aliases, overflowDepth, takeAtOverflow+1, request.measureAliases)
			if err != nil {
				return nil, true, runner.profileWithRows(len(rows)), err
			}
		}
		if payload != nil && payload.RowCount() > takeAtOverflow {
			firstHiddenKey = stagedDepthKey(payload, request.aliases, takeAtOverflow, overflowDepth)
		} else if payload != nil && payload.RowCount() > 0 {
			firstHiddenKey = stagedDepthKey(payload, request.aliases, payload.RowCount()-1, overflowDepth)
		}
	}
	othersValues := map[string]any{}
	hiddenValues := map[string]any(nil)
	if stagedHiddenAggregateRequired(request.measureAliases, translated) {
		var err error
		var hiddenSQL string
		if single {
			hiddenSQL = stagedHiddenFromVisibleSQL(runner.backend, translated, request, overflowPayload, takeAtOverflow)
		}
		if hiddenSQL == "" {
			hiddenSQL = buildStagedHiddenValuesSQL(translated, request.aliases, overflowDepth, takeAtOverflow, request.measureAliases)
		}
		hiddenValues, err = executeStagedHiddenValues(runner, hiddenSQL, request.measureAliases)
		if err != nil {
			return nil, true, runner.profileWithRows(len(rows)), err
		}
	}
	for _, alias := range request.measureAliases {
		if visibleOverflowSumValid[alias] {
			othersValues[alias] = subtractAggregateValue(totalValues[alias], visibleOverflowSums[alias])
		} else if hiddenValues != nil {
			othersValues[alias] = hiddenValues[alias]
		} else {
			othersValues[alias] = nil
		}
	}
	appendEntry(overflowDepth, firstHiddenKey, othersValues, hiddenCount, true)

	source := &prelimitedAxisRenderSource{
		axis:           request.axis,
		aliases:        append([]string(nil), request.aliases...),
		measureAliases: append([]string(nil), request.measureAliases...),
		tuples:         tuples,
		valuesByAlias:  clonePrelimitedValuesMap(valuesByAlias),
		rows:           rows,
		stringRows:     stringRows,
		limit: visibleAxisLimit{
			axis:         request.axis,
			visibleCount: visibleCount,
			hiddenCount:  hiddenCount,
		},
	}
	return source, true, runner.profileWithRows(source.RowCount()), nil
}

type stagedCrossAxisTupleRow struct {
	order  int
	depth  int
	values []string
}

func tryExecuteStagedCrossAxisPrelimitedVisibleAxisSQL(
	runner *stagedPrelimitRunner,
	cube *model.CubeConfig,
	translated *sqlbackend.TranslatedQuery,
	request prelimitedAxisRequest,
	limit int,
) (renderResultSource, bool, sqlbackend.QueryProfile, error) {
	if runner == nil || runner.backend == nil || translated == nil || len(request.otherAliases) == 0 {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	allAliases := append(append([]string(nil), request.aliases...), request.otherAliases...)
	if !translatedSupportsStagedPrelimit(translated, allAliases, request.measureAliases) {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}

	axisOnly := request
	axisOnly.otherDims = nil
	axisOnly.otherAliases = nil
	axisSource, handled, axisProfile, err := tryExecuteStagedPrelimitedVisibleAxisSQL(runner.backend, cube, translated, axisOnly, limit)
	if err != nil || !handled {
		return axisSource, handled, axisProfile, err
	}
	runner.profile.SQLElapsed += axisProfile.SQLElapsed
	runner.profile.FetchElapsed += axisProfile.FetchElapsed
	axisPrelimited, ok := axisSource.(*prelimitedAxisRenderSource)
	if !ok || axisPrelimited == nil || !axisPrelimited.limit.applied() {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	visibleRows, othersRows, ok := stagedCrossAxisTupleRows(axisPrelimited, len(request.aliases))
	if !ok || len(othersRows) == 0 || len(visibleRows) == 0 {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}

	sqlText := buildStagedCrossAxisPrelimitedValuesSQL(translated, request, visibleRows, othersRows)
	payload, err := runner.executeArrow(sqlText)
	if err != nil {
		return nil, true, runner.profileWithRows(0), err
	}
	source := buildPrelimitedCrossAxisSourceFromPayload(payload, axisPrelimited, request)
	if source == nil || source.RowCount() == 0 {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	return source, true, runner.profileWithRows(source.RowCount()), nil
}

func stagedCrossAxisTupleRows(source *prelimitedAxisRenderSource, aliasCount int) ([]stagedCrossAxisTupleRow, []stagedCrossAxisTupleRow, bool) {
	if source == nil || aliasCount <= 0 || len(source.tuples) == 0 || !source.limit.applied() {
		return nil, nil, false
	}
	visibleRows := make([]stagedCrossAxisTupleRow, 0, source.limit.visibleCount)
	othersRows := []stagedCrossAxisTupleRow{}
	for tupleIdx, tuple := range source.tuples {
		values := normalizeContextTuple(tuple.DimValues, aliasCount)
		depth := tupleContextDepth(values, aliasCount)
		row := stagedCrossAxisTupleRow{
			order:  tupleIdx,
			depth:  depth,
			values: values,
		}
		if axisTupleIsDataLimitOthers(tuple) {
			if depth <= 0 {
				return nil, nil, false
			}
			othersRows = append(othersRows, row)
			continue
		}
		visibleRows = append(visibleRows, row)
	}
	if len(visibleRows) != source.limit.visibleCount || len(othersRows) == 0 {
		return nil, nil, false
	}
	return visibleRows, othersRows, true
}

func axisTupleIsDataLimitOthers(tuple axisRenderTuple) bool {
	for _, member := range tuple.Members {
		if strings.HasPrefix(strings.TrimSpace(member.Caption), "Others (") {
			return true
		}
	}
	for _, value := range tuple.DimValues {
		if strings.HasPrefix(strings.TrimSpace(value), "Others (") {
			return true
		}
	}
	return false
}

func buildPrelimitedCrossAxisSourceFromPayload(payload *sqlbackend.ColumnarResult, axisSource *prelimitedAxisRenderSource, request prelimitedAxisRequest) *prelimitedCrossAxisRenderSource {
	if payload == nil || payload.RowCount() == 0 || axisSource == nil {
		return nil
	}
	rows := make([]sqlbackend.Row, 0, payload.RowCount())
	stringRows := make([]map[string]string, 0, payload.RowCount())
	rowTotals := make([]bool, 0, payload.RowCount())
	for rowIdx := 0; rowIdx < payload.RowCount(); rowIdx++ {
		row := sqlbackend.Row{}
		stringRow := map[string]string{}
		for _, alias := range request.aliases {
			value, _ := payload.Value(rowIdx, alias)
			override, _ := payload.Value(rowIdx, dataLimitSQLStringColumn(alias))
			overrideText := stringifyValue(override)
			if overrideText != "" {
				if value == nil {
					row[alias] = overrideText
				} else {
					row[alias] = value
				}
				stringRow[alias] = overrideText
				continue
			}
			if value == nil {
				row[alias] = nil
				stringRow[alias] = tupleNilSentinel
				continue
			}
			row[alias] = value
			stringValue := stringifyValue(value)
			if stringValue == "" {
				stringValue = tupleNilSentinel
			}
			stringRow[alias] = stringValue
		}
		for _, alias := range request.otherAliases {
			value, _ := payload.Value(rowIdx, alias)
			override, _ := payload.Value(rowIdx, dataLimitSQLStringColumn(alias))
			overrideText := stringifyValue(override)
			if overrideText != "" {
				if value == nil {
					row[alias] = overrideText
				} else {
					row[alias] = value
				}
				stringRow[alias] = overrideText
				continue
			}
			if value == nil {
				row[alias] = nil
				stringRow[alias] = tupleNilSentinel
				continue
			}
			row[alias] = value
			stringValue := stringifyValue(value)
			if stringValue == "" {
				stringValue = tupleNilSentinel
			}
			stringRow[alias] = stringValue
		}
		for _, alias := range request.measureAliases {
			value, _ := payload.Value(rowIdx, alias)
			row[alias] = value
			stringRow[alias] = stringifyValue(value)
		}
		rows = append(rows, row)
		stringRows = append(stringRows, stringRow)
		rowTotals = append(rowTotals, boolColumnValue(payload, rowIdx, dataLimitSQLRowTotalColumn))
	}
	base := &prelimitedAxisRenderSource{
		axis:           axisSource.axis,
		valuesByAlias:  axisSource.valuesByAlias,
		aliases:        append([]string(nil), axisSource.aliases...),
		measureAliases: append([]string(nil), axisSource.measureAliases...),
		tuples:         append([]axisRenderTuple(nil), axisSource.tuples...),
		rows:           rows,
		stringRows:     stringRows,
		limit:          axisSource.limit,
	}
	return &prelimitedCrossAxisRenderSource{
		prelimitedAxisRenderSource: base,
		otherAliases:               append([]string(nil), request.otherAliases...),
		rowTotals:                  rowTotals,
	}
}

type stagedPerParentEntry struct {
	depth      int
	key        []string
	values     map[string]any
	childCount int
}

type stagedPerParentParentState struct {
	children        []*stagedPerParentEntry
	firstHidden     *stagedPerParentEntry
	childCount      int
	visibleSums     map[string]float64
	visibleSumsOK   map[string]bool
	parentValues    map[string]any
	parentValuesSet bool
}

func tryExecuteStagedPerParentPrelimitedVisibleAxisSQL(
	runner *stagedPrelimitRunner,
	translated *sqlbackend.TranslatedQuery,
	request prelimitedAxisRequest,
	limit int,
	totalValues map[string]any,
	counts []int,
	fullCount int,
	prefetched []*sqlbackend.ColumnarResult,
) (renderResultSource, bool, sqlbackend.QueryProfile, error) {
	if runner == nil || translated == nil || limit <= 0 || len(request.aliases) <= 1 || len(counts) != len(request.aliases)+1 {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	dimCount := len(request.aliases)
	if counts[dimCount] <= limit {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}

	leafCount := counts[dimCount]
	byDepth := make([]map[string]*stagedPerParentParentState, dimCount+1)
	limitByDepth := make([]int, dimCount+1)
	var parentKeys [][]any
	for depth := 1; depth <= dimCount; depth++ {
		byDepth[depth] = map[string]*stagedPerParentParentState{}
		depthLimit := stagedPerParentDepthVisibleLimit(depth, limit, len(parentKeys))
		limitByDepth[depth] = depthLimit
		var payload *sqlbackend.ColumnarResult
		if depth <= len(prefetched) {
			payload = prefetched[depth-1]
		} else {
			var err error
			payload, err = executeStagedPerParentDepthRows(runner, translated, request.aliases, depth, depthLimit, request.measureAliases, parentKeys)
			if err != nil {
				return nil, true, runner.profileWithRows(0), err
			}
		}
		if payload == nil || payload.RowCount() == 0 {
			parentKeys = nil
			continue
		}
		nextParentKeys := make([][]any, 0, min(payload.RowCount(), depthLimit))
		for rowIdx := 0; rowIdx < payload.RowCount(); rowIdx++ {
			key := stagedDepthKey(payload, request.aliases, rowIdx, depth)
			parentKey := stagedPrefixMapKey(key, depth-1)
			state := byDepth[depth][parentKey]
			if state == nil {
				state = newStagedPerParentParentState(request.measureAliases)
				byDepth[depth][parentKey] = state
			}
			childCount := intColumnValue(payload, rowIdx, dataLimitSQLChildCountColumn)
			if childCount > state.childCount {
				state.childCount = childCount
			}
			values := map[string]any{}
			for _, alias := range request.measureAliases {
				value, _ := payload.Value(rowIdx, alias)
				values[alias] = value
			}
			entry := &stagedPerParentEntry{
				depth:      depth,
				key:        key,
				values:     values,
				childCount: childCount,
			}
			rank := intColumnValue(payload, rowIdx, dataLimitSQLRankColumn)
			switch {
			case rank <= depthLimit:
				state.children = append(state.children, entry)
				stagedPerParentAddVisibleSums(state, request.measureAliases, translated, values)
				if depth < dimCount {
					nextParentKeys = append(nextParentKeys, stagedDepthRawKey(payload, request.aliases, rowIdx, depth))
				}
			case state.firstHidden == nil:
				state.firstHidden = entry
			}
		}
		parentKeys = nextParentKeys
	}

	capacityHint := min(fullCount+1, max(limit*dimCount+dimCount+1, 1))
	if len(prefetched) == 2 {
		capacityHint = 1 + prefetched[0].RowCount() + prefetched[1].RowCount()
	}
	rows := make([]sqlbackend.Row, 0, capacityHint)
	tuples := make([]axisRenderTuple, 0, capacityHint)
	valuesByAlias := newPrelimitedValuesMap(request.measureAliases, capacityHint)
	visibleCount := 0

	appendEntry := func(entry *stagedPerParentEntry, hiddenCount int, isOthers bool) {
		// The entry owns its measure map. Reuse it as the data row and
		// defer conversion to strings until a renderer needs that form.
		tuple := makeEarlyLimitDimensionTuple(request.dims, entry.key, leafCount)
		if isOthers {
			tuple = makeDataLimitOthersTuple([]axisRenderTuple{tuple}, 0, dataLimitOthersCaption(hiddenCount))
		}
		tuples = append(tuples, tuple)
		row := sqlbackend.Row(entry.values)
		for i, alias := range request.aliases {
			if _, exists := row[alias]; exists {
				continue
			}
			row[alias] = nil
			if i < len(tuple.DimValues) && tuple.DimValues[i] != "" && tuple.DimValues[i] != tupleNilSentinel {
				row[alias] = tuple.DimValues[i]
			}
		}
		rows = append(rows, row)
		for _, alias := range request.measureAliases {
			valuesByAlias[alias] = append(valuesByAlias[alias], row[alias])
		}
		if !isOthers {
			visibleCount++
		}
	}
	rootEntry := &stagedPerParentEntry{
		depth:  0,
		key:    noneSuffix(dimCount),
		values: totalValues,
	}
	appendEntry(rootEntry, 0, false)

	var emitChildren func(parentPrefix []string, depth int, parentValues map[string]any)
	emitChildren = func(parentPrefix []string, depth int, parentValues map[string]any) {
		if depth > dimCount {
			return
		}
		state := byDepth[depth][stagedSliceMapKey(parentPrefix)]
		if state == nil {
			return
		}
		state.parentValues = parentValues
		state.parentValuesSet = true
		for _, child := range state.children {
			appendEntry(child, 0, false)
			emitChildren(child.key[:min(depth, len(child.key))], depth+1, child.values)
		}
		depthLimit := limitByDepth[depth]
		if state.firstHidden == nil || state.childCount <= depthLimit {
			return
		}
		hiddenValues, ok := stagedPerParentHiddenValues(state, request.measureAliases)
		if !ok {
			return
		}
		others := &stagedPerParentEntry{
			depth:  depth,
			key:    state.firstHidden.key,
			values: hiddenValues,
		}
		appendEntry(others, state.childCount-depthLimit, true)
	}
	emitChildren(nil, 1, totalValues)

	hiddenCount := fullCount - visibleCount
	if hiddenCount <= 0 || len(rows) == 0 {
		return nil, false, sqlbackend.QueryProfile{}, nil
	}
	source := &prelimitedAxisRenderSource{
		axis:           request.axis,
		aliases:        append([]string(nil), request.aliases...),
		measureAliases: append([]string(nil), request.measureAliases...),
		tuples:         tuples,
		valuesByAlias:  valuesByAlias,
		rows:           rows,
		limit: visibleAxisLimit{
			axis:         request.axis,
			visibleCount: visibleCount,
			hiddenCount:  hiddenCount,
		},
	}
	return source, true, runner.profileWithRows(source.RowCount()), nil
}

func newStagedPerParentParentState(measureAliases []string) *stagedPerParentParentState {
	state := &stagedPerParentParentState{
		visibleSums:   map[string]float64{},
		visibleSumsOK: map[string]bool{},
	}
	for _, alias := range measureAliases {
		state.visibleSumsOK[alias] = true
	}
	return state
}

func stagedPerParentAddVisibleSums(state *stagedPerParentParentState, measureAliases []string, translated *sqlbackend.TranslatedQuery, values map[string]any) {
	if state == nil {
		return
	}
	for _, alias := range measureAliases {
		if !state.visibleSumsOK[alias] {
			continue
		}
		value, ok := additiveSubtractionValue(values[alias], alias, translated)
		if !ok {
			state.visibleSumsOK[alias] = false
			continue
		}
		state.visibleSums[alias] += value
	}
}

func stagedPerParentHiddenValues(state *stagedPerParentParentState, measureAliases []string) (map[string]any, bool) {
	if state == nil || !state.parentValuesSet {
		return nil, false
	}
	values := make(map[string]any, len(measureAliases))
	for _, alias := range measureAliases {
		if !state.visibleSumsOK[alias] {
			return nil, false
		}
		values[alias] = subtractAggregateValue(state.parentValues[alias], state.visibleSums[alias])
	}
	return values, true
}

func stagedPrefixMapKey(key []string, depth int) string {
	if depth <= 0 {
		return ""
	}
	depth = min(depth, len(key))
	return stagedSliceMapKey(key[:depth])
}

func stagedSliceMapKey(values []string) string {
	if len(values) == 0 {
		return ""
	}
	var b strings.Builder
	for idx, value := range values {
		if idx > 0 {
			b.WriteByte('\x1f')
		}
		b.WriteString(value)
	}
	return b.String()
}
