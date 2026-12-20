package execute

import (
	"sort"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
)

// A single row field with its All member already has every leaf in the
// translated result. Ask for just the exact grand total. The next drill
// uses the same staged total SQL and can reuse it without another scan.
func fileParentCells(backend sql.Backend, t *sql.TranslatedQuery, cube *model.CubeConfig, query *mdx.MdxQuery,
	source renderResultSource, cols, rows []axisRenderTuple, parent string, measures []string, opts renderOptions) ([]any, bool) {
	info, ok := backend.(workbookSource)
	if !ok || t == nil || cube == nil || query == nil || t.PresenceMode || len(query.WithMeasures) != 0 ||
		len(query.Slicer) != 0 || t.WhereSQL != "" || t.HavingSQL != "" || len(t.RowDimensions) != 1 ||
		t.RowDimensions[0] != parent || len(t.ColumnDimensions) != 0 || source.RowCount() == 0 ||
		source.RowCount() > 10000 || len(rows) != source.RowCount()+1 || len(measures) == 0 ||
		len(cols) != len(measures) || !envBool("PIV_DRILL_REUSE_PARENT", true) {
		return nil, false
	}
	gen := cubeSourceGeneration(cube)
	key := simpleQuotedColumnName(t.DimensionSQL[parent])
	if key == "" || qIdent(key) != t.DimensionSQL[parent] || gen == "" {
		return nil, false
	}
	typ, _, records, ok := info.WorkbookColumn(t.SourceSQL, gen, key)
	if !ok {
		return nil, false
	}
	evaluator := MeasureContextEvaluator{cube: cube, translated: t}
	for j, col := range cols {
		alias := measures[j]
		def := t.MeasureDefinitions[alias]
		if col.MeasureAlias != alias || alias == "" || t.MeasureSQL[alias] == "" ||
			evaluator.aggExprForMeasure(alias) != t.MeasureSQL[alias] {
			return nil, false
		}
		if def.Agg == "count" && def.Column == "*" {
			continue
		}
		typ, _, _, ok := info.WorkbookColumn(t.SourceSQL, gen, def.Column)
		if !ok || def.Agg != "sum" || !workbookExactMeasureType(typ) {
			return nil, false
		}
	}

	// Accept only a complete, aligned sequence. A blank, reordered,
	// missing or ambiguous member keeps the context evaluator.
	values := make([]any, len(cols)*len(rows))
	all, leaf := -1, 0
	for i, row := range rows {
		if len(row.DimValues) != 1 || row.MeasureAlias != "" {
			return nil, false
		}
		member := row.DimValues[0]
		if member == tupleNilSentinel {
			if all >= 0 {
				return nil, false
			}
			all = i
			continue
		}
		v, ok := source.Value(leaf, parent)
		if !ok || v == nil || member == "" || stringifyValue(v) != member {
			return nil, false
		}
		for j, alias := range measures {
			value, ok := source.Value(leaf, alias)
			if !ok {
				return nil, false
			}
			values[i*len(cols)+j] = value
		}
		leaf++
	}
	if all < 0 || leaf != source.RowCount() {
		return nil, false
	}
	runner := stagedPrelimitRunner{backend: backend, cachePrefix: cubeSourceSignature(cube), ctx: opts.Context}
	totals, ok, err := executeStagedTotalValues(&runner, t, measures)
	if !ok || err != nil {
		return nil, false
	}
	for j, alias := range measures {
		values[all*len(cols)+j] = totals[alias]
	}
	logDrill("parent=reused groups=%d", leaf)
	if typ == "VARCHAR" && t.MeasureSQL[measures[0]] == "COUNT(*)" && leaf <= 1000 {
		if limit, active := dataLimitActiveLimitForAxis(query, opts, visibleAxisLimitAxis1, false); active && leaf <= limit {
			req := prelimitedAxisRequest{aliases: []string{parent}, measureAliases: measures}
			cacheRankedParents(&runner, t, req, limit, records, source)
		}
	}
	if opts.drill != nil && len(measures) >= 2 && opts.checkCancelled() == nil {
		opts.drill.tryRemainingField(t, key, measures, leaf, opts)
	}
	return values, true
}

// COUNT(*) is an exact integer. For strictly ascending non-null text keys
// a stable count sort preserves DuckDB's tie order. Require the counts to
// cover the whole file before sharing this result with another query.
func cacheRankedParents(r *stagedPrelimitRunner, t *sql.TranslatedQuery, req prelimitedAxisRequest, limit int, records int64, source renderResultSource) {
	key := stagedQueryResultCacheKey(r.cachePrefix, drillParentQuery(t, req, limit))
	if key == "" || records <= 0 {
		return
	}
	parent := req.aliases[0]
	n := source.RowCount()
	type entry struct {
		index int
		count int64
	}
	order := make([]entry, n)
	prev := ""
	for i := range order {
		p, _ := source.Value(i, parent)
		v, _ := source.Value(i, req.measureAliases[0])
		name, text := p.(string)
		count, exact := v.(int64)
		if !text || name <= prev || !exact || count <= 0 || count > records {
			return
		}
		prev, records = name, records-count
		order[i] = entry{i, count}
	}
	if records != 0 {
		return
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].count > order[j].count })
	columns := map[string][]any{dataLimitSQLRankColumn: make([]any, n), dataLimitSQLChildCountColumn: make([]any, n)}
	for _, alias := range append([]string{parent}, req.measureAliases...) {
		if _, exists := columns[alias]; exists {
			return
		}
		values := make([]any, n)
		for i, item := range order {
			values[i], _ = source.Value(item.index, alias)
		}
		columns[alias] = values
	}
	for i := range order {
		columns[dataLimitSQLRankColumn][i] = int64(i + 1)
		columns[dataLimitSQLChildCountColumn][i] = int64(n)
	}
	stagedQueryResultCacheSet(key, sql.NewColumnarResultFromAnyColumns(columns))
	logDrill("parent=ranked groups=%d", n)
}
