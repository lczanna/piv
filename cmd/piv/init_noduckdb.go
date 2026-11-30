//go:build !duckdb
// +build !duckdb

package main

import "fmt"

func runInitImpl(opts initOptions) error {
	_ = opts
	return fmt.Errorf("init requires duckdb-enabled build (compile with -tags duckdb)")
}
