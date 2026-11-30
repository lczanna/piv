# First-pivot handoff: results (2026-11-29)

Implements `first-pivot-agent-handoff.md`. Baseline build: `20ccddd`
(`speed-usability-pass`), built from a detached worktree. After build: the
working tree on top of `20ccddd`. Machine: i9-13900HX, 32 GB, Windows 11,
Windows PowerShell 5.1. Fixtures: the kit's deterministic synthetic CSVs and
the first 120,000 records of the local Chicago crimes CSV. Raw outputs:
`lab/first-pivot-review/results/2026-11-29/`.

**Kit fix (affects the brief's Chicago numbers):** on Windows PowerShell 5.1
`run.ps1` passed `-prefix ''` as a separate argument, which 5.1 drops, so
every Chicago probe ran with default flags (field `Bucket`, `-wait=true`) and
the matrix failed waiting for metadata. `run.ps1` now passes `-prefix=` as one
token. `run-engines.ps1` also fails under 5.1 when `uv` writes "Installed N
packages" to stderr; it was run with `-Python <venv> -UseInstalledPolars`.

## Ticket 1: source-version correctness (ship first)

Cause: the cached Parquet copy was reused when its mtime was within 1 s of
the rewritten source (and LRU touches refreshed that mtime), metadata built
from the stale copy was stamped with the new source identity, and execute's
ranking fast path read metadata by path without checking which source it
described.

Fix: a *source generation* (normalized path, size, precise mtime, hash of the
first and last 64 KiB) is computed per open and bound to everything derived:

- Parquet copies are named `<hash>.<generation>.parquet` (serve: beside the
  source, `.piv.<generation>.parquet`); reuse is a name lookup, mtime is only
  an LRU signal; a conversion is published only if the source still has the
  same generation afterwards, else `ErrSourceChanged` and the load retries.
- Metadata records `generation`; reuse requires an exact match; enrichment
  publishes only while the source still has its generation (mutex-guarded),
  so a delayed worker for A cannot overwrite B.
- Execute: `source_generation` on the cube; ranking/depth fast paths reject
  other generations; level-count disk fingerprints and staged in-memory cache
  keys include the generation.
- In-process: entries and in-flight loads are keyed by generation, so a B
  request never waits on (or receives) an A load.

| Kit replacement scenario (first measure / second) | Before (20ccddd) | After |
|---|---|---|
| Immediate rewrite, first response | 1,000 A leaves, 50,000 / -560 | 1,000 B leaves, 50,008 / -735, digests = clean B |
| Immediate rewrite, fresh-process reopen | 1,000 A leaves, 50,000 / -560 | = clean B |
| Delayed rewrite, first response | 1,000 A leaves, 50,008 / -735 | = clean B |
| Delayed rewrite, reopen | = clean B | = clean B |

Ordered and membership digests on the first response equal the clean-cache B
run (`6323007340…`/`ef30a1afa3…` Row Count, `971c0c00f9…`/`b2a845fe11…`
Amount). Deterministic Go tests (`replacement_duckdb_test.go`): immediate and
out-of-tolerance rewrites with sync and deferred enrichment, same service,
fresh process and restart; same size with new mtime; same size *and*
preserved mtime; replacement while A's enrichment is paused behind a test
hook (B served correctly, A never published); prewarm plus six concurrent
requests; direct Parquet replacement. Residual case (documented in
`env-flags.md`): an in-place rewrite preserving size, mtime and both 64 KiB
ends is not detected.

## Ticket 2: foreground metadata deferral

Default policy (no explicit env): defer enrichment at >= 250,000 rows, or at
>= 10,000 rows when a field's approximate cardinality exceeds the Data Limit
cap and >= 2 numeric columns are eligible for ranked sums. Decided from the
basic stats scan only. `PIV_FILE_METADATA_DEFER_MIN_ROWS`, when set, is an
explicit override (`0` never defers); `PIV_FILE_METADATA_DEFER=0` disables.
Background builds run one at a time.

Cold first pivot, default policy, 3 fresh processes per build, alternating
order (`default-policy-cold-open.jsonl`):

| Fixture | Before | After | Recovered | Execute portion after |
|---|---:|---:|---:|---:|
| small (1k rows) | 139 | 135 | 4 ms | 39 |
| 10k rows / 5k buckets | 294 | 132 | 162 ms (55%) | 14 |
| 50k / 16 buckets | 179 | 196 | -17 ms | 35 |
| 50k / 25k buckets | 433 | 175 | 258 ms (60%) | 21 |
| Chicago 120k, Case Number | 5,137 | **394** | 4,743 ms (**92%**) | 33 |

Target "recover >= 60% of Chicago cold first pivot" met. The 50k
low-cardinality file is 17 ms slower (below the brief's 30 ms investigation
gate, consistent across rounds); likely the synchronous write of per-field
ranking payloads. Result digests are identical across builds for every
fixture and measure.

## Ticket 3: warm opens read a small index

Metadata v4 is a compact index (`<hash>.metadata.json`: schema, stats,
cardinalities, rollups, generation, ranking file names) plus one immutable,
generation-named payload per ranking (`*.c<i>.count.rank.json`,
`*.c<i>.sum<j>.rank.json`), written before the index. Opening reads the
index only; a query loads only its field's ranking through a shared
generation-checked reader (`internal/metastore`, which breaks the
filecube/execute import cycle); a missing/corrupt/other-generation payload
falls back to SQL. Count-ranked payloads keep per-member sums only for the
first 2,001 entries. Old v3 caches are rebuilt.

Chicago 120k warm reopen, same Parquet, 3 fresh processes
(`kit-*.jsonl`, `disk/*`):

| Cache variant | Discover | First pivot (Row Count) | Ward execute |
|---|---:|---:|---:|
| Before: full indented JSON (100,153,803 B) | 892 ms | 1,696 ms | 7 ms |
| Before: stats-only copy (4,489 B) | 64 ms | 85 ms | 23 ms |
| **After: default layout (35,455 B index)** | **66 ms** | **80 ms** | 9 ms |

Target "< 300 ms warm first pivot" met with full rankings available. Cold
Chicago with forced synchronous enrichment: 4,230 -> 2,950 ms. Tests: index
has no inline rankings; deleting all payloads still returns correct results;
other-generation/corrupt/missing payloads rejected; legacy v3 metadata and a
leftover `.tmp` from an interrupted write are ignored.

## Experiment: smaller column window (opt-in)

> **Correction (later the same day).** The Excel timings in this section
> included the benchmark's validation step, which read the last body row
> through COM one cell per visible column. With validation timed separately
> (`timing_scope=refresh_and_async_wait_excluding_validation`), the waited
> refresh on the same layout is 148/167 ms for 1,002 columns versus 127/141 ms
> for 252 columns: about 24 ms (~15%) saved, not 55-70%. Validation alone took
> 2.6-2.9 s versus 0.72-0.75 s. Raw: `results/2026-11-29/workbook/wide-*.json`.
> Keep the column window opt-in.

`PIV_DATA_LIMIT_VISIBLE_COLUMNS` (default off) caps the column axis of
cross-axis layouts while Data Limit is on its default page; explicit Top N /
Full data selections win. Excel sends every single-axis pivot `ON COLUMNS`,
so single-axis queries always keep the row limit (a first version capped a
row-only pivot to 252 rows in Excel; fixed and covered by a test).
Limitation: without depth metadata the generic layout still caps one axis.

Waited real Excel refresh (SX+XPRESS `binary_all`), Chicago 120k,
`Arrest` rows x `Case Number` columns, Row Count, 1 warm-up + 3 passes:

| Session | Window | Columns | Median Excel ms |
|---|---|---:|---:|
| 1 (2 rounds) | default 1,000 | 1,002 | ~4,960 |
| 1 | 250 | 252 | ~1,490 (-70%) |
| 1 | 100 | 102 | ~740 (-85%) |
| 1 | 100 + explicit Top 1000 | 1,002 | ~5,270 (precedence holds) |
| 2 (after fix) | default | 1,002 | 1,913 |
| 2 | 250 | 252 | 856 (-55%) |
| 2 | row-only `Case Number`, default vs 250 | 1,002 rows both | 234 vs 196 |

Server time was 5-31 ms in every case. Gate (>= 30% less wall time, stable
row pivots) passes. Recommendation: keep opt-in for now and consider 250 as
a default for cross-axis columns as a product decision; Full data was not run
in Excel (118,958 columns exceed Excel's 16,384-column limit).

**Pre-existing defect found (also on 20ccddd):** capped cross-axis layouts
return no cells for the grand-total row (ordinals start at the first non-All
row), so Excel's Grand Total row is blank. Fixed afterwards: cross-axis
sources now fill the grand-total cells (`fillGrandTotals`), asserted on cell
ordinal 0 in `column_window_duckdb_test.go`; a capped Chicago pivot matched
the source across all 3,006 cell positions.

## Experiment: Polars 2.2

Parity on the kit corpus is unchanged from the brief: 16 of 21 unmodified
queries equal, 3 differ, 2 fail; the adapted SUM-ranked query matches all
12,006 rows. Resident-engine latency (1M rows): filtered SUM 4.7 -> 3.3 ms,
grouping sets 12.8 -> 7.6, ranked top-1000 34.9 -> 15.3, per-parent top-100
73.0 -> 27.3 ms.

Against the improved baseline the Chicago cold first pivot is 394 ms, of
which Execute (SQL + render) is 33 ms; synthetic first executes are
14-39 ms. Even free SQL saves <= 8-10%, below the brief's 25% go threshold
on SQL-heavy layouts. **Decision: no-go for the Polars prototype now.** The
opt-in Polars Execute path was not built because this upper bound already
fails the gate; revisit only for uncached filtered top-N on much larger
sources, where Execute dominates.

## Excel checks that actually ran

- Waited COM refresh matrix above (column windows, explicit Top 1000,
  row-only control), two sessions, binary built from the tested tree.
- `tools/product_smoke.py` against the release exe earlier the same day
  (before tickets 1-3), plus the waited refresh in
  `excel-column-window-v2` with the final code.
- Not run: Full data in Excel; a clean-machine installer pass; Excel runs of
  the replacement scenarios (covered by the dispatcher probe and Go tests).

## Also fixed

- Data race in `model.CubeConfig.initIndexes` (lazy maps built without
  synchronization), found by `-race` with the new concurrent test.

## Workbook speed improvements (continued from the workbook handoff)

**Field-list types from the file schema.** Discovery resolves column types
from the published metadata snapshot of the current source generation
(`sql.ColumnTypeResolver`: found / missing-in-complete-schema / unavailable ->
catalog fallback, exact case-sensitive names). Wide fixture: catalog type
lookups 452 -> 0, the four discovery bodies byte-identical, first populated
pivot identical (`schema_types_duckdb_test.go`). Five alternating pairs on
the desktop: four discoveries 716 -> 33 ms; discovery plus first populated
pivot 444 -> 65 ms.

**Move 37 (`PIV_WORKBOOK_AGGREGATE`, default off).** Learns the dimensions,
measures and slicer fields a workbook session uses, builds one exact
aggregate (row count, non-null counts, sums, min, max; AVG from sum/count)
for a recurring low-cardinality combination, routes covered layouts to it,
and sends distinct counts, uncovered fields and high-cardinality drills to
the facts. Held-out replay (`workbook_replay_duckdb_test.go`: trains on the
first three interactions, then replays seven unseen ones including a new
slicer value, reordered axes, a distinct count and a high-cardinality drill;
every result compared with the fact path), 2,000,000 rows, five runs:

| | Facts only | Aggregate on |
|---|---:|---:|
| Whole replay incl. build and misses, median | 431 ms | 225 ms |
| Held-out p50 | 35.6 ms | 9.0 ms |
| Aggregate build | - | 17-25 ms (399 groups) |
| Hits / misses | - | 5 / 5 |

Server-side only; no waited Excel refresh of the aggregate path ran.
Recommendation: keep it default-off for the first public release. It wins
on this synthetic held-out sequence, but it has not been measured on real
workbooks, on wide or rarely revisited workbooks, or in Excel.
Raw: `results/2026-11-29/workbook/move37-heldout-2m.log`.
