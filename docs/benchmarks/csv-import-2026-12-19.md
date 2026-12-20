# CSV first pivot and Parquet footer checks, 19 December 2026

## What changed

For eligible CSVs the file dispatcher now parses once into a temporary
DuckDB table. Excel can issue queries against it before Zstandard
compression finishes. After a short idle period, Piv writes that table to
Parquet, verifies the source generation, publishes the file and switches
the complete view in one statement. That test dropped the temporary table
immediately. The [active CSV comparison](active-csv-2026-12-19.md)
covers the subsequent change to the timing of that switch.
The original streaming converter remains available for large files and
machines with smaller memory budgets.

## Paired measurements

The same Windows development PC ran six pairs per file, alternating
which path ran first. Values are medians. Each first open used an empty
Piv cache and included loading the CSV, four field-list responses and
streaming a populated 1,000-item preview of Amount by Bucket. The Region
test opened the same saved Parquet file twice using new dispatchers and
timed the query alone with footer hints off and on. All compared response
bytes matched. Windows file caching remained enabled. These measurements
exclude HTTP, Excel startup and rendering.

| Operation | Streaming / hints off | Staged / hints on | Time saved |
|---|---:|---:|---:|
| First pivot, 120,000 rows, 43,000 buckets | 146.0 ms | 115.0 ms | 21% |
| First pivot, 5 million rows, 200,000 buckets | 586.2 ms | 423.4 ms | 28% |
| Region pivot, 120,000 rows, 13 regions | 31.0 ms | 28.1 ms | 10% |
| Region pivot, 5 million rows, 13 regions | 130.4 ms | 94.8 ms | 27% |

The five-million-row CSV was 81,428,592 bytes. The median cache sizes were
3.69 MB for streaming and 3.64 MB for staging. Timings vary with machine
load. An earlier set of six pairs measured 546.1 and 369.8 ms for the same
first pivot. The timing difference on the smaller Region test is only a
few milliseconds.

## Costs and limits

Staging prioritizes the first usable result. When the test forced the cache
write immediately after the first pivot, total elapsed time through cache
completion rose from 586.2 to 794.4 ms on the large fixture and from 146.3
to 161.8 ms on the smaller one. Normal operation waits for a pause before
writing. If prewarming finishes before Excel requests data, the visible
benefit can be smaller. A separate process-level probe on the large fixture
observed roughly 370–400 MiB peak working set for the streaming query and
524 MiB for the temporary table and query before writing the cache. These
are indicative measurements of the query prototype, not memory limits.

The default staging range is 1–96 MiB with one active snapshot per process.
A DuckDB memory budget below 6 GiB, an explicit memory limit, append mode,
or an unavailable staging slot selects streaming. See the
[configuration notes](../development/env-flags.md) for the two switches.

## Why keep DuckDB and the native footer

The comparison included direct CSV queries, writing concurrently with the
first query, delaying the write, changing row groups, read buffers and
compression levels, and reducing the CSV type sample. Starting a parallel
write immediately competed with the query. The effects of writer tuning
varied by file. A separate 1.8-million-row, 12-column CSV showed a smaller
gain from staging. Reducing the type sample sped up parsing but could
change inferred types. The shipped path retains the 204,800-row sample and
full-file retries. No custom parser was benchmarked.

Piv adds only a source-generation tag to its single-file cache. The native
footer already provides row-group statistics. Piv checks the tag and
row coverage, sums chunk distinct counts conservatively, accounts for
blanks and can tighten integer bounds using min and max. Repeated values
across chunks make the sum an upper bound. It can prove a preview fits,
but never supplies an exact count or an Others value. Missing or untrusted
data falls back to normal queries. Rankings and full statistics remain in
the generation-specific index and payloads so an update needs no rewrite
of the Parquet data.

## Reproduce in PowerShell

Run from the repository root with the project Go cache settings and no
explicit DuckDB memory limit. The opt-in timing test requires a machine
eligible for staging. Predictive prewarming and result caches are disabled
by the test. Fixture generation is outside the timer.

```powershell
$env:PIV_BENCH_CSV_IMPORT = "1"
go test -buildvcs=false -tags duckdb -count=1 -v -run '^TestCSVImportTiming$' ./internal/filecube
```
