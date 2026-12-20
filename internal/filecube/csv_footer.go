package filecube

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"piv/internal/sql"
)

// PreviewGroupBound answers only "could this field exceed the preview?"
// No exact count, label, or measure may be derived from these upper bounds.
func (b *metadataBackend) PreviewGroupBound(table, generation, column string) (int64, bool) {
	m := b.metadata()
	if m == nil || generation == "" || m.Generation != generation || !b.matches(table) ||
		!strings.EqualFold(filepath.Ext(m.SourcePath), ".csv") || m.RowCount < 10000 ||
		!envBoolDefault("PIV_CSV_FOOTER_HINTS", true) {
		return 0, false
	}
	c := m.column(column)
	if c == nil || c.Name != column || c.ExactCardinality != nil {
		return 0, false
	}
	// Derive the cache location from the trusted index path. Exclude
	// multi-part append snapshots, models and arbitrary user Parquet files.
	path := filepath.Join(filepath.Dir(m.path), sourceHash(m.SourcePath)+"."+generation+".parquet")
	if m.path == "" || path != m.DataPath || strings.ContainsAny(path, "*?[]") {
		return 0, false
	}
	// Wait until a complete snapshot exists before consuming the one read.
	if _, err := os.Stat(path); err != nil {
		return 0, false
	}
	b.footerOnce.Do(func() {
		b.footerBounds = csvFooterBounds(b, path, generation, m.RowCount)
	})
	n, ok := b.footerBounds[column]
	return n, ok
}

// Sum per-chunk distinct counts as an upper bound, allowing for a blank
// member. A missing statistic contributes the entire chunk. For integers
// with complete bounds, the range can prove a much tighter upper bound.
// Never trust incomplete coverage or an untagged or mismatched file.
func csvFooterBounds(backend sql.Backend, path, generation string, rows int64) map[string]int64 {
	p := "'" + escapeLiteral(path) + "'"
	query := fmt.Sprintf(`SELECT path_in_schema AS field,
		CAST(LEAST(
			SUM(CASE WHEN stats_distinct_count BETWEEN 1 AND row_group_num_rows
				THEN stats_distinct_count ELSE row_group_num_rows END),
			CASE WHEN bool_and(type IN ('INT32','INT64') AND
				coalesce(TRY_CAST(stats_min_value AS BIGINT) <= TRY_CAST(stats_max_value AS BIGINT),false))
				THEN MAX(TRY_CAST(stats_max_value AS BIGINT))::HUGEINT - MIN(TRY_CAST(stats_min_value AS BIGINT))::HUGEINT + 1
				ELSE SUM(row_group_num_rows) END
		) + CASE WHEN bool_and(coalesce(stats_null_count,-1) = 0) THEN 0 ELSE 1 END AS BIGINT) AS max_groups
	FROM parquet_metadata(%s)
	WHERE EXISTS (SELECT 1 FROM parquet_kv_metadata(%s)
		WHERE key = 'piv_generation' AND value = '%s')
	GROUP BY path_in_schema
	HAVING SUM(row_group_num_rows) = %d AND COUNT(*) = COUNT(DISTINCT row_group_id)`,
		p, p, escapeLiteral(generation), rows)
	result, err := backend.Execute(query)
	if err != nil {
		return nil
	}
	out := make(map[string]int64, len(result))
	for _, group := range result {
		name, ok := group["field"].(string)
		n, valid := group["max_groups"].(int64)
		if ok && valid && n > 0 && n < rows {
			out[name] = n
		}
	}
	return out
}
