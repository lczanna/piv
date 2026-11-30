# TODO

Product behavior, runtime layout, and release-gate details live in
`docs/product-v1.md`; transport internals in
`docs/transport/binary-xml-transport.md`; measured numbers and probe
methodology in `docs/benchmarks/excel-speed-suite.md`; flags in
`docs/development/env-flags.md`. This file tracks only open work.

## Before Public Release

1. Run the release gates on a clean Windows machine (this repo's machine has
   Developer Mode and cached toolchains that can mask setup issues):
   - `go test -buildvcs=false ./...` and `go test -buildvcs=false -tags duckdb ./...`
   - `uv run --python 3.11 --extra dev python tools\product_smoke.py --exe .\var\dist\piv.exe --csv .\testdata\sample_sales.csv`
   - `.\tools\installer_smoke.ps1` after installing `var\dist\piv-setup.exe`
   - Manual installer checks: GUI setup without a console window,
     Reinstall/Uninstall/Cancel on an existing install, Explorer verbs, tray
     behavior, uninstall cleanup.
2. Obtain a CA-issued code-signing certificate. The pipeline is in place —
   `tools/build_windows_release.ps1` signs `piv.exe`, `piv-setup.exe`, and the
   sparse `piv-shell.msix` (patching its `Publisher` to the certificate
   subject) from `PIV_SIGN_PFX`/`PIV_SIGN_CERT_SHA1`, and
   `tools/new_dev_signing_cert.ps1` covers local testing — but only a trusted
   certificate makes the Windows 11 context-menu package and SmartScreen
   reputation work on end-user machines.
3. Validate non-additive measures under `Data Limit` in Excel COM probes:
   unit coverage verifies the hidden-window SQL for `AVG`; run probes for
   `AVG`, `MIN`, `MAX`, and `distinctcount` across row and column drilldowns
   on a wide real-world dataset.
4. Public repo metadata: review license/copyright owner, add screenshots or a
   demo GIF once the signed installer exists.

## Workbook speed improvements

Both items shipped (field-list types from the file schema; Move 37 behind
`PIV_WORKBOOK_AGGREGATE`, default off). Results:
`docs/benchmarks/first-pivot-results-2026-11.md`. Open: measure Move 37 on
real workbooks and in a waited Excel refresh before considering it as a
default.

## Engine Projects (largest first-load and uncapped wins remaining)

1. Extend persisted top-N windows beyond the single-level case. File metadata
   now stores COUNT- and SUM-ranked top values (with per-member sums for up
   to 8 numeric columns) for capped fields, so unfiltered one-level
   `Row Count`/`Sum of X` previews skip the source scan. Still cold:
   filtered previews, AVG/MIN/MAX-first layouts, multi-level drilldowns, and
   cross-axis value payloads (persisted rollup tables would cover these).
2. Reduce repeated hierarchical axis payload for uncapped full-data responses
   (~299 MB uncompressed BINXML for 733k visible tuples because XMLA repeats
   parent members per tuple). Session-local compact member unique names are
   Excel-compatible but cost more CPU than they save
   (`PIV_XMLA_COMPACT_MEMBER_UNAMES*`, off by default); a cheaper
   representation is needed.
3. A virtualized detail explorer (Office add-in or sidecar grid) for genuinely
   huge uncapped result sets; built-in PivotTables render every visible row,
   so 700k+ rows can never feel instant through the XMLA path alone.
4. DuckDB chunk producer feeding byte-weighted BINXML tile tasks, and per-tile
   string pre-encoding for axis/member strings (constant, dictionary,
   low-cardinality, high-cardinality classes).

5. First-pivot follow-ups (2026-11-29 handoff): derive count- and
   SUM-ranked orderings from one shared grouped relation; build missing
   rankings on demand for the queried field only; let background
   enrichment yield to foreground queries instead of only serializing
   builds; and make the opt-in `PIV_DATA_LIMIT_VISIBLE_COLUMNS` window
   independent of the row cap in the generic (no-metadata) layout path.

## Refactor Roadmap (remaining)

1. Unify the three cell evaluators (exact-context, prefix-aggregate, layout
   rollup) behind one evaluator with an explicit source-shape contract; their
   silent disagreement about subtotal tuples caused the 2026-06-12 capped
   cross-axis bugs, and the guards added then would become unrepresentable.
2. Make the prelimited-source contract explicit: a small source-shape
   descriptor on `renderResultSource` ("grouped by which aliases") to replace
   the scattered is-this-source-mine boolean guards in
   `buildAxisTuplesWithEarlyVisibleLimit`, the staged builders, and the
   leaf-payload prelimit.

## Retire Python Deliberately

Keep the Python tests and helper scripts while they catch real parity or
release issues; move Python implementation docs into a legacy/reference
section before deleting obsolete server code.
