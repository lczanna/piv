package execute

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"piv/internal/model"
	"piv/internal/sql"
)

// Only a file dispatcher can vouch for an immutable source generation.
type drillSource interface {
	workbookSource
	sql.Backend
	ExecuteArrowContext(context.Context, string) (*sql.ColumnarResult, error)
}

type drillOptimizer struct {
	source          drillSource
	prewarm, encode bool
	mu              sync.Mutex
	closed          bool
	workers         sync.WaitGroup
	base            *preparedExecutePlan
	seen            time.Time
	flight          *drillFlight
	recent          string
	recentAt        time.Time
	lastLookahead   time.Time
	candidate       *drillDictionary
	dictionary      *drillDictionary
	building        bool
	lastBuild       time.Time
	stop            chan struct{}
}

type drillFlight struct {
	generation, parentSQL, template string
	created                         time.Time
	ctx                             context.Context
	cancel                          context.CancelFunc
	done                            chan struct{}
	rows                            []*sql.ColumnarResult
	leaves                          int
	take                            int
	elapsed                         time.Duration
}

// Limit the extra work across simultaneously open files.
var drillPrewarmSlot = make(chan struct{}, 1)

func newDrillOptimizer(backend sql.Backend) *drillOptimizer {
	src, ok := backend.(drillSource)
	if !ok || !envBool("PIV_DATA_LIMIT_DRILL_TOPN", true) {
		return nil
	}
	predict := envBool("PIV_EXECUTE_PREWARM_ENABLED", true) && envBool("PIV_DRILL_PREWARM", true) &&
		envBool("PIV_DATA_LIMIT_SQL_PUSH", true) && envBool("PIV_DATA_LIMIT_SQL_STAGED", true)
	// The desktop benchmark showed no material savings after the build cost.
	// Keep the experiment independent of field prediction.
	encode := envBool("PIV_DRILL_DICTIONARY", false)
	if !predict && !encode {
		return nil
	}
	return &drillOptimizer{source: src, prewarm: predict, encode: encode, stop: make(chan struct{})}
}

func logDrill(format string, args ...any) {
	if envBool("PIV_XMLA_LOG_EXECUTE_STAGES", false) {
		log.Printf("Piv drill "+format, args...)
	}
}

func (h *Handler) CloseDrills() {
	d := h.renderOptions.drill
	if d == nil {
		return
	}
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		close(d.stop)
		d.cancelLocked()
	}
	d.mu.Unlock()
	d.workers.Wait()
}

func (d *drillOptimizer) cancelLocked() {
	if d.flight != nil {
		d.flight.cancel()
		d.flight = nil
	}
}

// Excel changes XMLA sessions between actions. Treat the previous plan only
// as a prediction and check the actual SQL before using any of its results.
func (h *Handler) rememberDrillBase(p *preparedExecutePlan) {
	d := h.renderOptions.drill
	if d == nil || !d.prewarm {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.base = nil
	if d.closed || p == nil || p.Translated == nil || p.Query == nil || cubeSourceGeneration(p.Cube) == "" {
		d.cancelLocked()
		return
	}
	t := p.Translated
	if len(t.RowDimensions) == 2 && len(t.ColumnDimensions) == 0 {
		return
	}
	d.cancelLocked()
	if len(t.RowDimensions) != 1 || len(t.ColumnDimensions) != 0 || t.PresenceMode ||
		len(p.Query.WithMeasures) != 0 || t.HavingSQL != "" || !dataLimitAllMeasuresCanSubtract(p.Layout.MeasureAliases, t) {
		return
	}
	if _, ok := resolvePrelimitedAxisRequest(p.Cube, t, p.Layout, p.Query, h.renderOptions); !ok {
		return
	}
	d.base = p
	d.seen = time.Now()
}

// A cache hit bypasses planning. Reuse the existing plan only if it is still available.
func (h *Handler) RememberCachedStatement(statement string) {
	d := h.renderOptions.drill
	if d == nil || !d.prewarm {
		return
	}
	d.mu.Lock()
	d.cancelLocked()
	d.mu.Unlock()
	p, _ := h.planCache.Get(executePlanCacheKey(statement))
	h.rememberDrillBase(p)
}

// A generic request for all fields gives no useful clue. Require one unique
// hierarchy from this model, and reject conflicting or multi-value restrictions.
func hintedLevel(cube *model.CubeConfig, restrictions map[string]string) (string, string) {
	hierarchy, level := restrictions["HIERARCHY_UNIQUE_NAME"], restrictions["LEVEL_UNIQUE_NAME"]
	if hierarchy == "" && level == "" {
		return "", ""
	}
	if name := restrictions["CUBE_NAME"]; name != "" && name != cube.Name {
		return "", ""
	}
	alias, column := "", ""
	id := func(s string) string { return "[" + strings.ReplaceAll(s, "]", "]]") + "]" }
	for _, dim := range cube.Dimensions {
		if dn := restrictions["DIMENSION_UNIQUE_NAME"]; dn != "" && dn != id(dim.Name) {
			continue
		}
		for _, l := range dim.Hierarchy {
			name := id(dim.Name) + "." + id(l.Name)
			if hierarchy != "" && hierarchy != name || level != "" && level != name+"."+id(l.Name) {
				continue
			}
			if alias != "" || l.Column == "" {
				return "", ""
			}
			alias, column = sql.DimensionAlias(dim.Name, l.Name), l.Column
		}
	}
	return alias, column
}

func drillParentQuery(t *sql.TranslatedQuery, req prelimitedAxisRequest, limit int) string {
	return buildStagedPerParentDepthRowsSQL(t, req.aliases, 1, promotedStagedPerParentVisibleLimit(1, limit), req.measureAliases, nil)
}

// HintDrill starts at most one bounded child window. Only identifiers from
// the inferred model enter the SQL. No user-supplied restriction is SQL.
func (h *Handler) HintDrill(restrictions map[string]string) {
	d := h.renderOptions.drill
	if d == nil || !d.prewarm {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.base
	if d.closed || p == nil || time.Since(d.seen) > 2*time.Minute || d.flight != nil {
		return
	}
	child, column := hintedLevel(p.Cube, restrictions)
	parent := p.Translated.RowDimensions[0]
	if child == "" || strings.EqualFold(parent, child) || p.Translated.DimensionSQL[parent] == qIdent(column) {
		logDrill("hint=ignored hierarchy=%t level=%t", restrictions["HIERARCHY_UNIQUE_NAME"] != "", restrictions["LEVEL_UNIQUE_NAME"] != "")
		return
	}
	d.startLocked(p, child, column, h.renderOptions, 0)
}

// When exactly one source field is unused, Excel can spend its time
// laying out the parent report while the next preview runs. Do not guess
// between columns, infer roles from their names, or retry on every refresh.
func (d *drillOptimizer) tryRemainingField(t *sql.TranslatedQuery, parent string, measures []string, groups int, opts renderOptions) {
	if !d.prewarm || !envBool("PIV_DRILL_LOOKAHEAD", true) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.base
	if d.closed || p == nil || p.Translated != t || d.flight != nil || time.Since(d.lastLookahead) < time.Minute {
		return
	}
	used := map[string]bool{parent: true}
	for _, alias := range measures {
		used[t.MeasureDefinitions[alias].Column] = true
	}
	var child, column string
	for _, dim := range p.Cube.Dimensions {
		for _, level := range dim.Hierarchy {
			if level.Column == "" || used[level.Column] {
				continue
			}
			if column != "" {
				return
			}
			child, column = sql.DimensionAlias(dim.Name, level.Name), level.Column
		}
	}
	if column == "" || strings.EqualFold(child, t.RowDimensions[0]) {
		return
	}
	d.startLocked(p, child, column, opts, groups)
}

func (d *drillOptimizer) startLocked(p *preparedExecutePlan, child, column string, opts renderOptions, groups int) {
	t := *p.Translated
	parent := t.RowDimensions[0]
	gen := cubeSourceGeneration(p.Cube)
	if _, _, rows, ok := d.source.WorkbookColumn(t.SourceSQL, gen, column); !ok || rows < 100000 || rows > 8000000 {
		return
	}
	limit, active := dataLimitActiveLimitForAxis(p.Query, opts, visibleAxisLimitAxis1, false)
	if !active || limit <= 0 || limit > 10000 || groups > limit {
		return
	}
	t.DimensionSQL = map[string]string{parent: t.DimensionSQL[parent], child: qIdent(column)}
	req := prelimitedAxisRequest{aliases: []string{parent, child}, measureAliases: p.Layout.MeasureAliases}
	template := drillTopSQL(&t, req, 1)
	// Avoid a speculative scan when a recent matching result is likely still
	// cached. A miss will simply follow the regular foreground path.
	if template == d.recent && time.Since(d.recentAt) < time.Minute {
		logDrill("hint=recent")
		return
	}
	select {
	case drillPrewarmSlot <- struct{}{}:
	default:
		return
	}
	// An early preview may finish before the user has picked the next
	// field. Give it more time to be used, never more time to run.
	retain := 4 * time.Second
	if groups > 0 {
		retain = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), retain)
	f := &drillFlight{generation: gen, parentSQL: drillParentQuery(&t, req, limit), template: template,
		created: time.Now(), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	d.flight = f
	d.workers.Add(1)
	if groups > 0 {
		d.lastLookahead = f.created
	}
	logDrill("hint=started lookahead=%t", groups > 0)
	go func() {
		defer d.workers.Done()
		defer func() { <-drillPrewarmSlot }()
		defer close(f.done)
		work, stop := context.WithDeadline(ctx, f.created.Add(4*time.Second))
		defer stop()
		if !d.source.WorkbookGenerationCurrent(gen) || work.Err() != nil {
			return
		}
		r := stagedPrelimitRunner{backend: d.source, cachePrefix: cubeSourceSignature(p.Cube), ctx: work, drill: d, speculative: true}
		f.rows, f.leaves = r.drillWindow(p.Cube, &t, req, limit)
		if work.Err() != nil || f.rows == nil {
			cancel()
			return
		}
		f.elapsed = r.profile.SQLElapsed
		f.take = r.drillTake
	}()
	context.AfterFunc(ctx, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.flight == f {
			d.cancelLocked()
		}
	})
}

func (r *stagedPrelimitRunner) joinDrill(cube *model.CubeConfig, t *sql.TranslatedQuery, req prelimitedAxisRequest, limit int) ([]*sql.ColumnarResult, int) {
	d := r.drill
	d.mu.Lock()
	f := d.flight
	d.flight = nil
	d.mu.Unlock()
	if f == nil {
		return nil, 0
	}
	defer f.cancel()
	if f.generation != cubeSourceGeneration(cube) || f.template != drillTopSQL(t, req, 1) ||
		f.parentSQL != drillParentQuery(t, req, limit) {
		logDrill("prediction=mismatch")
		return nil, 0
	}
	start := time.Now()
	ctx := r.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-f.done:
	case <-ctx.Done():
		return nil, 0
	case <-f.ctx.Done():
		return nil, 0
	}
	if len(f.rows) != 2 || f.ctx.Err() != nil || ctx.Err() != nil || !d.source.WorkbookGenerationCurrent(f.generation) ||
		f.rows[0].RowCount() > limit || f.take != stagedPerParentDepthVisibleLimit(2, limit, f.rows[0].RowCount())+1 {
		return nil, 0
	}
	// Only an exact foreground match may publish staged results.
	stagedQueryResultCacheSet(stagedQueryResultCacheKey(r.cachePrefix, f.parentSQL), f.rows[0])
	stagedQueryResultCacheSet(stagedQueryResultCacheKey(r.cachePrefix, drillTopSQL(t, req, f.take)), f.rows[1])
	r.profile.SQLElapsed += time.Since(start)
	r.profile.Columnar = true
	d.completed(f.generation, t, req, f.elapsed)
	logDrill("prediction=joined lead_ms=%d wait_ms=%d work_ms=%d", start.Sub(f.created).Milliseconds(), time.Since(start).Milliseconds(), f.elapsed.Milliseconds())
	return f.rows, f.leaves
}

func (d *drillOptimizer) completed(gen string, t *sql.TranslatedQuery, req prelimitedAxisRequest, cost time.Duration) {
	if d.prewarm && (envBool("PIV_DATA_LIMIT_QUERY_RESULT_CACHE", true) || envBool("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE", true)) {
		d.mu.Lock()
		d.recent, d.recentAt = drillTopSQL(t, req, 1), time.Now()
		d.mu.Unlock()
	}
	d.considerDictionary(gen, t, req, cost)
}
