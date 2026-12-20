//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

// The same public file-routed Execute requests run once against facts and
// once against a fresh learner. Only the first three interactions train it.
func TestWorkbookAggregateHeldOutReplay(t *testing.T) {
	for _, k := range []string{"PIV_EXECUTE_CACHE_SIZE", "PIV_EXECUTE_CACHE_PIN_BASE", "PIV_EXECUTE_PREWARM_ENABLED", "PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", "PIV_DATA_LIMIT_QUERY_RESULT_CACHE", "PIV_DATA_LIMIT_LEVEL_COUNT_DISK_CACHE", "PIV_FILE_METADATA_DEFER_MIN_ROWS"} {
		t.Setenv(k, "0")
	}
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "8")
	dir := t.TempDir()
	source := filepath.Join(dir, "ledger.parquet")
	b, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	n := envIntDefault("PIV_BENCH_REPLAY_ROWS", 60000)
	_, err = b.Execute(fmt.Sprintf(`COPY (SELECT (i%%7)::INT AS BU, ((i//7)%%19)::INT AS Service, ((i//133)%%3)::INT AS Region,
		(i%%4009)::INT AS "Order ID", CASE WHEN (i//7)%%19=4 OR i%%11=0 THEN NULL ELSE ((i%%997)-413)::DECIMAL(18,2)/100 END::DECIMAL(18,2) AS Amount
		FROM range(%d) r(i)) TO '%s' (FORMAT PARQUET)`, n, escapeLiteral(source)))
	closeBackend(b)
	if err != nil {
		t.Fatal(err)
	}
	template, err := os.ReadFile("../../testdata/replay_fixtures/req_009_execute_native.xml")
	if err != nil {
		t.Fatal(err)
	}
	type layout struct{ row, col, measure, region string }
	train := []layout{{"BU", "Service", "Amount", "0"}, {"Service", "BU", "Row Count", "1"}, {"BU", "", "Average of Amount", "0"}}
	held := []layout{{"Service", "BU", "Amount", "2"}, {"BU", "Service", "Average of Amount", "2"}, {"Service", "", "Min of Amount", "1"}, {"Service", "", "Max of Amount", "2"}, {"BU", "", "Row Count", "9"}, {"Order ID", "", "Row Count", "1"}, {"BU", "", "Distinct Order ID", "2"}}
	all := append(append([]layout{}, train...), held...)
	var reference [][32]byte
	modes := []string{"0", "1"}
	if os.Getenv("PIV_BENCH_LEARN_FIRST") == "1" {
		modes = []string{"1", "0"}
	}
	for pass, mode := range modes {
		t.Setenv("PIV_WORKBOOK_AGGREGATE", mode)
		d := NewDispatcher(Options{CacheDir: filepath.Join(dir, "cache")})
		inner, err := d.dispatcherForPath(context.Background(), source)
		if err != nil {
			t.Fatal(err)
		}
		clock := time.Now()
		var heldMS []float64
		for i, l := range all {
			drill := func(field string) string {
				return "Hierarchize({DrilldownLevel({[Ledger].[" + field + "].[All]},,,INCLUDE_CALC_MEMBERS)})"
			}
			cols := "{[Measures].[" + l.measure + "]}"
			filter := "[Ledger].[Region].&[" + l.region + "]"
			if l.col != "" {
				cols = drill(l.col)
				filter += ",[Measures].[" + l.measure + "]"
			}
			stmt := "SELECT NON EMPTY " + cols + " ON COLUMNS, NON EMPTY " + drill(l.row) + " ON ROWS FROM [" + source + "] WHERE (" + filter + ") CELL PROPERTIES VALUE"
			var escaped bytes.Buffer
			_ = xml.EscapeText(&escaped, []byte(stmt))
			req := strings.Replace(string(template), "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Sample Sales]", escaped.String(), 1)
			req = strings.Replace(req, "<xmla:PropertyList/>", "<xmla:PropertyList><Format>Native</Format></xmla:PropertyList>", 1)
			// A saved workbook can reconnect between every interaction.
			req = strings.Replace(req, "<soap:Body>", fmt.Sprintf("<soap:Header><xmla:Session SessionId=\"AAAAAAAA-1111-2222-3333-%012d\"/></soap:Header><soap:Body>", i+1), 1)
			before := inner.Execute.WorkbookAggregateStats()
			start := time.Now()
			stream, ok, err := d.PrepareNativeExecuteStreamContext(context.Background(), []byte(req), true)
			if err != nil || !ok || stream == nil {
				t.Fatalf("layout %d: %v", i, err)
			}
			var buf bytes.Buffer
			if err := stream.WriteBinaryEnvelopeTo(&buf); err != nil {
				t.Fatal(err)
			}
			ms := float64(time.Since(start)) / float64(time.Millisecond)
			if i >= len(train) {
				heldMS = append(heldMS, ms)
			}
			body, err := soap.DecodeBinaryXMLToText(buf.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(body, []byte("<Axis ")) {
				t.Fatalf("empty result %d", i)
			}
			if i == len(train) && !bytes.Contains(body, []byte("Others (")) {
				t.Fatal("expected capped held-out axis")
			}
			hash := sha256.Sum256(body)
			if pass == 0 {
				reference = append(reference, hash)
			} else if hash != reference[i] {
				t.Fatalf("replay differs at %d %+v", i, l)
			}
			if i == len(train)-1 && mode == "1" {
				deadline := time.Now().Add(20 * time.Second)
				for !inner.Execute.WorkbookAggregateStats().Finished && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if !inner.Execute.WorkbookAggregateStats().Ready {
					t.Fatalf("workbook failed to learn %+v", inner.Execute.WorkbookAggregateStats())
				}
			}
			if mode == "1" && i >= len(train) {
				hit := inner.Execute.WorkbookAggregateStats().Hits > before.Hits
				if want := i < len(train)+5; hit != want {
					t.Fatalf("layout %+v hit=%t want %t", l, hit, want)
				}
			}
		}
		total := time.Since(clock)
		stats := inner.Execute.WorkbookAggregateStats()
		var covered, allMS float64
		for i, v := range heldMS {
			allMS += v
			if i < 5 {
				covered += v
			}
		}
		sorted := append([]float64{}, heldMS...)
		sort.Float64s(sorted)
		record, _ := json.Marshal(map[string]any{"mode": mode, "run_order": pass + 1, "rows": n, "total_ms": total.Milliseconds(), "build_ms": stats.Build.Milliseconds(), "groups": stats.Groups, "held_ms": heldMS, "held_p50_ms": sorted[len(sorted)/2], "held_p95_ms": sorted[len(sorted)-1], "eligible_time_fraction": covered / allMS, "hits": stats.Hits, "misses": stats.Misses})
		t.Logf("WORKBOOK_REPLAY %s", record)
		for _, e := range d.entries {
			closeEntry(e)
		}
	}
}
