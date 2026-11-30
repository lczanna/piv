package filecube

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"piv/internal/xmla"
)

func TestCandidateFilePathsFromExecuteStatement(t *testing.T) {
	req := &xmla.ParsedRequest{
		IsExecute:    true,
		Statement:    `SELECT {[Measures].[Row Count]} ON COLUMNS FROM [C:\Users\user\Downloads\sales.csv]`,
		Restrictions: map[string]string{},
		Properties:   map[string]string{},
	}

	got := CandidateFilePaths(req)
	if len(got) != 1 || !strings.HasSuffix(got[0], `sales.csv`) {
		t.Fatalf("unexpected candidates: %#v", got)
	}
}

func TestDispatcherLoadsCSVForCubeRestriction(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	source := filepath.Join(root, "testdata", "sample_sales.csv")
	cacheDir := t.TempDir()
	d := NewDispatcher(Options{CacheDir: cacheDir})

	payload := []byte(`<Envelope><Body><Discover><RequestType>MDSCHEMA_MEASURES</RequestType><Restrictions><RestrictionList><CUBE_NAME>` +
		source +
		`</CUBE_NAME></RestrictionList></Restrictions><Properties><PropertyList><Catalog>piv</Catalog></PropertyList></Properties></Discover></Body></Envelope>`)
	envelope, err := d.HandleEnvelopeContext(context.Background(), payload)
	if err != nil {
		t.Fatalf("HandleEnvelopeContext returned error: %v", err)
	}
	body := string(envelope.Body)
	if strings.Contains(body, "duckdb backend is unavailable") {
		t.Skip("duckdb build tag not enabled")
	}
	if !strings.Contains(body, "Row Count") || !strings.Contains(body, "revenue") || !strings.Contains(body, "discount_pct") {
		t.Fatalf("expected inferred measures in response, got %s", body)
	}
	loaded := d.LoadedFiles()
	if len(loaded) != 1 {
		t.Fatalf("expected one loaded file, got %#v", loaded)
	}
	if loaded[0].Path != source || loaded[0].RowCount <= 0 {
		t.Fatalf("unexpected loaded file snapshot: %#v", loaded[0])
	}
	metadataPath := metadataPathForSource(cacheDir, source)
	meta, err := loadFileMetadata(metadataPath)
	if err != nil {
		t.Fatalf("expected durable metadata at %s: %v", metadataPath, err)
	}
	if meta.RowCount <= 0 || meta.column("revenue") == nil {
		t.Fatalf("unexpected metadata: %#v", meta)
	}
}

func TestCandidateFilePathsFromCubeRestriction(t *testing.T) {
	req := &xmla.ParsedRequest{
		IsDiscover: true,
		Restrictions: map[string]string{
			"CUBE_NAME": `[C:\data\facts.parquet]`,
		},
		Properties: map[string]string{},
	}

	got := CandidateFilePaths(req)
	if len(got) != 1 || got[0] != `C:\data\facts.parquet` {
		t.Fatalf("unexpected candidates: %#v", got)
	}
}

func TestCandidateFilePathsIgnoresUnsupportedExtensions(t *testing.T) {
	req := &xmla.ParsedRequest{
		IsExecute:    true,
		Statement:    `SELECT {} ON COLUMNS FROM [C:\data\facts.xlsx]`,
		Restrictions: map[string]string{},
		Properties:   map[string]string{},
	}

	if got := CandidateFilePaths(req); len(got) != 0 {
		t.Fatalf("expected no candidates, got %#v", got)
	}
}

func TestDispatcherReportsMissingSource(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.csv")
	var gotErr error
	d := NewDispatcher(Options{
		CacheDir: t.TempDir(),
		Events: Events{
			FileLoadFailed: func(event Event) {
				gotErr = event.Err
			},
		},
	})
	payload := []byte(`<Envelope><Body><Discover><RequestType>MDSCHEMA_MEASURES</RequestType><Restrictions><RestrictionList><CUBE_NAME>` +
		missing +
		`</CUBE_NAME></RestrictionList></Restrictions><Properties><PropertyList><Catalog>piv</Catalog></PropertyList></Properties></Discover></Body></Envelope>`)
	envelope, err := d.HandleEnvelopeContext(context.Background(), payload)
	if err != nil {
		t.Fatalf("HandleEnvelopeContext returned error: %v", err)
	}
	body := string(envelope.Body)
	if !strings.Contains(body, "source file unavailable") {
		t.Fatalf("expected source unavailable SOAP fault, got %s", body)
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "source file unavailable") {
		t.Fatalf("expected file-load failure event, got %v", gotErr)
	}
}
