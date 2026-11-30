# piv

Excel stops at 1,048,576 rows. Your CSV doesn't have to.

Open a 5-million-row CSV in Excel and it loads the first 1,048,576 rows,
warns once, and every total you build is quietly wrong. Piv fixes this from
the other side: a PivotTable never needs the rows, only the answers. When you
drag "Customer" into Rows and "Revenue" into Values, Piv adds up every row of
the file on your PC and sends Excel the small table of answers it asked for
(the same way PivotTables talk to corporate data servers). No import, no
Data Model, nothing uploaded. Tested on 8.5 million real records.

## Use It

1. Run `piv-setup.exe`. It installs for the current Windows user (no
   administrator rights) and starts Piv in the notification area.
2. Right-click any `.csv`, `.parquet`, or `.pq` file and choose
   **Analyze in Excel with Piv**. On Windows 11 it is in the main right-click
   menu; otherwise look under **Show more options**.
3. Excel opens with a PivotTable field list for that file. Drag fields into
   Rows, Columns, and Values as usual.

What to expect:

- **First open of a big CSV** takes a moment while Piv builds a fast Parquet
  copy; the tray icon tooltip shows progress. Later opens are near-instant.
- **Values**: every number column is available as a Sum. Average, Min, and
  Max versions sit in the *Average*, *Minimum*, and *Maximum* folders of the
  field list, and ID-like columns (`order_id`, `invoice_number`, ...) are
  offered as a *Distinct Count* instead of a meaningless sum. Excel cannot
  switch an OLAP value between Sum and Average itself, so pick the measure
  you want from the list.
- **Data Limit**: fields with many distinct values show the top 1,000 by
  default plus an `Others (N rows not shown)` row, so a PivotTable never
  tries to draw millions of rows. Drag the `Data Limit` field to Filters and
  choose `Top 2000` ... `Full data` to see more.
- **Saved workbooks** keep only the connection. Reopen the workbook and
  refresh; Piv reads the file again from disk.

Settings live in `%LOCALAPPDATA%\Piv\config.ini`. Open them from the tray
icon's **Settings...** item: default row limit, cache folder and size cap
(10 GB), and memory/thread limits for large files. Uninstall from the tray
menu (**Uninstall Piv...**) or by running `piv-setup.exe` again.

Piv is local-only by design: it listens on `127.0.0.1:19840`, refuses
non-local clients, and rejects cross-site browser requests.

## Build From Source

```powershell
.\tools\build_windows_release.ps1 -NoSign
.\var\dist\piv-setup.exe
```

The release script needs Go, the DuckDB CGO toolchain, and `windres.exe`
from LLVM-MinGW or MSYS2. See `docs/product-v1.md` for installer behavior,
runtime paths, signing, and the Windows release gate.

## Develop

```powershell
go test -buildvcs=false ./...
go test -buildvcs=false -tags duckdb ./...
go build -buildvcs=false -tags duckdb ./cmd/piv

go run -tags duckdb ./cmd/piv help
go run -tags duckdb ./cmd/piv tray
go run -tags duckdb ./cmd/piv open C:\path\to\data.csv
go run -tags duckdb ./cmd/piv serve C:\path\to\data.csv --model data.cubes.yaml
go run -tags duckdb ./cmd/piv init testdata\sample_sales.csv --output sample.cubes.yaml
go run ./cmd/binxmldecode --bin testdata\binxml\atoti_empty_execute_response.bin
```

Python remains under `python/` as a reference implementation plus parity and
development tooling; its checks always run through `uv`:

```powershell
uv run --python 3.11 --extra dev python -m pytest tests -q
```

Cleanup of generated artifacts (keeps reusable `lab/` assets):

```powershell
uv run --python 3.11 python tools\clean_workspace.py --dry-run
uv run --python 3.11 python tools\clean_workspace.py
```

## Repository Map

- `cmd/`: Go command entrypoints (`piv`, BINXML tools, XML test tool).
- `internal/`: Go server, XMLA, MDX, SQL, model, inference, and settings packages.
- `shellext/`: Windows 11 right-click menu extension.
- `testdata/`: Go replay fixtures and binary transport fixtures.
- `python/`: legacy/reference Python CLI and XMLA server.
- `tests/`: Python parity, helper, and endpoint tests.
- `tools/`: benchmark, cleanup, replay, and maintenance scripts.
- `lab/`: reusable protocol investigation assets and Power BI references.
- `docs/`: architecture, transport, development, and benchmark documentation.
- `examples/`: hand-authored example model configs.

## Docs

- `TODO.md`: open work.
- `docs/README.md`: documentation index.
- `docs/product-v1.md`: product behavior, runtime files, release gate.
- `docs/architecture/code-map.md`: Go-first architecture map.
- `docs/transport/binary-xml-transport.md`: BINXML and XPRESS notes.
- `docs/development/env-flags.md`: settings and developer flags.
- `docs/benchmarks/excel-speed-suite.md`: Excel benchmark method and results.
