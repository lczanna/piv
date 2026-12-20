package filecube

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"piv/internal/infer"
	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla"
	"piv/internal/xmla/execute"
	"piv/internal/xmla/soap"
)

const DefaultPort = 19840
const retiredEntryCloseDelay = 2 * time.Minute

type Options struct {
	Catalog  string
	IdleTTL  time.Duration
	CacheDir string
	Events   Events
	// ResolveMissing returns an explicitly selected replacement for an absent source.
	ResolveMissing func(string) string
}

type Dispatcher struct {
	catalog        string
	idleTTL        time.Duration
	cacheDir       string
	events         Events
	resolveMissing func(string) string

	fallback *xmla.Dispatcher

	mu      sync.Mutex
	entries map[string]*entry
	// loading de-duplicates concurrent loads of the same file, so a prewarm
	// started by the Explorer action and Excel's first request share one
	// CSV conversion instead of racing on the same cache temp file.
	loading map[string]*loadCall
}

type loadCall struct {
	done   chan struct{}
	loaded *entry
	err    error
}

type entry struct {
	path       string
	size       int64
	modTime    time.Time
	generation string
	rowCount   int64
	lastUsed   time.Time
	backend    sql.Backend
	dispatcher *xmla.Dispatcher
	stage      *csvStage
}

type LoadedFile struct {
	Path     string
	Size     int64
	RowCount int64
	ModTime  time.Time
	LastUsed time.Time
}

type Events struct {
	SourceMissing           func(Event)
	FileLoadStarted         func(Event)
	FileLoadFinished        func(Event)
	FileLoadFailed          func(Event)
	CSVOptimizationStarted  func(Event)
	CSVOptimizationFinished func(Event)
	CSVOptimizationFailed   func(Event)
	// CSVOptimizationProgress fires about once a second while a CSV is being
	// converted; Event.BytesWritten is the Parquet output written so far.
	CSVOptimizationProgress func(Event)
}

type Event struct {
	Path      string
	CachePath string
	RowCount  int64
	Message   string
	Err       error
	// SourceBytes and BytesWritten describe CSV conversion progress.
	SourceBytes  int64
	BytesWritten int64
	Elapsed      time.Duration
}

var fromCubeRE = regexp.MustCompile(`(?is)\bFROM\s+\[([^\]]+)\]`)

func NewDispatcher(opts Options) *Dispatcher {
	catalog := strings.TrimSpace(opts.Catalog)
	if catalog == "" {
		catalog = "piv"
	}
	idleTTL := opts.IdleTTL
	if idleTTL <= 0 {
		idleTTL = time.Hour
	}
	cacheDir := strings.TrimSpace(opts.CacheDir)
	if cacheDir == "" {
		cacheDir = DefaultCacheDir()
	}
	d := &Dispatcher{
		catalog:        catalog,
		idleTTL:        idleTTL,
		cacheDir:       cacheDir,
		events:         opts.Events,
		resolveMissing: opts.ResolveMissing,
		fallback:       xmla.NewDispatcher(&model.CatalogConfig{Catalog: catalog}, nil),
		entries:        map[string]*entry{},
		loading:        map[string]*loadCall{},
	}
	go d.evictIdleLoop()
	go d.pruneCache()
	return d
}

func (d *Dispatcher) HandleBinaryXMLContext(ctx context.Context, payload []byte) ([]byte, error) {
	dispatcher, routed, err := d.dispatcherForPayload(ctx, payload)
	if err != nil {
		return soap.EncodeTextXMLResponseToBinary(soap.BuildSOAPFault(err.Error()))
	}
	if !routed {
		return d.fallback.HandleBinaryXMLContext(ctx, payload)
	}
	return dispatcher.HandleBinaryXMLContext(ctx, payload)
}

func (d *Dispatcher) HandleEnvelopeContext(ctx context.Context, payload []byte) (soap.ResponseEnvelope, error) {
	dispatcher, routed, err := d.dispatcherForPayload(ctx, payload)
	if err != nil {
		return soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(err.Error())}, nil
	}
	if !routed {
		return d.fallback.HandleEnvelopeContext(ctx, payload)
	}
	return dispatcher.HandleEnvelopeContext(ctx, payload)
}

func (d *Dispatcher) PrepareNativeExecuteStreamContext(ctx context.Context, payload []byte, preferBinary bool) (*execute.NativeExecuteStream, bool, error) {
	dispatcher, err := d.BindNativeExecute(ctx, payload)
	if err != nil {
		return nil, true, err
	}
	return dispatcher.PrepareNativeExecuteStreamContext(ctx, payload, preferBinary)
}

func (d *Dispatcher) InitialPrewarm() {}

// BindNativeExecute resolves the source once. A streamed response can only
// enter the cache of the dispatcher that actually produced it.
func (d *Dispatcher) BindNativeExecute(ctx context.Context, payload []byte) (*xmla.Dispatcher, error) {
	dispatcher, routed, err := d.dispatcherForPayload(ctx, payload)
	if !routed && err == nil {
		return d.fallback, nil
	}
	return dispatcher, err
}

func (d *Dispatcher) PreloadDistinctValues() int {
	return 0
}

func (d *Dispatcher) LoadedFiles() []LoadedFile {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	files := make([]LoadedFile, 0, len(d.entries))
	for _, entry := range d.entries {
		files = append(files, LoadedFile{
			Path:     entry.path,
			Size:     entry.size,
			RowCount: entry.rowCount,
			ModTime:  entry.modTime,
			LastUsed: entry.lastUsed,
		})
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].LastUsed.After(files[j].LastUsed)
	})
	return files
}

func (d *Dispatcher) dispatcherForPayload(ctx context.Context, payload []byte) (*xmla.Dispatcher, bool, error) {
	req, err := xmla.ParseSOAPRequest(payload)
	if err != nil {
		return nil, false, err
	}
	for _, candidate := range CandidateFilePaths(req) {
		dispatcher, err := d.dispatcherForPath(ctx, candidate)
		return dispatcher, true, err
	}
	if req.IsExecute && strings.TrimSpace(req.Statement) != "" {
		return nil, true, fmt.Errorf("piv could not find a source file path in the XMLA cube name")
	}
	return nil, false, nil
}

func CandidateFilePaths(req *xmla.ParsedRequest) []string {
	if req == nil {
		return nil
	}
	candidates := []string{}
	if req.IsExecute {
		for _, match := range fromCubeRE.FindAllStringSubmatch(req.Statement, -1) {
			if len(match) > 1 {
				candidates = append(candidates, match[1])
			}
		}
	}
	for _, key := range []string{"CUBE_NAME", "Cube", "CubeName", "COMMAND_TEXT", "CommandText"} {
		if value := strings.TrimSpace(req.Restrictions[key]); value != "" {
			candidates = append(candidates, splitRestrictionValues(value)...)
		}
		if value := strings.TrimSpace(req.Properties[key]); value != "" {
			candidates = append(candidates, splitRestrictionValues(value)...)
		}
	}
	out := make([]string, 0, len(candidates))
	seen := map[string]struct{}{}
	for _, candidate := range candidates {
		path := normalizeCubePath(candidate)
		if path == "" || !isSupportedSourcePath(path) {
			continue
		}
		key := strings.ToLower(path)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, path)
	}
	return out
}

func splitRestrictionValues(value string) []string {
	parts := strings.Split(value, "\n")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func normalizeCubePath(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, "'\"")
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		value = strings.TrimPrefix(strings.TrimSuffix(value, "]"), "[")
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	if isWindowsAbsPath(value) {
		// Piv is a Windows product, so cube names carry Windows paths
		// even when this code runs elsewhere (Linux CI). filepath on
		// non-Windows hosts neither recognizes nor safely Cleans
		// backslash paths, so keep the value verbatim.
		return value
	}
	return ""
}

// isWindowsAbsPath reports Windows-style absolute paths — drive-letter
// (C:\ or C:/) and UNC (\\server\share) — regardless of host platform,
// where filepath.IsAbs only recognizes the native syntax.
func isWindowsAbsPath(value string) bool {
	if len(value) >= 3 && isASCIILetter(value[0]) && value[1] == ':' && (value[2] == '\\' || value[2] == '/') {
		return true
	}
	return strings.HasPrefix(value, `\\`)
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// Prewarm starts loading a source file in the background — CSV conversion,
// metadata, and model inference — so the work overlaps with Excel starting
// up. Excel's first request for the file then joins the in-flight load.
func (d *Dispatcher) Prewarm(sourcePath string) error {
	path := normalizeCubePath(sourcePath)
	if path == "" || !isSupportedSourcePath(path) {
		return fmt.Errorf("unsupported source file: %s", sourcePath)
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return fmt.Errorf("source file unavailable: %s", path)
	}
	go func() {
		_, _ = d.dispatcherForPath(context.Background(), path)
	}()
	return nil
}

func isSupportedSourcePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".csv", ".parquet", ".pq":
		return true
	default:
		return false
	}
}

func (d *Dispatcher) dispatcherForPath(ctx context.Context, sourcePath string) (*xmla.Dispatcher, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := normalizeCubePath(sourcePath)
	if path == "" {
		return nil, fmt.Errorf("invalid source file path: %s", sourcePath)
	}
	// Each attempt binds to the generation read now. A load that finds the
	// file changed underneath it is discarded and retried against the new
	// generation, so the published entry always matches what is on disk.
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		dispatcher, err := d.dispatcherForGeneration(ctx, path)
		if !errors.Is(err, ErrSourceChanged) {
			return dispatcher, err
		}
		lastErr = err
	}
	d.notifyFileLoadFailed(path, lastErr)
	return nil, lastErr
}

func (d *Dispatcher) dispatcherForGeneration(ctx context.Context, path string) (*xmla.Dispatcher, error) {
	gen, err := CurrentSourceGeneration(path)
	if os.IsNotExist(err) && d.resolveMissing != nil {
		if chosen := normalizeCubePath(d.resolveMissing(path)); chosen != "" && isSupportedSourcePath(chosen) {
			gen, err = CurrentSourceGeneration(chosen)
		}
		if err != nil {
			loadErr := fmt.Errorf("source file missing: %s. Choose Locate missing file in the Piv tray menu, then refresh", path)
			notify(d.events.SourceMissing, Event{Path: path, Err: loadErr})
			return nil, loadErr
		}
	}
	if err != nil {
		loadErr := fmt.Errorf("source file unavailable: %s", path)
		d.notifyFileLoadFailed(path, loadErr)
		return nil, loadErr
	}

	key := strings.ToLower(path)
	// In-flight loads are shared per generation: a request for B never
	// waits on (and receives) an A load that started before the rewrite.
	loadKey := key + "|" + gen.ID()
	now := time.Now()
	d.mu.Lock()
	if current := d.entries[key]; current != nil && current.generation == gen.ID() {
		current.lastUsed = now
		if current.stage != nil {
			current.stage.touch(now)
		}
		dispatcher := current.dispatcher
		d.mu.Unlock()
		return dispatcher, nil
	}
	call, leader := d.loading[loadKey], false
	if call == nil {
		call, leader = &loadCall{done: make(chan struct{})}, true
		d.loading[loadKey] = call
	}
	d.mu.Unlock()

	if !leader {
		select {
		case <-call.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if call.err != nil {
			return nil, call.err
		}
		return call.loaded.dispatcher, nil
	}
	loaded, err := d.loadEntry(path, gen, now)
	if err == nil && !gen.Matches() {
		closeEntry(loaded)
		loaded, err = nil, ErrSourceChanged
	}
	d.mu.Lock()
	// Publish the entry before releasing waiters or accepting another load.
	delete(d.loading, loadKey)
	call.loaded, call.err = loaded, err
	if err != nil {
		close(call.done)
		d.mu.Unlock()
		return nil, err
	}
	if current := d.entries[key]; current != nil {
		// Requests already holding the old dispatcher finish on it; the
		// retired entry closes after a grace period.
		retireEntry(current)
	}
	d.entries[key] = loaded
	close(call.done)
	d.mu.Unlock()
	d.notifyFileLoadFinished(gen.Path, loaded.rowCount)
	go d.pruneCache()
	return loaded.dispatcher, nil
}

func (d *Dispatcher) loadEntry(path string, gen SourceGeneration, now time.Time) (*entry, error) {
	d.notifyFileLoadStarted(gen.Path)
	backend, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		d.notifyFileLoadFailed(path, err)
		return nil, err
	}
	tableName := defaultTableName(path)
	stage, sourcePath := tryStageCSV(backend, gen, tableName, d.cacheDir, d.events)
	if stage == nil {
		sourcePath, err = prepareDuckDBRelation(backend, gen, tableName, d.cacheDir, d.events)
	} else {
		defer stage.releaseIfUnstarted()
	}
	if err != nil {
		closeBackend(backend)
		if !errors.Is(err, ErrSourceChanged) {
			d.notifyFileLoadFailed(path, err)
		}
		return nil, err
	}
	touchCacheFile(metadataPathForSource(d.cacheDir, gen.Path))
	metadata, upgradedMetadata := ensureFileMetadataAsync(backend, tableName, gen, sourcePath, d.cacheDir)
	servedBackend := wrapMetadataBackend(backend, tableName, metadata)
	UpgradeMetadataBackend(servedBackend, upgradedMetadata)
	builder := infer.NewModelBuilder(servedBackend, "duckdb", sourcePath)
	cfg, err := builder.Build(tableName, d.catalog)
	if err != nil {
		closeBackend(servedBackend)
		d.notifyFileLoadFailed(path, err)
		return nil, err
	}
	if len(cfg.Cubes) == 0 {
		closeBackend(servedBackend)
		err := fmt.Errorf("no cube inferred for source file: %s", path)
		d.notifyFileLoadFailed(path, err)
		return nil, err
	}
	rowCount := int64(-1)
	if metadata != nil && metadata.RowCount > 0 {
		rowCount = metadata.RowCount
	} else {
		rowCount = countTableRows(servedBackend, tableName)
	}
	cfg.Catalog = d.catalog
	cfg.Cubes[0].Name = path
	cfg.Cubes[0].Source.DuckDB = map[string]any{"path": sourcePath, "table": tableName, "source_generation": gen.ID()}
	if metadata != nil && strings.TrimSpace(metadata.path) != "" {
		cfg.Cubes[0].Source.DuckDB["metadata_path"] = metadata.path
	}
	loaded := &entry{
		path:       gen.Path,
		size:       gen.Size,
		modTime:    gen.ModTime,
		generation: gen.ID(),
		rowCount:   rowCount,
		lastUsed:   now,
		backend:    servedBackend,
		dispatcher: xmla.NewDispatcher(cfg, servedBackend),
		stage:      stage,
	}
	if stage != nil {
		var activity *profileActivity
		if metadata != nil {
			activity = metadata.activity
		}
		stage.start(backend, gen, tableName, sourcePath, d.events, activity)
	}
	return loaded, nil
}

func countTableRows(backend sql.Backend, tableName string) int64 {
	if backend == nil || strings.TrimSpace(tableName) == "" {
		return -1
	}
	rows, err := backend.Execute(fmt.Sprintf("SELECT COUNT(*) AS row_count FROM %s", quoteIdentifier(tableName)))
	if err != nil || len(rows) == 0 {
		return -1
	}
	value, ok := rows[0]["row_count"]
	if !ok {
		value = rows[0]["count_star()"]
	}
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	case int64:
		return typed
	case uint64:
		if typed <= uint64(^uint64(0)>>1) {
			return int64(typed)
		}
	case float64:
		return int64(typed)
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil {
			return parsed
		}
	default:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(fmt.Sprintf("%v", typed)), 10, 64); err == nil {
			return parsed
		}
	}
	return -1
}

func prepareDuckDBRelation(backend sql.Backend, gen SourceGeneration, tableName string, cacheDir string, events Events) (string, error) {
	sourcePath := gen.Path
	ext := strings.ToLower(filepath.Ext(sourcePath))
	switch ext {
	case ".csv":
		parquetPath, err := ensureCSVParquetCache(backend, gen, cacheDir, events)
		if err != nil {
			return "", err
		}
		if err := createParquetViewWithDerivedTimeColumns(backend, tableName, parquetPath); err != nil {
			return "", err
		}
		return parquetPath, nil
	case ".parquet", ".pq":
		if err := createParquetViewWithDerivedTimeColumns(backend, tableName, sourcePath); err != nil {
			return "", err
		}
		return sourcePath, nil
	default:
		return "", fmt.Errorf("unsupported file type %q; Piv v1 supports CSV and Parquet", ext)
	}
}

// ensureCSVParquetCache returns the Parquet copy for exactly this source
// generation, converting if needed. Reuse is a name lookup on the
// generation-specific file; the file's mtime is only an LRU signal. A copy is
// published only if the source still has the same generation after the
// conversion, otherwise ErrSourceChanged is returned and nothing is kept.
func ensureCSVParquetCache(backend sql.Backend, gen SourceGeneration, cacheDir string, events Events) (string, error) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	sourcePath := gen.Path
	parquetPath := generationParquetPath(cacheDir, gen)
	if info, err := os.Stat(parquetPath); err == nil && info.Size() > 0 {
		touchCacheFile(parquetPath)
		return parquetPath, nil
	}
	appendEnabled := envBoolDefault("PIV_CSV_APPEND_CACHE", false)
	if appendEnabled {
		if parts, ok := appendedCSVCache(backend, gen, cacheDir); ok {
			return parts, nil
		}
	}
	notify(events.CSVOptimizationStarted, Event{Path: sourcePath, CachePath: parquetPath, Message: "Optimizing CSV for analysis", SourceBytes: gen.Size})
	stopProgress := watchConversionProgress(events.CSVOptimizationProgress, sourcePath, parquetPath, gen.Size)
	standardCSV, err := convertCSVToParquet(backend, sourcePath, parquetPath, gen)
	stopProgress()
	if err != nil {
		if !errors.Is(err, ErrSourceChanged) {
			notify(events.CSVOptimizationFailed, Event{Path: sourcePath, CachePath: parquetPath, Err: err})
		}
		return "", err
	}
	if appendEnabled && standardCSV {
		recordAppendBase(backend, gen, cacheDir)
	}
	removeObsoleteGenerations(cacheDir, gen)
	notify(events.CSVOptimizationFinished, Event{Path: sourcePath, CachePath: parquetPath, Message: "CSV optimization complete"})
	return parquetPath, nil
}

// watchConversionProgress reports the growing Parquet temp file once a
// second until the returned stop function is called.
func watchConversionProgress(fn func(Event), sourcePath string, parquetPath string, sourceBytes int64) func() {
	if fn == nil {
		return func() {}
	}
	stop := make(chan struct{})
	finished := make(chan struct{})
	started := time.Now()
	go func() {
		defer close(finished)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				written := int64(0)
				if info, err := os.Stat(parquetPath + ".tmp"); err == nil {
					written = info.Size()
				}
				fn(Event{Path: sourcePath, CachePath: parquetPath, SourceBytes: sourceBytes, BytesWritten: written, Elapsed: time.Since(started)})
			}
		}
	}()
	return func() {
		close(stop)
		<-finished
	}
}

// convertCSVToParquet streams the source CSV straight into the Parquet cache.
// It never materializes the table in memory, so sources larger than RAM
// convert with bounded memory, and it writes through a temp file so a crash
// mid-conversion cannot leave a partial Parquet that looks cache-fresh.
func convertCSVToParquet(backend sql.Backend, sourcePath string, parquetPath string, gen SourceGeneration) (bool, error) {
	escaped := escapeLiteral(sourcePath)
	// The first attempt sniffs types from a large bounded sample instead of the
	// whole file, which avoids a second full parse of big sources. If a later
	// row contradicts the sampled types DuckDB fails the read, and the ladder
	// falls back to the exhaustive full-file sniff before trying encodings.
	attempts := []string{
		boundedCSVReader(sourcePath),
		fmt.Sprintf("read_csv_auto('%s', sample_size=-1)", escaped),
		fmt.Sprintf("read_csv_auto('%s', nullstr='NULL', sample_size=-1)", escaped),
		fmt.Sprintf("read_csv_auto('%s', encoding='utf-8', sample_size=-1)", escaped),
		fmt.Sprintf("read_csv_auto('%s', encoding='latin-1', sample_size=-1)", escaped),
		fmt.Sprintf("read_csv_auto('%s', encoding='cp1252', sample_size=-1)", escaped),
		fmt.Sprintf("read_csv_auto('%s', encoding='shift_jis', sample_size=-1)", escaped),
	}
	tmpPath := parquetPath + ".tmp"
	// Row order in the cache is irrelevant to PivotTables (every query
	// aggregates and members are explicitly sorted), and letting DuckDB write
	// Parquet out of order parallelizes the write: ~30% faster conversion of
	// a 553 MB CSV on DuckDB 1.1-2.0 (2026-11 benchmark). The backend is
	// per-file and conversion runs before it serves queries; reset anyway.
	if _, err := backend.Execute("SET GLOBAL preserve_insertion_order = false"); err == nil {
		defer func() { _, _ = backend.Execute("RESET GLOBAL preserve_insertion_order") }()
	}
	var lastErr error
	for i, readExpr := range attempts {
		_ = os.Remove(tmpPath)
		_, err := backend.Execute(fmt.Sprintf(
			"COPY (SELECT * FROM %s) TO '%s' %s",
			readExpr,
			escapeLiteral(tmpPath),
			csvParquetOptions(gen),
		))
		if err != nil {
			lastErr = err
			continue
		}
		// Publish only what was read from this generation: a rewrite during
		// the COPY would otherwise produce a mixed or stale copy under the
		// new file's identity.
		if !gen.Matches() {
			_ = os.Remove(tmpPath)
			return false, ErrSourceChanged
		}
		if err := os.Rename(tmpPath, parquetPath); err != nil {
			_ = os.Remove(tmpPath)
			return false, err
		}
		return i == 0, nil
	}
	_ = os.Remove(tmpPath)
	return false, fmt.Errorf("could not read CSV; try re-saving as CSV UTF-8: %w", lastErr)
}

func createParquetViewWithDerivedTimeColumns(backend sql.Backend, tableName string, parquetPath string) error {
	return createFileView(backend, tableName, fmt.Sprintf("read_parquet('%s')", escapeLiteral(parquetPath)))
}

// Publish the complete view in one statement. A concurrent request must
// never see a temporary version without the calendar fields.
func createFileView(backend sql.Backend, tableName, relation string) error {
	quotedTable := quoteIdentifier(tableName)
	rows, err := backend.Execute("SELECT column_name, column_type AS data_type FROM (DESCRIBE SELECT * FROM " + relation + ")")
	if err != nil {
		return err
	}
	existing := map[string]struct{}{}
	for _, row := range rows {
		name := strings.TrimSpace(fmt.Sprintf("%v", row["column_name"]))
		if name != "" {
			existing[strings.ToLower(name)] = struct{}{}
		}
	}
	selectParts := []string{"*"}
	for _, row := range rows {
		name := strings.TrimSpace(fmt.Sprintf("%v", row["column_name"]))
		dataType := strings.ToUpper(strings.TrimSpace(fmt.Sprintf("%v", row["data_type"])))
		if name == "" || !infer.HasCalendarDate(dataType) {
			continue
		}
		yearName := uniqueColumnName(name+" Year", existing)
		quarterName := uniqueColumnName(name+" Quarter", existing)
		monthName := uniqueColumnName(name+" Month", existing)
		col := quoteIdentifier(name)
		selectParts = append(selectParts,
			fmt.Sprintf("EXTRACT(year FROM %s)::INTEGER AS %s", col, quoteIdentifier(yearName)),
			fmt.Sprintf("EXTRACT(quarter FROM %s)::INTEGER AS %s", col, quoteIdentifier(quarterName)),
			fmt.Sprintf("strftime(%s, '%%Y-%%m') AS %s", col, quoteIdentifier(monthName)),
		)
	}
	_, err = backend.Execute(fmt.Sprintf("CREATE OR REPLACE VIEW %s AS SELECT %s FROM %s", quotedTable, strings.Join(selectParts, ", "), relation))
	return err
}

func uniqueColumnName(base string, existing map[string]struct{}) string {
	name := strings.TrimSpace(base)
	if name == "" {
		name = "Column"
	}
	candidate := name
	for i := 2; ; i++ {
		key := strings.ToLower(candidate)
		if _, ok := existing[key]; !ok {
			existing[key] = struct{}{}
			return candidate
		}
		candidate = fmt.Sprintf("%s %d", name, i)
	}
}

func sourceHash(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	sum := sha1.Sum([]byte(strings.ToLower(abs)))
	return hex.EncodeToString(sum[:])
}

func defaultTableName(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	base = regexp.MustCompile(`[^a-zA-Z0-9_]+`).ReplaceAllString(base, "_")
	base = strings.Trim(base, "_")
	if base == "" {
		base = "data"
	}
	if base[0] >= '0' && base[0] <= '9' {
		base = "t_" + base
	}
	return base
}

func quoteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func escapeLiteral(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}

func (d *Dispatcher) evictIdleLoop() {
	interval := d.idleTTL / 2
	if interval < time.Minute {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		d.evictIdle(time.Now())
	}
}

func (d *Dispatcher) evictIdle(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for key, entry := range d.entries {
		if now.Sub(entry.lastUsed) < d.idleTTL {
			continue
		}
		delete(d.entries, key)
		retireEntry(entry)
	}
}

func retireEntry(entry *entry) {
	if entry == nil {
		return
	}
	if entry.stage != nil {
		entry.stage.requestDrop()
	}
	time.AfterFunc(retiredEntryCloseDelay, func() {
		closeEntry(entry)
	})
}

func closeEntry(entry *entry) {
	if entry == nil {
		return
	}
	if entry.dispatcher != nil && entry.dispatcher.Execute != nil {
		entry.dispatcher.Execute.CloseDrills()
	}
	if entry.stage != nil {
		entry.stage.finish()
	}
	closeBackend(entry.backend)
}

func closeBackend(backend sql.Backend) {
	if closer, ok := backend.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
}

func (d *Dispatcher) notifyFileLoadStarted(path string) {
	if d != nil {
		notify(d.events.FileLoadStarted, Event{Path: path, Message: "Loading file"})
	}
}

func (d *Dispatcher) notifyFileLoadFinished(path string, rowCount int64) {
	if d != nil {
		notify(d.events.FileLoadFinished, Event{Path: path, RowCount: rowCount, Message: "File ready"})
	}
}

func (d *Dispatcher) notifyFileLoadFailed(path string, err error) {
	if d != nil {
		notify(d.events.FileLoadFailed, Event{Path: path, Err: err})
	}
}

func notify(fn func(Event), event Event) {
	if fn != nil {
		fn(event)
	}
}
