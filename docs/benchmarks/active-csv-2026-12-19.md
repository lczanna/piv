# Active CSV performance, 19 December 2026

Keeping the imported DuckDB table available for the next five queries
reduced median engine time from **802 ms to 651 ms** on one Windows PC.
The table stayed within the default threshold, with DuckDB reporting
174.2 MiB at the time Piv saved Parquet. The memory path won four of six
pairs. The last two were about 3% slower. The measurements cover a single
synthetic workload and exclude Excel, HTTP, import and the cache write.

## Excel PivotTable timings

Excel 16.0 build 20813 completed four alternating pairs on the same
five-million-row CSV. Both modes use the same build and save Parquet.
The baseline switches to Parquet immediately after saving. The other
mode can keep the imported table. All eight passes validated the
first pivot and all 56 follow-up totals. The seven follow-up actions
together took less time in memory in all four pairs.

| Excel action | Immediate Parquet | Retain table | Change in median time |
| --- | ---: | ---: | ---: |
| First pivot | 895 ms | 907 ms | +1% |
| Add Amount | 203 ms | 168 ms | −17% |
| Add Bucket below Region | 1,613 ms | 1,185 ms | −27% |
| Move Region to filters | 594 ms | 526 ms | −11% |
| Filter to R00 | 380 ms | 343 ms | −10% |
| Clear filter | 272 ms | 270 ms | −1% |
| Repeat filter | 293 ms | 271 ms | −8% |
| Refresh | 178 ms | 174 ms | −3% |
| **Seven follow-up actions** | **3,518 ms** | **2,917 ms** | **−17%** |
| **Including first pivot** | **4,427 ms** | **3,925 ms** | **−11%** |

The totals are medians of the sums within each pass. They exclude
fixed waits, validation and time between actions. Timers used hidden
Excel with asynchronous queries completed. Excel startup, workbook
creation and visible screen rendering are outside these measurements.
The comparison is small, and the first pivot has no consistent benefit.
DuckDB reported 174 to 243 MiB when the four memory passes saved Parquet.

| Pair | First mode | Follow-up on Parquet | Follow-up in memory |
| ---: | --- | ---: | ---: |
| 1 | Parquet | 3,397.8 ms | 2,930.0 ms |
| 2 | Memory | 3,639.0 ms | 3,210.4 ms |
| 3 | Parquet | 3,954.1 ms | 2,903.9 ms |
| 4 | Memory | 3,315.3 ms | 2,581.9 ms |

Adding the second row field was the slowest action in both modes.
The corresponding Piv query returned 5,019 rows to Excel. Median SQL
time fell from 1,081 ms to 536 ms. The complete server execution fell
from 1,152 ms to 578 ms. The remaining time includes other requests,
Excel and automation overhead.

Excel exposed zero page-field items via COM on all eight passes, so
there is no dropdown timing. The independent server check returned
all 13 regions every time. The timed filters used the member's unique
name and verified both the filtered count and amount.
The run identifier is `run-20261219-160632-089`.

## Engine measurements

Each pass opened a fresh copy of the same five-million-row dataset with
an empty Piv cache. The 77.7 MiB CSV contains 200,000 buckets, 13 regions
and a numeric amount. Both paths finished writing Parquet before timing
began. Each pair alternated which mode ran first. Background profiling,
predictive prewarming and result caches were disabled for the timed
queries. Windows file caching stayed enabled. Timings include writing
the native XMLA response to a buffer. All 60 responses matched the
reference bytes for their respective actions.

| Query | Parquet median | In memory median | Time saved |
| --- | ---: | ---: | ---: |
| Sum by region | 79.4 ms | 57.8 ms | 27% |
| Sum by bucket, 1,000 displayed | 216.4 ms | 188.3 ms | 13% |
| Sum by bucket for R00 | 102.6 ms | 75.3 ms | 27% |
| Average by bucket | 238.9 ms | 192.1 ms | 20% |
| Repeat sum by bucket without result caching | 180.8 ms | 144.3 ms | 20% |
| Median time for the five queries together | **802.4 ms** | **651.2 ms** | **19%** |

The last row uses the median of the per-pass totals. The individual
totals in milliseconds make the variation visible.

| Pair | First mode | Parquet | In memory |
| ---: | --- | ---: | ---: |
| 1 | Parquet | 898.2 | 585.3 |
| 2 | Memory | 785.0 | 541.9 |
| 3 | Parquet | 774.4 | 579.3 |
| 4 | Memory | 782.3 | 717.0 |
| 5 | Parquet | 819.7 | 846.6 |
| 6 | Memory | 868.7 | 895.4 |

## When this helps

Piv only retains the table it already built on an eligible CSV cache
miss. Reopening an existing Parquet cache still goes directly to that
file. After the durable write, the default threshold is 256 MiB of
DuckDB-reported memory for this file, with zero temporary disk usage.
This is a one-time decision. Process memory and peak import or query
memory can be higher. Piv allows one table, switches to Parquet after
90 seconds without a foreground request and can release it earlier
under contention. The [environment flags](../development/env-flags.md)
document the other conditions and how to turn retention off.

## Reproduce

From the repository root in PowerShell on a machine eligible for CSV
staging, run the opt-in engine test.

```powershell
$env:PIV_BENCH_CSV_ACTIVE = "1"
go test -buildvcs=false -tags duckdb -count=1 -v -run '^TestCSVActiveTiming$' ./internal/filecube
```

For the separate Excel test, use a regular desktop PowerShell session
with Excel and the MSOLAP provider installed. The default executable is
`var/dist/active/piv.exe`. Use `-ServerExe` to select another DuckDB-enabled
Piv build. The runner creates the synthetic CSV if absent, checks
its contents and uses a fresh service, cache and unsaved workbook for
each pass. It opens one hidden Excel instance for the four alternating
pairs. The first pivot timer starts at the prewarm request, after Excel
and the local service have started. The remaining actions wait for Piv
to confirm its storage mode.

```powershell
& .\lab\first-pivot-review\run-excel-active.ps1 -ServerExe .\var\dist\active\piv.exe
```

The runner times adding a measure, adding a second row field, moving a
field to the filter area, enumerating filter items, applying, clearing
and repeating the filter, and refreshing. Filter enumeration measures
COM access to members. It excludes painting the dropdown. If Excel
exposes fewer than 13 regions to COM, the runner records `unavailable`
for that measurement and applies the filter using the fixture's
known member key. A separate XMLA request checks that expanding All
returns exactly R00 through R12. The runner validates the grand totals
after each change. A failed pass leaves its results available and
does not cancel the remaining passes.

Results and server logs go to `var/benchmarks/active-desktop/run-*/`. Check for
a final `complete` event with `service_only=false` in `results.jsonl`
before drawing conclusions about Excel latency.

Adding `-ServiceOnly -Pairs 1` runs an XMLA correctness check without
Excel. The packaged build returned 5,000,000 rows and 465,000,031 total
amount in both modes. Filtering to R00 returned 384,616 rows and
35,769,195 in both modes. In a separate idle check, the packaged service
received a second request ten seconds after the first. It switched to
Parquet 90.1 seconds after that second request. Both totals matched
before and after the switch.

## Excel filter check

A first run on Excel 16.0 build 20813 stopped after moving Region into
the filter area. The benchmark had assumed that Excel exposed R00 in
the page field's `PivotItems` collection. The existing server log
recorded a member discovery request but did not include its restrictions.
In an independent reproduction, a request for the children of
`[Sales].[Region].[All]` returned only the parent or, with a level
restriction, no rows. The corrected server returned all 13 keys for
both forms of the request. Looking up the parent alone still returned
one row. The incomplete run is excluded from paired timings.
