//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func waitCSVSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for CSV cache worker")
	}
}

func TestCSVActiveBudgetAndRelease(t *testing.T) {
	for _, mode := range []string{"budget", "contended", "close"} {
		t.Run(mode, func(t *testing.T) {
			b, gen, dir := stageFixture(t)
			t.Setenv("PIV_CSV_ACTIVE_MB", "256")
			if mode == "budget" {
				t.Setenv("PIV_CSV_ACTIVE_MB", "1")
			}
			s, target := tryStageCSV(b, gen, "sales", dir, Events{})
			if s == nil {
				t.Fatal("expected staging")
			}
			s.start(b, gen, "sales", target, Events{}, nil)
			defer s.finish()
			s.flush <- struct{}{}
			waitCSVSignal(t, s.cached)
			if _, err := os.Stat(target); err != nil {
				t.Fatal(err)
			}
			if mode != "budget" {
				if n := s.residentBytes.Load(); n <= 0 || n > 256<<20 || activeCSV.Load() != s {
					t.Fatalf("missing or oversized snapshot %d", n)
				}
				if _, err := b.Execute("SELECT * FROM " + quoteIdentifier(csvStageTable) + " LIMIT 1"); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "contended":
				if next, _ := tryStageCSV(b, gen, "sales2", t.TempDir(), Events{}); next != nil {
					next.release()
					t.Fatal("concurrent import overcommitted staging")
				}
			case "close":
				s.finish()
			}
			waitCSVSignal(t, s.done)
			if activeCSV.Load() != nil || s.residentBytes.Load() != 0 {
				t.Fatal("resident slot leaked")
			}
			if _, err := b.Execute("SELECT * FROM " + quoteIdentifier(csvStageTable) + " LIMIT 1"); err == nil {
				t.Fatal("resident table leaked")
			}
			rows, err := b.Execute(`SELECT count(*) n, min("Posted Year") y FROM sales`)
			if err != nil || len(rows) != 1 || metadataInt64(rows[0]["n"]) != 270000 || metadataInt64(rows[0]["y"]) != 2020 {
				t.Fatalf("fallback data %v %v", rows, err)
			}
		})
	}
}

func TestCSVActiveRequestRenewsIdleTime(t *testing.T) {
	s := &csvStage{idleFor: 150 * time.Millisecond, evict: make(chan struct{}, 1)}
	s.touch(time.Now().Add(-100 * time.Millisecond))
	start := time.Now()
	s.touch(start)
	s.waitForDrop()
	if time.Since(start) < 100*time.Millisecond {
		t.Fatal("idle deadline ignored a foreground request")
	}
}

// Run the same fields and filters with no query or response caching. Each
// measurement begins after the durable copy is present in both variants.
func TestCSVActiveTiming(t *testing.T) {
	if os.Getenv("PIV_BENCH_CSV_ACTIVE") != "1" {
		t.Skip("set PIV_BENCH_CSV_ACTIVE=1")
	}
	disablePivotCaches(t)
	t.Setenv("PIV_CSV_STAGE", "1")
	t.Setenv("PIV_CSV_APPEND_CACHE", "0")
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "1")
	source := filepath.Join(t.TempDir(), "sales.csv")
	writeTimingSales(t, source, 5000000, 200000)
	sum := salesRequest(t, source, "Amount")
	filtered := bytes.Replace(sum, []byte("WHERE ("), []byte("WHERE ([Sales].[Region].&amp;[R00],"), 1)
	cases := []struct {
		name string
		req  []byte
	}{
		{"region", bytes.Replace(sum, []byte("[Bucket]"), []byte("[Region]"), 1)},
		{"bucket", sum},
		{"filter", filtered},
		{"average", salesRequest(t, source, "Average of Amount")},
		{"repeat", sum},
	}
	expected := make(map[string][]byte)
	run := func(i, mb int) {
		t.Helper()
		t.Setenv("PIV_CSV_ACTIVE_MB", fmt.Sprint(mb))
		d := NewDispatcher(Options{CacheDir: t.TempDir()})
		if _, err := d.dispatcherForPath(context.Background(), source); err != nil {
			t.Fatal(err)
		}
		d.mu.Lock()
		e := d.entries[strings.ToLower(source)]
		d.mu.Unlock()
		defer closeEntry(e)
		if e.stage == nil {
			t.Fatal("staging unavailable")
		}
		if m, ok := e.backend.(*metadataBackend); ok && m.activity != nil {
			m.activity.close()
		}
		e.stage.flush <- struct{}{}
		if mb == 0 {
			waitCSVSignal(t, e.stage.done)
		} else {
			waitCSVSignal(t, e.stage.cached)
		}
		n := e.stage.residentBytes.Load()
		if (n > 0) != (mb > 0) {
			t.Fatalf("unexpected bytes %d for budget %d", n, mb)
		}
		for _, tc := range cases {
			start := time.Now()
			resp := importResponse(t, d, tc.req)
			ms := time.Since(start).Seconds() * 1000
			prev := expected[tc.name]
			if prev == nil {
				expected[tc.name] = resp
			} else if !bytes.Equal(prev, resp) {
				t.Fatalf("changed %s response at pair %d", tc.name, i)
			}
			if tc.name == "repeat" && !bytes.Equal(expected["bucket"], resp) {
				t.Fatal("different repeat")
			}
			t.Logf("pair=%d mb=%d resident=%d action=%s ms=%.1f", i, mb, n, tc.name, ms)
		}
	}
	for i := 0; i < 6; i++ {
		run(i, (i%2)*256)
		run(i, ((i+1)%2)*256)
	}
}
