package filecube

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"piv/internal/datalimit"
	"piv/internal/envutil"
	"piv/internal/infer"
	"piv/internal/metastore"
	"piv/internal/sql"
)

const fileMetadataVersion = 4

type FileMetadata struct {
	Version       int    `json:"version"`
	Partial       bool   `json:"partial,omitempty"`
	SourcePath    string `json:"source_path"`
	SourceSize    int64  `json:"source_size"`
	SourceModTime string `json:"source_mod_time"`
	// Generation is SourceGeneration.ID() of the file this metadata was
	// computed from. Readers must reject metadata whose generation differs
	// from the generation they are serving.
	Generation  string           `json:"generation"`
	DataPath    string           `json:"data_path"`
	GeneratedAt string           `json:"generated_at"`
	RowCount    int64            `json:"row_count"`
	Columns     []ColumnMetadata `json:"columns"`
	Rollups     []RollupMetadata `json:"rollups,omitempty"`

	path     string
	byColumn map[string]*ColumnMetadata
	activity *profileActivity
}

type ColumnMetadata struct {
	Name              string     `json:"name"`
	DataType          string     `json:"data_type"`
	NullCount         int64      `json:"null_count"`
	Min               string     `json:"min,omitempty"`
	Max               string     `json:"max,omitempty"`
	ApproxCardinality int64      `json:"approx_cardinality"`
	ExactCardinality  *int64     `json:"exact_cardinality,omitempty"`
	TopValues         []TopValue `json:"top_values,omitempty"`
	// TopValuesBySum holds, per numeric column, the members ranked by
	// SUM(column) DESC NULLS LAST, member NULLS FIRST — the same order the
	// Data Limit SQL uses when that SUM is the first measure. It is only
	// stored for columns wide enough to be capped, and lets the first
	// "Sum of X by <high-cardinality field>" preview skip the source scan.
	TopValuesBySum map[string][]TopValue `json:"top_values_by_sum,omitempty"`
	// Rankings names this column's persisted ranking payloads in the
	// compact on-disk index; TopValues/TopValuesBySum are never written
	// inline. See metadata_store.go.
	Rankings *RankingFiles `json:"rankings,omitempty"`
}

// TopValue is one ranked member; shared with the execute package through
// internal/metastore so both read the same persisted payloads.
type TopValue = metastore.TopValue

type RollupMetadata struct {
	Name   string                `json:"name"`
	Kind   string                `json:"kind"`
	Levels []string              `json:"levels"`
	Counts []RollupLevelMetadata `json:"counts"`
}

type RollupLevelMetadata struct {
	Depth       int              `json:"depth"`
	Cardinality int64            `json:"cardinality"`
	TopValues   []RollupTopValue `json:"top_values,omitempty"`
}

type RollupTopValue struct {
	Keys  []string `json:"keys"`
	Count int64    `json:"count"`
}

type metadataColumnInfo struct {
	Name     string
	DataType string
}

func ensureFileMetadata(backend sql.Backend, tableName string, gen SourceGeneration, dataPath string, cacheDir string) *FileMetadata {
	meta, upgraded := ensureFileMetadataAsync(backend, tableName, gen, dataPath, cacheDir)
	if upgraded != nil {
		if full := <-upgraded; full != nil {
			return full
		}
	}
	return meta
}

// ensureFileMetadataAsync returns usable metadata as fast as possible. Fresh
// durable metadata for this exact source generation loads from disk.
// Wide and medium-to-large files can start with the schema and a row
// count. The worker publishes a full snapshot after the first quiet period.
func ensureFileMetadataAsync(backend sql.Backend, tableName string, gen SourceGeneration, dataPath string, cacheDir string) (*FileMetadata, <-chan *FileMetadata) {
	if backend == nil || strings.TrimSpace(tableName) == "" || strings.TrimSpace(cacheDir) == "" || gen.Path == "" {
		return nil, nil
	}
	path := metadataPathForSource(cacheDir, gen.Path)
	if meta, err := loadFileMetadata(path); err == nil && metadataFresh(meta, gen) {
		return meta, nil
	}
	columns, err := metadataColumns(backend, tableName)
	if err != nil || len(columns) == 0 {
		log.Printf("Piv metadata schema unavailable path=%s err=%v", gen.Path, err)
		return nil, nil
	}
	// Row counts can use the Parquet footer. Read the full stats up front
	// when the optional workbook learner needs cardinalities immediately.
	var basic *FileMetadata
	schemaOnly := false
	if _, ok := backend.(sql.TableDescriber); ok && envBoolDefault("PIV_FILE_METADATA_DEFER", true) && !envBoolDefault("PIV_WORKBOOK_AGGREGATE", false) &&
		(gen.Size >= 64<<10 || len(columns) >= metadataDeferWideColumns) {
		rows := countTableRows(backend, tableName)
		if rows >= 0 && metadataDeferDecision(&FileMetadata{RowCount: rows}, columns).Defer {
			basic = metadataFromStats(gen, dataPath, columns, sql.Row{"__piv_row_count": rows})
			schemaOnly = true
		}
	}
	if basic == nil {
		basic, err = scanFileStats(backend, tableName, gen, dataPath, columns)
		if err != nil {
			log.Printf("Piv metadata build skipped path=%s err=%v", gen.Path, err)
			return nil, nil
		}
	}
	basic.path = path
	if !metadataDeferDecision(basic, columns).Defer {
		return finishFileMetadata(backend, tableName, gen, basic, columns), nil
	}
	basic.activity = newProfileActivity()
	upgraded := make(chan *FileMetadata, 1)
	hook := enrichmentStartHook
	go func() {
		defer close(upgraded)
		idle := &idleProfileBackend{Backend: backend, activity: basic.activity}
		if idle.activity.wait() != nil {
			return
		}
		select {
		case backgroundEnrichSlots <- struct{}{}:
			defer func() { <-backgroundEnrichSlots }()
		case <-idle.activity.done:
			return
		}
		if hook != nil {
			hook(gen)
		}
		if !gen.Matches() {
			return
		}
		// A second connection may have finished this exact generation
		// while we waited for the single background slot.
		if cached, err := loadFileMetadata(path); err == nil && metadataFresh(cached, gen) {
			upgraded <- cached
			return
		}
		snapshot := basic
		if schemaOnly {
			stats, err := scanFileStats(idle, tableName, gen, dataPath, columns)
			if err != nil || !gen.Matches() {
				return
			}
			stats.path, stats.activity = path, basic.activity
			snapshot = stats
		}
		full := finishFileMetadata(idle, tableName, gen, snapshot, columns)
		if gen.Matches() {
			upgraded <- full
		}
	}()
	return basic, upgraded
}

// backgroundEnrichSlots bounds concurrent background enrichment when several
// files open at once: each build already parallelizes inside DuckDB, so
// running them one at a time keeps foreground queries responsive.
var backgroundEnrichSlots = make(chan struct{}, 1)

// enrichmentStartHook lets tests hold a background enrichment at a known
// point to make replacement races deterministic. Nil in production.
var enrichmentStartHook func(SourceGeneration)

func finishFileMetadata(backend sql.Backend, tableName string, gen SourceGeneration, basic *FileMetadata, columns []metadataColumnInfo) *FileMetadata {
	full, enrichErr := enrichFileMetadata(backend, tableName, gen.Path, basic, columns)
	if enrichErr != nil {
		// Likely a backend shutdown race or a per-column query failure. Keep
		// whatever enrichment succeeded for this session, but do not persist a
		// degraded file that would be trusted as fresh on the next start.
		log.Printf("Piv metadata enrich incomplete path=%s err=%v", gen.Path, enrichErr)
		return full
	}
	if err := publishFileMetadata(full.path, full, gen); err != nil && !errors.Is(err, ErrSourceChanged) {
		log.Printf("Piv metadata write failed path=%s err=%v", full.path, err)
	}
	return full
}

// EnsureFileMetadata builds or loads metadata for one source generation.
func EnsureFileMetadata(backend sql.Backend, tableName string, gen SourceGeneration, dataPath string, cacheDir string) *FileMetadata {
	return ensureFileMetadata(backend, tableName, gen, dataPath, cacheDir)
}

// EnsureFileMetadataAsync is the deferred-enrichment variant for callers that
// can swap upgraded metadata into a wrapped backend; see UpgradeMetadataBackend.
func EnsureFileMetadataAsync(backend sql.Backend, tableName string, gen SourceGeneration, dataPath string, cacheDir string) (*FileMetadata, <-chan *FileMetadata) {
	return ensureFileMetadataAsync(backend, tableName, gen, dataPath, cacheDir)
}

func (m *FileMetadata) Path() string {
	if m == nil {
		return ""
	}
	return m.path
}

func metadataPathForSource(cacheDir string, sourcePath string) string {
	return filepath.Join(cacheDir, sourceHash(sourcePath)+".metadata.json")
}

func metadataFresh(meta *FileMetadata, gen SourceGeneration) bool {
	if meta == nil || meta.Partial || meta.Version != fileMetadataVersion {
		return false
	}
	if !strings.EqualFold(filepath.Clean(meta.SourcePath), filepath.Clean(gen.Path)) {
		return false
	}
	return meta.Generation != "" && meta.Generation == gen.ID()
}

func loadFileMetadata(path string) (*FileMetadata, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var meta FileMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	meta.path = path
	meta.index()
	return &meta, nil
}

// metadataPublishMu serializes publish decisions in this process so a
// delayed worker for an older generation cannot interleave with a newer one.
var metadataPublishMu sync.Mutex

// publishFileMetadata persists metadata only while the source still has the
// generation it was computed from, and never replaces a file that already
// describes the current generation with one for another generation.
func publishFileMetadata(path string, meta *FileMetadata, gen SourceGeneration) error {
	metadataPublishMu.Lock()
	defer metadataPublishMu.Unlock()
	if meta == nil || meta.Generation != gen.ID() || !gen.Matches() {
		return ErrSourceChanged
	}
	return writeFileMetadata(path, meta)
}

func buildFileMetadata(backend sql.Backend, tableName string, gen SourceGeneration, dataPath string) (*FileMetadata, error) {
	basic, columns, err := buildBasicFileMetadata(backend, tableName, gen, dataPath)
	if err != nil {
		return nil, err
	}
	full, err := enrichFileMetadata(backend, tableName, gen.Path, basic, columns)
	if err != nil {
		return nil, err
	}
	return full, nil
}

// buildBasicFileMetadata is the synchronous stats path.
func buildBasicFileMetadata(backend sql.Backend, tableName string, gen SourceGeneration, dataPath string) (*FileMetadata, []metadataColumnInfo, error) {
	columns, err := metadataColumns(backend, tableName)
	if err != nil {
		return nil, nil, err
	}
	if len(columns) == 0 {
		return nil, nil, fmt.Errorf("no columns found for metadata table %s", tableName)
	}
	basic, err := scanFileStats(backend, tableName, gen, dataPath, columns)
	return basic, columns, err
}

func scanFileStats(backend sql.Backend, tableName string, gen SourceGeneration, dataPath string, columns []metadataColumnInfo) (*FileMetadata, error) {
	statsStarted := time.Now()
	stats, err := metadataColumnStats(backend, tableName, columns)
	if err != nil {
		return nil, err
	}
	out := metadataFromStats(gen, dataPath, columns, stats)
	if envBoolDefault("PIV_FILE_METADATA_LOG", false) {
		log.Printf("Piv metadata stats path=%s cols=%d rows=%d stats=%s", gen.Path, len(columns), out.RowCount, time.Since(statsStarted).Round(time.Millisecond))
	}
	return out, nil
}

func metadataFromStats(gen SourceGeneration, dataPath string, columns []metadataColumnInfo, stats sql.Row) *FileMetadata {
	rowCount := int64(0)
	if raw, ok := stats["__piv_row_count"]; ok {
		rowCount = metadataInt64(raw)
	}
	out := &FileMetadata{
		Version:       fileMetadataVersion,
		SourcePath:    filepath.Clean(gen.Path),
		SourceSize:    gen.Size,
		SourceModTime: gen.ModTime.UTC().Format(time.RFC3339Nano),
		Generation:    gen.ID(),
		DataPath:      filepath.Clean(dataPath),
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339Nano),
		RowCount:      rowCount,
		Columns:       make([]ColumnMetadata, 0, len(columns)),
	}
	for idx, col := range columns {
		out.Columns = append(out.Columns, ColumnMetadata{
			Name:              col.Name,
			DataType:          col.DataType,
			NullCount:         metadataInt64(stats[fmt.Sprintf("__piv_null_%d", idx)]),
			Min:               metadataString(stats[fmt.Sprintf("__piv_min_%d", idx)]),
			Max:               metadataString(stats[fmt.Sprintf("__piv_max_%d", idx)]),
			ApproxCardinality: metadataInt64(stats[fmt.Sprintf("__piv_approx_%d", idx)]),
		})
	}
	out.index()
	return out
}

// enrichFileMetadata adds the expensive per-column top-value/exact-cardinality
// scans and rollup scans on top of basic stats. It never mutates basic, so a
// caller may keep serving basic from other goroutines while this runs.
func enrichFileMetadata(backend sql.Backend, tableName string, sourcePath string, basic *FileMetadata, columns []metadataColumnInfo) (*FileMetadata, error) {
	enrichStarted := time.Now()
	out := *basic
	out.Columns = append([]ColumnMetadata(nil), basic.Columns...)
	out.byColumn = nil
	out.GeneratedAt = time.Now().UTC().Format(time.RFC3339Nano)

	exactMax := 200000
	topMax := 10000000
	topLimit := 10000
	if exactMax < 0 {
		exactMax = 0
	}
	if topMax < 0 {
		topMax = 0
	}
	if topLimit < 1 {
		topLimit = 1
	}
	// SUM-ranked lists only pay off where Data Limit actually caps the axis,
	// and only the default and first larger window are worth persisting
	// (Top 1000 and Top 2000 need one extra entry each to know a hidden
	// remainder exists).
	sumRankMinCardinality := datalimit.VisibleRowsFromEnv()
	if sumRankMinCardinality <= 0 {
		sumRankMinCardinality = math.MaxInt32
	}
	sumRankLimit := 2*sumRankMinCardinality + 1
	if sumRankLimit > topLimit {
		sumRankLimit = topLimit
	}
	var firstErr error
	var publishedPreview bool
	topsStarted := time.Now()
	pending := make([]int, len(out.Columns))
	for idx := range pending {
		pending[idx] = idx
	}
	for len(pending) > 0 {
		idx, requested := basic.activity.nextColumn(pending, out.Columns)
		pending = pending[1:]
		meta := &out.Columns[idx]
		wantExact := meta.ApproxCardinality > 0 && meta.ApproxCardinality <= int64(exactMax)
		if meta.ApproxCardinality > 0 && meta.ApproxCardinality <= int64(topMax) {
			sumColumns := metadataSumColumns(columns, meta.Name)
			var top []TopValue
			var exact *int64
			var err error
			if len(sumColumns) > 0 && meta.ApproxCardinality > int64(sumRankMinCardinality) {
				top, exact, meta.TopValuesBySum, err = metadataRankings(backend, tableName, meta.Name, topLimit, sumRankLimit, sumColumns)
			} else {
				top, exact, err = metadataTopValues(backend, tableName, meta.Name, topLimit, wantExact, sumColumns)
			}
			if err == nil {
				// Per-member sums only serve the Top 1000/Top 2000 windows of
				// count-ranked multi-measure previews; dropping them past
				// that window keeps the payload a fraction of the size.
				for i := sumRankLimit; i < len(top); i++ {
					top[i].Sums = nil
				}
				meta.TopValues = top
				if exact != nil {
					meta.ExactCardinality = exact
				}
			} else if firstErr == nil {
				firstErr = err
			}
		}
		if wantExact && meta.ExactCardinality == nil {
			if exact, err := metadataExactCardinality(backend, tableName, meta.Name); err == nil {
				meta.ExactCardinality = &exact
			} else if firstErr == nil {
				firstErr = err
			}
		}
		// Make the first requested ranking available to Execute before the
		// other fields finish. An interrupted preview must never count as a
		// completed index on the next open.
		if requested && !publishedPreview && len(pending) > 0 && len(meta.TopValues) > 0 && len(out.Columns) >= 4 {
			gen, err := CurrentSourceGeneration(sourcePath)
			if err != nil || gen.ID() != out.Generation {
				return nil, ErrSourceChanged
			}
			preview := out
			preview.Partial = true
			publishedPreview = publishFileMetadata(out.path, &preview, gen) == nil
		}
	}
	topsElapsed := time.Since(topsStarted)
	rollupsStarted := time.Now()
	out.Rollups = buildRollupMetadata(backend, tableName, columns)
	if envBoolDefault("PIV_FILE_METADATA_LOG", false) {
		log.Printf(
			"Piv metadata enrich path=%s cols=%d tops=%s rollups=%s total=%s err=%v",
			sourcePath,
			len(columns),
			topsElapsed.Round(time.Millisecond),
			time.Since(rollupsStarted).Round(time.Millisecond),
			time.Since(enrichStarted).Round(time.Millisecond),
			firstErr,
		)
	}
	out.index()
	return &out, firstErr
}

func metadataColumns(backend sql.Backend, tableName string) ([]metadataColumnInfo, error) {
	rows, err := sql.TableColumns(backend, tableName)
	if err != nil {
		return nil, err
	}
	out := make([]metadataColumnInfo, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(fmt.Sprintf("%v", row["column_name"]))
		if name == "" {
			continue
		}
		out = append(out, metadataColumnInfo{
			Name:     name,
			DataType: strings.ToUpper(strings.TrimSpace(fmt.Sprintf("%v", row["data_type"]))),
		})
	}
	return out, nil
}

func metadataColumnStats(backend sql.Backend, tableName string, columns []metadataColumnInfo) (sql.Row, error) {
	selects := []string{"COUNT(*) AS " + quoteIdentifier("__piv_row_count")}
	for idx, col := range columns {
		qcol := quoteIdentifier(col.Name)
		selects = append(selects,
			fmt.Sprintf("COUNT(*) - COUNT(%s) AS %s", qcol, quoteIdentifier(fmt.Sprintf("__piv_null_%d", idx))),
			fmt.Sprintf("MIN(%s) AS %s", qcol, quoteIdentifier(fmt.Sprintf("__piv_min_%d", idx))),
			fmt.Sprintf("MAX(%s) AS %s", qcol, quoteIdentifier(fmt.Sprintf("__piv_max_%d", idx))),
			fmt.Sprintf("approx_count_distinct(%s) AS %s", qcol, quoteIdentifier(fmt.Sprintf("__piv_approx_%d", idx))),
		)
	}
	rows, err := backend.Execute(fmt.Sprintf("SELECT %s FROM %s", strings.Join(selects, ", "), quoteIdentifier(tableName)))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return sql.Row{}, nil
	}
	return rows[0], nil
}

func metadataExactCardinality(backend sql.Backend, tableName string, column string) (int64, error) {
	rows, err := backend.Execute(fmt.Sprintf(
		"SELECT COUNT(DISTINCT %s) AS exact_cardinality FROM %s",
		quoteIdentifier(column),
		quoteIdentifier(tableName),
	))
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	return metadataInt64(rows[0]["exact_cardinality"]), nil
}

// metadataTopValues fetches the top values for one column in a single scan.
// With withExact it also returns the exact non-null distinct count computed
// over the same grouped scan, so callers do not need a separate COUNT(DISTINCT)
// pass. Even without withExact, a result smaller than limit means the grouped
// scan saw every distinct value, so the exact count is still known for free.
// sumColumns are numeric columns whose per-group SUMs ride the same scan into
// TopValue.Sums.
func metadataTopValues(backend sql.Backend, tableName string, column string, limit int, withExact bool, sumColumns []string) ([]TopValue, *int64, error) {
	col := quoteIdentifier(column)
	sumSelects := make([]string, 0, len(sumColumns))
	for idx, sumColumn := range sumColumns {
		sumSelects = append(sumSelects, fmt.Sprintf(", SUM(%s) AS %s", quoteIdentifier(sumColumn), quoteIdentifier(fmt.Sprintf("__piv_sum_%d", idx))))
	}
	sumOuter := make([]string, 0, len(sumColumns))
	for idx := range sumColumns {
		sumOuter = append(sumOuter, ", "+quoteIdentifier(fmt.Sprintf("__piv_sum_%d", idx)))
	}
	var query string
	if withExact {
		query = fmt.Sprintf(
			"SELECT member_value, row_count%s, COUNT(member_value) OVER () AS distinct_count FROM (SELECT %s AS member_value, COUNT(*) AS row_count%s FROM %s GROUP BY %s) AS __piv_top_groups ORDER BY row_count DESC, member_value LIMIT %d",
			strings.Join(sumOuter, ""),
			col,
			strings.Join(sumSelects, ""),
			quoteIdentifier(tableName),
			col,
			limit,
		)
	} else {
		query = fmt.Sprintf(
			"SELECT %s AS member_value, COUNT(*) AS row_count%s FROM %s GROUP BY %s ORDER BY row_count DESC, member_value LIMIT %d",
			col,
			strings.Join(sumSelects, ""),
			quoteIdentifier(tableName),
			col,
			limit,
		)
	}
	rows, err := backend.Execute(query)
	if err != nil {
		return nil, nil, err
	}
	out := make([]TopValue, 0, len(rows))
	nonNull := int64(0)
	for _, row := range rows {
		if row["member_value"] != nil {
			nonNull++
		}
		out = append(out, metadataTopValueFromRow(row, sumColumns))
	}
	var exact *int64
	if withExact && len(rows) > 0 {
		value := metadataInt64(rows[0]["distinct_count"])
		exact = &value
	} else if len(rows) < limit {
		exact = &nonNull
	}
	return out, exact, nil
}

// metadataRankings builds the count ranking and every SUM ranking with one
// grouped scan: the per-member aggregate is a MATERIALIZED CTE, and each
// ranking is a cheap top-N over it. It is a single statement on purpose —
// the backend is a connection pool, so temp tables would not be visible
// across calls. Every entry carries the count and all sums so multi-measure
// previews can be served from any list.
func metadataRankings(backend sql.Backend, tableName, column string, countLimit, limit int, sumColumns []string) ([]TopValue, *int64, map[string][]TopValue, error) {
	sumSelects := make([]string, 0, len(sumColumns))
	for idx, sumColumn := range sumColumns {
		sumSelects = append(sumSelects, fmt.Sprintf(", SUM(%s) AS %s", quoteIdentifier(sumColumn), quoteIdentifier(fmt.Sprintf("__piv_sum_%d", idx))))
	}
	// Count over the grouped relation, keeping SQL NULL out of cardinality.
	// Only number the bounded top lists, never sort all groups for ROW_NUMBER.
	branches := []string{fmt.Sprintf("SELECT -1 AS __piv_rank_by, ROW_NUMBER() OVER (ORDER BY row_count DESC, member_value) AS __piv_rn, * FROM (SELECT * FROM __piv_groups ORDER BY row_count DESC, member_value LIMIT %d)", countLimit)}
	for idx := range sumColumns {
		order := fmt.Sprintf("%s DESC NULLS LAST, member_value NULLS FIRST", quoteIdentifier(fmt.Sprintf("__piv_sum_%d", idx)))
		branches = append(branches, fmt.Sprintf(
			"SELECT %d AS __piv_rank_by, ROW_NUMBER() OVER (ORDER BY %s) AS __piv_rn, * FROM (SELECT * FROM __piv_groups ORDER BY %s LIMIT %d)",
			idx, order, order, limit,
		))
	}
	query := fmt.Sprintf(
		"WITH __piv_groups AS MATERIALIZED (SELECT %s AS member_value, COUNT(*) AS row_count%s FROM %s GROUP BY %s)\nSELECT r.*, c.distinct_count FROM (\n%s\n) r CROSS JOIN (SELECT COUNT(member_value) AS distinct_count FROM __piv_groups) c ORDER BY __piv_rank_by, __piv_rn",
		quoteIdentifier(column),
		strings.Join(sumSelects, ""),
		quoteIdentifier(tableName),
		quoteIdentifier(column),
		strings.Join(branches, "\nUNION ALL\n"),
	)
	rows, err := backend.Execute(query)
	if err != nil {
		return nil, nil, nil, err
	}
	out := make(map[string][]TopValue, len(sumColumns))
	var counts []TopValue
	distinct := int64(0)
	for _, row := range rows {
		rankBy := int(metadataInt64(row["__piv_rank_by"]))
		if rankBy == -1 {
			distinct = metadataInt64(row["distinct_count"])
			counts = append(counts, metadataTopValueFromRow(row, sumColumns))
			continue
		}
		if rankBy < 0 || rankBy >= len(sumColumns) {
			continue
		}
		out[sumColumns[rankBy]] = append(out[sumColumns[rankBy]], metadataTopValueFromRow(row, sumColumns))
	}
	return counts, &distinct, out, nil
}

func metadataTopValueFromRow(row sql.Row, sumColumns []string) TopValue {
	entry := TopValue{
		Value: metadataMemberString(row["member_value"]),
		Count: metadataInt64(row["row_count"]),
	}
	for idx, sumColumn := range sumColumns {
		raw := row[fmt.Sprintf("__piv_sum_%d", idx)]
		if raw == nil {
			continue
		}
		if value, ok := metadataFloat64(raw); ok {
			if entry.Sums == nil {
				entry.Sums = make(map[string]float64, len(sumColumns))
			}
			entry.Sums[sumColumn] = value
		}
	}
	return entry
}

// metadataSumColumnLimit bounds how many numeric columns ride each top-values
// scan; wide fact tables would otherwise multiply metadata size.
const metadataSumColumnLimit = 8

func metadataSumColumns(columns []metadataColumnInfo, exclude string) []string {
	out := make([]string, 0, metadataSumColumnLimit)
	for _, col := range columns {
		if len(out) == metadataSumColumnLimit {
			break
		}
		// Identifier and code columns (order_id, year, zip) are never
		// inferred as SUM measures, so persisting their sums would only
		// crowd out real measures from the limited slots.
		if strings.EqualFold(col.Name, exclude) || !metadataNumericType(col.DataType) || infer.IsKeyLikeColumnName(col.Name) {
			continue
		}
		out = append(out, col.Name)
	}
	return out
}

func metadataNumericType(dataType string) bool {
	upper := strings.ToUpper(dataType)
	for _, marker := range []string{"INT", "DECIMAL", "NUMERIC", "DOUBLE", "FLOAT", "REAL"} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

func metadataFloat64(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint64:
		return float64(v), true
	case interface{ Float64() float64 }:
		return v.Float64(), true
	default:
		// DECIMAL sums arrive as the driver's Decimal struct, whose
		// Float64 method has a pointer receiver.
		if v == nil {
			return 0, false
		}
		ptr := reflect.New(reflect.TypeOf(v))
		ptr.Elem().Set(reflect.ValueOf(v))
		if f, ok := ptr.Interface().(interface{ Float64() float64 }); ok {
			return f.Float64(), true
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprintf("%v", v)), 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
}

func buildRollupMetadata(backend sql.Backend, tableName string, columns []metadataColumnInfo) []RollupMetadata {
	sets := detectRollupColumnSets(columns)
	out := make([]RollupMetadata, 0, len(sets))
	for _, set := range sets {
		rollup := RollupMetadata{Name: set.name, Kind: set.kind, Levels: append([]string(nil), set.columns...)}
		for depth := 1; depth <= len(set.columns); depth++ {
			cardinality, top := metadataRollupLevel(backend, tableName, set.columns[:depth])
			rollup.Counts = append(rollup.Counts, RollupLevelMetadata{
				Depth:       depth,
				Cardinality: cardinality,
				TopValues:   top,
			})
		}
		out = append(out, rollup)
	}
	return out
}

type rollupColumnSet struct {
	name    string
	kind    string
	columns []string
}

func detectRollupColumnSets(columns []metadataColumnInfo) []rollupColumnSet {
	lookup := map[string]string{}
	for _, col := range columns {
		lookup[normalizeMetadataName(col.Name)] = col.Name
	}
	specs := []struct {
		name    string
		kind    string
		aliases [][]string
	}{
		{name: "Geography", kind: "geography", aliases: [][]string{
			{"country", "country_name"},
			{"region", "state", "province"},
			{"city", "city_name"},
		}},
		{name: "Product", kind: "product", aliases: [][]string{
			{"category", "product_category", "product_cat"},
			{"subcategory", "sub_category", "product_subcategory", "product_sub_category"},
			{"product_name", "product", "item_name", "sku"},
		}},
		{name: "Organization", kind: "organization", aliases: [][]string{
			{"division", "org_division", "business_unit"},
			{"department", "dept", "team_department"},
			{"team", "group", "workgroup"},
		}},
	}
	out := []rollupColumnSet{}
	for _, spec := range specs {
		cols := []string{}
		for _, aliases := range spec.aliases {
			if col := lookupMetadataAlias(lookup, aliases); col != "" {
				cols = append(cols, col)
			}
		}
		if len(cols) >= 2 {
			out = append(out, rollupColumnSet{name: spec.name, kind: spec.kind, columns: cols})
		}
	}
	out = append(out, detectDateRollupColumnSets(columns)...)
	return out
}

func detectDateRollupColumnSets(columns []metadataColumnInfo) []rollupColumnSet {
	names := map[string]string{}
	for _, col := range columns {
		names[strings.ToLower(col.Name)] = col.Name
	}
	out := []rollupColumnSet{}
	for _, col := range columns {
		base := strings.TrimSpace(col.Name)
		if base == "" {
			continue
		}
		year := names[strings.ToLower(base+" Year")]
		quarter := names[strings.ToLower(base+" Quarter")]
		month := names[strings.ToLower(base+" Month")]
		if year == "" || quarter == "" || month == "" {
			continue
		}
		out = append(out, rollupColumnSet{
			name:    base + " Date",
			kind:    "date",
			columns: []string{year, quarter, month},
		})
	}
	return out
}

func lookupMetadataAlias(lookup map[string]string, aliases []string) string {
	for _, alias := range aliases {
		if value := lookup[normalizeMetadataName(alias)]; value != "" {
			return value
		}
	}
	return ""
}

func metadataRollupLevel(backend sql.Backend, tableName string, columns []string) (int64, []RollupTopValue) {
	if len(columns) == 0 {
		return 0, nil
	}
	exprs := make([]string, 0, len(columns))
	groups := make([]string, 0, len(columns))
	for _, col := range columns {
		qcol := quoteIdentifier(col)
		exprs = append(exprs, qcol+" AS "+quoteIdentifier(col))
		groups = append(groups, qcol)
	}
	limit := 200
	// One grouped scan yields both the level cardinality (window count over all
	// groups before LIMIT) and the top values, instead of two scans.
	rows, err := backend.Execute(fmt.Sprintf(
		"SELECT %s, COUNT(*) AS row_count, COUNT(*) OVER () AS level_cardinality FROM %s GROUP BY %s ORDER BY row_count DESC LIMIT %d",
		strings.Join(exprs, ", "),
		quoteIdentifier(tableName),
		strings.Join(groups, ", "),
		limit,
	))
	if err != nil {
		return 0, nil
	}
	cardinality := int64(0)
	if len(rows) > 0 {
		cardinality = metadataInt64(rows[0]["level_cardinality"])
	}
	top := make([]RollupTopValue, 0, len(rows))
	for _, row := range rows {
		keys := make([]string, 0, len(columns))
		for _, col := range columns {
			keys = append(keys, metadataMemberString(row[col]))
		}
		top = append(top, RollupTopValue{Keys: keys, Count: metadataInt64(row["row_count"])})
	}
	return cardinality, top
}

func normalizeMetadataName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	replacer := strings.NewReplacer(" ", "_", "-", "_", ".", "_")
	name = replacer.Replace(name)
	for strings.Contains(name, "__") {
		name = strings.ReplaceAll(name, "__", "_")
	}
	return strings.Trim(name, "_")
}

func (m *FileMetadata) index() {
	if m == nil {
		return
	}
	m.byColumn = make(map[string]*ColumnMetadata, len(m.Columns))
	for i := range m.Columns {
		col := &m.Columns[i]
		m.byColumn[strings.ToLower(col.Name)] = col
	}
}

func (m *FileMetadata) column(column string) *ColumnMetadata {
	if m == nil {
		return nil
	}
	if m.byColumn == nil {
		m.index()
	}
	return m.byColumn[strings.ToLower(strings.TrimSpace(column))]
}

func metadataString(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprintf("%v", value)
}

func metadataMemberString(value any) string {
	if value == nil {
		return "None"
	}
	return metadataString(value)
}

func metadataInt64(value any) int64 {
	switch v := value.(type) {
	case int:
		return int64(v)
	case int32:
		return int64(v)
	case int64:
		return v
	case uint64:
		if v <= uint64(^uint64(0)>>1) {
			return int64(v)
		}
	case float64:
		return int64(v)
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return parsed
		}
	default:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(fmt.Sprintf("%v", v)), 10, 64); err == nil {
			return parsed
		}
	}
	return 0
}

func envBoolDefault(name string, defaultValue bool) bool {
	return envutil.Bool(name, defaultValue)
}

func envIntDefault(name string, defaultValue int) int {
	return envutil.Int(name, defaultValue)
}

type metadataBackend struct {
	sql.Backend
	table        string
	meta         atomic.Pointer[FileMetadata]
	activity     *profileActivity
	footerOnce   sync.Once
	footerBounds map[string]int64
}

func wrapMetadataBackend(backend sql.Backend, table string, meta *FileMetadata) sql.Backend {
	if backend == nil || meta == nil {
		return backend
	}
	wrapped := &metadataBackend{Backend: backend, table: strings.TrimSpace(table), activity: meta.activity}
	wrapped.meta.Store(meta)
	return wrapped
}

func WrapMetadataBackend(backend sql.Backend, table string, meta *FileMetadata) sql.Backend {
	return wrapMetadataBackend(backend, table, meta)
}

// SetMetadata atomically swaps the metadata served by the wrapper; readers on
// other goroutines see either the old or the new snapshot.
func (b *metadataBackend) SetMetadata(meta *FileMetadata) {
	if b == nil || meta == nil {
		return
	}
	b.meta.Store(meta)
}

func (b *metadataBackend) metadata() *FileMetadata {
	if b == nil {
		return nil
	}
	return b.meta.Load()
}

// UpgradeMetadataBackend swaps enriched metadata into a wrapped backend once
// the deferred build delivers it. It is a no-op for nil channels or backends
// that are not metadata wrappers.
func UpgradeMetadataBackend(backend sql.Backend, upgraded <-chan *FileMetadata) {
	if backend == nil || upgraded == nil {
		return
	}
	wrapped, ok := backend.(*metadataBackend)
	if !ok {
		return
	}
	go func() {
		if full := <-upgraded; full != nil {
			wrapped.SetMetadata(full)
		}
	}()
}

func (b *metadataBackend) Close() error {
	if b.activity != nil {
		b.activity.close()
	}
	if closer, ok := b.Backend.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}

// Reuse the schema that was just read for this generation during inference.
// Allocate new rows so callers cannot mutate the published metadata.
func (b *metadataBackend) DescribeTable(table string) ([]sql.Row, error) {
	if m := b.metadata(); m != nil && table == b.table && len(m.Columns) > 0 {
		rows := make([]sql.Row, 0, len(m.Columns))
		for _, c := range m.Columns {
			rows = append(rows, sql.Row{"column_name": c.Name, "data_type": c.DataType})
		}
		return rows, nil
	}
	return sql.TableColumns(b.Backend, table)
}

// schemaTypeLookupEnabled lets tests compare against the catalog path.
var schemaTypeLookupEnabled = true

// ResolveColumnType answers discovery type lookups from the published
// metadata snapshot of this source generation. The basic stats scan reads
// every column of the relation (including derived time columns) from
// information_schema, so the snapshot is a complete schema for b.table.
// Matching is exact on both names, mirroring the catalog query.
func (b *metadataBackend) ResolveColumnType(table string, column string) (string, sql.SchemaLookupStatus) {
	if !schemaTypeLookupEnabled || b == nil || table != b.table {
		return "", sql.SchemaUnavailable
	}
	meta := b.metadata() // one snapshot for the whole lookup
	if meta == nil || len(meta.Columns) == 0 {
		return "", sql.SchemaUnavailable
	}
	for i := range meta.Columns {
		if meta.Columns[i].Name == column {
			if strings.TrimSpace(meta.Columns[i].DataType) == "" {
				return "", sql.SchemaUnavailable
			}
			return meta.Columns[i].DataType, sql.SchemaColumnFound
		}
	}
	return "", sql.SchemaColumnMissing
}

func (b *metadataBackend) GetApproxCountDistinct(table string, column string) (int, error) {
	if b.matches(table) {
		if col := b.metadata().column(column); col != nil && col.ApproxCardinality > 0 {
			return int(col.ApproxCardinality), nil
		}
	}
	return b.Backend.GetApproxCountDistinct(table, column)
}

func (b *metadataBackend) GetTopDistinctValues(table string, column string, limit int) ([]string, error) {
	if b.matches(table) {
		if values := metadataTopValueStrings(b.metadata().topValues(column), limit); len(values) > 0 {
			return values, nil
		}
	}
	return b.Backend.GetTopDistinctValues(table, column, limit)
}

func (b *metadataBackend) GetDistinctValues(table string, column string, limit *int) ([]string, error) {
	if b.matches(table) {
		if values, ok := metadataDistinctValueStrings(b.metadata().column(column), b.metadata().topValues(column), limit); ok {
			return values, nil
		}
	}
	return b.Backend.GetDistinctValues(table, column, limit)
}

func (b *metadataBackend) SearchDistinctValues(table string, column string, term string, limit int, mode string) ([]string, error) {
	if b.matches(table) {
		if values, ok := metadataSearchValueStrings(b.metadata().column(column), b.metadata().topValues(column), term, limit, mode); ok {
			return values, nil
		}
	}
	return b.Backend.SearchDistinctValues(table, column, term, limit, mode)
}

func (b *metadataBackend) matches(table string) bool {
	return b != nil && b.metadata() != nil && strings.EqualFold(strings.Trim(table, `"`), strings.Trim(b.table, `"`))
}

// WorkbookColumn exposes only generation-bound information already in memory.
func (b *metadataBackend) WorkbookColumn(table, generation, name string) (typ string, cardinality, rows int64, ok bool) {
	m := b.metadata()
	if m == nil || table != b.table || generation == "" || generation != m.Generation {
		return
	}
	c := m.column(name)
	if c == nil || c.Name != name {
		return
	}
	return c.DataType, c.ApproxCardinality, m.RowCount, true
}

func (b *metadataBackend) WorkbookGenerationCurrent(generation string) bool {
	m := b.metadata()
	if m == nil || generation != m.Generation {
		return false
	}
	gen, err := CurrentSourceGeneration(m.SourcePath)
	return err == nil && gen.ID() == generation
}

func metadataTopValueStrings(top []TopValue, limit int) []string {
	if len(top) == 0 {
		return nil
	}
	if limit < 1 || limit > len(top) {
		limit = len(top)
	}
	out := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, top[i].Value)
	}
	return out
}

func metadataDistinctValueStrings(col *ColumnMetadata, top []TopValue, limit *int) ([]string, bool) {
	if col == nil || col.ExactCardinality == nil || int64(len(top)) < *col.ExactCardinality {
		return nil, false
	}
	values := make([]string, 0, len(top))
	for _, item := range top {
		values = append(values, item.Value)
	}
	sort.Strings(values)
	if limit != nil && *limit > 0 && *limit < len(values) {
		values = values[:*limit]
	}
	return values, true
}

func metadataSearchValueStrings(col *ColumnMetadata, top []TopValue, term string, limit int, mode string) ([]string, bool) {
	values, ok := metadataDistinctValueStrings(col, top, nil)
	if !ok {
		return nil, false
	}
	term = strings.ToLower(strings.TrimSpace(term))
	mode = strings.ToLower(strings.TrimSpace(mode))
	if limit < 1 {
		limit = 1
	}
	out := make([]string, 0, min(limit, len(values)))
	for _, value := range values {
		normalized := strings.ToLower(value)
		matched := false
		switch mode {
		case "exact":
			matched = normalized == term
		case "contains":
			matched = strings.Contains(normalized, term)
		default:
			matched = strings.HasPrefix(normalized, term)
		}
		if matched {
			out = append(out, value)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, true
}
