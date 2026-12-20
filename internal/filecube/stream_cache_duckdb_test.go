//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"piv/internal/xmla/soap"
)

func salesRequest(t *testing.T, source, measure string) []byte {
	template, err := os.ReadFile(filepath.Join("..", "..", "testdata", "replay_fixtures", "req_009_execute_native.xml"))
	if err != nil {
		t.Fatal(err)
	}
	req := strings.Replace(string(template), "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Sample Sales]", "SELECT NON EMPTY Hierarchize({DrilldownLevel({[Sales].[Bucket].[All]},,,INCLUDE_CALC_MEMBERS)}) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS FROM ["+source+"] WHERE ([Measures].[Row Count]) CELL PROPERTIES VALUE", 1)
	req = strings.Replace(req, "[Row Count]", "["+measure+"]", 1)
	req = strings.Replace(req, "<xmla:PropertyList/>", "<xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList>", 1)
	req = strings.Replace(req, "<soap:Body>", "<soap:Header><xmla:Session SessionId=\"AAAAAAAA-1111-2222-3333-444444444444\"/></soap:Header><soap:Body>", 1)
	return []byte(req)
}

// Simulate the HTTP writer boundary so a rewrite can happen between
// rendering and publishing without a timing-dependent goroutine race.
func renderSales(t *testing.T, d *Dispatcher, req []byte, want string) func() {
	t.Helper()
	ctx := context.Background()
	bound, err := d.BindNativeExecute(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	hit, store := bound.ExecuteResponseCache(req, "binary_xpress")
	if hit != nil || store == nil {
		t.Fatal("expected cacheable miss")
	}
	stream, ok, err := bound.PrepareNativeExecuteStreamContext(ctx, req, true)
	if !ok || err != nil || stream == nil {
		t.Fatalf("prepare: %v, ok=%t", err, ok)
	}
	var wire bytes.Buffer
	if err := stream.WriteBinaryEnvelopeTo(&wire); err != nil {
		t.Fatal(err)
	}
	body, err := soap.DecodeBinaryXMLToText(wire.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if got := parseCappedAxis(t, body).grand; got != want {
		t.Fatalf("grand total %s, want %s", got, want)
	}
	return func() {
		store(wire.Bytes())
		hit, _ := bound.ExecuteResponseCache(req, "binary_xpress")
		if !bytes.Equal(hit, wire.Bytes()) {
			t.Fatal("response not retained by original dispatcher")
		}
	}
}

func TestReplacementWhileStreamingResponse(t *testing.T) {
	source, cache := replacementSetup(t, false)
	fixtureA.write(t, source)
	d := NewDispatcher(Options{CacheDir: cache})
	p := salesRequest(t, source, "Row Count")
	publish := renderSales(t, d, p, "820")
	fixtureB.write(t, source)
	publish()
	renderSales(t, d, p, "861")()
}

func TestStreamSeparatesMeasuresAndLoadsClockTime(t *testing.T) {
	source, cache := replacementSetup(t, false)
	if err := os.WriteFile(source, []byte("Bucket,Net Sales,Net  Sales,EventTime\na,10,80,12:34:56\nb,11,81,15:12:05\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(Options{CacheDir: cache})
	renderSales(t, d, salesRequest(t, source, "Net Sales"), "21")()
	renderSales(t, d, salesRequest(t, source, "Net  Sales"), "161")()
}
