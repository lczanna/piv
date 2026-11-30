package main

import (
	"os"
	"strings"
	"testing"
)

func TestGenerateFileODCStoresFilePathAsCube(t *testing.T) {
	path := `C:\Users\user\Downloads\sales_export.csv`

	odcPath, err := generateFileODC(path, "localhost", 19840)
	if err != nil {
		t.Fatalf("generateFileODC returned error: %v", err)
	}
	data, err := os.ReadFile(odcPath)
	if err != nil {
		t.Fatalf("read ODC: %v", err)
	}
	text := string(data)
	for _, want := range []string{
		"Data Source=http://localhost:19840/xmla;",
		"Initial Catalog=piv;",
		"Cube=C:\\Users\\user\\Downloads\\sales_export.csv;",
		"<odc:CommandText>C:\\Users\\user\\Downloads\\sales_export.csv</odc:CommandText>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected ODC to contain %q\n%s", want, text)
		}
	}
}

func TestParseOpenOptionsAcceptsFlagsAfterFile(t *testing.T) {
	tmp, err := os.CreateTemp(t.TempDir(), "sample-*.csv")
	if err != nil {
		t.Fatalf("temp file: %v", err)
	}
	_ = tmp.Close()

	opts, err := parseOpenOptions([]string{tmp.Name(), "--port", "19999", "--no-open"})
	if err != nil {
		t.Fatalf("parseOpenOptions returned error: %v", err)
	}
	if opts.Port != 19999 {
		t.Fatalf("unexpected port: %d", opts.Port)
	}
	if !opts.NoOpen {
		t.Fatalf("expected no-open")
	}
}
