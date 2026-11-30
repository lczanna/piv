package main

import (
	"errors"
	"flag"
)

type initOptions struct {
	FilePath string
	Table    string
	Output   string
	Catalog  string
}

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	table := fs.String("table", "", "table name")
	output := fs.String("output", "cubes.yaml", "output yaml path")
	catalog := fs.String("catalog", "auto", "catalog name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("init requires a file path")
	}

	opts := initOptions{
		FilePath: fs.Arg(0),
		Table:    *table,
		Output:   *output,
		Catalog:  *catalog,
	}
	return runInitImpl(opts)
}
