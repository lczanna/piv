# Code Map

This map is optimized for quick onboarding and targeted edits. The Go module at
the repository root is the whole implementation.

## Primary Go Flow

1. CLI entrypoint: `cmd/piv/main.go`
2. Serve command parsing: `cmd/piv/serve.go`
3. DuckDB-backed serve implementation: `cmd/piv/serve_duckdb.go`
4. Model inference and YAML loading:
   - `internal/infer/`
   - `internal/model/`
5. HTTP XMLA endpoint:
   - `internal/server/server.go`
   - `internal/server/transport.go`
   - `internal/server/xpress_windows.go`
6. XMLA dispatch/session handling:
   - `internal/xmla/dispatcher.go`
7. Discover metadata:
   - `internal/xmla/discover/handler.go`
   - `internal/xmla/discover/schema_rowsets.go`
   - `internal/xmla/discover/discover_properties.go`
8. Execute handling:
   - `internal/xmla/execute/handler.go`
   - `internal/xmla/execute/plan.go`
   - `internal/xmla/execute/tabular.go`
   - `internal/xmla/execute/mddataset*.go`
9. MDX parse and SQL translation:
   - `internal/mdx/`
   - `internal/sql/`
10. XML/BINXML codecs:
   - `internal/xmla/soap/`

## Common Fix Areas

- Excel cannot connect: `internal/server/transport.go`, `internal/xmla/discover/discover_properties.go`, `internal/xmla/dispatcher.go`
- Binary/XMLA transport issue: `internal/server/transport.go`, `internal/server/xpress_windows.go`, `internal/xmla/soap/binxml*.go`
- Field list wrong or missing: `internal/xmla/discover/`
- Wrong cells or totals: `internal/xmla/execute/mddataset*.go`, `internal/xmla/execute/tabular.go`, `internal/sql/translator.go`
- MDX parse failure: `internal/mdx/`
- DuckDB/runtime issue: `internal/sql/duckdb*.go`, `cmd/piv/*duckdb.go`

## Test Entrypoints

```powershell
go test -buildvcs=false ./internal/server ./internal/xmla/...
go test -buildvcs=false ./...
go test -buildvcs=false -tags duckdb ./...
```

## Development Tools

- `tools/build_windows_release.ps1`: test, build and (optionally) sign the
  Windows installer.
- `internal/server/endpoint_replay_test.go`: replays the recorded Excel
  requests in `testdata/replay_fixtures/` against a running server (CI).
- `cmd/binxmldecode`: decode captured BINXML payloads.

The Excel COM benchmarks and Power BI protocol capture scripts used during
development are local tools and are not part of this repository.
