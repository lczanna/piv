# CLAUDE.md - Working Notes

## Product Focus

`piv` is a local Go XMLA server that lets Excel desktop build PivotTables over
local data files. Python is retained as a reference implementation and parity
test harness under `python/`.

## Project Map

- `cmd/piv/`: primary CLI (`serve`, `init`, `replay`).
- `internal/server/`: HTTP XMLA endpoint and transport negotiation.
- `internal/xmla/`: SOAP dispatch, session handling, Discover, and Execute.
- `internal/mdx/`: MDX parser for the Excel subset.
- `internal/sql/`: SQL translation and DuckDB backends.
- `internal/model/`, `internal/infer/`: cube model types and inference.
- `testdata/`: Go replay and BINXML fixtures.
- `python/piv_cli/`, `python/piv_server/`: legacy/reference Python path.
- `tools/`: benchmark, cleanup, replay, and maintenance scripts.
- `lab/`: reusable Power BI and protocol investigation assets.

## Checks

```powershell
go test -buildvcs=false ./...
uv run --python 3.11 --extra dev python -m pytest tests -q
```

For Excel transport changes, run a waited COM refresh through:

```powershell
uv run --python 3.11 --extra dev python tools\benchmark_excel_refresh.py --warmups 0 --passes 1
```

Cleanup generated artifacts:

```powershell
uv run --python 3.11 python tools\clean_workspace.py
```
