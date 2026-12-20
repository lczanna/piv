// Data Limit level-count and result caches (in-process plus the versioned
// *.levelcounts.json sidecar), and the durable file-metadata fast paths that
// answer unfiltered first-level windows without a SQL scan.
package execute

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"piv/internal/metastore"
	"piv/internal/model"
	sqlbackend "piv/internal/sql"
)

type stagedPrelimitRunner struct {
	drill       *drillOptimizer
	ctx         context.Context
	speculative bool
	drillTake   int
	backend     sqlbackend.Backend
	cachePrefix string
	// axisFits is true only when a single field, including the total,
	// leaves room in the legacy tuple budget.
	axisFits bool
	profile  sqlbackend.QueryProfile
}

var stagedLevelCountCache = struct {
	mu      sync.Mutex
	entries map[string]stagedLevelCount
}{
	entries: map[string]stagedLevelCount{},
}

var stagedQueryResultCache = struct {
	mu      sync.Mutex
	entries map[string]*sqlbackend.ColumnarResult
}{
	entries: map[string]*sqlbackend.ColumnarResult{},
}

var stagedLevelCountDiskCacheMu sync.Mutex

// Version 2 added exactness tracking to entries; older files are discarded
// and repopulate on demand.
const stagedLevelCountDiskCacheVersion = 2

func stagedLevelCountCacheKey(cube *model.CubeConfig, translated *sqlbackend.TranslatedQuery, aliases []string) string {
	if translated == nil || len(aliases) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(cubeSourceSignature(cube))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(translated.SourceSQL))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(translated.WhereSQL))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(translated.HavingSQL))
	for _, alias := range aliases {
		b.WriteByte('|')
		b.WriteString(alias)
		b.WriteByte('=')
		b.WriteString(strings.TrimSpace(translated.DimensionSQL[alias]))
	}
	sum := sha1.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func cubeSourceSignature(cube *model.CubeConfig) string {
	if cube == nil || cube.Source.DuckDB == nil {
		return ""
	}
	keys := []string{"path", "table", "metadata_path", "source_generation", "source_path", "source_size", "source_mod_time", "level_count_cache_path"}
	parts := make([]string, 0, len(keys)+1)
	parts = append(parts, cube.Name)
	for _, key := range keys {
		if raw, ok := cube.Source.DuckDB[key]; ok {
			parts = append(parts, key+"="+strings.TrimSpace(fmt.Sprintf("%v", raw)))
		}
	}
	if fingerprint := stagedLevelCountDiskCacheFingerprint(cube); fingerprint != "" {
		parts = append(parts, "cache_fingerprint="+fingerprint)
	}
	return strings.Join(parts, "|")
}

// stagedLevelCount carries a hierarchy level count along with whether it came
// from an exact scan or an approximate cardinality estimate, so downstream
// Others labels do not present estimates as exact numbers.
type stagedLevelCount struct {
	Count int  `json:"count"`
	Exact bool `json:"exact"`
}

func stagedLevelCountCacheGet(key string) (stagedLevelCount, bool) {
	if key == "" || !envBool("PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", true) {
		return stagedLevelCount{}, false
	}
	stagedLevelCountCache.mu.Lock()
	defer stagedLevelCountCache.mu.Unlock()
	value, ok := stagedLevelCountCache.entries[key]
	return value, ok
}

func stagedLevelCountCacheSet(key string, value stagedLevelCount) {
	if key == "" || value.Count < 0 || !envBool("PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", true) {
		return
	}
	stagedLevelCountCache.mu.Lock()
	defer stagedLevelCountCache.mu.Unlock()
	stagedLevelCountCache.entries[key] = value
	maxEntries := 4096
	if maxEntries > 0 && len(stagedLevelCountCache.entries) > maxEntries {
		stagedLevelCountCache.entries = map[string]stagedLevelCount{key: value}
	}
}

func stagedQueryResultCacheKey(prefix string, sqlText string) string {
	prefix = strings.TrimSpace(prefix)
	sqlText = strings.TrimSpace(sqlText)
	if prefix == "" || sqlText == "" || !envBool("PIV_DATA_LIMIT_QUERY_RESULT_CACHE", true) {
		return ""
	}
	sum := sha1.Sum([]byte(prefix + "\x00" + sqlText))
	return hex.EncodeToString(sum[:])
}

func stagedQueryResultCacheGet(key string) (*sqlbackend.ColumnarResult, bool) {
	if key == "" || !envBool("PIV_DATA_LIMIT_QUERY_RESULT_CACHE", true) {
		return nil, false
	}
	stagedQueryResultCache.mu.Lock()
	defer stagedQueryResultCache.mu.Unlock()
	payload, ok := stagedQueryResultCache.entries[key]
	return payload, ok && payload != nil
}

func stagedQueryResultCacheSet(key string, payload *sqlbackend.ColumnarResult) {
	if key == "" || payload == nil || !envBool("PIV_DATA_LIMIT_QUERY_RESULT_CACHE", true) {
		return
	}
	maxRows := 20000
	if maxRows > 0 && payload.RowCount() > maxRows {
		return
	}
	stagedQueryResultCache.mu.Lock()
	defer stagedQueryResultCache.mu.Unlock()
	stagedQueryResultCache.entries[key] = payload
	maxEntries := 128
	if maxEntries > 0 && len(stagedQueryResultCache.entries) > maxEntries {
		stagedQueryResultCache.entries = map[string]*sqlbackend.ColumnarResult{key: payload}
	}
}

type stagedLevelCountDiskCacheFile struct {
	Version             int                         `json:"version"`
	MetadataFingerprint string                      `json:"metadata_fingerprint"`
	Entries             map[string]stagedLevelCount `json:"entries"`
}

func stagedLevelCountDiskCacheGet(cube *model.CubeConfig, key string) (stagedLevelCount, bool) {
	if key == "" || !envBool("PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", true) || !envBool("PIV_DATA_LIMIT_LEVEL_COUNT_DISK_CACHE", true) {
		return stagedLevelCount{}, false
	}
	path := stagedLevelCountDiskCachePath(cube)
	fingerprint := stagedLevelCountDiskCacheFingerprint(cube)
	if path == "" || fingerprint == "" {
		return stagedLevelCount{}, false
	}
	stagedLevelCountDiskCacheMu.Lock()
	defer stagedLevelCountDiskCacheMu.Unlock()
	cache, ok := readStagedLevelCountDiskCacheFile(path, fingerprint)
	if !ok || cache.Entries == nil {
		return stagedLevelCount{}, false
	}
	value, ok := cache.Entries[key]
	return value, ok
}

func stagedLevelCountDiskCacheSet(cube *model.CubeConfig, key string, value stagedLevelCount) {
	if key == "" || value.Count < 0 || !envBool("PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", true) || !envBool("PIV_DATA_LIMIT_LEVEL_COUNT_DISK_CACHE", true) {
		return
	}
	path := stagedLevelCountDiskCachePath(cube)
	fingerprint := stagedLevelCountDiskCacheFingerprint(cube)
	if path == "" || fingerprint == "" {
		return
	}
	stagedLevelCountDiskCacheMu.Lock()
	defer stagedLevelCountDiskCacheMu.Unlock()
	cache, ok := readStagedLevelCountDiskCacheFile(path, fingerprint)
	if !ok || cache.Entries == nil {
		cache = stagedLevelCountDiskCacheFile{
			Version:             stagedLevelCountDiskCacheVersion,
			MetadataFingerprint: fingerprint,
			Entries:             map[string]stagedLevelCount{},
		}
	}
	cache.Entries[key] = value
	maxEntries := 16384
	if maxEntries > 0 && len(cache.Entries) > maxEntries {
		cache.Entries = map[string]stagedLevelCount{key: value}
	}
	_ = writeStagedLevelCountDiskCacheFile(path, cache)
}

func stagedLevelCountDiskCachePath(cube *model.CubeConfig) string {
	metaPath := cubeMetadataPath(cube)
	if metaPath == "" {
		if cube == nil || cube.Source.DuckDB == nil {
			return ""
		}
		raw, ok := cube.Source.DuckDB["level_count_cache_path"]
		if !ok {
			return ""
		}
		return strings.TrimSpace(fmt.Sprintf("%v", raw))
	}
	return metaPath + ".levelcounts.json"
}

func stagedLevelCountDiskCacheFingerprint(cube *model.CubeConfig) string {
	// Level counts depend only on the source data, so the source generation
	// is the exact identity. Deriving it from the metadata file instead let a
	// replacement file read the previous file's counts while its own
	// metadata was still being built.
	if gen := cubeSourceGeneration(cube); gen != "" {
		return "generation:" + gen
	}
	if fingerprint := stagedMetadataFingerprint(cubeMetadataPath(cube)); fingerprint != "" {
		return "metadata:" + fingerprint
	}
	if cube == nil || cube.Source.DuckDB == nil {
		return ""
	}
	parts := make([]string, 0, 3)
	for _, key := range []string{"source_path", "source_size", "source_mod_time"} {
		raw, ok := cube.Source.DuckDB[key]
		value := strings.TrimSpace(fmt.Sprintf("%v", raw))
		if !ok || value == "" {
			continue
		}
		parts = append(parts, key+"="+value)
	}
	if len(parts) == 0 {
		return ""
	}
	return "source:" + strings.Join(parts, ";")
}

func readStagedLevelCountDiskCacheFile(path string, fingerprint string) (stagedLevelCountDiskCacheFile, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return stagedLevelCountDiskCacheFile{}, false
	}
	var cache stagedLevelCountDiskCacheFile
	if err := json.Unmarshal(data, &cache); err != nil {
		return stagedLevelCountDiskCacheFile{}, false
	}
	if cache.Version != stagedLevelCountDiskCacheVersion || cache.MetadataFingerprint != fingerprint {
		return stagedLevelCountDiskCacheFile{}, false
	}
	return cache, true
}

func writeStagedLevelCountDiskCacheFile(path string, cache stagedLevelCountDiskCacheFile) error {
	data, err := json.Marshal(cache)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type stagedFileMetadata struct {
	Version       int                    `json:"version"`
	Generation    string                 `json:"generation"`
	SourceSize    int64                  `json:"source_size"`
	SourceModTime string                 `json:"source_mod_time"`
	GeneratedAt   string                 `json:"generated_at"`
	RowCount      int64                  `json:"row_count"`
	Columns       []stagedColumnMetadata `json:"columns"`
	Rollups       []stagedRollupMetadata `json:"rollups"`
}

type stagedColumnMetadata struct {
	NullCount         int64                               `json:"null_count"`
	Name              string                              `json:"name"`
	ApproxCardinality int64                               `json:"approx_cardinality"`
	ExactCardinality  *int64                              `json:"exact_cardinality"`
	TopValues         []stagedTopValueMetadata            `json:"top_values,omitempty"`
	TopValuesBySum    map[string][]stagedTopValueMetadata `json:"top_values_by_sum,omitempty"`
	Rankings          *stagedRankingFiles                 `json:"rankings,omitempty"`
}

type stagedRankingFiles struct {
	Count string            `json:"count,omitempty"`
	Sum   map[string]string `json:"sum,omitempty"`
}

type stagedTopValueMetadata = metastore.TopValue

// stagedColumnRanking returns one ranking for a column: inline lists (older
// test fixtures) or the generation-checked payload file the compact index
// names. ok=false means not built, so the caller uses live SQL.
func stagedColumnRanking(metaPath string, meta stagedFileMetadata, col *stagedColumnMetadata, sumColumn string) ([]stagedTopValueMetadata, bool) {
	if sumColumn == "" {
		if len(col.TopValues) > 0 {
			return col.TopValues, true
		}
		if col.Rankings == nil || col.Rankings.Count == "" {
			return nil, false
		}
		return metastore.LoadRankingFile(filepath.Join(filepath.Dir(metaPath), col.Rankings.Count), meta.Generation)
	}
	if values := col.TopValuesBySum[sumColumn]; len(values) > 0 {
		return values, true
	}
	if col.Rankings == nil || col.Rankings.Sum[sumColumn] == "" {
		return nil, false
	}
	return metastore.LoadRankingFile(filepath.Join(filepath.Dir(metaPath), col.Rankings.Sum[sumColumn]), meta.Generation)
}

type stagedRollupMetadata struct {
	Levels []string                    `json:"levels"`
	Counts []stagedRollupLevelMetadata `json:"counts"`
}

type stagedRollupLevelMetadata struct {
	Depth       int   `json:"depth"`
	Cardinality int64 `json:"cardinality"`
}

// Even with a slicer, filtering cannot introduce new keys. Only an exact
// whole-file upper bound can prove that a field fits without a query.
func stagedFieldFits(cube *model.CubeConfig, translated *sqlbackend.TranslatedQuery, alias string, limit int) bool {
	column := simpleQuotedColumnName(translated.DimensionSQL[alias])
	if column == "" {
		return false
	}
	meta, ok := stagedMetadataForCube(cube)
	if !ok {
		return false
	}
	for _, c := range meta.Columns {
		if c.Name != column || c.ExactCardinality == nil || *c.ExactCardinality < 0 {
			continue
		}
		n := *c.ExactCardinality
		if c.NullCount > 0 {
			n++
		}
		return n <= int64(limit)
	}
	return false
}

func stagedMetadataDepthCount(cube *model.CubeConfig, translated *sqlbackend.TranslatedQuery, aliases []string) (stagedLevelCount, bool) {
	if cube == nil || translated == nil || len(aliases) == 0 {
		return stagedLevelCount{}, false
	}
	if strings.TrimSpace(translated.WhereSQL) != "" || !stagedMetadataCompatibleHaving(translated.HavingSQL) {
		return stagedLevelCount{}, false
	}
	meta, ok := stagedMetadataForCube(cube)
	if !ok {
		return stagedLevelCount{}, false
	}
	columns := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		column := simpleQuotedColumnName(translated.DimensionSQL[alias])
		if column == "" {
			return stagedLevelCount{}, false
		}
		columns = append(columns, column)
	}
	if len(columns) == 1 {
		for _, col := range meta.Columns {
			if strings.EqualFold(col.Name, columns[0]) && col.ExactCardinality != nil && *col.ExactCardinality >= 0 {
				return stagedLevelCount{Count: int(*col.ExactCardinality), Exact: true}, true
			}
			if strings.EqualFold(col.Name, columns[0]) && col.ApproxCardinality > 0 {
				return stagedLevelCount{Count: int(col.ApproxCardinality), Exact: false}, true
			}
		}
	}
	for _, rollup := range meta.Rollups {
		if !stringPrefixEqualFold(rollup.Levels, columns) {
			continue
		}
		for _, count := range rollup.Counts {
			if count.Depth == len(columns) && count.Cardinality >= 0 {
				return stagedLevelCount{Count: int(count.Cardinality), Exact: true}, true
			}
		}
	}
	return stagedLevelCount{}, false
}

func buildStagedMetadataCountPrelimitedAxisSource(
	cube *model.CubeConfig,
	translated *sqlbackend.TranslatedQuery,
	request prelimitedAxisRequest,
	limit int,
	totalValues map[string]any,
) (*prelimitedAxisRenderSource, bool) {
	if cube == nil || translated == nil || len(request.aliases) != 1 || len(request.measureAliases) == 0 || limit <= 0 {
		return nil, false
	}
	if strings.TrimSpace(translated.WhereSQL) != "" || !stagedMetadataCompatibleHaving(translated.HavingSQL) {
		return nil, false
	}
	// The first measure decides the ranking. Stored top values are ranked by
	// row count (TopValues) or by SUM(column) (TopValuesBySum[column]), so
	// the first measure must be a COUNT or a SUM with a persisted ranking.
	// Additional measures ride along when they are counts or additive SUMs
	// whose per-member values were persisted beside each entry (Sums);
	// anything else falls back to the staged SQL path.
	measureAlias := request.measureAliases[0]
	rankSumColumn := ""
	switch stagedMetadataMeasureKind(measureAlias, translated) {
	case "count":
	case "sum":
		rankSumColumn = strings.TrimSpace(translated.MeasureDefinitions[measureAlias].Column)
		if rankSumColumn == "" {
			return nil, false
		}
	default:
		return nil, false
	}
	sumColumns := map[string]string{}
	countAliases := map[string]bool{}
	for _, alias := range request.measureAliases {
		switch stagedMetadataMeasureKind(alias, translated) {
		case "count":
			countAliases[alias] = true
		case "sum":
			column := strings.TrimSpace(translated.MeasureDefinitions[alias].Column)
			if column == "" {
				return nil, false
			}
			sumColumns[alias] = column
		default:
			return nil, false
		}
	}
	column := simpleQuotedColumnName(translated.DimensionSQL[request.aliases[0]])
	if column == "" {
		return nil, false
	}
	meta, ok := stagedMetadataForCube(cube)
	if !ok {
		return nil, false
	}
	var col *stagedColumnMetadata
	for idx := range meta.Columns {
		if strings.EqualFold(meta.Columns[idx].Name, column) {
			col = &meta.Columns[idx]
			break
		}
	}
	if col == nil {
		return nil, false
	}
	topValues, ok := stagedColumnRanking(cubeMetadataPath(cube), meta, col, rankSumColumn)
	if !ok || len(topValues) == 0 {
		return nil, false
	}
	leafCount := int(col.ApproxCardinality)
	leafCountExact := false
	if col.ExactCardinality != nil && *col.ExactCardinality >= 0 {
		leafCount = int(*col.ExactCardinality)
		leafCountExact = true
	}
	if leafCount <= limit {
		return nil, false
	}
	visibleCount := min(limit, len(topValues))
	if visibleCount <= 0 || visibleCount >= leafCount {
		return nil, false
	}
	if len(topValues) <= visibleCount {
		return nil, false
	}
	// Sum measures need persisted per-member sums on every visible entry and
	// a total from the totals query; missing either falls back to staged SQL.
	for idx := 0; idx < visibleCount; idx++ {
		for alias, sumColumn := range sumColumns {
			if _, ok := topValues[idx].Sums[sumColumn]; !ok {
				return nil, false
			}
			if totalValues[alias] == nil {
				return nil, false
			}
		}
	}

	totals := map[string]any{}
	for alias := range countAliases {
		totals[alias] = totalValues[alias]
		if totals[alias] == nil && meta.RowCount > 0 {
			totals[alias] = meta.RowCount
		}
	}
	for alias := range sumColumns {
		totals[alias] = totalValues[alias]
	}
	visibleSums := map[string]float64{}
	capacity := visibleCount + 2
	rows := make([]sqlbackend.Row, 0, capacity)
	stringRows := make([]map[string]string, 0, capacity)
	tuples := make([]axisRenderTuple, 0, capacity)
	valuesByAlias := newPrelimitedValuesMap(request.measureAliases, capacity)
	appendEntry := func(key []string, values map[string]any, hiddenCount int, isOthers bool) {
		appendPrelimitedAxisEntry(&rows, &stringRows, &tuples, valuesByAlias, request.dims, request.aliases, request.measureAliases, key, values, leafCount, hiddenCount, leafCountExact, isOthers)
	}

	appendEntry(noneSuffix(1), totals, 0, false)
	for idx := 0; idx < visibleCount; idx++ {
		item := topValues[idx]
		count := item.Count
		if count < 0 {
			count = 0
		}
		values := map[string]any{}
		for alias := range countAliases {
			values[alias] = count
			visibleSums[alias] += float64(count)
		}
		for alias, sumColumn := range sumColumns {
			sum := item.Sums[sumColumn]
			values[alias] = sum
			visibleSums[alias] += sum
		}
		appendEntry([]string{item.Value}, values, 0, false)
	}
	hiddenCount := leafCount - visibleCount
	if hiddenCount <= 0 {
		return nil, false
	}
	othersValues := map[string]any{}
	for _, alias := range request.measureAliases {
		othersValues[alias] = subtractAggregateValue(totals[alias], visibleSums[alias])
	}
	firstHidden := topValues[visibleCount].Value
	if strings.TrimSpace(firstHidden) == "" {
		firstHidden = tupleNilSentinel
	}
	appendEntry([]string{firstHidden}, othersValues, hiddenCount, true)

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
			visibleCount: visibleCount + 1,
			hiddenCount:  hiddenCount,
		},
	}, true
}

// cubeSourceGeneration is the source generation the cube is serving, set by
// the file-backed dispatcher and the serve entry point. Empty for
// hand-written models without a source file.
func cubeSourceGeneration(cube *model.CubeConfig) string {
	if cube == nil || cube.Source.DuckDB == nil {
		return ""
	}
	raw, ok := cube.Source.DuckDB["source_generation"]
	if !ok || raw == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%v", raw))
}

// stagedMetadataForCube returns the cube's durable metadata only when it was
// computed from the generation being served. A missing, corrupt, older, or
// newer file is rejected and callers fall back to live SQL on the current
// relation, so totals, leaves, and Others always share one generation.
func stagedMetadataForCube(cube *model.CubeConfig) (stagedFileMetadata, bool) {
	metaPath := cubeMetadataPath(cube)
	if metaPath == "" {
		return stagedFileMetadata{}, false
	}
	meta, ok := readStagedFileMetadata(metaPath)
	if !ok {
		return stagedFileMetadata{}, false
	}
	if gen := cubeSourceGeneration(cube); gen != "" && meta.Generation != gen {
		return stagedFileMetadata{}, false
	}
	return meta, true
}

func cubeMetadataPath(cube *model.CubeConfig) string {
	if cube == nil || cube.Source.DuckDB == nil {
		return ""
	}
	raw, ok := cube.Source.DuckDB["metadata_path"]
	if !ok {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%v", raw))
}

// stagedMetadataMeasureKind normalizes a measure's aggregation for the
// metadata fast path ("count", "sum", or anything else).
func stagedMetadataMeasureKind(alias string, translated *sqlbackend.TranslatedQuery) string {
	kind := strings.ToLower(strings.TrimSpace(measureAggregationKind(alias, translated)))
	if kind == "" && strings.Contains(strings.ToUpper(translated.MeasureSQL[alias]), "COUNT(") {
		kind = "count"
	}
	return kind
}

// stagedMetadataCache keeps parsed metadata files keyed by path and
// validated by size+mtime. Several Data Limit lookups read the same file on
// every Execute; with thousands of top values per column the JSON decode
// otherwise dominates warm preview latency.
var stagedMetadataCache = struct {
	sync.Mutex
	entries map[string]stagedMetadataCacheEntry
}{entries: map[string]stagedMetadataCacheEntry{}}

type stagedMetadataCacheEntry struct {
	size    int64
	modTime time.Time
	meta    stagedFileMetadata
}

const stagedMetadataCacheMaxEntries = 16

// readStagedFileMetadata returns the parsed metadata file. The returned value
// shares slices and maps with the cache and must be treated as read-only.
func readStagedFileMetadata(path string) (stagedFileMetadata, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return stagedFileMetadata{}, false
	}
	stagedMetadataCache.Lock()
	if cached, ok := stagedMetadataCache.entries[path]; ok && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
		stagedMetadataCache.Unlock()
		return cached.meta, true
	}
	stagedMetadataCache.Unlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return stagedFileMetadata{}, false
	}
	var meta stagedFileMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return stagedFileMetadata{}, false
	}
	stagedMetadataCache.Lock()
	if len(stagedMetadataCache.entries) >= stagedMetadataCacheMaxEntries {
		for key := range stagedMetadataCache.entries {
			delete(stagedMetadataCache.entries, key)
			break
		}
	}
	stagedMetadataCache.entries[path] = stagedMetadataCacheEntry{size: info.Size(), modTime: info.ModTime(), meta: meta}
	stagedMetadataCache.Unlock()
	return meta, true
}

func stagedMetadataFingerprint(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if meta, ok := readStagedFileMetadata(path); ok {
		parts := make([]string, 0, 5)
		if meta.Version != 0 {
			parts = append(parts, "version="+strconv.Itoa(meta.Version))
		}
		if meta.SourceSize != 0 {
			parts = append(parts, "source_size="+strconv.FormatInt(meta.SourceSize, 10))
		}
		if meta.SourceModTime != "" {
			parts = append(parts, "source_mod_time="+meta.SourceModTime)
		}
		if meta.GeneratedAt != "" {
			parts = append(parts, "generated_at="+meta.GeneratedAt)
		}
		if meta.RowCount != 0 {
			parts = append(parts, "row_count="+strconv.FormatInt(meta.RowCount, 10))
		}
		if len(parts) > 0 {
			return strings.Join(parts, ";")
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return "file_size=" + strconv.FormatInt(info.Size(), 10) + ";file_mod_time=" + info.ModTime().UTC().Format(time.RFC3339Nano)
}

func stagedMetadataCompatibleHaving(havingSQL string) bool {
	having := strings.ToUpper(strings.TrimSpace(havingSQL))
	return having == "" || strings.Contains(having, "COUNT(")
}

func simpleQuotedColumnName(expr string) string {
	expr = strings.TrimSpace(expr)
	if len(expr) >= 2 && strings.HasPrefix(expr, `"`) && strings.HasSuffix(expr, `"`) && strings.Count(expr, `"`) >= 2 {
		inner := strings.TrimSuffix(strings.TrimPrefix(expr, `"`), `"`)
		if !strings.Contains(inner, `"`) || strings.Contains(inner, `""`) {
			return strings.ReplaceAll(inner, `""`, `"`)
		}
	}
	if expr == "" || strings.ContainsAny(expr, " ()+-*/'") {
		return ""
	}
	return expr
}

func stringPrefixEqualFold(values []string, prefix []string) bool {
	if len(prefix) > len(values) {
		return false
	}
	for idx := range prefix {
		if !strings.EqualFold(values[idx], prefix[idx]) {
			return false
		}
	}
	return true
}
