//go:build duckdb

package execute

import (
	"sync/atomic"
	"testing"

	"piv/internal/model"
	"piv/internal/sql"
)

// Change the source identity at the publish boundary, after DuckDB has built
// the table. An already queued build must never become the next file's data.
type changingWorkbookSource struct{ checks atomic.Int32 }

func (*changingWorkbookSource) WorkbookColumn(table, gen, name string) (string, int64, int64, bool) {
	return "INTEGER", 2, 2000, true
}
func (s *changingWorkbookSource) WorkbookGenerationCurrent(string) bool { return s.checks.Add(1) == 1 }

func TestWorkbookBuildDiscardedAfterReplacement(t *testing.T) {
	b, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer b.(interface{ Close() error }).Close()
	if _, err := b.Execute("CREATE TABLE facts AS SELECT i%2 AS k, i AS amount FROM range(2000) t(i)"); err != nil {
		t.Fatal(err)
	}
	w := &workbookLearner{source: &changingWorkbookSource{}, done: make(chan struct{})}
	w.build(b, &model.CubeConfig{}, "facts", "A", []string{"k"}, []string{"amount"})
	if w.ready != nil {
		t.Fatal("published a replaced generation")
	}
	rows, err := b.Execute("SELECT table_name FROM information_schema.tables WHERE starts_with(table_name,'__piv_wb_')")
	if err != nil || len(rows) != 0 {
		t.Fatalf("abandoned tables %v, error %v", rows, err)
	}
}
