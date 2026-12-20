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

## Follow-up on 20 December 2026

The current capped drill uses per-parent `arg_min` and ranks only the
short lists. The November window results do not predict its speed.
The [Excel drill fixture](excel-drill-2026-12-20.md) has 5 million rows,
13 regions, 200,000 bucket keys and 2.6 million distinct pairs. Piv
still embeds 1.1.3 via `marcboeker/go-duckdb v1.8.5`. The comparison used
the two v2 Go drivers above in separate builds, checking `version()` at
runtime. The standalone DuckDB command on PATH has no role in Piv.

Median milliseconds on this Windows machine with 32 threads

| Task | 1.1.3 | 1.5.6 | 2.0.1 LTS |
| --- | ---: | ---: | ---: |
| Read CSV into a resident table | 133 | 244 | 246 |
| Count and sum by region | 8.6 | 10.1 | 10.7 |
| Group pairs and reduce to a checksum | 91.4 | 87.9 | 79.4 |
| Full ranked child SQL | 128.9 | 139.6 | 139.2 |
| Top 1,000 buckets filtered to one region | 18.4 | 13.4 | 14.0 |

Three rounds rotated which engine went first. Each fresh process loaded
the CSV once with `read_csv_auto(sample_size=204800)` and insertion order
preservation off, then reset that option. Query order rotated after a
warm-up with three measured runs per process, nine per version. Times
stop when the Go driver returns a materialized result. They exclude
scanning into Go values, Arrow, XMLA and Excel. The load excludes
writing Parquet. Compare within a row. The checksum is a separate query.

The child SQL grouped by region and bucket with count and sum, kept 385
children per region by count descending then bucket ascending, and
returned the rank and full group size. All engines matched on all six
columns of all 5,005 rows, including the first hidden key per region.
The full-query times overlap across rounds. Neither newer version
consistently sped up this drill, and both took longer on this CSV.
Revisit 2.0 LTS for maintenance, with a separate check of the Arrow
build, conversion, type inference and desktop workbook compatibility.
See the [DuckDB release calendar](https://duckdb.org/release_calendar).

## Why CSV loading changed

On 20 December we repeated the comparison with the same three-column
5M-row file, varying one import setting at a time. These medians are
from a separate 5-round session on the same laptop. Compare variants
within this table because absolute times varied between sessions.

| Operation, milliseconds | 1.1.3 | 2.0.1 |
| --- | ---: | ---: |
| Piv import with 204,800 sampled rows | 175 | 404 |
| Read schema only with LIMIT 0 | 68 | 302 |
| Sniff CSV once | 71 | 136 |
| Import with known double quote and escape | 151 | 215 |
| Import with explicit schema and dialect | 130 | 150 |

On this file, schema detection explains most of the difference. The
driver prepares a query even without parameters. The newer engines
repeat expensive file binding on execution. DuckDB's multi-file reader
disables statement caching. A file can change between separate calls.
The [standalone reproducer](../../lab/first-pivot-review/duckdb-csv-repro.md)
compares the Go driver, the direct binding and two executions of the
same explicitly prepared statement. Its data is generated locally.
The report and timings are in
[duckdb-go #274](https://github.com/duckdb/duckdb-go/issues/274).

In a separate five-round test of DuckDB 2.0.1 with the 5M rows, a direct
native call took 160 ms and a prepared statement took 229 ms. With an
explicit schema they took 85 and 103 ms. Hard-coding quote rules is
unsafe for arbitrary input. The comparison isolates detection overhead.

### Correctness and migration

The full DuckDB-tagged Go suite passed with an isolated Go module and
source overlay using `duckdb-go/v2 v2.20001.0` and `duckdb_arrow`.
No switch was made to the production dependency. Test a release build
and actual Excel before changing the distributed engine.

All three versions reproduced [DuckDB #25824](https://github.com/duckdb/duckdb/issues/25824).
In separate 500,001-row CSVs, the first 325,000 data rows contained
`21`. With the 204,800-row sample, a later `17.64` became `18`, and
`00017` became `17`. Both read successfully, bypassing the existing
conversion-error retry. Full sampling preserved both. A late `USD`
raised an error as expected. For these examples, reading inferred
integers as text, checking a round trip through BIGINT and retrying a
full sniff on mismatch matched full inference row-for-row on both
1.1.3 and 2.0.1. This was a diagnostic prototype on known input shapes.
It does not cover every date, numeric type, CSV dialect or append case.

As of 20 December, [the proposed upstream warning](https://github.com/duckdb-bot/duckdb/pull/32)
is a draft in a fork. By default the proposal still returns the converted
values. A warning alone would leave Piv's conversion-error retry inactive.

DuckDB 2.0.1 accepted a Latin-1 test using the encoding option that
1.1.3 rejected. The stock 2.0.1 build rejected an explicit Shift-JIS
encoding. The default reader also rejected an example with mixed LF
and CRLF endings that 1.1.3 read. Include those inputs and already
generated Parquet caches in the next migration check.
