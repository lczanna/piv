// Staged Data Limit query execution: the runner, per-stage query wrappers,
// and measure aggregation predicates.
package execute

import (
	"strings"
	"time"

	"piv/internal/model"
	sqlbackend "piv/internal/sql"
)

func (r *stagedPrelimitRunner) executeArrow(sqlText string) (*sqlbackend.ColumnarResult, error) {
	return r.executeArrowWith(sqlText, r.queryArrow)
}

func (r *stagedPrelimitRunner) queryArrow(sqlText string) (*sqlbackend.ColumnarResult, error) {
	if r.ctx != nil && r.ctx.Err() != nil {
		return nil, r.ctx.Err()
	}
	if r.speculative {
		return r.drill.source.ExecuteArrowContext(r.ctx, sqlText)
	}
	return r.backend.ExecuteArrow(sqlText)
}

func (r *stagedPrelimitRunner) executeArrowWith(sqlText string, query func(string) (*sqlbackend.ColumnarResult, error)) (*sqlbackend.ColumnarResult, error) {
	started := time.Now()
	cacheKey := stagedQueryResultCacheKey(r.cachePrefix, sqlText)
	if payload, ok := stagedQueryResultCacheGet(cacheKey); ok {
		if payload != nil {
			r.profile.Rows += payload.RowCount()
		}
		elapsed := time.Since(started)
		if elapsed <= 0 {
			elapsed = time.Microsecond
		}
		r.profile.FetchElapsed += elapsed
		r.profile.Columnar = true
		return payload, nil
	}
	payload, err := query(sqlText)
	elapsed := time.Since(started)
	r.profile.SQLElapsed += elapsed
	if payload != nil {
		r.profile.Rows += payload.RowCount()
	}
	r.profile.Columnar = true
	if err == nil && !r.speculative {
		stagedQueryResultCacheSet(cacheKey, payload)
	}
	return payload, err
}

func (r *stagedPrelimitRunner) profileWithRows(rows int) sqlbackend.QueryProfile {
	if r == nil {
		return sqlbackend.QueryProfile{Rows: rows, Columnar: true}
	}
	profile := r.profile
	profile.Rows = rows
	profile.Columnar = true
	return profile
}

func translatedSupportsStagedPrelimit(translated *sqlbackend.TranslatedQuery, aliases []string, measureAliases []string) bool {
	if translated == nil || strings.TrimSpace(translated.SourceSQL) == "" || len(measureAliases) == 0 {
		return false
	}
	for _, measureAlias := range measureAliases {
		if strings.TrimSpace(measureAlias) == "" || strings.TrimSpace(translated.MeasureSQL[measureAlias]) == "" {
			return false
		}
	}
	for _, alias := range aliases {
		if strings.TrimSpace(translated.DimensionSQL[alias]) == "" {
			return false
		}
	}
	return true
}

func executeStagedTotalValues(runner *stagedPrelimitRunner, translated *sqlbackend.TranslatedQuery, measureAliases []string) (map[string]any, bool, error) {
	sqlText := buildStagedTotalSQL(translated, measureAliases)
	payload, err := runner.executeArrow(sqlText)
	if err != nil {
		return nil, false, err
	}
	if payload == nil || payload.RowCount() == 0 {
		return nil, false, nil
	}
	out := map[string]any{}
	for _, alias := range measureAliases {
		value, ok := payload.Value(0, alias)
		if !ok {
			return nil, false, nil
		}
		out[alias] = value
	}
	return out, true, nil
}

func lookupStagedDepthCount(cacheKey string, cube *model.CubeConfig, translated *sqlbackend.TranslatedQuery, aliases []string) (stagedLevelCount, bool) {
	if count, ok := stagedLevelCountCacheGet(cacheKey); ok {
		return count, true
	}
	if count, ok := stagedLevelCountDiskCacheGet(cube, cacheKey); ok {
		stagedLevelCountCacheSet(cacheKey, count)
		return count, true
	}
	if count, ok := stagedMetadataDepthCount(cube, translated, aliases); ok {
		stagedLevelCountCacheSet(cacheKey, count)
		stagedLevelCountDiskCacheSet(cube, cacheKey, count)
		return count, true
	}
	return stagedLevelCount{}, false
}

func executeStagedDepthCount(runner *stagedPrelimitRunner, cube *model.CubeConfig, translated *sqlbackend.TranslatedQuery, aliases []string) (stagedLevelCount, error) {
	cacheKey := stagedLevelCountCacheKey(cube, translated, aliases)
	if count, ok := lookupStagedDepthCount(cacheKey, cube, translated, aliases); ok {
		return count, nil
	}
	sqlText := buildStagedDepthCountSQL(translated, aliases)
	payload, err := runner.executeArrow(sqlText)
	if err != nil {
		return stagedLevelCount{}, err
	}
	if payload == nil || payload.RowCount() == 0 {
		return stagedLevelCount{Exact: true}, nil
	}
	count := stagedLevelCount{Count: intColumnValue(payload, 0, dataLimitSQLCountColumn), Exact: true}
	stagedLevelCountCacheSet(cacheKey, count)
	stagedLevelCountDiskCacheSet(cube, cacheKey, count)
	return count, nil
}

// For a cold, single-field file preview we need both the number of
// groups and the first visible window. If the count is known, leave
// ranking to the existing metadata, query cache and top-N fast paths.
func firstLevelWindow(runner *stagedPrelimitRunner, cube *model.CubeConfig, translated *sqlbackend.TranslatedQuery, request prelimitedAxisRequest, limit int) (stagedLevelCount, *sqlbackend.ColumnarResult, error) {
	key := stagedLevelCountCacheKey(cube, translated, request.aliases)
	if count, ok := lookupStagedDepthCount(key, cube, translated, request.aliases); ok {
		return count, nil, nil
	}
	fetch := promotedStagedDepthRowsFetchLimit(1, limit+1)
	query := stagedDepthSQL(translated, request.aliases, 1, fetch, request.measureAliases, true)
	payload, err := runner.executeArrow(query)
	if err != nil {
		return stagedLevelCount{}, nil, err
	}
	count := stagedLevelCount{Exact: true}
	if payload != nil && payload.RowCount() > 0 {
		count.Count = intColumnValue(payload, 0, dataLimitSQLCountColumn)
	}
	stagedLevelCountCacheSet(key, count)
	stagedLevelCountDiskCacheSet(cube, key, count)
	if count.Count > limit {
		// Later requests find the count separately. Let them also reuse
		// these same immutable rows, without re-running the grouping.
		plain := buildStagedDepthRowsSQL(translated, request.aliases, 1, fetch, request.measureAliases)
		stagedQueryResultCacheSet(stagedQueryResultCacheKey(runner.cachePrefix, plain), payload)
	}
	return count, payload, nil
}

func executeStagedDepthRows(runner *stagedPrelimitRunner, translated *sqlbackend.TranslatedQuery, allAliases []string, depth int, limit int, measureAliases []string) (*sqlbackend.ColumnarResult, error) {
	limit = promotedStagedDepthRowsFetchLimit(depth, limit)
	sqlText := buildStagedDepthRowsSQL(translated, allAliases, depth, limit, measureAliases)
	return runner.executeArrow(sqlText)
}

func executeStagedPerParentDepthRows(runner *stagedPrelimitRunner, translated *sqlbackend.TranslatedQuery, allAliases []string, depth int, limit int, measureAliases []string, parentKeys [][]any) (*sqlbackend.ColumnarResult, error) {
	limit = promotedStagedPerParentVisibleLimit(depth, limit)
	sqlText := buildStagedPerParentDepthRowsSQL(translated, allAliases, depth, limit, measureAliases, parentKeys)
	return runner.executeArrow(sqlText)
}

func executeStagedHiddenValues(runner *stagedPrelimitRunner, sqlText string, measureAliases []string) (map[string]any, error) {
	payload, err := runner.executeArrow(sqlText)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if payload == nil || payload.RowCount() == 0 {
		return out, nil
	}
	for _, alias := range measureAliases {
		value, _ := payload.Value(0, alias)
		out[alias] = value
	}
	return out, nil
}

func stagedHiddenAggregateRequired(measureAliases []string, translated *sqlbackend.TranslatedQuery) bool {
	for _, alias := range measureAliases {
		if !dataLimitMeasureCanSubtract(alias, translated) {
			return true
		}
	}
	return false
}

func dataLimitMeasureCanSubtract(measureAlias string, translated *sqlbackend.TranslatedQuery) bool {
	switch strings.ToLower(strings.TrimSpace(measureAggregationKind(measureAlias, translated))) {
	case "", "count", "sum":
		return true
	default:
		return false
	}
}

func dataLimitAllMeasuresCanSubtract(measureAliases []string, translated *sqlbackend.TranslatedQuery) bool {
	for _, alias := range measureAliases {
		if !dataLimitMeasureCanSubtract(alias, translated) {
			return false
		}
	}
	return len(measureAliases) > 0
}

func appendStagedDepthRows(
	payload *sqlbackend.ColumnarResult,
	request prelimitedAxisRequest,
	depth int,
	maxRows int,
	appendEntry func(depth int, key []string, values map[string]any, hiddenCount int, isOthers bool),
) error {
	if payload == nil || maxRows <= 0 {
		return nil
	}
	rowLimit := min(maxRows, payload.RowCount())
	for rowIdx := 0; rowIdx < rowLimit; rowIdx++ {
		key := stagedDepthKey(payload, request.aliases, rowIdx, depth)
		values := map[string]any{}
		for _, alias := range request.measureAliases {
			value, _ := payload.Value(rowIdx, alias)
			values[alias] = value
		}
		appendEntry(depth, key, values, 0, false)
	}
	return nil
}

func stagedDepthKey(payload *sqlbackend.ColumnarResult, aliases []string, rowIdx int, depth int) []string {
	key := make([]string, 0, len(aliases))
	for idx, alias := range aliases {
		value := tupleNilSentinel
		if idx < depth && payload != nil {
			raw, _ := payload.Value(rowIdx, alias)
			value = stringifyValue(raw)
			if value == "" {
				value = tupleNilSentinel
			}
		}
		key = append(key, value)
	}
	return key
}

func stagedDepthRawKey(payload *sqlbackend.ColumnarResult, aliases []string, rowIdx int, depth int) []any {
	depth = min(depth, len(aliases))
	key := make([]any, 0, depth)
	for idx := 0; idx < depth; idx++ {
		raw, _ := payload.Value(rowIdx, aliases[idx])
		key = append(key, raw)
	}
	return key
}
