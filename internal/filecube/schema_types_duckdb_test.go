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
	"sync"
	"testing"

	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

var discoveryRequestTypes = []string{"MDSCHEMA_MEASURES", "MDSCHEMA_LEVELS", "MDSCHEMA_PROPERTIES", "DISCOVER_CSDL_METADATA"}

const catalogTypeQuery = "SELECT data_type FROM information_schema.columns WHERE table_name"

// writeWideFixture is the handoff's wide fixture: Bucket plus 64 numeric
// columns, 512 rows.
func writeWideFixture(t *testing.T, path string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("Bucket")
	for j := 1; j <= 64; j++ {
		fmt.Fprintf(&b, ",Amount%d", j)
	}
	b.WriteString("\n")
	for i := 0; i < 512; i++ {
		fmt.Fprintf(&b, "class%d", i%8)
		for j := 1; j <= 64; j++ {
			fmt.Fprintf(&b, ",%d", (i*31+j*7)%1201)
		}
		b.WriteString("\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// queryLog captures DuckDB query log lines for the duration of fn.
var queryLogMu sync.Mutex

func countCatalogTypeQueries(t *testing.T, fn func()) int {
	t.Helper()
	queryLogMu.Lock()
	defer queryLogMu.Unlock()
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	t.Setenv("PIV_DUCKDB_LOG_QUERIES", "1")
	defer func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
		os.Unsetenv("PIV_DUCKDB_LOG_QUERIES")
	}()
	fn()
	return strings.Count(buf.String(), catalogTypeQuery)
}

func runDiscoveries(t *testing.T, d *Dispatcher, source string) [][]byte {
	t.Helper()
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(source))
	out := make([][]byte, 0, len(discoveryRequestTypes))
	for _, kind := range discoveryRequestTypes {
		req := "<Envelope><Body><Discover><RequestType>" + kind + "</RequestType><Restrictions><RestrictionList><CUBE_NAME>" + escaped.String() + "</CUBE_NAME></RestrictionList></Restrictions><Properties><PropertyList><Catalog>piv</Catalog></PropertyList></Properties></Discover></Body></Envelope>"
		envelope, err := d.HandleEnvelopeContext(context.Background(), []byte(req))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if bytes.Contains(envelope.Body, []byte("faultstring")) {
			t.Fatalf("%s fault: %s", kind, envelope.Body)
		}
		out = append(out, envelope.Body)
	}
	return out
}

// discoverAndPivot opens a fresh dispatcher over a warm cache (like a new
// Piv process), runs the four field-list discoveries and the first populated
// pivot, and returns their bodies plus the number of catalog type queries.
func discoverAndPivot(t *testing.T, source, cache, field string, schemaPath bool) ([][]byte, observedPivot, int) {
	t.Helper()
	schemaTypeLookupEnabled = schemaPath
	defer func() { schemaTypeLookupEnabled = true }()
	var bodies [][]byte
	var pivot observedPivot
	d := NewDispatcher(Options{CacheDir: cache})
	// Load outside the counted window so only discovery lookups are counted.
	if _, err := d.dispatcherForPath(context.Background(), source); err != nil {
		t.Fatal(err)
	}
	n := countCatalogTypeQueries(t, func() {
		bodies = runDiscoveries(t, d, source)
	})
	pivot = cappedFieldQuery(t, d, source, field)
	return bodies, pivot, n
}

func cappedFieldQuery(t *testing.T, d *Dispatcher, source, field string) observedPivot {
	t.Helper()
	template, err := os.ReadFile(filepath.Join("..", "..", "testdata", "replay_fixtures", "req_009_execute_native.xml"))
	if err != nil {
		t.Fatal(err)
	}
	dim := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	dim = strings.ToUpper(dim[:1]) + dim[1:]
	hier := "[" + dim + "].[" + field + "]"
	mdx := "SELECT NON EMPTY Hierarchize({DrilldownLevel({" + hier + ".[All]},,,INCLUDE_CALC_MEMBERS)}) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS FROM [" + source + "] WHERE ([Measures].[Row Count]) CELL PROPERTIES VALUE"
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(mdx))
	req := strings.Replace(string(template), "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Sample Sales]", escaped.String(), 1)
	req = strings.Replace(req, "<xmla:PropertyList/>", "<xmla:PropertyList><Format>Native</Format></xmla:PropertyList>", 1)
	stream, ok, err := d.PrepareNativeExecuteStreamContext(context.Background(), []byte(req), true)
	if err != nil || !ok {
		t.Fatalf("execute ok=%v err=%v", ok, err)
	}
	var wire bytes.Buffer
	if err := stream.WriteBinaryEnvelopeTo(&wire); err != nil {
		t.Fatal(err)
	}
	text, err := soap.DecodeBinaryXMLToText(wire.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return parseCappedAxis(t, text)
}

func assertSameDiscovery(t *testing.T, catalog, schema [][]byte) {
	t.Helper()
	for i := range catalog {
		if !bytes.Equal(catalog[i], schema[i]) {
			t.Fatalf("%s body differs between catalog and schema paths", discoveryRequestTypes[i])
		}
	}
}

func TestFieldListTypesComeFromSchemaWithIdenticalXML(t *testing.T) {
	t.Setenv("PIV_EXECUTE_CACHE_SIZE", "0")
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "0")
	dir := t.TempDir()
	source := filepath.Join(dir, "wide.csv")
	writeWideFixture(t, source)
	cache := filepath.Join(dir, "cache")

	catalogBodies, catalogPivot, catalogLookups := discoverAndPivot(t, source, cache, "Bucket", false)
	schemaBodies, schemaPivot, schemaLookups := discoverAndPivot(t, source, cache, "Bucket", true)

	if catalogLookups != 452 {
		t.Fatalf("catalog path made %d type lookups, want the handoff's 452", catalogLookups)
	}
	if schemaLookups != 0 {
		t.Fatalf("schema path made %d catalog type lookups, want 0", schemaLookups)
	}
	assertSameDiscovery(t, catalogBodies, schemaBodies)
	if catalogPivot.grand != "512" || schemaPivot.grand != catalogPivot.grand ||
		strings.Join(schemaPivot.leaves, ",") != strings.Join(catalogPivot.leaves, ",") {
		t.Fatalf("first pivot differs: catalog %+v schema %+v", catalogPivot, schemaPivot)
	}
}

func TestFieldListTypesMixedCaseQuotedAndDates(t *testing.T) {
	t.Setenv("PIV_EXECUTE_CACHE_SIZE", "0")
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "0")
	dir := t.TempDir()
	source := filepath.Join(dir, "mixed.csv")
	csv := "Region Name,\"Quote\"\"d\",AMOUNT,amount_2,When,Flag,Big\n" +
		"East,a,1.5,3,2024-01-02,true,9007199254740993\n" +
		"West,b,-2.25,,2024-02-03,false,1\n"
	if err := os.WriteFile(source, []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(dir, "cache")
	catalogBodies, _, _ := discoverAndPivot(t, source, cache, "Region Name", false)
	schemaBodies, _, lookups := discoverAndPivot(t, source, cache, "Region Name", true)
	if lookups != 0 {
		t.Fatalf("schema path made %d catalog lookups", lookups)
	}
	assertSameDiscovery(t, catalogBodies, schemaBodies)
}

func TestFieldListTypesFollowSchemaReplacementAtSamePath(t *testing.T) {
	t.Setenv("PIV_EXECUTE_CACHE_SIZE", "0")
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "0")
	dir := t.TempDir()
	source := filepath.Join(dir, "sales.csv")
	cache := filepath.Join(dir, "cache")
	if err := os.WriteFile(source, []byte("Region,Value\nEast,1\nWest,2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(Options{CacheDir: cache})
	before := runDiscoveries(t, d, source)
	if !bytes.Contains(before[3], []byte(`Name="Value" Type="Edm.Int64"`)) && !bytes.Contains(before[3], []byte("Edm.Int64")) {
		t.Fatalf("expected an Int64 Value column before replacement")
	}
	// Same path, Value becomes text.
	if err := os.WriteFile(source, []byte("Region,Value\nEast,one\nWest,two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	schemaAfter := runDiscoveries(t, d, source)
	schemaTypeLookupEnabled = false
	catalogAfter := runDiscoveries(t, NewDispatcher(Options{CacheDir: cache}), source)
	schemaTypeLookupEnabled = true
	assertSameDiscovery(t, catalogAfter, schemaAfter)
	if bytes.Equal(before[3], schemaAfter[3]) {
		t.Fatalf("CSDL types must change when the file's schema changes")
	}
}

func TestFieldListTypesStableDuringConcurrentMetadataPublish(t *testing.T) {
	t.Setenv("PIV_EXECUTE_CACHE_SIZE", "0")
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "1") // background enrichment publishes mid-discovery
	dir := t.TempDir()
	source := filepath.Join(dir, "wide.csv")
	writeWideFixture(t, source)
	cache := filepath.Join(dir, "cache")
	schemaTypeLookupEnabled = false
	reference := runDiscoveries(t, NewDispatcher(Options{CacheDir: filepath.Join(dir, "ref")}), source)
	schemaTypeLookupEnabled = true
	for i := 0; i < 3; i++ {
		got := runDiscoveries(t, NewDispatcher(Options{CacheDir: cache}), source)
		assertSameDiscovery(t, reference, got)
	}
}

func TestResolveColumnTypeSemantics(t *testing.T) {
	meta := &FileMetadata{Columns: []ColumnMetadata{{Name: "Amount", DataType: "DECIMAL(18,2)"}, {Name: "Note", DataType: ""}}}
	b := wrapMetadataBackend(nil, "sales", meta)
	if b != nil {
		t.Fatalf("nil base backend should not be wrapped")
	}
	mb := &metadataBackend{table: "sales"}
	mb.meta.Store(meta)
	cases := []struct {
		table, column string
		want          sql.SchemaLookupStatus
		typ           string
	}{
		{"sales", "Amount", sql.SchemaColumnFound, "DECIMAL(18,2)"},
		{"sales", "amount", sql.SchemaColumnMissing, ""}, // exact match, like the catalog query
		{"sales", "*", sql.SchemaColumnMissing, ""},      // Row Count pseudo-column keeps its default
		{"sales", "Note", sql.SchemaUnavailable, ""},     // incomplete entry -> catalog
		{"other", "Amount", sql.SchemaUnavailable, ""},   // model-defined/other table -> catalog
	}
	for _, tc := range cases {
		typ, status := mb.ResolveColumnType(tc.table, tc.column)
		if status != tc.want || typ != tc.typ {
			t.Fatalf("%s.%s: got (%q,%v) want (%q,%v)", tc.table, tc.column, typ, status, tc.typ, tc.want)
		}
	}
	empty := &metadataBackend{table: "sales"}
	if _, status := empty.ResolveColumnType("sales", "Amount"); status != sql.SchemaUnavailable {
		t.Fatalf("no published metadata must fall back to the catalog")
	}
}
