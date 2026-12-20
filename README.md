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
  copy. The Piv tray menu shows conversion progress and tells you when
  the field list is ready. Later opens reuse the copy while the file is unchanged.
- **Rows, Columns and Filters** accept the plain field, including numeric
  fields. To group by a numeric code, drag the entry without the *fx* icon.
- **Values** use the *fx* entries. For example, drag *Amount* to Rows to
  group by amount, or *Sum of Amount* to Values to add the amounts.
  Average, Min and Max are in the *Average*, *Minimum* and *Maximum*
  folders. ID-like fields such as `order_id` offer a *Distinct Count*.
  Pick the aggregation in the field list because Excel fixes the
  aggregation for each OLAP measure.
- **Data Limit**: fields with many distinct values show the top 1,000 by
  default, ranked by the first value. `Others (199,000 more items)` means
  199,000 additional groups contribute to the total. An estimated count
  includes the word *about*. Drag `Data Limit` to Filters to choose a
  larger preview. **Full data** can slow Excel substantially on big fields.
- **Show Details** supports a single cell with simple filters. Double-click
  a value to request up to 1,000 matching records. Excel may request fewer.
  For *Others* or a multi-select filter, pick one specific item first.
  Extracted rows become part of the workbook if you save the new sheet.
- **Moved file**. If refreshing a saved workbook reports a missing source,
  choose **Locate missing file...** in the Piv tray menu. Confirm a file
  with the same columns and refresh again. This choice applies on this PC
  to all workbooks using the missing path. The original takes priority if
  it comes back.

Use **Settings...** in the tray menu to change the default row preview,
column preview for two-axis layouts, drill-down preview or Show Details limit.
Under **Excel mode**, **Standard** opens the usual ODC connection file.
**Connected** keeps the workbook's connection open between actions and
leaves formatting alone. **Fast** also allows smaller row responses and
disables automatic formatting and preservation of custom PivotTable
formatting on refresh. Choose Connected if you style reports by hand.
Both options use Windows PowerShell to create a new Excel workbook.
Existing workbooks keep their settings.

For a faster, smaller nested preview, set **Drill-down preview** to **1,000**.
The default is 5,000. For sums and counts, each deeper level shares that
budget across the visible groups. Totals still cover the full selection.
Reusing summaries
across refreshes is experimental and off by default. **Advanced...** opens
`%LOCALAPPDATA%\Piv\config.ini` for cache size, location and DuckDB limits.
Quit Piv and reopen your file to apply changes. To uninstall, choose
**Uninstall Piv...** or run `piv-setup.exe` again.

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

Tests:

```powershell
go test -buildvcs=false ./...
go test -buildvcs=false -tags duckdb ./...
```

Build the Windows installer (`var\dist\piv-setup.exe`):

```powershell
.\tools\build_windows_release.ps1 -NoSign
```

## Repository Map

- `cmd/`: Go command entrypoints (`piv`, BINXML tools, XML test tool).
- `internal/`: Go server, XMLA, MDX, SQL, model, inference, and settings packages.
- `shellext/`: Windows 11 right-click menu extension.
- `testdata/`: Go replay fixtures and binary transport fixtures.
- `tools/`: Windows release build, installer smoke test, and dev signing scripts.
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
