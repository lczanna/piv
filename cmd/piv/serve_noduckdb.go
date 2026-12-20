//go:build !duckdb
// +build !duckdb

package main

import "fmt"

func runServeImpl(opts serveOptions) error {
	_ = opts
	return fmt.Errorf("serve requires duckdb-enabled build (compile with -tags duckdb)")
}
