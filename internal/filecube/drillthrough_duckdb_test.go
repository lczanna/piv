//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"piv/internal/xmla/soap"
)

func TestShowDetails(t *testing.T) {
	source, cache := replacementSetup(t, false)
	t.Setenv("PIV_DETAIL_ROWS", "2")
	if err := os.WriteFile(source, []byte("Bucket,Invoice,Amount,Status,Time\nNorth,A123,10,Open,10:27:43\nNorth,A124,11,Open,13:12:51\nNorth,A125,20,Closed,16:42:45\nSouth,A126,90,Open,10:00:00\nO'Brien,A127,50,Open,08:00:18\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(Options{CacheDir: cache})
	template, err := os.ReadFile(filepath.Join("..", "..", "testdata", "replay_fixtures", "req_003_execute_tabular.xml"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fetch := func(stmt string, binary bool) string {
		t.Helper()
		var escaped bytes.Buffer
		_ = xml.EscapeText(&escaped, []byte(strings.ReplaceAll(stmt, "[File]", "["+source+"]")))
		req := strings.Replace(string(template), "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Sample Sales]", escaped.String(), 1)
		if binary {
			req = strings.ReplaceAll(req, "Tabular", "Native")
			wire, err := d.HandleBinaryXMLContext(ctx, []byte(req))
			if err != nil {
				t.Fatal(err)
			}
			body, err := soap.DecodeBinaryXMLToText(wire)
			if err != nil {
				t.Fatal(err)
			}
			return string(body)
		}
		response, err := d.HandleEnvelopeContext(ctx, []byte(req))
		if err != nil {
			t.Fatal(err)
		}
		return string(response.Body)
	}
	stmt := "SELECT {[Measures].[Amount]} ON COLUMNS FROM [File] WHERE ([Sales].[Bucket].&[North],[Sales].[Status].&[Open])"
	for _, binary := range []bool{false, true} {
		body := fetch("DRILLTHROUGH MAXROWS 30 "+stmt, binary)
		if !strings.Contains(body, `name="Amount" type="xsd:double"`) || !strings.Contains(body, ">10:27:43<") {
			t.Fatalf("expected numeric values and clock-only time: %s", body)
		}
		if strings.Count(body, "</row>") != 2 || !strings.Contains(body, "A123") || !strings.Contains(body, "A124") || strings.Contains(body, "A125") || strings.Contains(body, "A126") {
			t.Fatalf("bad detail rows: %s", body)
		}
	}
	if body := fetch("DRILLTHROUGH MAXROWS 1 "+stmt, false); strings.Count(body, "</row>") != 1 {
		t.Fatal(body)
	}
	if body := fetch("DRILLTHROUGH SELECT FROM [File] WHERE ([Measures].[Row Count])", false); strings.Count(body, "</row>") != 2 {
		t.Fatal(body)
	}
	if body := fetch("DRILLTHROUGH SELECT {([Sales].[Bucket].&[O'Brien],[Measures].[Row Count])} ON 0 FROM [File]", false); strings.Count(body, "</row>") != 1 || !strings.Contains(body, "A127") {
		t.Fatal(body)
	}
	for _, bad := range []string{"[Sales].[Missing].&[X]", "[Unknown].[Data Limit].&[X]", "[Data Limit].[Data Limit].&[Unknown]", "[Sales].[Bucket].&[Others (5 more items)]", "{[Sales].[Bucket].&[North],[Sales].[Bucket].&[South]}", "[Sales].[Bucket].Children"} {
		body := fetch("DRILLTHROUGH SELECT FROM [File] WHERE ("+bad+")", false)
		if !strings.Contains(body, "faultstring") || strings.Contains(body, "<row>") {
			t.Fatalf("expected explicit fault for %q, got %s", bad, body)
		}
	}
}
