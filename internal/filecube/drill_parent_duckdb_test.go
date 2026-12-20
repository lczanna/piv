//go:build duckdb

package filecube

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDrillParentReuseAndLookahead(t *testing.T) {
	disablePivotCaches(t)
	t.Setenv("PIV_CSV_STAGE", "0")
	t.Setenv("PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES", "500")
	t.Setenv("PIV_DRILL_DICTIONARY", "0")
	t.Setenv("PIV_XMLA_LOG_EXECUTE_STAGES", "1")
	t.Setenv("PIV_DUCKDB_LOG_QUERIES", "1")
	source := filepath.Join(t.TempDir(), "sales.csv")
	writeTimingSales(t, source, 120000, 8000)
	parent := regionBase(t, source)
	child := drillRequest(t, source, "[Measures].[Row Count],[Measures].[Amount]", "")
	queryLogMu.Lock()
	defer queryLogMu.Unlock()
	var trace bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&trace)
	defer log.SetOutput(previous)
	run := func(reuse, predict string) ([]byte, []byte) {
		t.Setenv("PIV_DRILL_REUSE_PARENT", reuse)
		t.Setenv("PIV_EXECUTE_PREWARM_ENABLED", predict)
		t.Setenv("PIV_DRILL_LOOKAHEAD", predict)
		d := NewDispatcher(Options{CacheDir: t.TempDir()})
		trace.Reset()
		a := importResponse(t, d, parent)
		d.mu.Lock()
		e := d.entries[strings.ToLower(source)]
		d.mu.Unlock()
		defer closeEntry(e)
		b := importResponse(t, d, child)
		return a, b
	}
	a, b := run("0", "0")
	if !strings.Contains(trace.String(), "GROUPING SETS") {
		t.Fatal("expected the control to run the context evaluator")
	}
	t.Setenv("PIV_DATA_LIMIT_QUERY_RESULT_CACHE", "1")
	c, d := run("1", "1")
	if !bytes.Equal(a, c) || !bytes.Equal(b, d) {
		t.Fatal("reuse or prediction changed the native response")
	}
	for _, expected := range []string{"parent=reused", "parent=ranked", "hint=started lookahead=true", "prediction=joined"} {
		if !strings.Contains(trace.String(), expected) {
			t.Fatalf("missing %s in %.4800s", expected, trace.String())
		}
	}
	if strings.Contains(trace.String(), "GROUPING SETS") || strings.Contains(trace.String(), "__piv_d1_groups") ||
		strings.Count(trace.String(), "sql=SELECT COUNT(*) AS \"Row_Count\", SUM(\"Amount\") AS \"Amount\" FROM sales") != 1 {
		t.Fatalf("expected just one total and no repeat grouping: %.4500s", trace.String())
	}
}

func TestDrillParentFallbacks(t *testing.T) {
	disablePivotCaches(t)
	t.Setenv("PIV_CSV_STAGE", "0")
	t.Setenv("PIV_EXECUTE_PREWARM_ENABLED", "1")
	t.Setenv("PIV_DRILL_LOOKAHEAD", "1")
	t.Setenv("PIV_XMLA_LOG_EXECUTE_STAGES", "1")
	t.Setenv("PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES", "40")
	queryLogMu.Lock()
	defer queryLogMu.Unlock()
	var trace bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&trace)
	defer log.SetOutput(previous)

	// Two unused fields, one of them numeric. Neither the type nor the
	// field name gives us permission to guess the next axis.
	source := filepath.Join(t.TempDir(), "sales.csv")
	var data strings.Builder
	data.WriteString("Bucket,Region,Amount,Code\n")
	for i := 0; i < 100100; i++ {
		amount := fmt.Sprint(i%17 - 9)
		if i%3 == 0 {
			amount = "" // one region has only NULL measures
		}
		fmt.Fprintf(&data, "C%d,R%d,%s,%d\n", i%200, i%3, amount, i%11)
	}
	if err := os.WriteFile(source, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(Options{CacheDir: t.TempDir()})
	parent := regionBase(t, source)
	defer func() {
		d.mu.Lock()
		e := d.entries[strings.ToLower(source)]
		d.mu.Unlock()
		if e != nil {
			closeEntry(e)
		}
	}()
	for _, tc := range []struct {
		request []byte
		reuse   bool
	}{
		{parent, true},
		{bytes.Replace(parent, []byte("[Measures].[Amount]"), []byte("[Measures].[Average of Amount]"), 1), false},
		{bytes.Replace(parent, []byte(" CELL PROPERTIES"), []byte(" WHERE ([Sales].[Bucket].&amp;[C1]) CELL PROPERTIES"), 1), false},
	} {
		t.Setenv("PIV_DRILL_REUSE_PARENT", "0")
		expected := importResponse(t, d, tc.request)
		trace.Reset()
		t.Setenv("PIV_DRILL_REUSE_PARENT", "1")
		actual := importResponse(t, d, tc.request)
		if !bytes.Equal(actual, expected) || strings.Contains(trace.String(), "parent=reused") != tc.reuse ||
			strings.Contains(trace.String(), "hint=started") {
			t.Fatalf("incorrect result or path for reuse=%v: %.1200s", tc.reuse, trace.String())
		}
	}
}
