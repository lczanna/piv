//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

// These tests pin the replaced-source correctness fix: every response after
// a file is rewritten must come entirely from the new file. Expected results
// are computed independently from the rows the test writes, never from Piv.

const replacementCap = 5

type replacementFixture struct {
	prefix string
	groups int
	// extraRows pads the file so a "same size" variant can match another
	// fixture's byte length exactly.
	padNote string
}

// write produces groups g = 0..groups-1 where group g has g+1 rows, so
// row counts are distinct and the top-N order is unambiguous. Amount is
// row-dependent and every 7th group is all NULL.
func (f replacementFixture) write(t *testing.T, path string) {
	t.Helper()
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"Bucket", "Amount", "Note"})
	for g := 0; g < f.groups; g++ {
		for r := 0; r <= g; r++ {
			amount := strconv.Itoa((g*13+r*7)%41 - 20)
			if g%7 == 0 {
				amount = ""
			}
			_ = w.Write([]string{fmt.Sprintf("%s%04d", f.prefix, g), amount, f.padNote})
		}
	}
	w.Flush()
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

type expectedPivot struct {
	leaves     []string // top-N captions in order
	grandCount int
	grandSum   int
}

func (f replacementFixture) expected() expectedPivot {
	out := expectedPivot{}
	for g := 0; g < f.groups; g++ {
		out.grandCount += g + 1
		if g%7 == 0 {
			continue
		}
		for r := 0; r <= g; r++ {
			out.grandSum += (g*13+r*7)%41 - 20
		}
	}
	for g := f.groups - 1; g >= 0 && len(out.leaves) < replacementCap; g-- {
		out.leaves = append(out.leaves, fmt.Sprintf("%s%04d", f.prefix, g))
	}
	return out
}

type observedPivot struct {
	leaves []string
	grand  string
}

func cappedQuery(t *testing.T, d *Dispatcher, source string, measure string) observedPivot {
	t.Helper()
	template, err := os.ReadFile(filepath.Join("..", "..", "testdata", "replay_fixtures", "req_009_execute_native.xml"))
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	dim := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	dim = strings.ToUpper(dim[:1]) + dim[1:]
	hier := "[" + dim + "].[Bucket]"
	mdx := "SELECT NON EMPTY Hierarchize({DrilldownLevel({" + hier + ".[All]},,,INCLUDE_CALC_MEMBERS)}) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS FROM [" + source + "] WHERE ([Measures].[" + measure + "]) CELL PROPERTIES VALUE"
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(mdx))
	req := strings.Replace(string(template), "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Sample Sales]", escaped.String(), 1)
	req = strings.Replace(req, "<xmla:PropertyList/>", "<xmla:PropertyList><Format>Native</Format></xmla:PropertyList>", 1)
	stream, ok, err := d.PrepareNativeExecuteStreamContext(context.Background(), []byte(req), true)
	if err != nil || !ok || stream == nil {
		t.Fatalf("execute failed ok=%v err=%v", ok, err)
	}
	var wire bytes.Buffer
	if err := stream.WriteBinaryEnvelopeTo(&wire); err != nil {
		t.Fatalf("write response: %v", err)
	}
	text, err := soap.DecodeBinaryXMLToText(wire.Bytes())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return parseCappedAxis(t, text)
}

func parseCappedAxis(t *testing.T, data []byte) observedPivot {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	type member struct {
		Caption string
		UName   string
	}
	var tuples []struct {
		Members []member `xml:"Member"`
	}
	values := map[int]string{}
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "Axis":
			var axis struct {
				Name   string `xml:"name,attr"`
				Tuples []struct {
					Members []member `xml:"Member"`
				} `xml:"Tuples>Tuple"`
			}
			if err := dec.DecodeElement(&axis, &start); err != nil {
				t.Fatalf("axis: %v", err)
			}
			if axis.Name == "Axis0" {
				tuples = axis.Tuples
			}
		case "Cell":
			var c struct {
				Ord   int     `xml:"CellOrdinal,attr"`
				Value *string `xml:"Value"`
			}
			if err := dec.DecodeElement(&c, &start); err != nil {
				t.Fatalf("cell: %v", err)
			}
			if c.Value != nil {
				values[c.Ord] = *c.Value
			}
		}
	}
	out := observedPivot{}
	for i, tuple := range tuples {
		m := tuple.Members[0]
		switch {
		case strings.HasSuffix(m.UName, ".[All]"):
			out.grand = values[i]
		case strings.HasPrefix(m.Caption, "Others ("):
		default:
			out.leaves = append(out.leaves, m.Caption)
		}
	}
	return out
}

func assertPivot(t *testing.T, label string, got observedPivot, want expectedPivot, measure string) {
	t.Helper()
	wantGrand := strconv.Itoa(want.grandCount)
	if measure == "Amount" {
		wantGrand = strconv.Itoa(want.grandSum)
	}
	if got.grand != wantGrand {
		t.Fatalf("%s %s: grand total %q, want %s", label, measure, got.grand, wantGrand)
	}
	if measure != "Row Count" {
		return
	}
	if strings.Join(got.leaves, ",") != strings.Join(want.leaves, ",") {
		t.Fatalf("%s: leaves %v, want %v", label, got.leaves, want.leaves)
	}
}

func replacementSetup(t *testing.T, deferEnrichment bool) (string, string) {
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", strconv.Itoa(replacementCap))
	t.Setenv("PIV_EXECUTE_CACHE_SIZE", "0")
	t.Setenv("PIV_EXECUTE_PREWARM_ENABLED", "0")
	t.Setenv("PIV_EXECUTE_INITIAL_PREWARM_ENABLED", "0")
	if deferEnrichment {
		t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "1")
	} else {
		t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "0")
	}
	dir := t.TempDir()
	return filepath.Join(dir, "sales.csv"), filepath.Join(dir, "cache")
}

// waitPersisted waits for durable metadata of the current generation, so a
// "fresh process" sees a fully enriched cache, the case that used to serve A.
func waitPersisted(t *testing.T, cacheDir string, source string) {
	t.Helper()
	gen, err := CurrentSourceGeneration(source)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if meta, err := loadFileMetadata(metadataPathForSource(cacheDir, source)); err == nil && !meta.Partial && meta.Generation == gen.ID() && len(meta.Columns) > 0 && len(meta.topValues(meta.Columns[0].Name)) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("enriched metadata for the current generation never appeared")
}

var (
	fixtureA = replacementFixture{prefix: "A-", groups: 40}
	fixtureB = replacementFixture{prefix: "B-", groups: 41}
)

func TestReplacementServesNewFileOnFirstResponse(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		for _, timeline := range []string{"immediate", "outside-old-tolerance"} {
			t.Run(fmt.Sprintf("defer=%v/%s", deferred, timeline), func(t *testing.T) {
				source, cache := replacementSetup(t, deferred)
				fixtureA.write(t, source)
				first := NewDispatcher(Options{CacheDir: cache})
				assertPivot(t, "A", cappedQuery(t, first, source, "Row Count"), fixtureA.expected(), "Row Count")
				waitPersisted(t, cache, source)
				infoA, _ := os.Stat(source)

				fixtureB.write(t, source)
				if timeline == "immediate" {
					// The old check accepted a Parquet copy made up to 1 s
					// before the rewrite; put B's mtime inside that window.
					_ = os.Chtimes(source, infoA.ModTime().Add(300*time.Millisecond), infoA.ModTime().Add(300*time.Millisecond))
				} else {
					_ = os.Chtimes(source, infoA.ModTime().Add(5*time.Second), infoA.ModTime().Add(5*time.Second))
				}

				// Same service, first response after the rewrite.
				for _, measure := range []string{"Row Count", "Amount"} {
					assertPivot(t, "same service first B", cappedQuery(t, first, source, measure), fixtureB.expected(), measure)
				}
				// Fresh process reusing the cache, before and after B's
				// enrichment is published.
				fresh := NewDispatcher(Options{CacheDir: cache})
				assertPivot(t, "fresh process B", cappedQuery(t, fresh, source, "Row Count"), fixtureB.expected(), "Row Count")
				waitPersisted(t, cache, source)
				restarted := NewDispatcher(Options{CacheDir: cache})
				for _, measure := range []string{"Row Count", "Amount"} {
					assertPivot(t, "restarted B", cappedQuery(t, restarted, source, measure), fixtureB.expected(), measure)
				}
			})
		}
	}
}

func TestReplacementWithSameSizeAndSameMtimeIsDetected(t *testing.T) {
	source, cache := replacementSetup(t, false)
	// Same group count and prefix length: identical byte size.
	a := replacementFixture{prefix: "A-", groups: 40}
	b := replacementFixture{prefix: "B-", groups: 40}
	a.write(t, source)
	d := NewDispatcher(Options{CacheDir: cache})
	assertPivot(t, "A", cappedQuery(t, d, source, "Row Count"), a.expected(), "Row Count")
	infoA, _ := os.Stat(source)

	b.write(t, source)
	infoB, _ := os.Stat(source)
	if infoA.Size() != infoB.Size() {
		t.Fatalf("fixture sizes differ: %d vs %d", infoA.Size(), infoB.Size())
	}
	t.Run("same size, new mtime", func(t *testing.T) {
		assertPivot(t, "B", cappedQuery(t, d, source, "Row Count"), b.expected(), "Row Count")
	})
	t.Run("same size and preserved mtime", func(t *testing.T) {
		a.write(t, source)
		_ = os.Chtimes(source, infoB.ModTime(), infoB.ModTime())
		// Head bytes differ (A- vs B-), so the sampled content check sees it.
		assertPivot(t, "A again", cappedQuery(t, d, source, "Row Count"), a.expected(), "Row Count")
	})
}

func TestReplacementDuringPausedEnrichmentNeverPublishesOldGeneration(t *testing.T) {
	source, cache := replacementSetup(t, true)
	fixtureA.write(t, source)
	genA, _ := CurrentSourceGeneration(source)

	release := make(chan struct{})
	paused := make(chan struct{}, 4)
	enrichmentStartHook = func(gen SourceGeneration) {
		if gen.ID() == genA.ID() {
			paused <- struct{}{}
			<-release
		}
	}
	t.Cleanup(func() { enrichmentStartHook = nil })

	d := NewDispatcher(Options{CacheDir: cache})
	assertPivot(t, "A before enrichment", cappedQuery(t, d, source, "Row Count"), fixtureA.expected(), "Row Count")
	<-paused // A's enrichment is parked before it can publish.

	infoA, _ := os.Stat(source)
	fixtureB.write(t, source)
	_ = os.Chtimes(source, infoA.ModTime().Add(200*time.Millisecond), infoA.ModTime().Add(200*time.Millisecond))

	// B is served correctly while A's worker is still pending. B's own
	// enrichment queues behind A's slot, so this is the live-SQL path.
	assertPivot(t, "B while A enrichment pending", cappedQuery(t, d, source, "Row Count"), fixtureB.expected(), "Row Count")

	close(release)
	waitPersisted(t, cache, source)
	meta, err := loadFileMetadata(metadataPathForSource(cache, source))
	if err != nil {
		t.Fatal(err)
	}
	genB, _ := CurrentSourceGeneration(source)
	if meta.Generation != genB.ID() {
		t.Fatalf("published metadata generation %s, want B %s", meta.Generation, genB.ID())
	}
	// Give A's released worker time to (wrongly) publish, then re-check.
	time.Sleep(200 * time.Millisecond)
	meta, _ = loadFileMetadata(metadataPathForSource(cache, source))
	if meta.Generation != genB.ID() {
		t.Fatalf("A's delayed worker overwrote B's metadata")
	}
	restarted := NewDispatcher(Options{CacheDir: cache})
	assertPivot(t, "restarted B", cappedQuery(t, restarted, source, "Row Count"), fixtureB.expected(), "Row Count")
}

func TestReplacementWithPrewarmAndConcurrentRequests(t *testing.T) {
	source, cache := replacementSetup(t, true)
	fixtureA.write(t, source)
	d := NewDispatcher(Options{CacheDir: cache})
	assertPivot(t, "A", cappedQuery(t, d, source, "Row Count"), fixtureA.expected(), "Row Count")
	infoA, _ := os.Stat(source)
	fixtureB.write(t, source)
	_ = os.Chtimes(source, infoA.ModTime().Add(100*time.Millisecond), infoA.ModTime().Add(100*time.Millisecond))

	if err := d.Prewarm(source); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make([]observedPivot, 6)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = cappedQuery(t, d, source, "Row Count")
		}(i)
	}
	wg.Wait()
	for i, got := range results {
		assertPivot(t, fmt.Sprintf("concurrent request %d", i), got, fixtureB.expected(), "Row Count")
	}
}

func TestReplacementOfDirectParquetSource(t *testing.T) {
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", strconv.Itoa(replacementCap))
	t.Setenv("PIV_EXECUTE_CACHE_SIZE", "0")
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "1")
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	source := filepath.Join(dir, "sales.parquet")
	writeParquet := func(f replacementFixture) {
		csvPath := filepath.Join(dir, f.prefix+"src.csv")
		f.write(t, csvPath)
		backend, err := sql.NewBackend("duckdb", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer closeBackend(backend)
		tmp := source + ".writing"
		if _, err := backend.Execute(fmt.Sprintf("COPY (SELECT * FROM read_csv_auto('%s')) TO '%s' (FORMAT PARQUET)", escapeLiteral(csvPath), escapeLiteral(tmp))); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(source)
		if err := os.Rename(tmp, source); err != nil {
			t.Fatal(err)
		}
	}
	writeParquet(fixtureA)
	d := NewDispatcher(Options{CacheDir: cache})
	assertPivot(t, "A", cappedQuery(t, d, source, "Row Count"), fixtureA.expected(), "Row Count")
	waitPersisted(t, cache, source)
	infoA, _ := os.Stat(source)
	writeParquet(fixtureB)
	_ = os.Chtimes(source, infoA.ModTime().Add(100*time.Millisecond), infoA.ModTime().Add(100*time.Millisecond))
	assertPivot(t, "B same service", cappedQuery(t, d, source, "Row Count"), fixtureB.expected(), "Row Count")
	assertPivot(t, "B fresh process", cappedQuery(t, NewDispatcher(Options{CacheDir: cache}), source, "Row Count"), fixtureB.expected(), "Row Count")
}
