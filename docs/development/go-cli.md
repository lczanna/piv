# Go CLI

The root Go module is the primary implementation of the local XMLA server for
Excel PivotTables.

## Build And Test

```powershell
go test -buildvcs=false ./...
go build -buildvcs=false ./cmd/piv
```

DuckDB-backed commands require the `duckdb` build tag and a working CGO
toolchain:

```powershell
go test -buildvcs=false -tags duckdb ./...
go build -buildvcs=false -tags duckdb ./cmd/piv
```

The Windows release script also requires `windres.exe` from LLVM-MinGW or MSYS2
so it can embed the executable icon and common-controls manifest.

## Run

Product-style stateless service flow:

```powershell
go run -tags duckdb ./cmd/piv tray
go run -tags duckdb ./cmd/piv open C:\path\to\data.csv
go run -tags duckdb ./cmd/piv open C:\path\to\data.parquet
```

`piv open` writes a temporary ODC with:

```text
Provider=MSOLAP;
Data Source=http://127.0.0.1:19840/xmla;
Initial Catalog=piv;
Cube=C:\path\to\data.csv;
```

Excel preserves that cube name and sends it back in XMLA requests. The service
extracts the file path, lazily opens the file, infers the model, and drops the
in-memory DuckDB connection after the idle timeout. On Windows, `piv open`
starts the tray service first if `/health` is not already responding. `tray`
owns the same XMLA service as `service`, adds a Windows notification-area icon, and its menu shows
loaded files with row counts plus `Uninstall Piv...` and `Quit Piv`. In the
release build, the Explorer right-click command uses the GUI installed app, so
`Analyze in Excel with Piv` opens the generated ODC with `EXCEL.EXE /x <odc>`
without a console window. The explicit Excel launch avoids Windows `.odc`
association and DDE edge cases where an ODC can be routed into a hidden Excel
automation process.

Windows integration:

```powershell
go run -tags duckdb ./cmd/piv install
go run -tags duckdb ./cmd/piv uninstall
go run -tags duckdb ./cmd/piv setup --no-start
.\tools\build_windows_release.ps1
```

`install` registers an on-login Task Scheduler entry that starts `piv tray` and
falls back to the current-user Run key if Task Scheduler is denied. It also
registers Explorer context-menu verbs for `.csv`, `.parquet`, and `.pq` files.
`uninstall` removes those registrations and, when run from the installed app
location, schedules the installed binary for deletion. The service is local-only;
CLI host options reject non-loopback addresses.
`setup` is the current-user installer path used by `piv-setup.exe`; it copies
the binary to `%LOCALAPPDATA%\Programs\Piv`, writes the embedded icon, registers
the same integration, shows standard Windows Task Dialog install/success/failure
screens, offers Reinstall/Uninstall/Cancel when an install already exists, and
starts the tray unless `--no-start` is supplied. The release script embeds the
Piv icon and Windows common-controls manifest, builds `piv-setup.exe` as a
Windows GUI executable, and keeps `var\dist\piv.exe` as a console-friendly
binary for development tooling.

Developer single-file flow:

```powershell
go run -tags duckdb ./cmd/piv serve tests\fixtures\sample_sales.csv --port 8080 --no-open
go run -tags duckdb ./cmd/piv serve C:\path\to\data.parquet --port 8080 --no-open
go run -tags duckdb ./cmd/piv serve C:\path\to\warehouse.duckdb --table sales_fact --port 8080 --no-open
```

Excel connects to:

```text
http://127.0.0.1:8080/xmla
```

## Transport Flags

- `PIV_XMLA_ENABLE_RESPONSE_SX=0`: disable response-side BINXML for compatibility debugging.
- `PIV_XMLA_ENABLE_RESPONSE_XPRESS=0`: disable response-side XPRESS compression for compatibility debugging.
- `PIV_XMLA_BINARY_ALL=0`: disable Atoti-style binary response transport for compatibility debugging.
- `PIV_XMLA_LOG_TRANSPORT_HEADERS=1`: log negotiated request/response transport details.
- `PIV_XMLA_LOG_DECODED_REQUESTS=1`: log decoded binary XMLA requests for debugging.

Keep compatibility changes covered by `internal/server` tests and at least one
headless Excel refresh probe.
