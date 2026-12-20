//go:build duckdb
// +build duckdb

package sql

import (
	"context"
	dbsql "database/sql"
	"database/sql/driver"
	"fmt"
	"log"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	duckdb "github.com/marcboeker/go-duckdb"

	"piv/internal/envutil"
)

// DuckDBBackend implements Backend using database/sql + go-duckdb driver.
type DuckDBBackend struct {
	db *dbsql.DB

	profileMu   sync.Mutex
	lastProfile QueryProfile
}

// NewDuckDBBackend opens a DuckDB database path.
func NewDuckDBBackend(path string) (*DuckDBBackend, error) {
	if strings.TrimSpace(path) == "" {
		path = ":memory:"
	}
	db, err := dbsql.Open("duckdb", path)
	if err != nil {
		return nil, err
	}
	if err := configureDuckDBFromEnv(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &DuckDBBackend{db: db}, nil
}

func init() {
	openDuckDBBackend = func(path string) (Backend, error) {
		return NewDuckDBBackend(path)
	}
}

// NewDuckDBBackendFromDB wraps an existing sql.DB handle.
func NewDuckDBBackendFromDB(db *dbsql.DB) *DuckDBBackend {
	if err := configureDuckDBFromEnv(db); err != nil {
		log.Printf("DuckDB env configuration failed: %v", err)
	}
	return &DuckDBBackend{db: db}
}

func configureDuckDBFromEnv(db *dbsql.DB) error {
	if db == nil {
		return nil
	}
	threads := duckDBThreadsFromEnv(true)
	if threads > 0 {
		if _, err := db.Exec(fmt.Sprintf("SET threads TO %d", threads)); err != nil {
			return fmt.Errorf("set PIV_DUCKDB_THREADS: %w", err)
		}
	}
	if memoryLimit := strings.TrimSpace(os.Getenv("PIV_DUCKDB_MEMORY_LIMIT")); memoryLimit != "" {
		if _, err := db.Exec(fmt.Sprintf("SET memory_limit = '%s'", strings.ReplaceAll(memoryLimit, "'", "''"))); err != nil {
			return fmt.Errorf("set PIV_DUCKDB_MEMORY_LIMIT: %w", err)
		}
	}
	if tempDir := strings.TrimSpace(os.Getenv("PIV_DUCKDB_TEMP_DIRECTORY")); tempDir != "" {
		if _, err := db.Exec(fmt.Sprintf("SET temp_directory = '%s'", strings.ReplaceAll(tempDir, "'", "''"))); err != nil {
			return fmt.Errorf("set PIV_DUCKDB_TEMP_DIRECTORY: %w", err)
		}
	}
	if _, err := db.Exec("PRAGMA enable_object_cache"); err != nil {
		return fmt.Errorf("enable object cache: %w", err)
	}
	return nil
}

func duckDBThreadsFromEnv(autoTune bool) int {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv("PIV_DUCKDB_THREADS")))
	if raw == "" {
		if !autoTune {
			return 0
		}
		return autoDuckDBThreads()
	}
	if raw == "auto" {
		return autoDuckDBThreads()
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0
	}
	return n
}

func autoDuckDBThreads() int {
	n := runtime.GOMAXPROCS(0)
	if n < 1 {
		n = 1
	}
	// Every DuckDB thread needs its own working buffers. With a tight
	// PIV_DUCKDB_MEMORY_LIMIT and all cores, group-bys, sorts, and joins fail
	// with out-of-memory instead of spilling (2026-11 test: 256MB x 32 threads
	// failed every workload; 256MB x 4 threads finished all of them at a
	// ~300MB peak). Keep at least ~64MB per automatic thread.
	if limitMB := duckDBMemoryLimitMB(os.Getenv("PIV_DUCKDB_MEMORY_LIMIT")); limitMB > 0 {
		if maxThreads := max(1, limitMB/64); n > maxThreads {
			n = maxThreads
		}
	}
	return n
}

// duckDBMemoryLimitMB parses values like "8GB", "512MB", "1.5 GiB" into MiB;
// it returns 0 for empty, percentages, or anything it cannot read.
func duckDBMemoryLimitMB(raw string) int {
	value := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw), " ", ""))
	units := []struct {
		suffix string
		mb     float64
	}{{"TIB", 1 << 20}, {"TB", 1 << 20}, {"GIB", 1 << 10}, {"GB", 1 << 10}, {"MIB", 1}, {"MB", 1}, {"KIB", 1.0 / 1024}, {"KB", 1.0 / 1024}}
	for _, unit := range units {
		if strings.HasSuffix(value, unit.suffix) {
			n, err := strconv.ParseFloat(strings.TrimSuffix(value, unit.suffix), 64)
			if err != nil || n <= 0 {
				return 0
			}
			return int(n * unit.mb)
		}
	}
	return 0
}

// MemoryLimitMB returns zero if the engine cannot report its memory budget.
func (b *DuckDBBackend) MemoryLimitMB() int {
	rows, err := b.Execute("SELECT current_setting('memory_limit') AS memory_budget")
	if err != nil || len(rows) != 1 {
		return 0
	}
	return duckDBMemoryLimitMB(fmt.Sprint(rows[0]["memory_budget"]))
}

// Close closes the underlying DB handle.
func (b *DuckDBBackend) Close() error {
	if b == nil || b.db == nil {
		return nil
	}
	return b.db.Close()
}

// LastQueryProfile returns timing details for the most recent backend execution.
func (b *DuckDBBackend) LastQueryProfile() QueryProfile {
	if b == nil {
		return QueryProfile{}
	}
	b.profileMu.Lock()
	defer b.profileMu.Unlock()
	return b.lastProfile
}

func (b *DuckDBBackend) setLastQueryProfile(profile QueryProfile) {
	if b == nil {
		return
	}
	b.profileMu.Lock()
	b.lastProfile = profile
	b.profileMu.Unlock()
}

// DescribeTable binds just this relation, avoiding a global catalog scan.
func (b *DuckDBBackend) DescribeTable(table string) ([]Row, error) {
	return b.Execute("SELECT column_name, column_type AS data_type FROM (DESCRIBE SELECT * FROM " + qi(table) + ")")
}

// Execute runs SQL and returns generic row maps.
func (b *DuckDBBackend) Execute(sqlText string) ([]Row, error) {
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("duckdb backend is not initialized")
	}
	b.logExplainAnalyze(sqlText)
	totalStarted := time.Now()
	queryStarted := time.Now()

	rows, err := b.db.Query(sqlText)
	sqlElapsed := time.Since(queryStarted)
	if err != nil {
		b.setLastQueryProfile(QueryProfile{SQLElapsed: sqlElapsed})
		logDuckDBQuery(sqlText, totalStarted, 0, err)
		return nil, err
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		b.setLastQueryProfile(QueryProfile{SQLElapsed: sqlElapsed})
		logDuckDBQuery(sqlText, totalStarted, 0, err)
		return nil, err
	}

	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}

	out := []Row{}
	fetchStarted := time.Now()
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			b.setLastQueryProfile(QueryProfile{SQLElapsed: sqlElapsed, FetchElapsed: time.Since(fetchStarted), Rows: len(out)})
			logDuckDBQuery(sqlText, totalStarted, len(out), err)
			return nil, err
		}
		row := make(Row, len(columns))
		for i, col := range columns {
			row[col] = normalizeDBValue(values[i])
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		b.setLastQueryProfile(QueryProfile{SQLElapsed: sqlElapsed, FetchElapsed: time.Since(fetchStarted), Rows: len(out)})
		logDuckDBQuery(sqlText, totalStarted, len(out), err)
		return nil, err
	}
	b.setLastQueryProfile(QueryProfile{SQLElapsed: sqlElapsed, FetchElapsed: time.Since(fetchStarted), Rows: len(out)})
	logDuckDBQuery(sqlText, totalStarted, len(out), nil)
	return out, nil
}

// ExecuteArrow returns a typed columnar payload keyed by SQL result column name.
func (b *DuckDBBackend) ExecuteArrow(sqlText string) (*ColumnarResult, error) {
	return b.ExecuteArrowContext(context.Background(), sqlText)
}

// ExecuteArrowContext lets a superseded speculative query release its connection.
func (b *DuckDBBackend) ExecuteArrowContext(ctx context.Context, sqlText string) (*ColumnarResult, error) {
	return b.executeArrowColumns(ctx, sqlText, nil)
}

// ExecuteArrowColumns runs SQL and materializes requested columns directly.
func (b *DuckDBBackend) ExecuteArrowColumns(sqlText string, columns []string) (*ColumnarResult, error) {
	return b.executeArrowColumns(context.Background(), sqlText, columns)
}

// ExecuteArrowColumnsBatches streams query results as Arrow record batches
// converted to ColumnarResult values. It is intended for renderers that can
// consume ordered batches and avoid keeping duplicate columnar SQL payloads.
func (b *DuckDBBackend) ExecuteArrowColumnsBatches(sqlText string, columns []string, consume func(*ColumnarResult) error) error {
	if b == nil || b.db == nil {
		return fmt.Errorf("duckdb backend is not initialized")
	}
	b.logExplainAnalyze(sqlText)
	totalStarted := time.Now()
	ctx := context.Background()
	conn, err := b.db.Conn(ctx)
	if err != nil {
		logDuckDBQuery(sqlText, totalStarted, 0, err)
		return err
	}
	defer conn.Close()

	var (
		sqlElapsed   time.Duration
		fetchStarted time.Time
		rows         int
	)
	err = conn.Raw(func(rawConn any) error {
		drvConn, ok := rawConn.(driver.Conn)
		if !ok {
			return fmt.Errorf("unexpected duckdb raw connection type %T", rawConn)
		}
		arrowConn, err := duckdb.NewArrowFromConn(drvConn)
		if err != nil {
			return err
		}

		queryStarted := time.Now()
		reader, err := arrowConn.QueryContext(ctx, sqlText)
		sqlElapsed = time.Since(queryStarted)
		if err != nil {
			return err
		}
		defer reader.Release()

		fetchStarted = time.Now()
		for reader.Next() {
			builder := newColumnarBuilder(reader.Schema(), columns)
			if err := builder.appendRecord(reader.Record()); err != nil {
				return err
			}
			batch := builder.result()
			rows += batch.RowCount()
			if consume != nil && batch.RowCount() > 0 {
				if err := consume(batch); err != nil {
					return err
				}
			}
		}
		if err := reader.Err(); err != nil {
			return err
		}
		return nil
	})
	fetchElapsed := time.Duration(0)
	if !fetchStarted.IsZero() {
		fetchElapsed = time.Since(fetchStarted)
	}
	if err != nil {
		b.setLastQueryProfile(QueryProfile{SQLElapsed: sqlElapsed, FetchElapsed: fetchElapsed, Rows: rows, Columnar: true})
		logDuckDBQuery(sqlText, totalStarted, rows, err)
		return err
	}
	b.setLastQueryProfile(QueryProfile{SQLElapsed: sqlElapsed, FetchElapsed: fetchElapsed, Rows: rows, Columnar: true})
	logDuckDBQuery(sqlText, totalStarted, rows, nil)
	return nil
}

func (b *DuckDBBackend) executeArrowColumns(ctx context.Context, sqlText string, requested []string) (*ColumnarResult, error) {
	if b == nil || b.db == nil {
		return nil, fmt.Errorf("duckdb backend is not initialized")
	}
	b.logExplainAnalyze(sqlText)
	totalStarted := time.Now()
	conn, err := b.db.Conn(ctx)
	if err != nil {
		logDuckDBQuery(sqlText, totalStarted, 0, err)
		return nil, err
	}
	defer conn.Close()

	var (
		result     *ColumnarResult
		sqlElapsed time.Duration
	)
	fetchStarted := time.Time{}
	err = conn.Raw(func(rawConn any) error {
		drvConn, ok := rawConn.(driver.Conn)
		if !ok {
			return fmt.Errorf("unexpected duckdb raw connection type %T", rawConn)
		}
		arrowConn, err := duckdb.NewArrowFromConn(drvConn)
		if err != nil {
			return err
		}

		queryStarted := time.Now()
		reader, err := arrowConn.QueryContext(ctx, sqlText)
		sqlElapsed = time.Since(queryStarted)
		if err != nil {
			return err
		}
		defer reader.Release()

		builder := newColumnarBuilder(reader.Schema(), requested)
		fetchStarted = time.Now()
		for reader.Next() {
			rec := reader.Record()
			if err := builder.appendRecord(rec); err != nil {
				return err
			}
		}
		if err := reader.Err(); err != nil {
			return err
		}
		result = builder.result()
		return nil
	})
	fetchElapsed := time.Duration(0)
	if !fetchStarted.IsZero() {
		fetchElapsed = time.Since(fetchStarted)
	}
	if err != nil {
		b.setLastQueryProfile(QueryProfile{SQLElapsed: sqlElapsed, FetchElapsed: fetchElapsed, Columnar: true})
		logDuckDBQuery(sqlText, totalStarted, 0, err)
		return nil, err
	}
	if result == nil {
		result = &ColumnarResult{Order: []string{}, Columns: map[string]Column{}}
	}
	b.setLastQueryProfile(QueryProfile{SQLElapsed: sqlElapsed, FetchElapsed: fetchElapsed, Rows: result.RowCount(), Columnar: true})
	logDuckDBQuery(sqlText, totalStarted, result.RowCount(), nil)
	return result, nil
}

// GetDistinctValues returns sorted distinct values for one column.
func (b *DuckDBBackend) GetDistinctValues(table string, column string, limit *int) ([]string, error) {
	sqlText := fmt.Sprintf(
		"SELECT DISTINCT %s AS member_value FROM %s ORDER BY member_value",
		qi(column),
		table,
	)
	if limit != nil && *limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", *limit)
	}

	rows, err := b.Execute(sqlText)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, stringifyMember(row["member_value"]))
	}
	return out, nil
}

// GetApproxCountDistinct returns approx distinct count.
func (b *DuckDBBackend) GetApproxCountDistinct(table string, column string) (int, error) {
	sqlText := fmt.Sprintf("SELECT approx_count_distinct(%s) AS approx_cardinality FROM %s", qi(column), table)
	rows, err := b.Execute(sqlText)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	switch v := rows[0]["approx_cardinality"].(type) {
	case int:
		if v < 0 {
			return 0, nil
		}
		return v, nil
	case int64:
		if v < 0 {
			return 0, nil
		}
		return int(v), nil
	case float64:
		if v < 0 {
			return 0, nil
		}
		return int(v), nil
	default:
		return 0, nil
	}
}

// GetTopDistinctValues returns most frequent distinct values.
func (b *DuckDBBackend) GetTopDistinctValues(table string, column string, limit int) ([]string, error) {
	if limit < 1 {
		limit = 1
	}
	col := qi(column)
	sqlText := fmt.Sprintf(
		"SELECT %s AS member_value, COUNT(*) AS __freq FROM %s GROUP BY %s ORDER BY __freq DESC, member_value LIMIT %d",
		col,
		table,
		col,
		limit,
	)
	rows, err := b.Execute(sqlText)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, stringifyMember(row["member_value"]))
	}
	return out, nil
}

// SearchDistinctValues searches distinct members with prefix/contains/exact mode.
func (b *DuckDBBackend) SearchDistinctValues(table string, column string, term string, limit int, mode string) ([]string, error) {
	term = strings.TrimSpace(term)
	if limit < 1 {
		limit = 1
	}

	col := qi(column)
	colText := fmt.Sprintf("CAST(%s AS VARCHAR)", col)
	escapedTerm := strings.ReplaceAll(term, "'", "''")
	mode = strings.ToLower(strings.TrimSpace(mode))
	if term == "" && mode != "exact" {
		return []string{}, nil
	}

	var predicate string
	switch mode {
	case "exact":
		predicate = fmt.Sprintf("%s = '%s'", colText, escapedTerm)
	case "contains":
		predicate = fmt.Sprintf("LOWER(%s) LIKE LOWER('%%%s%%')", colText, escapedTerm)
	default:
		predicate = fmt.Sprintf("LOWER(%s) LIKE LOWER('%s%%')", colText, escapedTerm)
	}

	sqlText := fmt.Sprintf(
		"SELECT DISTINCT %s AS member_value FROM %s WHERE %s ORDER BY %s LIMIT %d",
		col,
		table,
		predicate,
		colText,
		limit,
	)
	rows, err := b.Execute(sqlText)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, stringifyMember(row["member_value"]))
	}
	return out, nil
}

func normalizeDBValue(v any) any {
	// database/sql often returns []byte for text columns.
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

func qi(name string) string {
	escaped := strings.ReplaceAll(name, `"`, `""`)
	return `"` + escaped + `"`
}

func stringifyMember(value any) string {
	if value == nil {
		return "None"
	}
	switch v := value.(type) {
	case time.Time:
		if v.Hour() == 0 && v.Minute() == 0 && v.Second() == 0 && v.Nanosecond() == 0 {
			return v.Format("2006-01-02")
		}
		return v.Format("2006-01-02 15:04:05")
	case float32:
		return formatMemberFloat(float64(v))
	case float64:
		return formatMemberFloat(v)
	}
	return fmt.Sprintf("%v", value)
}

func formatMemberFloat(value float64) string {
	text := strconv.FormatFloat(value, 'f', -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return text
}

func logDuckDBQuery(sqlText string, started time.Time, rows int, err error) {
	if strings.TrimSpace(os.Getenv("PIV_DUCKDB_LOG_QUERIES")) == "" {
		return
	}
	elapsed := time.Since(started)
	prefix := fmt.Sprintf("DuckDB query elapsed=%s rows=%d", elapsed.Truncate(time.Millisecond), rows)
	logSQL := loggedDuckDBSQL(sqlText)
	if err != nil {
		log.Printf("%s err=%v sql=%s", prefix, err, logSQL)
		return
	}
	log.Printf("%s sql=%s", prefix, logSQL)
}

func loggedDuckDBSQL(sqlText string) string {
	text := squashWhitespace(sqlText)
	maxChars := envInt("PIV_DUCKDB_LOG_QUERY_MAX_CHARS", 4000)
	if maxChars <= 0 || len(text) <= maxChars {
		return text
	}
	return text[:maxChars] + "... [truncated]"
}

func squashWhitespace(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func (b *DuckDBBackend) logExplainAnalyze(sqlText string) {
	if !envBool("PIV_DUCKDB_EXPLAIN_ANALYZE", false) || b == nil || b.db == nil {
		return
	}
	rows, err := b.db.Query("EXPLAIN ANALYZE " + sqlText)
	if err != nil {
		log.Printf("DuckDB explain analyze failed: %v", err)
		return
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		log.Printf("DuckDB explain analyze columns failed: %v", err)
		return
	}
	values := make([]any, len(cols))
	dests := make([]any, len(cols))
	for i := range values {
		dests[i] = &values[i]
	}
	var builder strings.Builder
	for rows.Next() {
		if err := rows.Scan(dests...); err != nil {
			log.Printf("DuckDB explain analyze scan failed: %v", err)
			return
		}
		for i, col := range cols {
			builder.WriteString(col)
			builder.WriteByte('=')
			builder.WriteString(fmt.Sprintf("%v", normalizeDBValue(values[i])))
			builder.WriteString(" ")
		}
	}
	if err := rows.Err(); err != nil {
		log.Printf("DuckDB explain analyze row error: %v", err)
		return
	}
	text := strings.TrimSpace(builder.String())
	if text != "" {
		log.Printf("DuckDB explain analyze %s", text)
	}
}

func duckdbEnvFlag(name string, fallback bool) bool {
	return envBool(name, fallback)
}

func envBool(name string, fallback bool) bool {
	return envutil.Bool(name, fallback)
}

func envInt(name string, fallback int) int {
	return envutil.Int(name, fallback)
}
