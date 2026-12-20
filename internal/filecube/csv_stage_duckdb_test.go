//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"piv/internal/sql"
)

// Exercise staging even on small CI machines with a modest fixture.
type stagingTestBackend struct {
	sql.Backend
	mb int
}

func (b stagingTestBackend) MemoryLimitMB() int { return b.mb }

func stageFixture(t *testing.T) (stagingTestBackend, SourceGeneration, string) {
	t.Helper()
	t.Setenv("PIV_CSV_STAGE", "1")
	t.Setenv("PIV_CSV_APPEND_CACHE", "0")
	t.Setenv("PIV_DUCKDB_MEMORY_LIMIT", "")
	t.Setenv("PIV_CSV_FOOTER_HINTS", "1")
	db, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeBackend(db) })
	dir := t.TempDir()
	source := filepath.Join(dir, "sales.csv")
	data := "SELECT 'Grp '||(i%13)::VARCHAR AS Bucket, CASE WHEN i%11=0 THEN NULL ELSE (i%17)-3 END AS Amount, DATE '2020-01-01'+(i%90)::INT AS Posted, i AS ID, 'O''Brien, quoted' AS Note FROM range(270000)t(i)"
	if _, err := db.Execute("COPY (" + data + ") TO '" + escapeLiteral(source) + "' (FORMAT CSV, HEADER)"); err != nil {
		t.Fatal(err)
	}
	gen, err := CurrentSourceGeneration(source)
	if err != nil {
		t.Fatal(err)
	}
	return stagingTestBackend{db, 8192}, gen, filepath.Join(dir, "cache")
}

func TestStagedCacheAndFooter(t *testing.T) {
	t.Setenv("PIV_CSV_ACTIVE_MB", "0")
	b, gen, dir := stageFixture(t)
	s, target := tryStageCSV(b, gen, "sales", dir, Events{})
	if s == nil {
		t.Fatal("expected staged snapshot")
	}
	defer s.releaseIfUnstarted()
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("premature cache: %v", err)
	}
	if other, _ := tryStageCSV(b, gen, "other", dir, Events{}); other != nil {
		other.release()
		t.Fatal("second snapshot acquired slot")
	}
	verify := func() error {
		rows, err := b.Execute(`SELECT count(*) AS n, sum(Amount)::BIGINT AS total, min("Posted Year") AS y, max("Posted Month") AS m, min(Note) AS note FROM sales`)
		if err != nil {
			return err
		}
		if len(rows) != 1 || metadataInt64(rows[0]["n"]) != 270000 || metadataInt64(rows[0]["y"]) != 2020 || rows[0]["m"] != "2020-03" || rows[0]["note"] != "O'Brien, quoted" {
			return fmt.Errorf("snapshot changed: %v", rows)
		}
		return nil
	}
	if err := verify(); err != nil {
		t.Fatal(err)
	}
	s.start(b, gen, "sales", target, Events{}, nil)
	defer s.finish()
	s.flush <- struct{}{}
	var readers sync.WaitGroup
	for i := 0; i < 3; i++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				if err := verify(); err != nil {
					t.Error(err)
					return
				}
				select {
				case <-s.done:
					return
				default:
				}
			}
		}()
	}
	readers.Wait()
	if err := verify(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Execute("SELECT * FROM " + quoteIdentifier(csvStageTable) + " LIMIT 1"); err == nil {
		t.Fatal("raw table retained")
	}
	cached := "SELECT * FROM read_parquet('" + escapeLiteral(target) + "')"
	original := "SELECT * FROM " + boundedCSVReader(gen.Path)
	if rows, err := b.Execute("SELECT * FROM ((" + cached + " EXCEPT ALL " + original + ") UNION ALL (" + original + " EXCEPT ALL " + cached + ")) LIMIT 1"); err != nil || len(rows) > 0 {
		t.Fatalf("different source rows: %v %v", rows, err)
	}
	hints := csvFooterBounds(b, target, gen.ID(), 270000)
	if hints["Bucket"] < 13 || hints["Bucket"] > 1000 || hints["Amount"] != 18 || hints["ID"] != 0 {
		t.Fatalf("bad bounds %v", hints)
	}
	if len(csvFooterBounds(b, target, "another", 270000)) != 0 || len(csvFooterBounds(b, target, gen.ID(), 269999)) != 0 {
		t.Fatal("accepted mismatched footer")
	}
}

func TestStagedCSVGuardrails(t *testing.T) {
	b, gen, dir := stageFixture(t)
	check := func(b stagingTestBackend, g SourceGeneration) {
		t.Helper()
		if s, _ := tryStageCSV(b, g, "sales", dir, Events{}); s != nil {
			s.release()
			t.Fatal("expected streaming path")
		}
	}
	small, large := gen, gen
	small.Size, large.Size = 100, 97<<20
	check(b, small)
	check(b, large)
	check(stagingTestBackend{b.Backend, 2048}, gen)
	t.Setenv("PIV_CSV_APPEND_CACHE", "1")
	check(b, gen)
	t.Setenv("PIV_CSV_APPEND_CACHE", "0")
	t.Setenv("PIV_DUCKDB_MEMORY_LIMIT", "128MB")
	check(b, gen)
	t.Setenv("PIV_DUCKDB_MEMORY_LIMIT", "")
	s, target := tryStageCSV(b, gen, "sales", dir, Events{})
	if s == nil {
		t.Fatal("missing stage")
	}
	defer s.releaseIfUnstarted()
	if err := os.WriteFile(gen.Path, []byte("Bucket,Amount\nnew,5\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.start(b, gen, "sales", target, Events{}, nil)
	s.finish()
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("published stale snapshot: %v", err)
	}
}

func TestCSVFooterPreviewParity(t *testing.T) {
	b, gen, dir := stageFixture(t)
	disablePivotCaches(t)
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "1")
	path, err := ensureCSVParquetCache(b, gen, dir, Events{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(Options{CacheDir: dir})
	if _, err := d.dispatcherForPath(context.Background(), gen.Path); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	e := d.entries[strings.ToLower(gen.Path)]
	d.mu.Unlock()
	defer closeEntry(e)
	if mb, ok := e.backend.(*metadataBackend); ok && mb.activity != nil {
		mb.activity.close()
	}
	req := salesRequest(t, gen.Path, "Amount")
	t.Setenv("PIV_CSV_FOOTER_HINTS", "0")
	before := importResponse(t, d, req)
	t.Setenv("PIV_CSV_FOOTER_HINTS", "1")
	after := importResponse(t, d, req)
	if !bytes.Equal(before, after) {
		t.Fatal("footer changed preview")
	}
	if n := e.backend.(*metadataBackend).footerBounds["Bucket"]; n < 13 || n > 1000 {
		t.Fatalf("preview missed footer: %d", n)
	}
}

func importResponse(t *testing.T, d *Dispatcher, req []byte) []byte {
	t.Helper()
	stream, ok, err := d.PrepareNativeExecuteStreamContext(context.Background(), req, true)
	if !ok || err != nil || stream == nil {
		t.Fatalf("stream unavailable: %v", err)
	}
	var out bytes.Buffer
	if err := stream.WriteBinaryEnvelopeTo(&out); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		t.Fatal("empty response")
	}
	return out.Bytes()
}

// Compare first useful output separately from finishing the durable cache.
// Each pair starts with empty Piv caches and uses identical request bytes.
func TestCSVImportTiming(t *testing.T) {
	if os.Getenv("PIV_BENCH_CSV_IMPORT") != "1" {
		t.Skip("set PIV_BENCH_CSV_IMPORT=1")
	}
	disablePivotCaches(t)
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "")
	t.Setenv("PIV_CSV_APPEND_CACHE", "0")
	for _, tc := range []struct{ rows, groups int }{{120000, 43000}, {5000000, 200000}} {
		n := tc.rows
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "sales.csv")
			writeTimingSales(t, source, n, tc.groups)
			req := salesRequest(t, source, "Amount")
			region := bytes.Replace(req, []byte("[Bucket]"), []byte("[Region]"), 1)
			var pivot, fields, regions []byte
			var cache string
			check := func(prev *[]byte, body []byte) {
				t.Helper()
				if *prev == nil {
					*prev = body
				} else if !bytes.Equal(*prev, body) {
					t.Fatal("response changed across modes")
				}
			}
			run := func(mode string, cached bool) {
				t.Helper()
				t.Setenv("PIV_CSV_STAGE", mode)
				t.Setenv("PIV_CSV_FOOTER_HINTS", mode)
				if !cached {
					cache = t.TempDir()
				}
				d := NewDispatcher(Options{CacheDir: cache})
				start := time.Now()
				if _, err := d.dispatcherForPath(context.Background(), source); err != nil {
					t.Fatal(err)
				}
				loaded := time.Now()
				d.mu.Lock()
				e := d.entries[strings.ToLower(source)]
				d.mu.Unlock()
				defer closeEntry(e)
				if cached {
					before := time.Now()
					resp := importResponse(t, d, region)
					elapsed := time.Since(before)
					check(&regions, resp)
					t.Logf("rows=%d hints=%s region_ms=%.1f", n, mode, elapsed.Seconds()*1000)
					return
				}
				if (e.stage != nil) != (mode == "1") {
					t.Fatal("staging unavailable, check memory settings")
				}
				check(&fields, bytes.Join(runDiscoveries(t, d, source), nil))
				body := importResponse(t, d, req)
				done := time.Now()
				check(&pivot, body)
				if e.stage != nil {
					e.stage.finish()
				}
				complete := time.Now()
				gen, err := CurrentSourceGeneration(source)
				if err != nil {
					t.Fatal(err)
				}
				info, err := os.Stat(generationParquetPath(cache, gen))
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("rows=%d stage=%s load_ms=%.1f first_ms=%.1f flushed_ms=%.1f bytes=%d", n, mode, loaded.Sub(start).Seconds()*1000, done.Sub(start).Seconds()*1000, complete.Sub(start).Seconds()*1000, info.Size())
			}
			for i := 0; i < 6; i++ {
				for j := 0; j < 2; j++ {
					mode := fmt.Sprint((i + j) % 2)
					run(mode, false)
				}
				// Both settings read the same Parquet snapshot.
				for j := 0; j < 2; j++ {
					run(fmt.Sprint((i+j)%2), true)
				}
			}
		})
	}
}
