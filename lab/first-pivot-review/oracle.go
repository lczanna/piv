//go:build ignore

// Use the Go driver pinned by Piv as the value oracle for engine compatibility.
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	_ "github.com/marcboeker/go-duckdb"
	"log"
	"os"
	"strings"
)

type testCase struct{ Name, SQL string }
type reference struct {
	Name    string
	Columns []string
	Rows    [][]*string
	Error   string
}

func compare(db *sql.DB, c testCase, parquet, csv string) reference {
	result := reference{Name: c.Name}
	sqlText := strings.NewReplacer("__PARQUET__", strings.ReplaceAll(parquet, "'", "''"), "__CSV__", strings.ReplaceAll(csv, "'", "''")).Replace(c.SQL)
	rs, err := db.Query(sqlText)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	defer rs.Close()
	result.Columns, err = rs.Columns()
	if err != nil {
		log.Fatal(err)
	}
	for rs.Next() {
		raw := make([]any, len(result.Columns))
		dest := make([]any, len(raw))
		for i := range raw {
			dest[i] = &raw[i]
		}
		if err := rs.Scan(dest...); err != nil {
			log.Fatal(err)
		}
		values := make([]*string, len(raw))
		for i, v := range raw {
			if v != nil {
				s := fmt.Sprint(v)
				values[i] = &s
			}
		}
		result.Rows = append(result.Rows, values)
	}
	if err := rs.Err(); err != nil {
		result.Error = err.Error()
	}
	return result
}
func main() {
	if len(os.Args) != 4 {
		log.Fatal("usage: oracle cases.json sales.parquet sales.csv")
	}
	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	var cases []testCase
	if err = json.Unmarshal(data, &cases); err != nil {
		log.Fatal(err)
	}
	db, err := sql.Open("duckdb", ":memory:")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec("CREATE VIEW sales AS SELECT * FROM read_parquet('" + strings.ReplaceAll(os.Args[2], "'", "''") + "')")
	if err != nil {
		log.Fatal(err)
	}
	encoder := json.NewEncoder(os.Stdout)
	for _, c := range cases {
		if err = encoder.Encode(compare(db, c, os.Args[2], os.Args[3])); err != nil {
			log.Fatal(err)
		}
	}
}
