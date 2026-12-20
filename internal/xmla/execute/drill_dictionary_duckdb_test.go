//go:build duckdb

package execute

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"piv/internal/model"
	"piv/internal/sql"
)

type dictionaryTestSource struct {
	sql.Backend
	current atomic.Bool
	hits    atomic.Int32
}

func (s *dictionaryTestSource) WorkbookColumn(table, gen, name string) (string, int64, int64, bool) {
	typ := "VARCHAR"
	if name == "val" {
		typ = "BIGINT"
	}
	return typ, 4, 100000, table == "sales" && gen == "one"
}
func (s *dictionaryTestSource) WorkbookGenerationCurrent(gen string) bool {
	return gen == "one" && s.current.Load()
}
func (s *dictionaryTestSource) ExecuteArrow(text string) (*sql.ColumnarResult, error) {
	if strings.Contains(text, "__piv_codes_") {
		s.hits.Add(1)
	}
	return s.Backend.ExecuteArrow(text)
}
func (s *dictionaryTestSource) ExecuteArrowContext(ctx context.Context, text string) (*sql.ColumnarResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.ExecuteArrow(text)
}

func TestDrillDictionaryOptIn(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_DRILL_TOPN", "1")
	t.Setenv("PIV_EXECUTE_PREWARM_ENABLED", "1")
	t.Setenv("PIV_DATA_LIMIT_SQL_PUSH", "1")
	t.Setenv("PIV_DATA_LIMIT_SQL_STAGED", "1")
	t.Setenv("PIV_DRILL_PREWARM", "1")
	t.Setenv("PIV_DRILL_DICTIONARY", "")
	src := &dictionaryTestSource{}
	if d := newDrillOptimizer(src); d == nil || !d.prewarm || d.encode {
		t.Fatal("the default should predict drills without building a dictionary")
	}
	t.Setenv("PIV_EXECUTE_PREWARM_ENABLED", "0")
	if newDrillOptimizer(src) != nil {
		t.Fatal("disabled prediction should not implicitly enable dictionaries")
	}
	t.Setenv("PIV_DRILL_DICTIONARY", "1")
	if d := newDrillOptimizer(src); d == nil || d.prewarm || !d.encode {
		t.Fatal("explicit dictionary opt-in should work independently of prediction")
	}
}

func TestDrillDictionaryMatchesText(t *testing.T) {
	t.Setenv("PIV_DRILL_DICTIONARY", "1")
	t.Setenv("PIV_DATA_LIMIT_QUERY_RESULT_CACHE", "0")
	backend, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.(interface{ Close() error }).Close()
	_, err = backend.Execute(`CREATE TABLE sales AS
SELECT p,k, CASE WHEN i%5=0 THEN NULL ELSE i%3-1 END AS val
FROM (VALUES ('x'), ('Y'), (NULL), ('店')) parents(p)
CROSS JOIN (VALUES ('A'),('a'),('AA'),(''),('1'),('B]B'),('ß'),('店'),(NULL)) children(k)
CROSS JOIN range(2800) n(i)`)
	if err != nil {
		t.Fatal(err)
	}
	src := &dictionaryTestSource{Backend: backend}
	src.current.Store(true)
	d := newDrillOptimizer(src)
	defer (&Handler{renderOptions: renderOptions{drill: d}}).CloseDrills()
	cube := &model.CubeConfig{Source: model.SourceConfig{DuckDB: map[string]any{"source_generation": "one"}}}
	r := &stagedPrelimitRunner{backend: src, drill: d}
	q := &sql.TranslatedQuery{SourceSQL: "sales", DimensionSQL: map[string]string{"P": `"p"`, "K": `"k"`},
		MeasureSQL:         map[string]string{"N": "COUNT(*)", "V": `SUM("val")`},
		MeasureDefinitions: map[string]sql.MeasureDefinition{"N": {Agg: "count", Column: "*"}, "V": {Agg: "sum", Column: "val"}}}
	req := prelimitedAxisRequest{aliases: []string{"P", "K"}, measureAliases: []string{"N", "V"}}
	d.considerDictionary("one", q, req, 200*time.Millisecond)
	if d.building {
		t.Fatal("built a projection after only one query")
	}
	d.considerDictionary("one", q, req, 200*time.Millisecond)
	deadline := time.Now().Add(10 * time.Second)
	for {
		d.mu.Lock()
		ready, building := d.dictionary != nil, d.building
		d.mu.Unlock()
		if ready {
			break
		}
		if !building || time.Now().After(deadline) {
			t.Fatal("dictionary build did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	compare := func(wantHit bool) {
		t.Helper()
		before := src.hits.Load()
		expected, err := backend.ExecuteArrow(drillTopSQL(q, req, 5))
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.drillChildren(cube, q, req, 5)
		if err != nil || !reflect.DeepEqual(expected, got) {
			t.Fatalf("encoded result differs for %v: %v", req, err)
		}
		if (src.hits.Load() > before) != wantHit {
			t.Fatalf("unexpected dictionary use for %v", req)
		}
	}
	compare(true)
	req.measureAliases = []string{"V", "N"}
	compare(true)
	req.aliases = []string{"K", "P"}
	compare(true)
	q.WhereSQL = `"p" = 'x'`
	compare(false)
	q.WhereSQL = ""
	src.current.Store(false)
	compare(false)
	src.current.Store(true)
	h := &Handler{renderOptions: renderOptions{drill: d}}
	h.CloseDrills()
	compare(false)
	rows, err := backend.Execute("SELECT table_name FROM information_schema.tables WHERE starts_with(table_name,'__piv_codes_')")
	if err != nil || len(rows) != 0 {
		t.Fatalf("temporary projection leaked: %v %v", rows, err)
	}
}
