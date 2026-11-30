//go:build duckdb
// +build duckdb

package main

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"piv/internal/infer"
)

func runInitImpl(opts initOptions) error {
	backend, tableName, sourcePath, err := openBackendForInput(opts.FilePath, opts.Table)
	if err != nil {
		return err
	}
	if closer, ok := backend.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}

	builder := infer.NewModelBuilder(backend, "duckdb", sourcePath)
	cfg, err := builder.Build(tableName, opts.Catalog)
	if err != nil {
		return err
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := os.WriteFile(opts.Output, data, 0o644); err != nil {
		return err
	}
	fmt.Printf("Wrote inferred model: %s\n", opts.Output)
	return nil
}
