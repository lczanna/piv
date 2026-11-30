//go:build duckdb
// +build duckdb

package main

import (
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"piv/internal/filecube"
	"regexp"
	"strconv"
	"strings"

	"piv/internal/envutil"
	"piv/internal/sql"
)

func openBackendForInput(filePath string, tableOpt string) (backend sql.Backend, tableName string, sourcePath string, err error) {
	ext := strings.ToLower(filepath.Ext(filePath))
	if ext == ".duckdb" {
		backend, err = sql.NewBackend("duckdb", filePath)
		if err != nil {
			return nil, "", "", err
		}
		tableName = strings.TrimSpace(tableOpt)
		if tableName == "" {
			tableName, err = firstUserTable(backend)
			if err != nil {
				return nil, "", "", err
			}
		}
		return backend, tableName, filePath, nil
	}

	backend, err = sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		return nil, "", "", err
	}
	tableName = strings.TrimSpace(tableOpt)
	if tableName == "" {
		tableName = defaultTableName(filePath)
	}
	if err := loadInputFile(backend, filePath, tableName); err != nil {
		return nil, "", "", err
	}
	return backend, tableName, ":memory:", nil
}

func loadInputFile(backend sql.Backend, filePath string, tableName string) error {
	ext := strings.ToLower(filepath.Ext(filePath))
	escapedPath := escapeLiteral(filePath)
	quotedTable := quoteIdentifier(tableName)

	switch ext {
	case ".csv":
		return loadCSVWithCache(backend, filePath, quotedTable)
	case ".parquet", ".pq":
		_, err := backend.Execute(fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM read_parquet('%s')", quotedTable, escapedPath))
		return err
	case ".json":
		_, err := backend.Execute(fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM read_json_auto('%s')", quotedTable, escapedPath))
		return err
	case ".xlsx", ".xls":
		_, _ = backend.Execute("INSTALL spatial;")
		_, _ = backend.Execute("LOAD spatial;")
		_, err := backend.Execute(fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM st_read('%s')", quotedTable, escapedPath))
		return err
	default:
		_, err := backend.Execute(fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM '%s'", quotedTable, escapedPath))
		return err
	}
}

func firstUserTable(backend sql.Backend) (string, error) {
	rows, err := backend.Execute(
		"SELECT table_name FROM information_schema.tables " +
			"WHERE table_schema = 'main' AND table_type = 'BASE TABLE' ORDER BY table_name",
	)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", fmt.Errorf("no tables found in duckdb file")
	}
	return strings.TrimSpace(fmt.Sprintf("%v", rows[0]["table_name"])), nil
}

var nonIdentRE = regexp.MustCompile(`[^a-zA-Z0-9_]+`)

func defaultTableName(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	base = nonIdentRE.ReplaceAllString(base, "_")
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

func loadCSVWithCache(backend sql.Backend, filePath string, quotedTable string) error {
	escapedPath := escapeLiteral(filePath)
	sortCfg := csvAutoSortConfigFromEnv()
	// The Parquet copy is named after the exact source generation, so a
	// rewritten CSV can never reuse the previous file's copy (the old mtime
	// tolerance accepted a copy made up to a second before the rewrite).
	gen, genErr := filecube.CurrentSourceGeneration(filePath)
	parquetPath := ""
	if genErr == nil {
		parquetPath = parquetCachePath(filePath, sortCfg, gen.ID())
	}
	useParquet := false

	autoParquetMinBytes := envInt("PIV_AUTO_PARQUET_MIN_BYTES", 100*1024*1024)
	csvInfo, csvErr := os.Stat(filePath)
	if parquetPath != "" && csvErr == nil && csvInfo.Size() >= int64(autoParquetMinBytes) {
		if parquetInfo, pErr := os.Stat(parquetPath); pErr == nil && parquetInfo.Size() > 0 {
			useParquet = true
		}
	}

	if useParquet {
		_, err := backend.Execute(
			fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM read_parquet('%s')", quotedTable, escapeLiteral(parquetPath)),
		)
		if err == nil {
			return nil
		}
	}

	_, err := backend.Execute(
		buildCSVCreateTableSQL(quotedTable, escapedPath, sortCfg, ""),
	)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), `could not convert string "null"`) {
		_, err = backend.Execute(
			buildCSVCreateTableSQL(quotedTable, escapedPath, sortCfg, ", nullstr='NULL', sample_size=-1"),
		)
	}
	if err != nil {
		return err
	}

	if parquetPath != "" && csvErr == nil && csvInfo.Size() >= int64(autoParquetMinBytes) && gen.Matches() {
		_, _ = backend.Execute(
			fmt.Sprintf(
				"COPY %s TO '%s' (FORMAT PARQUET, COMPRESSION ZSTD)",
				quotedTable,
				escapeLiteral(parquetPath),
			),
		)
	}
	return nil
}

func envInt(name string, fallback int) int {
	return envutil.IntAtLeast(name, fallback, 0)
}

type csvAutoSortConfig struct {
	columns     []string
	prefixBytes int
}

func (cfg csvAutoSortConfig) enabled() bool {
	return len(cfg.columns) > 0
}

func csvAutoSortConfigFromEnv() csvAutoSortConfig {
	rawColumns := strings.Split(os.Getenv("PIV_AUTO_SORT_COLUMNS"), ",")
	columns := make([]string, 0, len(rawColumns))
	seen := make(map[string]struct{}, len(rawColumns))
	for _, raw := range rawColumns {
		column := strings.TrimSpace(raw)
		if column == "" {
			continue
		}
		key := strings.ToLower(column)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		columns = append(columns, column)
	}
	return csvAutoSortConfig{
		columns:     columns,
		prefixBytes: envInt("PIV_AUTO_SORT_PREFIX_BYTES", 8),
	}
}

func parquetCachePath(filePath string, sortCfg csvAutoSortConfig, generation string) string {
	base := strings.TrimSuffix(filePath, filepath.Ext(filePath))
	if !sortCfg.enabled() {
		return base + ".piv." + generation + ".parquet"
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(csvAutoSortSignature(sortCfg)))
	return fmt.Sprintf("%s.piv.%s.sorted_%08x.parquet", base, generation, hash.Sum32())
}

func csvAutoSortSignature(sortCfg csvAutoSortConfig) string {
	parts := make([]string, 0, len(sortCfg.columns)+1)
	parts = append(parts, strconv.Itoa(sortCfg.prefixBytes))
	for _, column := range sortCfg.columns {
		parts = append(parts, strings.ToLower(strings.TrimSpace(column)))
	}
	return strings.Join(parts, "|")
}

func buildCSVCreateTableSQL(quotedTable string, escapedPath string, sortCfg csvAutoSortConfig, readCSVArgs string) string {
	return fmt.Sprintf(
		"CREATE TABLE %s AS SELECT * FROM read_csv_auto('%s'%s)%s",
		quotedTable,
		escapedPath,
		readCSVArgs,
		buildCSVAutoSortClause(sortCfg),
	)
}

func buildCSVAutoSortClause(sortCfg csvAutoSortConfig) string {
	if !sortCfg.enabled() {
		return ""
	}
	orderExprs := make([]string, 0, len(sortCfg.columns))
	for _, column := range sortCfg.columns {
		columnExpr := fmt.Sprintf("CAST(%s AS VARCHAR)", quoteIdentifier(column))
		if sortCfg.prefixBytes > 0 {
			columnExpr = fmt.Sprintf("substr(%s, 1, %d)", columnExpr, sortCfg.prefixBytes)
		}
		orderExprs = append(orderExprs, columnExpr+" NULLS LAST")
	}
	return " ORDER BY " + strings.Join(orderExprs, ", ")
}
