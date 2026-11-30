# Engine Comparison: DuckDB 1.1 / 1.5 / 2.0 and Polars 2.2 (2026-11-29)

Question: does upgrading DuckDB, or moving to Polars, make Piv faster?

## Setup

- Machine: i9-13900HX (32 threads), 32 GB RAM, Windows 11, laptop (thermal
  drift is real: sequential runs penalize whichever engine runs last, so the
  DuckDB table below uses interleaved rounds with rotating order).
- Data: deterministic synthetic CSV, 5,000,000 rows x 12 columns, 553 MB.
  Cardinalities: `order_id` 5M, `customer` 200k, `product` 5k, `city` 2k,
  `category` 50, `region` 10, plus a date, two numerics, a boolean, and an
  md5 string.
- Workloads mirror Piv: streamed CSV -> ZSTD Parquet conversion
  (`read_csv_auto(sample_size=204800)`), the metadata stats scan, the
  top-values scan with per-member sums, Data Limit top-1000 ranking with
  `ROW_NUMBER`, per-parent top-100, `GROUPING SETS`, `COUNT(DISTINCT)`, a
  200k-row result fetch through `database/sql`, and a filtered month x city
  aggregate. Queries read the same Parquet file for every DuckDB version.
- DuckDB drivers: `marcboeker/go-duckdb v1.8.5` (DuckDB 1.1.3, what Piv
  ships), `duckdb/duckdb-go/v2 v2.10506.0` (DuckDB 1.5.6),
  `duckdb/duckdb-go/v2 v2.20001.0` (DuckDB 2.0.1, released 2026-11-23).
- Polars: `polars 2.2.0` from Python (`SQLContext` over `scan_parquet`);
  `polars-cli 0.9.0` (latest on PyPI).

## DuckDB versions (median ms, 5 interleaved rounds)

| workload | 1.1.3 (current) | 1.5.6 | 2.0.1 |
| --- | ---: | ---: | ---: |
| CSV -> Parquet | **1,622** | 2,061 | 2,183 |
| metadata stats | 222 | 192 | **167** |
| top values 10k | **248** | 261 | 294 |
| Data Limit top 1000 (SUM) | 208 | 216 | 216 |
| per-parent top 100 | 688 | **404** | 483 |
| grouping sets pivot | 69 | 58 | **43** |
| COUNT DISTINCT by region | **151** | 174 | 169 |
| fetch 200k rows (`database/sql`) | 494 | **216** | 219 |
| filtered month x city | 71 | **62** | 64 |

Splitting conversion into read and write shows the CSV reader itself is
~15-30% slower on 1.5/2.0. `strict_mode=false` does not help.

`SET preserve_insertion_order = false` speeds conversion ~30% on every
version (1.1.3: ~1,380 -> ~980 ms; 1.5.6: ~1,730 -> ~1,270 ms; 2.0.1:
~1,690 -> ~1,350 ms). Piv's cache row order is irrelevant to PivotTables, so
`convertCSVToParquet` now sets it for the conversion (shipped with this
benchmark).

Verdict: an upgrade to the 1.5.x line wins on window-function drilldowns
(-40%), grouping sets, and row fetch (-55%, though Piv's hot path fetches via
Arrow, which this did not measure), but costs ~25% on first-open CSV
conversion. 2.0.1 is a week-old major release with no clear edge over 1.5.6.
If upgrading, target `duckdb-go/v2 v2.10506.0` (import path change, Arrow
needs the `duckdb_arrow` build tag) and gate it on the Excel benchmark matrix.

## Polars 2.2 (median ms, 5 runs)

| workload | Polars 2.2 | DuckDB 1.1.3 | note |
| --- | ---: | ---: | --- |
| CSV -> Parquet, `try_parse_dates=True` | 9,128 | 1,622 | date sniffing on every string column |
| CSV -> Parquet, sample-detected dates | ~830 | 1,622 (~980 unordered) | two-pass: detect on 204,800 rows, stream with overrides |
| metadata stats (lazy API) | 102 | 222 | |
| top values 10k | 92 | 248 | SQL |
| Data Limit top 1000 (SUM) | 113 | 208 | SQL, `ROW_NUMBER() OVER` |
| per-parent top 100 | 207 | 688 | SQL, `PARTITION BY` |
| grouping sets pivot | 39 | 69 | SQL `GROUPING SETS` works |
| COUNT DISTINCT by region | 73 | 151 | SQL |
| fetch 200k rows | 327 | 494 | includes sort + materialize |
| filtered month x city | 29 | 71 | SQL `date_trunc` |

Cross-checked with swapped files (Polars on DuckDB's Parquet, DuckDB on
Polars' Parquet): the 2-3x group-by advantage holds either way.

Polars SQL in 2.2 handled every query shape here (CTEs, window functions,
`GROUPING SETS`, `COUNT(DISTINCT)`). Piv's translator also emits
DuckDB-specific SQL (`read_parquet`, `IS NOT DISTINCT FROM`,
`approx_count_distinct`, `CAST(... AS VARCHAR)`, `NULLS FIRST`), which was
not tested.

`polars-cli 0.9.0` (still the newest release) embeds a mid-2024 engine:
`GROUPING SETS` and `row_number` are rejected, and it exits 0 on query errors.
It is not a viable backend.

## What This Means For Piv

- Warm Excel refreshes are dominated by Excel itself (~200-250 ms floor);
  Piv server time on cached/metadata paths is 4-65 ms. Engine speed matters
  for cold, uncached aggregates and first open.
- Polars is the faster engine for cold group-bys (2-3x) and, with
  sample-based date detection, for CSV conversion. But there are no Go
  bindings: adopting it means a Python sidecar (shipping a Python runtime
  plus Polars) or a Rust C-ABI library (new toolchain), and retargeting the
  SQL translator. That is a project, not an upgrade.
- Cheap win taken now: unordered Parquet writes during conversion (~30%).

Raw outputs and harness: `duckbench/` and `polarsbench/` were kept in the
session scratchpad only; recreate with the method above.
