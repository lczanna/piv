package sql

import "fmt"

var openDuckDBBackend func(path string) (Backend, error)

// NewBackend returns a backend by name.
func NewBackend(kind string, path string) (Backend, error) {
	switch kind {
	case "duckdb":
		if openDuckDBBackend == nil {
			return nil, fmt.Errorf("duckdb backend is unavailable in this build (compile with -tags duckdb)")
		}
		return openDuckDBBackend(path)
	default:
		return nil, fmt.Errorf("unknown backend: %s", kind)
	}
}
