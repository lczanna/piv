package execute

import (
	"container/list"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
)

type preparedExecutePlan struct {
	Query      *mdx.MdxQuery
	Cube       *model.CubeConfig
	Translated *sql.TranslatedQuery
	Layout     LayoutPlan
}

type executePlanTimings struct {
	Parse     time.Duration
	Prepare   time.Duration
	Translate time.Duration
}

type executePlanCache struct {
	mu         sync.Mutex
	maxEntries int
	order      *list.List
	entries    map[string]*list.Element
}

type executePlanCacheEntry struct {
	key         string
	plan        *preparedExecutePlan
	fingerprint string
}

func newExecutePlanCache(maxEntries int) *executePlanCache {
	if maxEntries <= 0 {
		return nil
	}
	return &executePlanCache{
		maxEntries: maxEntries,
		order:      list.New(),
		entries:    map[string]*list.Element{},
	}
}

func (c *executePlanCache) Get(key string) (*preparedExecutePlan, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	entry := elem.Value.(*executePlanCacheEntry)
	if entry.fingerprint != preparedExecutePlanFingerprint(entry.plan) {
		c.order.Remove(elem)
		delete(c.entries, key)
		return nil, false
	}
	c.order.MoveToFront(elem)
	return entry.plan, true
}

func (c *executePlanCache) Put(key string, plan *preparedExecutePlan) {
	if c == nil || key == "" || plan == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[key]; ok {
		entry := elem.Value.(*executePlanCacheEntry)
		entry.plan = plan
		entry.fingerprint = preparedExecutePlanFingerprint(plan)
		c.order.MoveToFront(elem)
		return
	}
	elem := c.order.PushFront(&executePlanCacheEntry{key: key, plan: plan, fingerprint: preparedExecutePlanFingerprint(plan)})
	c.entries[key] = elem
	for c.order.Len() > c.maxEntries {
		tail := c.order.Back()
		if tail == nil {
			return
		}
		c.order.Remove(tail)
		delete(c.entries, tail.Value.(*executePlanCacheEntry).key)
	}
}

func executePlanCacheKey(statement string) string {
	return mdx.CollapseMdxWhitespace(statement)
}

func preparedExecutePlanFingerprint(plan *preparedExecutePlan) string {
	if plan == nil {
		return ""
	}
	var b strings.Builder
	if plan.Query != nil {
		writeFingerprintPart(&b, plan.Query.Cube)
		writeFingerprintPart(&b, plan.Query.RawStatement)
		writeFingerprintSlice(&b, plan.Query.DimensionProperties)
		writeFingerprintSlice(&b, plan.Query.CellProperties)
	}
	if plan.Cube != nil {
		writeFingerprintPart(&b, plan.Cube.Name)
	}
	if plan.Translated != nil {
		writeFingerprintPart(&b, plan.Translated.SQL)
		writeFingerprintSlice(&b, plan.Translated.Columns)
		writeFingerprintSlice(&b, plan.Translated.Measures)
		writeFingerprintSlice(&b, plan.Translated.Dimensions)
		writeFingerprintSlice(&b, plan.Translated.RowDimensions)
		writeFingerprintSlice(&b, plan.Translated.ColumnDimensions)
		writeFingerprintStringMap(&b, plan.Translated.MeasureDisplayNames)
		writeFingerprintStringMap(&b, plan.Translated.MeasureFormatColumns)
		writeFingerprintMeasureDefinitions(&b, plan.Translated.MeasureDefinitions)
	}
	writeFingerprintSlice(&b, plan.Layout.ColumnDims)
	writeFingerprintSlice(&b, plan.Layout.RowDims)
	writeFingerprintSlice(&b, plan.Layout.MeasureAliases)
	writeFingerprintSlice(&b, plan.Layout.MeasureCaptions)
	return b.String()
}

func writeFingerprintStringMap(b *strings.Builder, values map[string]string) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	writeFingerprintPart(b, fmt.Sprintf("%d", len(keys)))
	for _, key := range keys {
		writeFingerprintPart(b, key)
		writeFingerprintPart(b, values[key])
	}
}

func writeFingerprintMeasureDefinitions(b *strings.Builder, values map[string]sql.MeasureDefinition) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	writeFingerprintPart(b, fmt.Sprintf("%d", len(keys)))
	for _, key := range keys {
		value := values[key]
		writeFingerprintPart(b, key)
		writeFingerprintPart(b, value.Agg)
		writeFingerprintPart(b, value.Column)
	}
}

func writeFingerprintSlice(b *strings.Builder, values []string) {
	writeFingerprintPart(b, fmt.Sprintf("%d", len(values)))
	for _, value := range values {
		writeFingerprintPart(b, value)
	}
}

func writeFingerprintPart(b *strings.Builder, value string) {
	b.WriteString(fmt.Sprintf("%d:", len(value)))
	b.WriteString(value)
	b.WriteByte('|')
}

func (h *Handler) prepareExecutePlan(statement string) (*preparedExecutePlan, executePlanTimings, error) {
	cacheKey := executePlanCacheKey(statement)
	if cached, ok := h.planCache.Get(cacheKey); ok {
		return cached, executePlanTimings{}, nil
	}

	var timings executePlanTimings
	parseStarted := time.Now()
	mdxQuery, err := h.Parser.Parse(statement)
	timings.Parse = time.Since(parseStarted)
	if err != nil {
		return nil, timings, fmt.Errorf("mdx parse failed: %w", err)
	}

	prepStarted := time.Now()
	if h.Config == nil {
		timings.Prepare = time.Since(prepStarted)
		return nil, timings, fmt.Errorf("execute config is nil")
	}
	cube := h.Config.FindCube(mdxQuery.Cube)
	if cube == nil {
		timings.Prepare = time.Since(prepStarted)
		return nil, timings, fmt.Errorf("Unknown cube: %s", mdxQuery.Cube)
	}
	injectWithMemberChildrenCount(mdxQuery, statement, cube)
	timings.Prepare = time.Since(prepStarted)

	translateStarted := time.Now()
	translator := sql.NewTranslator(cube, "duckdb")
	translated, err := translator.Translate(mdxQuery)
	timings.Translate = time.Since(translateStarted)
	if err != nil {
		return nil, timings, fmt.Errorf("mdx translation failed: %w", err)
	}

	// Let the background profiler serve the fields the user actually picked
	// first. A fresh plan is sufficient, even if it is reused many times.
	if b, ok := h.Backend.(interface{ PrioritizeColumns([]string) }); ok {
		var columns []string
		for _, expr := range translated.DimensionSQL {
			if name := simpleQuotedColumnName(expr); name != "" {
				columns = append(columns, name)
			}
		}
		for _, expr := range translated.FilterExpressions {
			if name := simpleQuotedColumnName(expr); name != "" {
				columns = append(columns, name)
			}
		}
		if len(columns) > 0 {
			b.PrioritizeColumns(columns)
		}
	}
	plan := &preparedExecutePlan{
		Query:      mdxQuery,
		Cube:       cube,
		Translated: translated,
		Layout:     BuildLayoutPlan(translated),
	}
	h.planCache.Put(cacheKey, plan)
	return plan, timings, nil
}
