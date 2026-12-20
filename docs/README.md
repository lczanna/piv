# Documentation

The benchmark notes were measured with local Excel automation scripts that are
not part of this repository; the commands and result folders they mention are
kept for the record.

- `architecture/code-map.md`: fast orientation for code changes.
- `architecture/project-structure.md`: directory ownership and naming rules.
- `transport/binary-xml-transport.md`: BINXML and XPRESS transport notes.
- [Desktop drill timings](benchmarks/excel-drill-2026-12-20.md) break down
  Excel's field change, metadata calls, SQL and response processing.
- [Excel drill-down](benchmarks/drill-down-2026-12-19.md) compares
  query plans, preview sizes and the time spent outside the main request.
- [Active CSV performance](benchmarks/active-csv-2026-12-19.md) compares
  serving later pivots from DuckDB memory and from the saved Parquet file.
- [CSV import and Parquet footer checks](benchmarks/csv-import-2026-12-19.md)
  measure first-pivot latency, cache completion time and memory use.
- [Single-file performance checks](benchmarks/mvp-2026-12.md) cover
  first-pivot and repeated-workbook timings and how to reproduce them.
- `benchmarks/engine-comparison-2026-11.md`: DuckDB 1.1/1.5/2.0 and Polars 2.2
  on a Piv-shaped workload, and what it means for upgrades.
- `benchmarks/excel-speed-suite.md`: Excel COM speed matrix for transport,
  data-shape, and PivotTable layout comparisons.
- `development/go-cli.md`: Go CLI build/run flags.
- `product-v1.md`: Windows v1 product flow, release artifacts, installer
  behavior, and release gate.
- `development/duckdb-runtime.md`: DuckDB runtime notes.
- `development/env-flags.md`: environment flag compatibility.
- `benchmarks/excel-baseline-2026-04-25.json`: Excel COM baseline summary.
