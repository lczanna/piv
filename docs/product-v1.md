# Piv v1 Product Notes

## What Ships

Piv v1 is a Windows background tray app for local CSV and Parquet files.

User flow:

1. User installs `piv-setup.exe`.
2. Setup runs as a GUI-subsystem Windows installer, with standard Task Dialog
   screens explaining the install location, Explorer right-click registration,
   startup registration, tray startup, and local-only security model.
3. Setup copies its GUI app binary to `%LOCALAPPDATA%\Programs\Piv\piv.exe`.
4. Setup registers startup for `piv tray` through Task Scheduler, falling back
   to the current-user Run key if Task Scheduler is denied by Windows policy.
5. Setup registers Explorer integration for `.csv`, `.parquet`, and `.pq`. On
   Windows 11 it registers a sparse package (`Piv.Shell`) whose
   `IExplorerCommand` DLL (`PivShellExt.dll`, source `shellext/pivshellext.c`)
   puts `Analyze in Excel with Piv` directly in the modern right-click menu.
   Unsigned registration needs Developer Mode; without it (or on Windows 10)
   setup falls back to the classic registry verb, which Windows 11 shows under
   `Show more options`. Shipping the direct menu entry to machines without
   Developer Mode requires signing the sparse package at release time.
6. Setup starts the tray and verifies the launched process through `/health`
   before showing the success dialog.
7. User right-clicks a file and chooses `Analyze in Excel with Piv`.
8. Piv starts the local tray service if needed, writes a temporary ODC whose `Cube=` and `CommandText` are the absolute file path, then launches `EXCEL.EXE /x <odc>` so Excel opens it in a visible new instance without depending on the `.odc` shell association Right before launching Excel it POSTs the path to the service's local `/prewarm` endpoint, so CSV conversion, metadata, and model inference run while Excel starts; Excel's first request joins that in-flight load (concurrent loads of one file are de-duplicated). The tray tooltip shows conversion progress (elapsed time and Parquet bytes written), and files of 200 MB or more get a heads-up notification that the first open takes a little while.
9. Excel connects to `http://127.0.0.1:19840/xmla`.
10. Piv extracts the path from Excel's XMLA request, loads the file lazily through DuckDB, writes/reuses durable file metadata beside the cache, and returns an XMLA cellset. CSV sources stream straight into the Parquet cache (`COPY (read_csv_auto(...)) TO ... (FORMAT PARQUET)` through a temp-file rename), so first open never copies the CSV, converts with bounded memory even when the file is larger than RAM, and cannot leave a partial cache entry behind.

The workbook stores only the connection. Data stays on disk.
Piv enables the compressed BINXML SX+XPRESS transport by default so large
PivotTable cellsets do not fall back to slow text XML responses.
File metadata and repeated Discover/schema response bodies are cached locally
to keep field-list, filter, and capped-preview interactions steady after the
first load. The same metadata path is used by the tray and by `piv serve`
benchmark runs, so development Excel probes exercise the installed-product
behavior.

For high-cardinality fields, Piv exposes a synthetic `Data Limit` filter. It
behaves like a normal OLAP page field: Excel defaults to the hierarchy `All`
member, and Piv interprets that default as the safe `Top 1000` preview. So the
filter cell does not misleadingly read `All` while a capped preview is shown,
the All member's display caption is `Default (Top 1000)` (it follows
`PIV_DATA_LIMIT_VISIBLE_ROWS`, and stays `All` when the cap is disabled); the
member unique name remains `[Data Limit].[Data Limit].[All]`, so saved
workbooks and drill state are unaffected. Expanding the field exposes
`Top 1000`, `Top 2000`, `Top 5000`, `Top 10000`, and `Full data`. The filter
members are synthetic and constant-time; opening or changing the filter does
not scan source columns. The selected top-N window is
applied per displayed parent at each hierarchy depth, so a layout such as
`Case Number -> Block` still shows Block detail for the displayed Case Numbers
instead of suppressing the lower level globally. Nested levels are also bounded
by a visible-tuple budget so a high-cardinality first level cannot multiply into
an unexpectedly huge second-level result.

During file load, Piv stores row counts, cardinality estimates, null/min/max
stats, common rollups, and top-value lists beside the cache. Unfiltered
count-only `Data Limit` previews can answer the first visible window directly
from that metadata; other previews still fall back to DuckDB SQL when the
requested measures or filters need a real aggregate.

The inferred Excel model has one source-table field group containing all visible
file columns, plus a separate synthetic `Data Limit` group. Numeric columns are
available both as normal fields and as measures; when a numeric column is placed
in Values, Piv exposes it as a `SUM` measure by default. Nullable numeric SUMs
stay null-preserving across layouts: if every source value in a group is null,
the PivotTable cell is blank whether the user has only rows or also adds another
field such as `Year` to columns.

Because Excel cannot switch an OLAP measure between Sum and Average in Value
Field Settings, inference also emits `Average of X`, `Min of X`, and `Max of X`
for each numeric column, grouped in the `Average`, `Minimum`, and `Maximum`
display folders of the field list. Identifier-like numeric columns
(`id`, `*_id`, `*_number`, `*_no`, ...) and code columns (`year`, `zip`,
`postal_code`) get a `Distinct <column>` measure in the `Distinct Count`
folder instead of a SUM; they stay available as row/column fields.

User settings live in `%LOCALAPPDATA%\Piv\config.ini`, opened from the tray's
`Settings...` item (created with commented defaults on first use). It covers
the default Data Limit rows, cache folder and size cap, and DuckDB memory,
thread, and spill-folder limits; see `docs/development/env-flags.md`.

## Supported Platform

- Windows 10 or newer.
- Desktop Microsoft Excel with MSOLAP/OLE DB PivotTable support.
- Local files only.
- CSV and Parquet only for v1.

## Build Release Artifacts

```powershell
.\tools\build_windows_release.ps1
```

The script expects Go, the DuckDB CGO toolchain, and `windres.exe` from
LLVM-MinGW or MSYS2.

Outputs:

- `var\dist\piv.exe`
- `var\dist\piv-setup.exe`

`piv-setup.exe` is built as a Windows GUI executable with the Piv icon and Windows common-controls manifest embedded. Running it with no arguments installs Piv for the current Windows user without opening a console window. If Piv is already installed, setup shows a standard dialog with Reinstall, Uninstall, and Cancel choices. `var\dist\piv.exe` remains console-friendly for development and smoke tests.

Optional signing:

```powershell
$env:PIV_SIGN_CERT_SHA1 = "<cert thumbprint>"
.\tools\build_windows_release.ps1
```

or:

```powershell
$env:PIV_SIGN_PFX = "C:\path\to\cert.pfx"
$env:PIV_SIGN_PFX_PASSWORD = "<password>"
.\tools\build_windows_release.ps1
```

If no signing certificate is configured, the script still builds local release artifacts and prints a warning.

## Install And Uninstall

Install:

```powershell
.\var\dist\piv-setup.exe
```

The installer does not require administrator rights. It writes under `%LOCALAPPDATA%` and `HKCU`. Uninstall is available from the tray right-click menu as `Uninstall Piv...` or from:

```powershell
%LOCALAPPDATA%\Programs\Piv\piv.exe uninstall
```

Uninstall removes the Task Scheduler entry, the Run-key fallback, all Piv
Explorer right-click verbs for CSV/Parquet extensions, the installed tray icon,
and the installed binary.

The tray uses the generated Piv icon. Left-click or right-click the tray icon to
open logs, copy status, uninstall, or quit Piv. If Windows hides the icon, it is
available from the tray overflow menu.

## Security

Piv is local-only:

- The default endpoint is `http://127.0.0.1:19840/xmla`.
- Setup, tray, open, and serve commands reject non-loopback hosts.
- The HTTP server refuses to listen on non-loopback addresses.
- The HTTP server rejects non-local remote clients and browser cross-site
  `Origin`/Fetch metadata headers. CORS is only reflected for same-origin
  loopback requests.
- No authentication is exposed because the service is intentionally reachable
  only from the same machine/user session.

## Runtime Files

- Installed binary: `%LOCALAPPDATA%\Programs\Piv\piv.exe`
- Tray/context-menu icon: `%LOCALAPPDATA%\Piv\piv.ico`
- Logs: `%LOCALAPPDATA%\Piv\logs\piv.log`
- CSV Parquet cache: `%LOCALAPPDATA%\Piv\cache` (override with `PIV_CACHE_DIR`).
  It sits outside `%TEMP%` so Storage Sense does not wipe it, and is capped at
  10 GiB (`PIV_CACHE_MAX_GB`, `0` = unlimited) by evicting the least recently
  opened sources; files that are currently loaded are never evicted.
- File metadata cache: `%LOCALAPPDATA%\Piv\cache\*.metadata.json`
- Data Limit level-count cache: `%LOCALAPPDATA%\Piv\cache\*.metadata.json.levelcounts.json` or `%LOCALAPPDATA%\Piv\cache\*.levelcounts.json`
- Temporary ODC files: `%TEMP%\piv\odc`

## Release Gate

Run before publishing:

```powershell
go test -buildvcs=false ./...
go test -buildvcs=false -tags duckdb ./...
uv run --python 3.11 --extra dev python tools\product_smoke.py --exe .\var\dist\piv.exe --csv .\testdata\sample_sales.csv
.\tools\installer_smoke.ps1
```

Manual checks:

- `piv-setup.exe` installs without admin rights and does not show a console window.
- Task Scheduler contains the `Piv` login task, or the current-user Run key
  contains the `Piv` fallback.
- Explorer shows `Analyze in Excel with Piv` for `.csv`, `.parquet`, and `.pq`, and launching it opens Excel from a generated ODC.
- Tray menu shows the loaded file after Excel connects.
- `Open Logs`, `Copy Status`, `Uninstall Piv...`, and `Quit Piv` work from the tray menu.
- Excel workbook save/reopen refreshes through the same file-backed connection.
