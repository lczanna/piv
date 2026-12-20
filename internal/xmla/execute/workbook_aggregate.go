package execute

import (
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"piv/internal/model"
	"piv/internal/sql"
)

type workbookSource interface {
	WorkbookColumn(table, generation, name string) (typ string, cardinality, rows int64, ok bool)
	WorkbookGenerationCurrent(generation string) bool
}

const maxWorkbookGroups = 65536

var workbookSerial atomic.Uint64
var workbookBuildSlots = make(chan struct{}, 1)

type workbookShape struct {
	key           string
	dims, columns []string
}
type workbookSummary struct {
	cube              *model.CubeConfig
	table, generation string
	dims              map[string]bool
	rollups           map[sql.MeasureDefinition]string
}
type workbookLearner struct {
	mu           sync.Mutex
	source       workbookSource
	cube         *model.CubeConfig
	generation   string
	history      []workbookShape
	observed     time.Duration
	active       int
	idle         *sync.Cond
	attempted    bool
	done         chan struct{}
	ready        *workbookSummary
	hits, misses int
	buildElapsed time.Duration
	groups       int
}

// WorkbookAggregateStats summarizes the experiment for this file dispatcher.
type WorkbookAggregateStats struct {
	Ready, Finished      bool
	Hits, Misses, Groups int
	Build                time.Duration
}

func (h *Handler) WorkbookAggregateStats() WorkbookAggregateStats {
	w := h.workbook
	if w == nil {
		return WorkbookAggregateStats{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	finished := false
	select {
	case <-w.done:
		finished = true
	default:
	}
	return WorkbookAggregateStats{Ready: w.ready != nil, Finished: finished, Hits: w.hits, Misses: w.misses, Groups: w.groups, Build: w.buildElapsed}
}

func newWorkbookLearner(b sql.Backend) *workbookLearner {
	source, ok := b.(workbookSource)
	if !ok || !envBool("PIV_WORKBOOK_AGGREGATE", false) {
		return nil
	}
	w := &workbookLearner{source: source, done: make(chan struct{})}
	w.idle = sync.NewCond(&w.mu)
	return w
}

func sortedKeys(set map[string]bool) []string {
	result := make([]string, 0, len(set))
	for k := range set {
		result = append(result, k)
	}
	sort.Strings(result)
	return result
}

func workbookShapeFor(p *preparedExecutePlan, info workbookSource) (workbookShape, bool) {
	q := p.Translated
	gen := cubeSourceGeneration(p.Cube)
	if gen == "" || q.PresenceMode || len(p.Query.WithMeasures) > 0 || len(q.MeasureDefinitions) == 0 {
		return workbookShape{}, false
	}
	dims, cols := map[string]bool{}, map[string]bool{}
	addDimension := func(expr string) bool {
		name := simpleQuotedColumnName(expr)
		if name == "" || expr != qIdent(name) || strings.HasPrefix(strings.ToLower(name), "__piv_wb_") {
			return false
		}
		_, card, rows, ok := info.WorkbookColumn(q.SourceSQL, gen, name)
		if !ok || rows < 1000 || card <= 0 || card > maxWorkbookGroups || card > rows/4 {
			return false
		}
		dims[name] = true
		return true
	}
	for _, expr := range q.DimensionSQL {
		if !addDimension(expr) {
			return workbookShape{}, false
		}
	}
	for _, expr := range q.FilterExpressions {
		if !addDimension(expr) {
			return workbookShape{}, false
		}
	}
	for _, d := range q.MeasureDefinitions {
		switch d.Agg {
		case "count", "sum", "min", "max", "avg", "average":
		default:
			return workbookShape{}, false
		}
		if d.Column == "*" {
			if d.Agg != "count" {
				return workbookShape{}, false
			}
			continue
		}
		typ, _, _, ok := info.WorkbookColumn(q.SourceSQL, gen, d.Column)
		if !ok || !workbookExactMeasureType(typ) {
			return workbookShape{}, false
		}
		cols[d.Column] = true
	}
	if len(dims) > 6 || len(cols) > 4 {
		return workbookShape{}, false
	}
	// Values are deliberately absent. An axis reorder is a distinct layout.
	key := fmt.Sprintf("%q/%q/%q/%q", q.RowDimensions, q.ColumnDimensions, sortedKeys(dims), q.Measures)
	return workbookShape{key: key, dims: sortedKeys(dims), columns: sortedKeys(cols)}, true
}

func workbookExactMeasureType(typ string) bool {
	switch typ {
	case "TINYINT", "SMALLINT", "INTEGER", "BIGINT", "UTINYINT", "USMALLINT", "UINTEGER", "UBIGINT":
		return true
	}
	return strings.HasPrefix(typ, "DECIMAL(")
}

// begin returns a private translated plan. Cached plans always refer to facts.
func (w *workbookLearner) begin(backend sql.Backend, p *preparedExecutePlan) (*preparedExecutePlan, func()) {
	shape, eligible := workbookShapeFor(p, w.source)
	w.mu.Lock()
	w.active++
	ready := w.ready
	w.mu.Unlock()
	if eligible && ready != nil && ready.cube == p.Cube && ready.generation == cubeSourceGeneration(p.Cube) {
		covered := true
		for _, d := range shape.dims {
			covered = covered && ready.dims[d]
		}
		if covered {
			translated := sql.NewTranslator(p.Cube, "duckdb").TranslateAggregate(p.Query, ready.table, ready.rollups)
			if translated != nil {
				copyPlan := *p
				copyPlan.Translated = translated
				w.mu.Lock()
				w.hits++
				w.mu.Unlock()
				return &copyPlan, w.finish
			}
		}
	}
	start := time.Now()
	return p, func() {
		w.mu.Lock()
		w.misses++
		if eligible && !w.attempted && len(shape.dims) > 0 {
			w.observe(backend, p, shape, time.Since(start))
		}
		w.mu.Unlock()
		w.finish()
	}
}

func (w *workbookLearner) finish() {
	w.mu.Lock()
	w.active--
	if w.active == 0 {
		w.idle.Broadcast()
	}
	w.mu.Unlock()
}

// Called under w.mu. Require three distinct, overlapping layouts; an isolated
// drill should neither consume a build nor expand the grain of the summary.
func (w *workbookLearner) observe(backend sql.Backend, p *preparedExecutePlan, s workbookShape, elapsed time.Duration) {
	// Excel may issue a fresh session for each refresh. Only layouts are
	// learned, never session state or filter values, and only for this file.
	gen := cubeSourceGeneration(p.Cube)
	if w.cube != p.Cube || w.generation != gen {
		w.history = nil
		w.observed = 0
		w.cube, w.generation = p.Cube, gen
	}
	for _, prev := range w.history {
		if prev.key == s.key {
			return
		}
	}
	if len(w.history) == 8 {
		w.history = w.history[1:]
	}
	w.history = append(w.history, s)
	w.observed += elapsed
	dims, cols := map[string]bool{}, map[string]bool{}
	for _, d := range s.dims {
		dims[d] = true
	}
	for _, c := range s.columns {
		cols[c] = true
	}
	matches := 1
	for i := len(w.history) - 2; i >= 0 && matches < 3; i-- {
		prev := w.history[i]
		overlap := false
		for _, d := range s.dims {
			for _, v := range prev.dims {
				if v == d {
					overlap = true
					break
				}
			}
		}
		if !overlap {
			continue
		}
		for _, d := range prev.dims {
			dims[d] = true
		}
		for _, c := range prev.columns {
			cols[c] = true
		}
		matches++
	}
	if matches < 3 || len(dims) > 6 || len(cols) > 4 || w.observed < time.Millisecond {
		return
	}
	w.attempted = true
	go w.build(backend, p.Cube, p.Translated.SourceSQL, cubeSourceGeneration(p.Cube), sortedKeys(dims), sortedKeys(cols))
}

func (w *workbookLearner) build(b sql.Backend, cube *model.CubeConfig, source, gen string, dims, cols []string) {
	defer close(w.done)
	workbookBuildSlots <- struct{}{}
	defer func() { <-workbookBuildSlots }()
	w.mu.Lock()
	for w.active > 0 {
		w.idle.Wait()
	}
	w.mu.Unlock()
	start := time.Now()
	defer func() { w.mu.Lock(); w.buildElapsed = time.Since(start); w.mu.Unlock() }()
	if !w.source.WorkbookGenerationCurrent(gen) {
		return
	}
	name := fmt.Sprintf("__piv_wb_%d", workbookSerial.Add(1))
	summary := &workbookSummary{cube: cube, table: qIdent(name), generation: gen, dims: map[string]bool{}, rollups: map[sql.MeasureDefinition]string{}}
	keys := make([]string, 0, len(dims))
	for _, d := range dims {
		keys = append(keys, qIdent(d))
		summary.dims[d] = true
	}
	_, _, rows, ok := w.source.WorkbookColumn(source, gen, dims[0])
	if !ok {
		return
	}
	limit := min(int64(maxWorkbookGroups), rows/4)
	if limit <= 0 {
		return
	}
	// Refuse combinations likely to require an unbounded hash table during
	// the probe itself. Keep the exact post-probe limit for estimation error.
	estimated := int64(1)
	for _, d := range dims {
		_, card, _, ok := w.source.WorkbookColumn(source, gen, d)
		if !ok || card <= 0 || estimated > limit*4/card {
			return
		}
		estimated *= card
	}
	grain := strings.Join(keys, ", ")
	// Probe the actual grain before allocating measure states for rejected combinations.
	size, err := b.Execute(fmt.Sprintf("SELECT COUNT(*) AS n FROM (SELECT DISTINCT %s FROM %s LIMIT %d) g", grain, source, limit+1))
	if err != nil || len(size) != 1 {
		return
	}
	n, err := strconv.Atoi(fmt.Sprint(size[0]["n"]))
	if err != nil || n == 0 || int64(n) > limit {
		return
	}
	selects := append([]string{}, keys...)
	selects = append(selects, "COUNT(*) AS __piv_wb_rows")
	summary.rollups[sql.MeasureDefinition{Agg: "count", Column: "*"}] = "CAST(COALESCE(SUM(__piv_wb_rows),0) AS BIGINT)"
	for i, c := range cols {
		prefix := fmt.Sprintf("__piv_wb_%d_", i)
		for _, op := range []string{"sum", "count", "min", "max"} {
			state := prefix + op
			selects = append(selects, strings.ToUpper(op)+"("+qIdent(c)+") AS "+state)
			expr := strings.ToUpper(op) + "(" + state + ")"
			if op == "count" {
				expr = "CAST(COALESCE(SUM(" + state + "),0) AS BIGINT)"
			}
			summary.rollups[sql.MeasureDefinition{Agg: op, Column: c}] = expr
		}
		sum := "SUM(" + prefix + "sum)"
		count := "CAST(NULLIF(SUM(" + prefix + "count),0) AS DOUBLE)"
		typ, _, _, ok := w.source.WorkbookColumn(source, gen, c)
		if !ok {
			return
		}
		if strings.HasPrefix(typ, "DECIMAL(") {
			var width, scale int
			if _, err := fmt.Sscanf(typ, "DECIMAL(%d,%d)", &width, &scale); err != nil || scale < 0 || scale > 38 {
				return
			}
			// DuckDB averages fixed-point values by dividing the unscaled
			// integer sum by count * scale, with one floating division.
			// Recover that integer after the final rollup, without an
			// intermediate decimal multiplication that could overflow.
			sum = "CAST(REPLACE(CAST(" + sum + " AS VARCHAR),'.','') AS HUGEINT)::DOUBLE"
			count = "(" + count + " * 1e" + strconv.Itoa(scale) + "::DOUBLE)"
		}
		avg := sum + " / " + count
		for _, op := range []string{"avg", "average"} {
			summary.rollups[sql.MeasureDefinition{Agg: op, Column: c}] = avg
		}
	}
	// A regular table belongs to this file's private in-memory database and
	// is accessible from every pooled connection. Closing the file frees it.
	_, err = b.Execute("CREATE TABLE " + summary.table + " AS SELECT " + strings.Join(selects, ", ") + " FROM " + source + " GROUP BY " + grain)
	if err != nil {
		log.Printf("Piv workbook aggregate skipped: %v", err)
		return
	}
	if !w.source.WorkbookGenerationCurrent(gen) {
		_, _ = b.Execute("DROP TABLE " + summary.table)
		return
	}
	w.mu.Lock()
	w.ready = summary
	w.groups = n
	w.mu.Unlock()
}
