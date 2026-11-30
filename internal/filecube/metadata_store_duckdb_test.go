//go:build duckdb

package filecube

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"piv/internal/metastore"
)

func TestWarmOpenReadsSmallIndexAndToleratesMissingRankings(t *testing.T) {
	source, cache := replacementSetup(t, false)
	big := replacementFixture{prefix: "A-", groups: 60}
	big.write(t, source)
	d := NewDispatcher(Options{CacheDir: cache})
	assertPivot(t, "cold", cappedQuery(t, d, source, "Row Count"), big.expected(), "Row Count")

	indexPath := metadataPathForSource(cache, source)
	index, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(index), `"top_values"`) || strings.Contains(string(index), "\n  ") {
		t.Fatalf("index must be compact and must not inline rankings")
	}
	payloads, _ := filepath.Glob(filepath.Join(cache, "*.rank.json"))
	if len(payloads) == 0 {
		t.Fatalf("expected per-field ranking payloads")
	}
	var meta FileMetadata
	if err := json.Unmarshal(index, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Columns[0].Rankings == nil || meta.Columns[0].Rankings.Count == "" {
		t.Fatalf("index should reference the Bucket count ranking: %#v", meta.Columns[0])
	}

	// Warm reopen with the payloads gone: discovery uses the index alone and
	// the capped query falls back to live SQL with identical results.
	for _, p := range payloads {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	warm := NewDispatcher(Options{CacheDir: cache})
	assertPivot(t, "warm without payloads", cappedQuery(t, warm, source, "Row Count"), big.expected(), "Row Count")
	assertPivot(t, "warm without payloads", cappedQuery(t, warm, source, "Amount"), big.expected(), "Amount")
}

func TestRankingPayloadFromAnotherGenerationIsRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.gen1.c0.count.rank.json")
	data, _ := json.Marshal(metastore.RankingPayload{Generation: "gen1", Column: "Bucket", Values: []metastore.TopValue{{Value: "A", Count: 3}}})
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := metastore.LoadRankingFile(path, "gen2"); ok {
		t.Fatalf("payload for another generation must be rejected")
	}
	if values, ok := metastore.LoadRankingFile(path, "gen1"); !ok || len(values) != 1 {
		t.Fatalf("matching generation should load, got %v %v", values, ok)
	}
	if _, ok := metastore.LoadRankingFile(filepath.Join(dir, "missing.rank.json"), "gen1"); ok {
		t.Fatalf("missing payload must report not available")
	}
	if err := os.WriteFile(path+".bad", []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := metastore.LoadRankingFile(path+".bad", "gen1"); ok {
		t.Fatalf("corrupt payload must report not available")
	}
}

func TestLegacyMetadataAndInterruptedWritesAreIgnored(t *testing.T) {
	source, cache := replacementSetup(t, false)
	fixtureB.write(t, source)
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	indexPath := metadataPathForSource(cache, source)
	info, _ := os.Stat(source)
	// A v3 file (pre-generation, indented, inline rankings) describing A,
	// stamped with B's size and mtime: exactly what the old bug persisted.
	legacy := `{
  "version": 3,
  "source_path": ` + jsonString(source) + `,
  "source_size": ` + jsonInt(info.Size()) + `,
  "source_mod_time": "` + info.ModTime().UTC().Format("2006-01-02T15:04:05.999999999Z07:00") + `",
  "row_count": 820,
  "columns": [{"name": "Bucket", "approx_cardinality": 40, "exact_cardinality": 40,
    "top_values": [{"value": "A-0039", "count": 40}, {"value": "A-0038", "count": 39}]}]
}`
	if err := os.WriteFile(indexPath, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	// Leftover temp files from an interrupted publish must never be read.
	_ = os.WriteFile(indexPath+".tmp", []byte(`{"version":4,"generation":"bogus"}`), 0o644)
	d := NewDispatcher(Options{CacheDir: cache})
	assertPivot(t, "B over legacy cache", cappedQuery(t, d, source, "Row Count"), fixtureB.expected(), "Row Count")
	meta, err := loadFileMetadata(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	gen, _ := CurrentSourceGeneration(source)
	if meta.Version != fileMetadataVersion || meta.Generation != gen.ID() {
		t.Fatalf("legacy metadata should have been rebuilt for B, got version %d generation %q", meta.Version, meta.Generation)
	}
}

func jsonString(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

func jsonInt(n int64) string {
	data, _ := json.Marshal(n)
	return string(data)
}
