//go:build ignore

// Persistent local DuckDB timing worker. Only the benchmark controller writes stdin.
package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	_ "github.com/marcboeker/go-duckdb"
	"log"
	"os"
	"strings"
	"time"
)

type sample struct {
	Value string
	MS    float64
}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: worker input.csv output.parquet")
	}
	db, err := sql.Open("duckdb", ":memory:")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("SET threads=8"); err != nil {
		log.Fatal(err)
	}
	csv, pq := strings.ReplaceAll(os.Args[1], "'", "''"), strings.ReplaceAll(os.Args[2], "'", "''")
	if _, err := os.Stat(os.Args[2]); os.IsNotExist(err) {
		if _, err = db.Exec("COPY (SELECT * FROM read_csv_auto('" + csv + "',sample_size=204800)) TO '" + pq + "' (FORMAT PARQUET,COMPRESSION ZSTD)"); err != nil {
			log.Fatal(err)
		}
	}
	if _, err = db.Exec("CREATE VIEW sales AS SELECT * FROM read_parquet('" + pq + "')"); err != nil {
		log.Fatal(err)
	}
	fmt.Println("ready")
	enc := json.NewEncoder(os.Stdout)
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		start := time.Now()
		var n any
		err := db.QueryRow(lines.Text()).Scan(&n)
		if err != nil {
			log.Fatal(err)
		}
		if err = enc.Encode(sample{fmt.Sprint(n), float64(time.Since(start).Nanoseconds()) / 1e6}); err != nil {
			log.Fatal(err)
		}
	}
	if err = lines.Err(); err != nil {
		log.Fatal(err)
	}
}
