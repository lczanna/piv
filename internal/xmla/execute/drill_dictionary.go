package execute

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"piv/internal/model"
	"piv/internal/sql"
)

// One narrow, temporary projection across open files. It never replaces
// the fact relation or changes a field's type in discovery or in Excel.
var drillDictionarySlot = make(chan struct{}, 1)
var dictionarySerial atomic.Uint64

const dictionaryBytes = 128 << 20

type drillDictionary struct {
	generation, source, table string
	keys                      [2]string
	values                    map[string]bool
	rows                      int64
	mu                        sync.RWMutex
	retired                   bool
	last                      atomic.Int64
}

func (r *stagedPrelimitRunner) drillChildren(cube *model.CubeConfig, t *sql.TranslatedQuery, req prelimitedAxisRequest, take int) (*sql.ColumnarResult, error) {
	r.drillTake = take
	plain := drillTopSQL(t, req, take)
	d := r.drill
	if d == nil {
		return r.executeArrow(plain)
	}
	return r.executeArrowWith(plain, func(query string) (*sql.ColumnarResult, error) {
		gen := cubeSourceGeneration(cube)
		d.mu.Lock()
		dict := d.dictionary
		d.mu.Unlock()
		if dict != nil && dict.covers(gen, t, req) && d.source.WorkbookGenerationCurrent(gen) {
			dict.mu.RLock()
			if !dict.retired {
				dict.last.Store(time.Now().UnixNano())
				rows, err := r.queryArrow(drillSQL(t, req, take, dict.table, true))
				dict.mu.RUnlock()
				if err == nil && rows != nil {
					logDrill("dictionary=hit")
					return rows, nil
				}
				if r.speculative && r.ctx.Err() != nil {
					return nil, r.ctx.Err()
				}
				logDrill("dictionary=fallback")
			} else {
				dict.mu.RUnlock()
			}
		}
		start := time.Now()
		rows, err := r.queryArrow(query)
		if !r.speculative && err == nil && rows != nil {
			d.completed(gen, t, req, time.Since(start))
		}
		return rows, err
	})
}

// A cast back to VARCHAR is sufficient only for simple text keys and
// unfiltered, exact additive measures. Other queries use the original table.
func (dict *drillDictionary) covers(gen string, t *sql.TranslatedQuery, req prelimitedAxisRequest) bool {
	if gen != dict.generation || t.SourceSQL != dict.source || t.WhereSQL != "" || t.HavingSQL != "" {
		return false
	}
	p, k := t.DimensionSQL[req.aliases[0]], t.DimensionSQL[req.aliases[1]]
	a, b := qIdent(dict.keys[0]), qIdent(dict.keys[1])
	if !(p == a && k == b || p == b && k == a) {
		return false
	}
	for _, alias := range req.measureAliases {
		def := t.MeasureDefinitions[alias]
		if def.Agg == "count" && def.Column == "*" {
			continue
		}
		if (def.Agg != "sum" && def.Agg != "count") || !dict.values[def.Column] {
			return false
		}
	}
	return true
}

func (d *drillOptimizer) considerDictionary(gen string, t *sql.TranslatedQuery, req prelimitedAxisRequest, cost time.Duration) {
	if !d.encode || cost < 80*time.Millisecond || t.WhereSQL != "" || t.HavingSQL != "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.building || d.dictionary != nil || time.Since(d.lastBuild) < time.Minute {
		return
	}
	dict := &drillDictionary{source: t.SourceSQL, generation: gen, values: map[string]bool{}}
	for i, alias := range req.aliases {
		col := simpleQuotedColumnName(t.DimensionSQL[alias])
		typ, card, rows, ok := d.source.WorkbookColumn(t.SourceSQL, gen, col)
		if !ok || typ != "VARCHAR" || rows < 100000 || rows > 8000000 || card > 300000 {
			return
		}
		dict.keys[i] = col
		dict.rows = rows
	}
	if dict.keys[0] == dict.keys[1] {
		return
	}
	for _, alias := range req.measureAliases {
		def := t.MeasureDefinitions[alias]
		if def.Column == "*" {
			continue
		}
		typ, _, _, ok := d.source.WorkbookColumn(t.SourceSQL, gen, def.Column)
		if !ok || !workbookExactMeasureType(typ) || strings.HasPrefix(typ, "DECIMAL") {
			return
		}
		dict.values[def.Column] = true
	}
	if len(dict.values) > 3 || !dict.covers(gen, t, req) ||
		dict.rows*int64(8+8*len(dict.values)) > dictionaryBytes-(32<<20) {
		return
	}
	// Avoid a second projection for a one-off action or repeated cache hits.
	// Only actual, expensive scans of the same keys count.
	previous := d.candidate
	if previous == nil || previous.generation != gen || previous.source != dict.source ||
		(previous.keys != dict.keys && previous.keys != [2]string{dict.keys[1], dict.keys[0]}) {
		d.candidate = dict
		logDrill("dictionary=candidate")
		return
	}
	// Keep the first drill's measures too if the user changes the Values area.
	for _, col := range sortedKeys(previous.values) {
		if len(dict.values) < 3 && dict.rows*int64(16+8*len(dict.values)) <= dictionaryBytes-(32<<20) {
			dict.values[col] = true
		}
	}
	d.candidate = nil
	d.building = true
	d.workers.Add(1)
	go d.prepareDictionary(dict)
}

func (d *drillOptimizer) prepareDictionary(dict *drillDictionary) {
	defer d.workers.Done()
	defer func() { d.mu.Lock(); d.building = false; d.mu.Unlock() }()
	// Do not delay the first drill or start building while a user is still
	// changing the layout. The file backend yields to active foreground SQL.
	select {
	case <-d.stop:
		return
	case <-time.After(time.Second):
	}
	select {
	case drillDictionarySlot <- struct{}{}:
	default:
		return
	}
	defer func() { <-drillDictionarySlot }()
	d.mu.Lock()
	d.lastBuild = time.Now()
	d.mu.Unlock()
	current := func() bool {
		select {
		case <-d.stop:
			return false
		default:
		}
		if idle, ok := d.source.(interface{ DrillIdle() bool }); ok && !idle.DrillIdle() {
			return false
		}
		return d.source.WorkbookGenerationCurrent(dict.generation)
	}
	start := time.Now()
	name := fmt.Sprintf("__piv_codes_%d", dictionarySerial.Add(1))
	dict.table = qIdent(name)
	fields := []string{}
	for i, col := range dict.keys {
		if !current() {
			return
		}
		key := qIdent(col)
		// Reject large dictionaries even when cardinality profiling was deferred.
		distinct := "SELECT DISTINCT " + key + " AS v FROM " + dict.source + " WHERE " + key + " IS NOT NULL LIMIT 300001"
		stats, err := d.source.Execute("SELECT count(*)::BIGINT AS n, sum(octet_length(encode(v)))::BIGINT AS bytes FROM (" + distinct + ")")
		if err != nil || len(stats) != 1 {
			return
		}
		n, known := stats[0]["n"].(int64)
		size, valid := stats[0]["bytes"].(int64)
		if !known || !valid || n == 0 || n > 300000 || n*40+size > 16<<20 || !current() {
			return
		}
		typ := qIdent(fmt.Sprintf("%s_%d", name, i))
		if _, err := d.source.Execute("CREATE TYPE " + typ + " AS ENUM (SELECT v FROM (" + distinct + ") ORDER BY v)"); err != nil {
			return
		}
		defer d.source.Execute("DROP TYPE IF EXISTS " + typ)
		fields = append(fields, key+"::"+typ+" AS "+key)
	}
	for _, col := range sortedKeys(dict.values) {
		fields = append(fields, qIdent(col))
	}
	if !current() {
		return
	}
	if _, err := d.source.Execute("CREATE TABLE " + dict.table + " AS SELECT " + strings.Join(fields, ", ") + " FROM " + dict.source); err != nil {
		return
	}
	defer d.source.Execute("DROP TABLE IF EXISTS " + dict.table)
	if !d.source.WorkbookGenerationCurrent(dict.generation) {
		return
	}
	dict.last.Store(time.Now().UnixNano())
	d.mu.Lock()
	d.dictionary = dict
	d.mu.Unlock()
	logDrill("dictionary=ready build_ms=%d", time.Since(start).Milliseconds())
	for {
		delay := time.Until(time.Unix(0, dict.last.Load()).Add(90 * time.Second))
		if delay <= 0 {
			break
		}
		select {
		case <-d.stop:
		case <-time.After(delay):
			continue
		}
		break
	}
	d.mu.Lock()
	d.dictionary = nil
	d.mu.Unlock()
	// Let an existing reader finish, and keep late readers off the old table.
	dict.mu.Lock()
	dict.retired = true
	dict.mu.Unlock()
}
