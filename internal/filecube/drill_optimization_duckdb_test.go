//go:build duckdb

package filecube

import (
	"bytes"
	"context"
	"encoding/xml"
	"log"
	"path/filepath"
	"strings"
	"testing"
)

func regionBase(t *testing.T, source string) []byte {
	t.Helper()
	raw := salesRequest(t, source, "Row Count")
	begin := bytes.Index(raw, []byte("<xmla:Statement>")) + len("<xmla:Statement>")
	end := bytes.Index(raw, []byte("</xmla:Statement>"))
	mdx := "SELECT {[Measures].[Row Count],[Measures].[Amount]} DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS , NON EMPTY Hierarchize({DrilldownLevel({[Sales].[Region].[All]},,,INCLUDE_CALC_MEMBERS)}) DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME,[Sales].[Region]KEY0,[Sales].[Region]NAME,[Sales].[Region]MEMBER_VALUE ON ROWS FROM [" + source + "] CELL PROPERTIES VALUE"
	var body bytes.Buffer
	body.Write(raw[:begin])
	if err := xml.EscapeText(&body, []byte(mdx)); err != nil {
		t.Fatal(err)
	}
	body.Write(raw[end:])
	return body.Bytes()
}

func TestEarlyDrillMatchesOnlyExactRequest(t *testing.T) {
	disablePivotCaches(t)
	t.Setenv("PIV_EXECUTE_PREWARM_ENABLED", "1")
	t.Setenv("PIV_DRILL_LOOKAHEAD", "0") // Exercise the Excel schema hint in isolation.
	t.Setenv("PIV_DRILL_DICTIONARY", "0")
	t.Setenv("PIV_CSV_STAGE", "0")
	t.Setenv("PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES", "500")
	t.Setenv("PIV_XMLA_LOG_EXECUTE_STAGES", "1")
	source := filepath.Join(t.TempDir(), "sales.csv")
	writeTimingSales(t, source, 120000, 8000)
	d := NewDispatcher(Options{CacheDir: t.TempDir()})
	parent := regionBase(t, source)
	importResponse(t, d, parent)
	d.mu.Lock()
	e := d.entries[strings.ToLower(source)]
	d.mu.Unlock()
	if e == nil {
		t.Fatal("missing file dispatcher")
	}
	defer closeEntry(e)
	var path bytes.Buffer
	if err := xml.EscapeText(&path, []byte(source)); err != nil {
		t.Fatal(err)
	}
	discover := func(level string) {
		req := []byte(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns="urn:schemas-microsoft-com:xml-analysis"><soap:Body><Discover><RequestType>MDSCHEMA_PROPERTIES</RequestType><Restrictions><RestrictionList><CUBE_NAME>` + path.String() + `</CUBE_NAME><LEVEL_UNIQUE_NAME>` + level + `</LEVEL_UNIQUE_NAME></RestrictionList></Restrictions><Properties><PropertyList/></Properties></Discover></soap:Body></soap:Envelope>`)
		if _, err := d.HandleEnvelopeContext(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	queryLogMu.Lock()
	defer queryLogMu.Unlock()
	var trace bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&trace)
	defer log.SetOutput(previous)
	defer e.dispatcher.Execute.CloseDrills()
	for _, tc := range []struct{ measure, level, result string }{
		{"[Measures].[Row Count],[Measures].[Amount]", "[Sales].[Bucket].[Bucket]", "prediction=joined"},
		{"[Measures].[Amount]", "[Sales].[Bucket].[Bucket]", "prediction=mismatch"},
		{"[Measures].[Row Count],[Measures].[Amount]", "[Sales].[Unknown].[Unknown]", "hint=ignored"},
	} {
		drill := drillRequest(t, source, tc.measure, "")
		expected := importResponse(t, d, drill)
		importResponse(t, d, parent)
		trace.Reset()
		discover(tc.level)
		discover(tc.level)
		got := importResponse(t, d, drill)
		if !bytes.Equal(got, expected) {
			t.Fatalf("prediction changed output for %s", tc.result)
		}
		if !strings.Contains(trace.String(), tc.result) || strings.Count(trace.String(), "hint=started") > 1 {
			t.Fatalf("expected %s in %.1700s", tc.result, trace.String())
		}
	}
}
