//go:build duckdb
// +build duckdb

package sql

import "testing"

func TestDuckDBBackendExecuteAndDistinctHelpers(t *testing.T) {
	backend, err := NewDuckDBBackend(":memory:")
	if err != nil {
		t.Fatalf("new backend failed: %v", err)
	}
	defer func() { _ = backend.Close() }()

	if _, err := backend.Execute("CREATE TABLE sales(country VARCHAR, revenue DOUBLE)"); err != nil {
		t.Fatalf("create table failed: %v", err)
	}
	if _, err := backend.Execute("INSERT INTO sales VALUES ('US', 10.0), ('US', 20.0), ('JP', 5.0), ('', 1.0)"); err != nil {
		t.Fatalf("insert failed: %v", err)
	}

	rows, err := backend.Execute("SELECT country, SUM(revenue) AS revenue FROM sales GROUP BY country ORDER BY country")
	if err != nil {
		t.Fatalf("execute query failed: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(rows))
	}

	distinct, err := backend.GetDistinctValues("sales", "country", nil)
	if err != nil {
		t.Fatalf("distinct values failed: %v", err)
	}
	if len(distinct) != 3 || distinct[0] != "" || distinct[1] != "JP" || distinct[2] != "US" {
		t.Fatalf("unexpected distinct values: %#v", distinct)
	}

	top, err := backend.GetTopDistinctValues("sales", "country", 1)
	if err != nil {
		t.Fatalf("top distinct values failed: %v", err)
	}
	if len(top) != 1 || top[0] != "US" {
		t.Fatalf("unexpected top distinct values: %#v", top)
	}

	search, err := backend.SearchDistinctValues("sales", "country", "U", 10, "prefix")
	if err != nil {
		t.Fatalf("search distinct values failed: %v", err)
	}
	if len(search) != 1 || search[0] != "US" {
		t.Fatalf("unexpected search results: %#v", search)
	}

	empty, err := backend.SearchDistinctValues("sales", "country", "", 10, "exact")
	if err != nil {
		t.Fatalf("exact empty search failed: %v", err)
	}
	if len(empty) != 1 || empty[0] != "" {
		t.Fatalf("unexpected exact empty search results: %#v", empty)
	}
}

func TestDuckDBBackendExecuteArrowReturnsColumnarPayload(t *testing.T) {
	backend, err := NewDuckDBBackend(":memory:")
	if err != nil {
		t.Fatalf("new backend failed: %v", err)
	}
	defer func() { _ = backend.Close() }()

	if _, err := backend.Execute("CREATE TABLE sales(country VARCHAR, revenue DOUBLE)"); err != nil {
		t.Fatalf("create table failed: %v", err)
	}
	if _, err := backend.Execute("INSERT INTO sales VALUES ('US', 10.0), ('JP', 5.0)"); err != nil {
		t.Fatalf("insert failed: %v", err)
	}

	payload, err := backend.ExecuteArrow("SELECT country, revenue FROM sales ORDER BY country")
	if err != nil {
		t.Fatalf("ExecuteArrow failed: %v", err)
	}
	if payload == nil {
		t.Fatalf("expected columnar payload")
	}
	if payload.RowCount() != 2 {
		t.Fatalf("unexpected row count: %d", payload.RowCount())
	}
	if got, _ := payload.Value(0, "country"); got != "JP" {
		t.Fatalf("unexpected first country value: %#v", got)
	}
	if got, _ := payload.Value(1, "country"); got != "US" {
		t.Fatalf("unexpected second country value: %#v", got)
	}
	if got, _ := payload.Value(0, "revenue"); got != 5.0 {
		t.Fatalf("unexpected first revenue value: %#v", got)
	}
	if got, _ := payload.Value(1, "revenue"); got != 10.0 {
		t.Fatalf("unexpected second revenue value: %#v", got)
	}
}

func TestDuckDBBackendExecuteArrowColumnsProjectsRequestedColumns(t *testing.T) {
	backend, err := NewDuckDBBackend(":memory:")
	if err != nil {
		t.Fatalf("new backend failed: %v", err)
	}
	defer func() { _ = backend.Close() }()

	if _, err := backend.Execute("CREATE TABLE members(country VARCHAR, revenue DOUBLE)"); err != nil {
		t.Fatalf("create table failed: %v", err)
	}
	if _, err := backend.Execute("INSERT INTO members VALUES ('US', 10.0), ('JP', 5.0)"); err != nil {
		t.Fatalf("insert failed: %v", err)
	}

	cols, err := backend.ExecuteArrowColumns("SELECT country, revenue FROM members ORDER BY country", []string{"revenue", "missing"})
	if err != nil {
		t.Fatalf("ExecuteArrowColumns failed: %v", err)
	}
	if cols == nil {
		t.Fatalf("expected projected columnar result")
	}
	if _, ok := cols.Columns["country"]; ok {
		t.Fatalf("did not expect unrequested country column: %#v", cols.ColumnNames())
	}
	if got, _ := cols.Value(0, "revenue"); got != 5.0 {
		t.Fatalf("unexpected first revenue value: %#v", got)
	}
	if got, _ := cols.Value(1, "revenue"); got != 10.0 {
		t.Fatalf("unexpected second revenue value: %#v", got)
	}
	if got, _ := cols.Value(0, "missing"); got != nil {
		t.Fatalf("expected first missing value nil, got %#v", got)
	}
	if got, _ := cols.Value(1, "missing"); got != nil {
		t.Fatalf("expected second missing value nil, got %#v", got)
	}
}

func TestDuckDBBackendExecuteArrowColumnsBatchesStreamsProjectedColumns(t *testing.T) {
	backend, err := NewDuckDBBackend(":memory:")
	if err != nil {
		t.Fatalf("new backend failed: %v", err)
	}
	defer func() { _ = backend.Close() }()

	if _, err := backend.Execute("CREATE TABLE members(country VARCHAR, revenue DOUBLE)"); err != nil {
		t.Fatalf("create table failed: %v", err)
	}
	if _, err := backend.Execute("INSERT INTO members VALUES ('US', 10.0), ('JP', 5.0)"); err != nil {
		t.Fatalf("insert failed: %v", err)
	}

	var countries []string
	err = backend.ExecuteArrowColumnsBatches("SELECT country, revenue FROM members ORDER BY country", []string{"country"}, func(batch *ColumnarResult) error {
		for rowIdx := 0; rowIdx < batch.RowCount(); rowIdx++ {
			value, _ := batch.Value(rowIdx, "country")
			countries = append(countries, value.(string))
			if _, ok := batch.Columns["revenue"]; ok {
				t.Fatalf("did not expect unrequested revenue column: %#v", batch.ColumnNames())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ExecuteArrowColumnsBatches failed: %v", err)
	}
	if len(countries) != 2 || countries[0] != "JP" || countries[1] != "US" {
		t.Fatalf("unexpected streamed countries: %#v", countries)
	}
	profile := backend.LastQueryProfile()
	if !profile.Columnar || profile.Rows != 2 {
		t.Fatalf("unexpected streamed query profile: %#v", profile)
	}
}

func TestDuckDBBackendNullAndEmptyStringDistinctValues(t *testing.T) {
	backend, err := NewDuckDBBackend(":memory:")
	if err != nil {
		t.Fatalf("new backend failed: %v", err)
	}
	defer func() { _ = backend.Close() }()

	if _, err := backend.Execute("CREATE TABLE members(v VARCHAR)"); err != nil {
		t.Fatalf("create table failed: %v", err)
	}
	if _, err := backend.Execute("INSERT INTO members VALUES (NULL), (''), ('A')"); err != nil {
		t.Fatalf("insert failed: %v", err)
	}

	values, err := backend.GetDistinctValues("members", "v", nil)
	if err != nil {
		t.Fatalf("GetDistinctValues failed: %v", err)
	}
	seen := map[string]bool{}
	for _, value := range values {
		seen[value] = true
	}
	if !seen[""] {
		t.Fatalf("expected empty string member in distinct values: %#v", values)
	}
	if !seen["A"] {
		t.Fatalf("expected literal value member in distinct values: %#v", values)
	}
	if !seen["None"] {
		t.Fatalf("expected NULL value to map to 'None': %#v", values)
	}
}
