//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"piv/internal/xmla/soap"
)

// Excel 16, adding Bucket as the second row field after Row Count and Amount.
func drillRequest(t *testing.T, source, measures, filter string) []byte {
	t.Helper()
	stmt := `SELECT {[Measures].[Row Count],[Measures].[Amount]} DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS , NON EMPTY Hierarchize(DrilldownMember(CrossJoin({[Sales].[Region].[All],[Sales].[Region].[Region].AllMembers}, {([Sales].[Bucket].[All])}), [Sales].[Region].[Region].AllMembers, [Sales].[Bucket])) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME,[Sales].[Region]KEY0,[Sales].[Region]NAME,[Sales].[Region]MEMBER_VALUE,[Sales].[Bucket]KEY0,[Sales].[Bucket]NAME,[Sales].[Bucket]MEMBER_VALUE ON ROWS FROM [SOURCE] CELL PROPERTIES VALUE`
	stmt = strings.Replace(stmt, "[Measures].[Row Count],[Measures].[Amount]", measures, 1)
	stmt = strings.Replace(stmt, "[SOURCE]", "["+source+"]"+filter, 1)
	req := salesRequest(t, source, "Amount")
	start := bytes.Index(req, []byte("<xmla:Statement>")) + len("<xmla:Statement>")
	end := bytes.Index(req, []byte("</xmla:Statement>"))
	var b bytes.Buffer
	b.Write(req[:start])
	if err := xml.EscapeText(&b, []byte(stmt)); err != nil {
		t.Fatal(err)
	}
	b.Write(req[end:])
	return b.Bytes()
}

func drillDispatcher(t *testing.T, source string) *Dispatcher {
	t.Helper()
	disablePivotCaches(t)
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "1")
	t.Setenv("PIV_CSV_APPEND_CACHE", "0")
	t.Setenv("PIV_CSV_STAGE", "1")
	t.Setenv("PIV_CSV_ACTIVE_MB", "256")
	d := NewDispatcher(Options{CacheDir: t.TempDir()})
	if _, err := d.dispatcherForPath(context.Background(), source); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	e := d.entries[strings.ToLower(source)]
	d.mu.Unlock()
	t.Cleanup(func() { closeEntry(e) })
	if m, ok := e.backend.(*metadataBackend); ok && m.activity != nil {
		m.activity.close()
	}
	if e.stage != nil {
		e.stage.flush <- struct{}{}
		waitCSVSignal(t, e.stage.cached)
		if e.stage.residentBytes.Load() == 0 {
			t.Fatal("expected retained table")
		}
	}
	return d
}

func TestDrillPreviewParity(t *testing.T) {
	source := filepath.Join(t.TempDir(), "sales.csv")
	var data strings.Builder
	data.WriteString("Bucket,Region,Amount,Kind\n")
	for i, region := range []string{"North", "South", "", "O'Brien"} {
		for j, key := range []string{"", "010", "2", "A", "AA", "a", "é", "東京", "B]B", "Z", "zz"} {
			for k := 0; k < (j+i)%3+1; k++ {
				amount := fmt.Sprint((i+j)%4 - 2)
				if i == 1 || j == 5 {
					amount = ""
				}
				fmt.Fprintf(&data, "%s,%s,%s,K%d\n", key, region, amount, j%2)
			}
		}
	}
	if err := os.WriteFile(source, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}
	d := drillDispatcher(t, source)
	t.Setenv("PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES", "13")
	queryLogMu.Lock()
	defer queryLogMu.Unlock()
	var trace bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&trace)
	defer log.SetOutput(prev)
	t.Setenv("PIV_DUCKDB_LOG_QUERIES", "1")
	for _, limit := range []string{"2", "4", "7", "1000"} {
		t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", limit)
		for _, m := range []string{"[Measures].[Row Count],[Measures].[Amount]", "[Measures].[Amount]", "[Measures].[Average of Amount]"} {
			for _, filter := range []string{"", " WHERE ([Sales].[Kind].&[K1])"} {
				req := drillRequest(t, source, m, filter)
				t.Setenv("PIV_DATA_LIMIT_DRILL_TOPN", "0")
				expected := importResponse(t, d, req)
				trace.Reset()
				t.Setenv("PIV_DATA_LIMIT_DRILL_TOPN", "1")
				got := importResponse(t, d, req)
				if !bytes.Equal(expected, got) {
					a, _ := soap.DecodeBinaryXMLToText(expected)
					b, _ := soap.DecodeBinaryXMLToText(got)
					at := 0
					for at < len(a) && at < len(b) && a[at] == b[at] {
						at++
					}
					t.Fatalf("limit=%s %s%s at %d: %.150s => %.150s", limit, m, filter, at, a[at:], b[at:])
				}
				if limit == "7" && strings.Contains(m, "Row Count") && (!strings.Contains(trace.String(), "__piv_pairs") || strings.Contains(trace.String(), "__piv_depth_groups")) {
					t.Fatalf("optimized path not exercised: %s", trace.String())
				}
			}
		}
	}
}

func TestDrillPreviewTiming(t *testing.T) {
	if os.Getenv("PIV_BENCH_DRILL") != "1" {
		t.Skip("set PIV_BENCH_DRILL=1")
	}
	source := filepath.Join(t.TempDir(), "sales.csv")
	writeTimingSales(t, source, 5000000, 200000)
	d := drillDispatcher(t, source)
	req := drillRequest(t, source, "[Measures].[Row Count],[Measures].[Amount]", "")
	var expected []byte
	for i := 0; i < 6; i++ {
		for _, opt := range []int{i % 2, 1 - i%2} {
			t.Setenv("PIV_DATA_LIMIT_DRILL_TOPN", fmt.Sprint(opt))
			start := time.Now()
			out := importResponse(t, d, req)
			elapsed := time.Since(start)
			if expected == nil {
				expected = out
			}
			if !bytes.Equal(expected, out) {
				t.Fatal("different drill response")
			}
			t.Logf("pair=%d optimized=%d bytes=%d ms=%.1f", i, opt, len(out), elapsed.Seconds()*1000)
		}
	}
}
