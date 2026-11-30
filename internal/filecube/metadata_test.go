package filecube

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"piv/internal/sql"
)

type fakeMetadataBackend struct {
	mu      sync.Mutex
	queries []string
	respond func(query string) ([]sql.Row, error)
}

func (b *fakeMetadataBackend) Execute(query string) ([]sql.Row, error) {
	b.mu.Lock()
	b.queries = append(b.queries, query)
	respond := b.respond
	b.mu.Unlock()
	if respond == nil {
		return nil, nil
	}
	return respond(query)
}

func (b *fakeMetadataBackend) queryLog() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.queries...)
}

func (b *fakeMetadataBackend) ExecuteArrow(string) (*sql.ColumnarResult, error) {
	return nil, sql.ErrNotImplemented
}

func (b *fakeMetadataBackend) ExecuteArrowColumns(string, []string) (*sql.ColumnarResult, error) {
	return nil, sql.ErrNotImplemented
}

func (b *fakeMetadataBackend) GetDistinctValues(string, string, *int) ([]string, error) {
	return nil, sql.ErrNotImplemented
}

func (b *fakeMetadataBackend) GetApproxCountDistinct(string, string) (int, error) {
	return 0, sql.ErrNotImplemented
}

func (b *fakeMetadataBackend) GetTopDistinctValues(string, string, int) ([]string, error) {
	return nil, sql.ErrNotImplemented
}

func (b *fakeMetadataBackend) SearchDistinctValues(string, string, string, int, string) ([]string, error) {
	return nil, sql.ErrNotImplemented
}

func metadataTestGeneration(t *testing.T) SourceGeneration {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sales.csv")
	if err := os.WriteFile(path, []byte("a,b\n1,2\n"), 0o644); err != nil {
		t.Fatalf("write temp source: %v", err)
	}
	gen, err := CurrentSourceGeneration(path)
	if err != nil {
		t.Fatalf("source generation: %v", err)
	}
	return gen
}

func TestBuildFileMetadataMergesExactCardinalityIntoTopValuesScan(t *testing.T) {
	backend := &fakeMetadataBackend{}
	backend.respond = func(query string) ([]sql.Row, error) {
		switch {
		case strings.Contains(query, "information_schema.columns"):
			return []sql.Row{
				{"column_name": "city", "data_type": "VARCHAR"},
				{"column_name": "order_id", "data_type": "VARCHAR"},
			}, nil
		case strings.Contains(query, "__piv_row_count"):
			return []sql.Row{{
				"__piv_row_count": int64(100),
				"__piv_null_0":    int64(0),
				"__piv_min_0":     "Austin",
				"__piv_max_0":     "Reno",
				"__piv_approx_0":  int64(3),
				"__piv_null_1":    int64(2),
				"__piv_min_1":     "A",
				"__piv_max_1":     "Z",
				"__piv_approx_1":  int64(300000),
			}}, nil
		case strings.Contains(query, "distinct_count"):
			if !strings.Contains(query, `"city"`) {
				return nil, fmt.Errorf("unexpected windowed top query: %s", query)
			}
			return []sql.Row{
				{"member_value": "Reno", "row_count": int64(60), "distinct_count": int64(3)},
				{"member_value": "Austin", "row_count": int64(30), "distinct_count": int64(3)},
				{"member_value": "Boise", "row_count": int64(10), "distinct_count": int64(3)},
			}, nil
		case strings.Contains(query, `"order_id"`):
			return []sql.Row{
				{"member_value": "A", "row_count": int64(5)},
				{"member_value": nil, "row_count": int64(2)},
			}, nil
		default:
			return nil, fmt.Errorf("unexpected query: %s", query)
		}
	}

	meta, err := buildFileMetadata(backend, "sales", metadataTestGeneration(t), `C:\cache\sales.parquet`)
	if err != nil {
		t.Fatalf("buildFileMetadata error: %v", err)
	}
	for _, query := range backend.queryLog() {
		if strings.Contains(strings.ToUpper(query), "COUNT(DISTINCT") {
			t.Fatalf("expected no separate COUNT(DISTINCT) scan, got %s", query)
		}
	}
	if len(backend.queryLog()) != 4 {
		t.Fatalf("expected 4 queries (schema, stats, 2 top scans), got %d: %#v", len(backend.queryLog()), backend.queryLog())
	}

	city := meta.column("city")
	if city == nil || city.ExactCardinality == nil || *city.ExactCardinality != 3 {
		t.Fatalf("expected city exact cardinality 3 from windowed scan, got %#v", city)
	}
	if len(city.TopValues) != 3 || city.TopValues[0].Value != "Reno" || city.TopValues[0].Count != 60 {
		t.Fatalf("unexpected city top values: %#v", city.TopValues)
	}

	orderID := meta.column("order_id")
	if orderID == nil || orderID.ExactCardinality == nil || *orderID.ExactCardinality != 1 {
		t.Fatalf("expected order_id exact cardinality 1 from complete top scan (nulls excluded), got %#v", orderID)
	}
	if len(orderID.TopValues) != 2 || orderID.TopValues[1].Value != "None" {
		t.Fatalf("unexpected order_id top values: %#v", orderID.TopValues)
	}
}

func TestMetadataTopValuesTruncatedWithoutExactStaysUnknown(t *testing.T) {
	backend := &fakeMetadataBackend{}
	backend.respond = func(query string) ([]sql.Row, error) {
		return []sql.Row{
			{"member_value": "A", "row_count": int64(5)},
			{"member_value": "B", "row_count": int64(4)},
		}, nil
	}
	top, exact, err := metadataTopValues(backend, "sales", "order_id", 2, false, nil)
	if err != nil {
		t.Fatalf("metadataTopValues error: %v", err)
	}
	if len(top) != 2 {
		t.Fatalf("unexpected top values: %#v", top)
	}
	if exact != nil {
		t.Fatalf("expected unknown exact cardinality for truncated scan, got %d", *exact)
	}
}

func TestEnsureFileMetadataDefersEnrichmentForLargeSources(t *testing.T) {
	t.Setenv("PIV_FILE_METADATA_DEFER", "1")
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "10")

	topQueries := make(chan struct{}, 16)
	releaseTops := make(chan struct{})
	backend := &fakeMetadataBackend{}
	backend.respond = func(query string) ([]sql.Row, error) {
		switch {
		case strings.Contains(query, "information_schema.columns"):
			return []sql.Row{{"column_name": "city", "data_type": "VARCHAR"}}, nil
		case strings.Contains(query, "__piv_row_count"):
			return []sql.Row{{
				"__piv_row_count": int64(100),
				"__piv_null_0":    int64(0),
				"__piv_min_0":     "Austin",
				"__piv_max_0":     "Reno",
				"__piv_approx_0":  int64(2),
			}}, nil
		case strings.Contains(query, "distinct_count"):
			topQueries <- struct{}{}
			<-releaseTops
			return []sql.Row{
				{"member_value": "Reno", "row_count": int64(60), "distinct_count": int64(2)},
				{"member_value": "Austin", "row_count": int64(40), "distinct_count": int64(2)},
			}, nil
		default:
			return nil, fmt.Errorf("unexpected query: %s", query)
		}
	}

	cacheDir := t.TempDir()
	basic, upgraded := ensureFileMetadataAsync(backend, "sales", metadataTestGeneration(t), `C:\cache\sales.parquet`, cacheDir)
	if basic == nil || upgraded == nil {
		t.Fatalf("expected deferred metadata with upgrade channel, got %#v %v", basic, upgraded)
	}
	if basic.RowCount != 100 || len(basic.Columns) != 1 || basic.Columns[0].ApproxCardinality != 2 {
		t.Fatalf("unexpected basic metadata: %#v", basic)
	}
	if len(basic.Columns[0].TopValues) != 0 {
		t.Fatalf("basic metadata must not include top values yet: %#v", basic.Columns[0])
	}
	if _, err := os.Stat(basic.Path()); !os.IsNotExist(err) {
		t.Fatalf("deferred metadata must not persist before enrichment, stat err=%v", err)
	}

	served := wrapMetadataBackend(backend, "sales", basic)
	UpgradeMetadataBackend(served, upgraded)

	<-topQueries
	close(releaseTops)

	deadline := time.Now().Add(5 * time.Second)
	for {
		values, err := served.GetTopDistinctValues("sales", "city", 5)
		if err == nil && len(values) == 2 && values[0] == "Reno" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected enriched top values to swap in, last=%v err=%v", values, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		if meta, err := loadFileMetadata(basic.Path()); err == nil && len(meta.Columns) == 1 && len(meta.topValues("city")) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected enriched metadata persisted at %s", basic.Path())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEnsureFileMetadataSmallSourcesStaySynchronous(t *testing.T) {
	t.Setenv("PIV_FILE_METADATA_DEFER", "1")
	t.Setenv("PIV_FILE_METADATA_DEFER_MIN_ROWS", "250000")

	backend := &fakeMetadataBackend{}
	backend.respond = func(query string) ([]sql.Row, error) {
		switch {
		case strings.Contains(query, "information_schema.columns"):
			return []sql.Row{{"column_name": "city", "data_type": "VARCHAR"}}, nil
		case strings.Contains(query, "__piv_row_count"):
			return []sql.Row{{
				"__piv_row_count": int64(100),
				"__piv_null_0":    int64(0),
				"__piv_min_0":     "Austin",
				"__piv_max_0":     "Reno",
				"__piv_approx_0":  int64(2),
			}}, nil
		case strings.Contains(query, "distinct_count"):
			return []sql.Row{
				{"member_value": "Reno", "row_count": int64(60), "distinct_count": int64(2)},
				{"member_value": "Austin", "row_count": int64(40), "distinct_count": int64(2)},
			}, nil
		default:
			return nil, fmt.Errorf("unexpected query: %s", query)
		}
	}

	meta, upgraded := ensureFileMetadataAsync(backend, "sales", metadataTestGeneration(t), `C:\cache\sales.parquet`, t.TempDir())
	if upgraded != nil {
		t.Fatalf("small sources must enrich synchronously")
	}
	if meta == nil || len(meta.Columns) != 1 || len(meta.Columns[0].TopValues) != 2 {
		t.Fatalf("expected fully enriched metadata, got %#v", meta)
	}
	if _, err := os.Stat(meta.Path()); err != nil {
		t.Fatalf("expected persisted metadata: %v", err)
	}
}

func TestMetadataRollupLevelUsesSingleGroupedScan(t *testing.T) {
	backend := &fakeMetadataBackend{}
	backend.respond = func(query string) ([]sql.Row, error) {
		if !strings.Contains(query, "level_cardinality") {
			return nil, fmt.Errorf("unexpected rollup query: %s", query)
		}
		return []sql.Row{
			{"country": "US", "region": "West", "row_count": int64(70), "level_cardinality": int64(12)},
			{"country": "US", "region": "East", "row_count": int64(20), "level_cardinality": int64(12)},
		}, nil
	}
	cardinality, top := metadataRollupLevel(backend, "sales", []string{"country", "region"})
	if cardinality != 12 {
		t.Fatalf("expected rollup cardinality 12 from windowed scan, got %d", cardinality)
	}
	if len(top) != 2 || top[0].Keys[0] != "US" || top[0].Keys[1] != "West" || top[0].Count != 70 {
		t.Fatalf("unexpected rollup top values: %#v", top)
	}
	if len(backend.queryLog()) != 1 {
		t.Fatalf("expected one rollup query per level, got %d: %#v", len(backend.queryLog()), backend.queryLog())
	}
}
