# Code Map

This map is optimized for quick onboarding and targeted edits. The Go module at
the repository root is the primary implementation; Python remains a reference
and parity harness.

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

```powershell
uv run --python 3.11 --extra dev python -m pytest tests -q
uv run --python 3.11 --extra dev python tools\benchmark_excel_refresh.py --warmups 0 --passes 1
```

## Development Tools

- `tools/benchmark_excel_refresh.py`: headless Excel COM refresh probe/benchmark.
- `tools/benchmark_execute_breakdown.py`: HTTP and execute-stage timing helper.
- `tools/screen_binxml_compact_cases.py`: parallel non-Excel screen for BINXML
  payload-size experiments before serial Excel validation.
- `tools/clean_workspace.py`: remove generated local artifacts.
- `lab/compare_xmla.py`: compare key responses against local Power BI.
- `lab/compare_profiler_trace_mdx.py`: replay consolidated MDX query corpus.
- `lab/tcp_proxy.py` and `lab/xmla_proxy.py`: capture/debug protocol traffic.
- `lab/reference/`: compact metadata snapshots used by tests.
- `lab/profiler_queries_consolidated.json`: reusable query corpus.

## Python Reference

Python implementation files live under `python/piv_cli/` and
`python/piv_server/`. Use them for behavior comparison and helper tests, not as
the main path for new XMLA server work.
