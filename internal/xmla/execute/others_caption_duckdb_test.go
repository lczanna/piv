//go:build duckdb

package execute

import (
	"piv/internal/sql"
	"testing"
)

func TestSQLAndRenderedOthersAgree(t *testing.T) {
	b, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := b.(interface{ Close() error }); ok {
		defer c.Close()
	}
	rows, err := b.Execute("SELECT " + dataLimitSQLOthersCaptionExpr("n") + " AS label FROM (VALUES (1), (199000)) t(n) ORDER BY n")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0]["label"] != dataLimitOthersCaption(1) || rows[1]["label"] != dataLimitOthersCaption(199000) {
		t.Fatalf("unexpected SQL captions %v", rows)
	}
}
