# Contributing

The Go module at the repository root is the primary development target. Keep
runtime changes in `cmd/`, `internal/`, or `testdata/`; keep repo maintenance
scripts in `tools/`; keep protocol investigation assets in `lab/`.

Before sending changes, run the relevant checks:

```powershell
go test -buildvcs=false ./...
uv run --python 3.11 --extra dev python -m pytest tests -q
```

For DuckDB/Excel work, also run the tagged Go checks and the documented Excel
probe on Windows:

```powershell
go test -buildvcs=false -tags duckdb ./...
uv run --python 3.11 --extra dev python tools\benchmark_excel_refresh.py --help
```

Do not commit generated logs, workbooks, local certificates, binaries, virtual
environments, or private data captures. Use `tools\clean_workspace.py` before
reviewing the final diff.
