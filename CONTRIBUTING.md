# Contributing

The Go module at the repository root is the primary development target. Keep
runtime changes in `cmd/`, `internal/`, or `testdata/`; keep build scripts in
`tools/`; keep protocol investigation assets in `lab/`.

Before sending changes, run the checks:

```powershell
go test -buildvcs=false ./...
go test -buildvcs=false -tags duckdb ./...
```

For Excel transport changes, also build the installer, install it, and refresh
a PivotTable in desktop Excel on Windows:

```powershell
.\tools\build_windows_release.ps1 -NoSign
```

Do not commit generated logs, workbooks, local certificates, binaries, or
private data captures.
