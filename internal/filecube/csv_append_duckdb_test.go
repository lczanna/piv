//go:build duckdb

package filecube

import (
	"fmt"
	"os"
	"path/filepath"
	"piv/internal/sql"
	"strings"
	"testing"
)

func TestVerifiedCSVAppendMatchesFullImport(t *testing.T) {
	t.Setenv("PIV_CSV_APPEND_CACHE", "1")
	b, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBackend(b)
	dir := t.TempDir()
	path := filepath.Join(dir, "ledger.csv")
	cache := filepath.Join(dir, "cache")
	var body strings.Builder
	body.WriteString("Item,Amount\n\"one, quoted\",1\n")
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&body, "item%d,%d\n", i%19, i)
	}
	check := func(data string, wantAppend bool) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		gen, err := CurrentSourceGeneration(path)
		if err != nil {
			t.Fatal(err)
		}
		parquet, err := ensureCSVParquetCache(b, gen, cache, Events{})
		if err != nil {
			t.Fatal(err)
		}
		if appended := strings.Contains(parquet, ".part[01]"); appended != wantAppend {
			p, _ := sniffAppendCSV(b, path)
			t.Fatalf("generation %s: append %t, want %t, parser %v", gen.ID(), appended, wantAppend, p)
		}
		fromCache := "SELECT * FROM read_parquet('" + escapeLiteral(parquet) + "')"
		fromCSV := "SELECT * FROM read_csv_auto('" + escapeLiteral(path) + "',sample_size=204800)"
		rows, err := b.Execute("SELECT * FROM ((" + fromCache + " EXCEPT ALL " + fromCSV + ") UNION ALL (" + fromCSV + " EXCEPT ALL " + fromCache + ")) LIMIT 1")
		if err != nil || len(rows) != 0 {
			t.Fatalf("difference %v, err %v", rows, err)
		}
	}
	base := body.String()
	check(base, false)
	appended := base + "\"two, fields\",12\nempty,\n"
	check(appended, true)
	check(strings.Replace(appended, "item1,1\n", "item1,2\n", 1)+"item2,7\n", false)
	check(strings.Replace(appended, "item1,1\n", "item1,2\n", 1)+"item2,7\ndrift,text\n", false)
}
