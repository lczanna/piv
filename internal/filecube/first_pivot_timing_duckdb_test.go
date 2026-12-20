//go:build duckdb

package filecube

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func disablePivotCaches(t *testing.T) {
	t.Helper()
	for _, key := range []string{"PIV_EXECUTE_CACHE_SIZE", "PIV_EXECUTE_CACHE_PIN_BASE", "PIV_EXECUTE_PREWARM_ENABLED", "PIV_EXECUTE_INITIAL_PREWARM_ENABLED", "PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE", "PIV_DATA_LIMIT_QUERY_RESULT_CACHE", "PIV_DATA_LIMIT_LEVEL_COUNT_CACHE", "PIV_DATA_LIMIT_LEVEL_COUNT_DISK_CACHE", "PIV_WORKBOOK_AGGREGATE"} {
		t.Setenv(key, "0")
	}
	t.Setenv("PIV_FILE_METADATA_DEFER", "1")
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "1000")
}

func writeTimingSales(t *testing.T, source string, rows, groups int) {
	t.Helper()
	f, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	fmt.Fprintln(w, "Bucket,Region,Amount")
	for i := 0; i < rows; i++ {
		fmt.Fprintf(w, "C%07d,R%02d,%d\n", (i*73)%groups, i%13, (i*93)%217)
	}
	err = w.Flush()
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Opt-in to keep the 5M-row CSV and timing runs out of the ordinary suite.
// Times cover load, discovery and rendering. No Excel or HTTP client is involved.
func TestFirstPivotTiming(t *testing.T) {
	if os.Getenv("PIV_BENCH_FIRST_PIVOT") != "1" {
		t.Skip("set PIV_BENCH_FIRST_PIVOT=1 for five paired runs")
	}
	disablePivotCaches(t)
	for _, tc := range []struct {
		name, measure string
		rows, groups  int
	}{
		{"sales", "Amount", 120000, 43000},
		{"wide", "Amount1", 512, 8},
		{"large", "Amount", 5000000, 200000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "sales.csv")
			if tc.name == "wide" {
				writeWideFixture(t, source)
			} else {
				writeTimingSales(t, source, tc.rows, tc.groups)
			}
			payload := salesRequest(t, source, tc.measure)
			var first, firstAverage []byte
			run := func(cache, mode string) {
				t.Helper()
				override := ""
				if mode == "sync" {
					override = "0"
				}
				t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", override)
				d := NewDispatcher(Options{CacheDir: cache})
				defer func() {
					d.mu.Lock()
					defer d.mu.Unlock()
					for _, entry := range d.entries {
						closeEntry(entry)
					}
				}()
				start := time.Now()
				if _, err := d.dispatcherForPath(context.Background(), source); err != nil {
					t.Fatal(err)
				}
				load := time.Now()
				runDiscoveries(t, d, source)
				discovered := time.Now()
				stream, ok, err := d.PrepareNativeExecuteStreamContext(context.Background(), payload, true)
				if !ok || err != nil || stream == nil {
					t.Fatalf("stream unavailable: %v", err)
				}
				var buf bytes.Buffer
				if err := stream.WriteBinaryEnvelopeTo(&buf); err != nil {
					t.Fatal(err)
				}
				done := time.Now()
				if tc.name == "large" && mode == "cached" {
					avg := salesRequest(t, source, "Average of Amount")
					startAverage := time.Now()
					stream, ok, err := d.PrepareNativeExecuteStreamContext(context.Background(), avg, true)
					if !ok || err != nil || stream == nil {
						t.Fatalf("average stream unavailable: %v", err)
					}
					var av bytes.Buffer
					if err := stream.WriteBinaryEnvelopeTo(&av); err != nil {
						t.Fatal(err)
					}
					t.Logf("average_ms=%.1f", float64(time.Since(startAverage))/float64(time.Millisecond))
					if firstAverage == nil {
						firstAverage = av.Bytes()
					}
					if av.Len() == 0 || !bytes.Equal(av.Bytes(), firstAverage) {
						t.Fatal("average changed across runs")
					}
				}
				if first == nil {
					first = buf.Bytes()
				}
				if buf.Len() == 0 || !bytes.Equal(buf.Bytes(), first) {
					t.Fatal("pivot changed across modes")
				}
				t.Logf("mode=%s load=%s discover=%s execute=%s total_ms=%.1f", mode, load.Sub(start), discovered.Sub(load), done.Sub(discovered), float64(done.Sub(start))/float64(time.Millisecond))
			}
			for i := 0; i < 5; i++ {
				if tc.name == "large" {
					cache := t.TempDir()
					run(cache, "default")
					run(cache, "cached")
				} else if i%2 == 0 {
					run(t.TempDir(), "sync")
					run(t.TempDir(), "default")
				} else {
					run(t.TempDir(), "default")
					run(t.TempDir(), "sync")
				}
			}
		})
	}
}
