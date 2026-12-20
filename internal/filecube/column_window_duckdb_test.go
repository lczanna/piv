//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"piv/internal/xmla/soap"
)

// The historical slow Excel layout: a small field on rows, a wide field on
// columns. With PIV_DATA_LIMIT_VISIBLE_COLUMNS the file-backed path (which
// has depth metadata) caps the column axis to the smaller window while rows
// and grand totals stay intact.
func TestColumnWindowOnFileBackedCrossAxisLayout(t *testing.T) {
	for _, tc := range []struct {
		name       string
		columnCap  string
		maxColumns int
	}{
		{"default columns", "", 102},
		{"column window 10", "10", 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "100")
			t.Setenv("PIV_DATA_LIMIT_VISIBLE_COLUMNS", tc.columnCap)
			t.Setenv("PIV_EXECUTE_CACHE_SIZE", "0")
			t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "0")
			dir := t.TempDir()
			source := filepath.Join(dir, "wide.csv")
			var b strings.Builder
			b.WriteString("Bucket,Flag\n")
			rows := 0
			for g := 0; g < 300; g++ {
				for r := 0; r <= g%5; r++ {
					b.WriteString("K")
					b.WriteString(strings.Repeat("0", 4-len(itoa(g))) + itoa(g))
					if (g+r)%2 == 0 {
						b.WriteString(",yes\n")
					} else {
						b.WriteString(",no\n")
					}
					rows++
				}
			}
			if err := os.WriteFile(source, []byte(b.String()), 0o644); err != nil {
				t.Fatal(err)
			}
			d := NewDispatcher(Options{CacheDir: filepath.Join(dir, "cache")})
			template, err := os.ReadFile(filepath.Join("..", "..", "testdata", "replay_fixtures", "req_009_execute_native.xml"))
			if err != nil {
				t.Fatal(err)
			}
			cols := "Hierarchize({DrilldownLevel({[Wide].[Bucket].[All]},,,INCLUDE_CALC_MEMBERS)})"
			rowsSet := "Hierarchize({DrilldownLevel({[Wide].[Flag].[All]},,,INCLUDE_CALC_MEMBERS)})"
			mdx := "SELECT NON EMPTY " + cols + " DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS , NON EMPTY " + rowsSet + " DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS FROM [" + source + "] WHERE ([Measures].[Row Count]) CELL PROPERTIES VALUE"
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
			axis := func(name string) string {
				m := regexp.MustCompile(`(?s)<Axis [^>]*name="` + name + `"[^>]*>.*?</Axis>`).FindString(string(text))
				return m
			}
			tupleRE := regexp.MustCompile(`<Tuple[ >]`)
			colTuples := len(tupleRE.FindAllString(axis("Axis0"), -1))
			rowTuples := len(tupleRE.FindAllString(axis("Axis1"), -1))
			if colTuples > tc.maxColumns {
				t.Fatalf("column tuples %d, want <= %d", colTuples, tc.maxColumns)
			}
			if tc.columnCap != "" && !strings.Contains(axis("Axis0"), "Others (") {
				t.Fatalf("expected Others on the capped column axis")
			}
			if rowTuples != 3 {
				t.Fatalf("rows must keep All, no, yes: got %d", rowTuples)
			}
			total := regexp.MustCompile(`<Cell [^>]*CellOrdinal="0"><Value[^>]*>([^<]*)</Value>`).FindSubmatch(text)
			if len(total) != 2 || string(total[1]) != itoa(rows) {
				t.Fatalf("grand-total cell 0: %q, want %d", total, rows)
			}
			if !strings.Contains(string(text), ">450<") {
				t.Fatalf("row totals missing")
			}
		})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
