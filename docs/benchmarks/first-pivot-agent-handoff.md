# Piv performance implementation brief

**Assignment for one implementation agent · 29 November 2026**

Work in the existing Go Piv repository. Start with source-cache correctness, then improve cold open and warm reopen. Keep DuckDB as the shipping engine for these changes. Evaluate Polars 2.2 in a separately measurable backend experiment after establishing the improved DuckDB baseline. Deliver code, regression tests, raw before/after timings and a decision for each experiment. The baseline checkout reached `speed-usability-pass` at `20ccddd` during this investigation. The working tree was active. Inspect the current diff and retain concurrent work. Use the measurements and symptoms below to confirm which changes are still needed.

**First ticket:** Replace a CSV behind a saved connection, then immediately ask for the top 1,000 members. On the tested code Piv can return 1,000 labels from the previous file. Fix this before enabling background metadata enrichment on more files.

## 1. Evidence and what each measurement means

The benchmark runs through the tray/file-backed dispatcher's public methods. A fresh process discovers measures, prepares a Native Execute, and writes the complete binary response into a buffer. The first-pivot timer ends there. BINXML decoding and validation happen afterward. It excludes Excel launch, HTTP, XPRESS and Excel rendering. “Cold” means an empty Piv cache, with normal OS file caching. “Reopen” means a fresh process and an existing on-disk cache. A second SUM query in the same process verifies another ranking. Only the first measure has a cumulative open-to-response time.

The probe hashes the ordered sequence of member unique names, captions and cell values, including missing cells, the total and Others. A second digest ignores order. This detects a wrong set of members even when the grand total looks plausible. It does not compare every cell property or every multi-axis layout. The synthetic generator includes ties, negative values and groups whose Amount is entirely NULL.

### First open and workload shape

Median milliseconds from three fresh processes per mode in the final synthetic matrix. The two runs per mode in the earlier Chicago comparison are shown as ranges.

| Source and queried field | Synchronous enrichment | Background enrichment | Time recovered |
|---|---:|---:|---:|
| 1,000 rows, 700 buckets | 164 ms | 158 ms | 6 ms |
| 10,000 rows, 5,000 buckets | 358 ms | 177 ms | 181 ms |
| 50,000 rows, 16 buckets | 241 ms | 222 ms | 19 ms |
| 50,000 rows, 25,000 buckets | 504 ms | 192 ms | 312 ms |
| First 120,000 Chicago CSV records, Case Number, earlier test | 4.49–4.52 s | 0.52–0.56 s | About 4 s |

Identical synthetic inputs gave identical ordered results for Row Count and Amount across both modes and all three rounds. The 50,000-row pair is the reason to use field cardinality in the default policy. Three runs are enough to prioritize the large wins. Treat differences around 6–20 ms as inconclusive.

### Cached reopen and how much metadata to load

The final matrix used the same 120,000 Chicago records and Parquet data for every variant. Each run executed Row Count by Case Number, then Ward by Case Number. Medians from three fresh processes per variant follow.

| Metadata available at open | Metadata bytes | Measures discovered | First Row Count response |
|---|---:|---:|---:|
| Existing indented JSON, all rankings | 100,154,929 | 911 ms | 1,772 ms |
| Compact JSON, all rankings | 52,214,051 | 753 ms | 1,417 ms |
| Compact JSON, rankings for Case Number only | 4,694,099 | 134 ms | 202 ms |
| Compact basic stats, all ranking lists and rollups omitted | 4,549 | 67 ms | **91 ms** |

These were edits to disposable *copies* of an already enriched cache. The smallest copy retained per-column stats and exact cardinalities. The engine could query Parquet for missing rankings. The two measures had the same ordered result hashes across all four variants. The 91 ms result establishes the benefit of avoiding eager JSON decoding for this shape. It does not establish that deleting rankings universally is a good default. In the earlier matrix the compact-only result was about 1.36 s, consistent with the direction above.

### Two distinct stale-data failures

The test starts with 50,000 rows, 12,500 bucket keys starting with A and an Amount grand total of −560. It rewrites the same path with 50,008 rows, all keys starting with B and an Amount grand total of −735. A clean-cache query on the new file is the reference.

| Replacement scenario | First response after replacement | Following fresh process |
|---|---|---|
| Rewrite immediately after generating cache A | All 1,000 visible leaves were A. Grand count 50,000 and Amount −560. | Still returned A and both old totals even after a metadata file for the new source timestamp was present. |
| Wait 1.8 s, then rewrite | Grand count 50,008 and Amount −735 were current. **All 1,000 visible leaves were still A.** | Returned B and matched the clean-cache reference. |

Inspection in the immediate-rewrite experiment found metadata labeled with the replacement source size but containing the old row count and A members. The Parquet copy in that cache also differed in size from the clean copy. The current Parquet freshness check accepts any nonempty cached file with an mtime later than source mtime minus one second. Cache access also touches mtimes. In the delayed case the new totals plus old members expose a second problem even after reconversion. The execute package opens metadata by path and caches it by metadata-file size and mtime. Both problems need a regression test. Check data values as well as timestamps.

## 2. Ship the cache correctness fix first

**Primary code:** `internal/filecube/dispatcher.go` (`dispatcherForPath`, `loadEntry`, `ensureCSVParquetCache`, `convertCSVToParquet`, `cacheFresh`), `internal/filecube/cache.go`, `internal/filecube/metadata.go`, `cmd/piv/serve_duckdb.go`, and `internal/xmla/execute/data_limit_caches.go`. Trace `cubeSourceSignature`, `stagedMetadataFingerprint`, `readStagedFileMetadata`, the staged aggregate caches and per-file execute response cache. The tray and single-file serve entry points construct cube source metadata separately.

1. **Define a source generation once per open.** At minimum use the normalized source path, byte size and precise source modification time. Persist what the Parquet copy was built from. Validate that recorded identity on reuse. Treat the LRU access timestamp solely as an eviction signal. A one-time rebuild is a reasonable migration for an old Parquet file with no trustworthy source identity. Document what happens when an external application deliberately preserves both size and mtime. Consider a platform file identity or a content check if that case must be guaranteed.
2. **Bind every fast path to the generation being served.** Pass the expected generation from the open file entry to both execution and discovery. Compare against the generation in each ranking or level-count file before accepting any values. A missing, corrupt, obsolete or mismatched ranking falls back to live SQL on the current Parquet relation. The grand total, leaves, Others and dropdown values for one response must come from that same generation.
3. **Publish safely.** Recheck the source before publishing a conversion or enriched metadata. A delayed worker for A must never overwrite B. Generation-specific temporary or final filenames plus an atomically replaced small manifest are one implementation. Retain a usable older snapshot for requests already using it, and clean obsolete generations under the existing disk budget. Test Windows replacement semantics, cancellation, parse failure and process restart. Publish the selected dispatcher and release concurrent prewarm/load waiters consistently.
4. **Scope invalidation.** Ensure lookup keys for staged SQL payloads, depth counts and reusable Execute envelopes distinguish A from B, including the interval before B's rich metadata exists. Inspect the in-memory cache as well as on-disk files. A process restart must be unnecessary to stop serving A. Per-file invalidation avoids cold-starting unrelated workbooks.
5. **Make the race deterministic in tests.** Pause A or B enrichment behind a test channel, issue a real capped query before releasing it, and compare all displayed members and values to an independent current-data result. Include rapid replacement, a replacement outside the timestamp tolerance, one prewarm plus concurrent Excel requests, and replacement during enrichment. Exercise two opens in one service and fresh-process reuse. Repeat with the same-size replacement and changed mtime. Cover CSV and direct Parquet. Keep the sleep only in the external reproduction harness.

**Done when:** The two recorded reproductions return 1,000 B leaves, a 50,008 grand count and −735 Amount on the **first** response. The sorted and ordered digests match the clean B run on this deterministic fixture. All later requests and a restarted process also match. Confirm no new A metadata can become current after B is published.

## 3. Shorten time to first populated pivot

**Primary code:** `ensureFileMetadataAsync`, `buildBasicFileMetadata`, `enrichFileMetadata`, `UpgradeMetadataBackend`, `metadataTopValues` and `metadataTopValuesBySum` in `internal/filecube/metadata.go`. The user-facing Explorer open already starts prewarming. The current deferral threshold is 250,000 rows and the existing basic/enriched backend swap is usable.

- Return basic schema and column stats as soon as available. Let the first query run against the source when its ranking has not been built. Keep the existing explicit deferral override useful for reproducible comparisons. Document default-policy behavior separately from an explicit threshold override, including zero and disabled deferral.
- A practical first candidate is to retain the large-row trigger and also defer when a medium-sized file has a dimension expected to exceed the visible cap and multiple numeric columns eligible for ranked sums. Start timing around 10,000 rows for that branch. Use the stats already collected. Do not make a second scan to decide whether to save a scan. Calibrate against the table above before freezing constants.
- Bound background work when several files are opened. Prioritize fields in active queries or yield to foreground work if the first interaction gets slower. Deduplicate builds for the same generation. Instrument foreground conversion, basic stats, discovery, first Execute, enrichment CPU/wall time and time until rankings are ready. A faster field list with a slower first pivot fails this objective.
- Count-ranked and SUM-ranked builders currently group the same source dimension in separate queries. After measuring the new defaults, consider deriving both orderings from a shared grouped relation for fields that merit both. Building all rankings for every field is expensive on wide files. Cover determinism under ties, NULL sort order, skipped high-cardinality columns, decimal precision and all-NULL SUM groups.

**Acceptance targets proposed for this machine:** Recover at least 60% of the old Chicago cold first-pivot time on the same source and settings. The experiment recovered about 88%. Keep the high-cardinality 50k case clearly faster. Rerun a small file and a low-cardinality file with alternating order and investigate regressions above 10% or 30 ms, whichever is larger. These thresholds are proposed engineering decisions, not a public service-level promise.

## 4. Make warm opens read a small index

**Primary code:** `loadFileMetadata` and `writeFileMetadata` in filecube, `stagedMetadataCache`, `stagedMetadataDepthCount` and `buildStagedMetadataCountPrelimitedAxisSource` in execute, and the per-source disk-pruning logic. Filecube decodes rich metadata to open the model. Execute has its own parsed representation and can decode that same file again for the first ranked query.

1. Ship compact JSON as a small independently testable change. Existing indented v3 JSON remains readable by the standard decoder. Confirm read/write size and round-trip tests.
2. Persist a compact generation index containing schema, row count, column stats, completeness flags and available ranking references. Open discovery using that index alone. Start with **one field per ranking payload** or a seekable field index. Load only the field and ranking a query needs. Expose one immutable, generation-validated accessor to discovery and execution. Break package import cycles with a small shared data contract if necessary.
3. On a missing ranking, return the current query's correct result using SQL. Build expensive rankings on demand or in the background when later queries can benefit. Measure first query, repeated user drills and total background cost independently. On the 120k workload SQL over a local Parquet file beat decoding even the 4.7 MB single-field cache on the first query.
4. Keep the current count and SUM ranking semantics, Others aggregation, exact/approximate cardinality distinction and optional rollups. An absent payload must be distinguishable from a genuinely empty field. Reuse an existing shared in-memory payload where possible. If ranked lists duplicate the same per-member sums, consider storing each member once plus ordered member references after profiling.
5. Version the persisted representation. Read or safely rebuild older caches. Publish payloads before publishing the manifest that references them. Apply cache eviction to the entire source generation and protect active readers. Add tests for interrupted writes, a missing payload, stale legacy caches and reopening while another process is writing. Verify discovery can load the field list without reading ranking bytes.

**Acceptance targets:** Aim for a median warm first pivot under 300 ms on the Chicago fixture, against 1,772 ms on the current full cache. Treat 91 ms as an experimental comparator. Test a larger multi-level/filtered workload as well. Record memory, ranking bytes read before first pivot, cold build time, warm lookup time, repeated SUM and COUNT queries and metadata storage per source. Compare against the existing capped non-additive tests for AVG, MIN, MAX and distinct count.

## 5. Evaluate a smaller preview for wide Excel layouts

The historical Excel benchmark recorded 4.0 s for 1,000 Case Number columns and 6.4 s for 2,000, with about 46-53 ms of SQL. Those wall times included one Python COM cell-value read per visible column. Use the corrected waited-refresh benchmark before estimating the user-visible gain from smaller windows. A server-only Case Number column probe on the stats-only Chicago cache produced the following. All returned 120,000 as the total.

| Current global cap used for this isolated test | Axis tuples including total and Others | Uncompressed binary response | Median open to binary result |
|---:|---:|---:|---:|
| 100 | 102 | 32,917 bytes | 85 ms |
| 250 | 252 | 53,617 bytes | 87 ms |
| 1,000 | 1,002 | 157,123 bytes | 90 ms |

The server timings are similar. The proposed benefit is in Excel's consumption of fewer columns. The historical test was a row-by-column matrix, and the fresh probe was column-only. No fresh Excel wall-time measurement was possible here. Windows denied Excel COM activation with `0x80070005`.

**Implementation experiment:** Test a default column window of 250 and a 100-column comparator. Keep the existing 1,000-row default and give explicit Data Limit selections, including Full data, documented precedence. Start opt-in. `dataLimitActiveLimit` currently resolves a single limit, and the generic `applyVisibleAxisLimit` prefers rows and only considers columns directly when there are no row tuples. Trace both the staged SQL and generic render paths before adding a setting. A smaller column cap must work with a real row axis present. Handle measure-only axes, Values on rows versus columns, sparse matrices, multi-measure expansion, and Others at row/column intersections. Preserve non-additive totals and correct cell ordinals. Ensure cache identities distinguish effective limits. If implementing simultaneous independent caps requires redesigning the shared evaluator, deliver the measured single-axis option separately and record the limitation.

**Decision:** Compare 100, 250 and 1,000 on unchanged source data using a waited, real Excel refresh, and compare explicit Top 1000 and Full data to the current behavior. Retain the feature only if time saved and lost visible detail warrant it. A reasonable starting gate is at least 30% less wall time on the wide stress case with stable ordinary row-focused pivots. This is a product choice; do not silently change a saved workbook's explicit selection.

## 6. Polars 2.2 migration decision

**Recommendation:** Fund a bounded prototype for cold grouped queries. Keep the current release on DuckDB while fixing data freshness and removing eager metadata decoding. A Polars migration offers measurable savings where SQL dominates. It would not have prevented either stale-cache failure, nor does it remove Excel's rendering time.

### Measured engine comparison

Both engines read the **same DuckDB-written Parquet file**. The synthetic input has 1,000,000 rows, 250,000 bucket keys, eight columns and signed/nullable integer measures. Both engines stayed resident, used eight threads and returned a scalar or aggregate checksum to keep transfer cost small. Each pair produced the same value. Five measured repetitions followed one warm-up per workload, rotating workload order and alternating engine order. DuckDB ran through Piv's pinned Go driver. Polars ran through Python Polars **2.2.0** and SQLContext. Timings exclude process launch, Parquet creation, transferring full result batches to Go, XMLA and Excel.

| Workload | DuckDB median | Polars median | Median time saved |
|---|---:|---:|---:|
| Filtered SUM | 7.17 ms | 4.08 ms | 3.09 ms |
| SUM-ranked top 1,000 | 41.70 ms | 19.35 ms | 22.35 ms |
| Top 100 per parent | 87.97 ms | 33.50 ms | 54.47 ms |
| Three grouping sets | 16.50 ms | 10.26 ms | 6.24 ms |

The existing repository report on five million rows also found faster Polars grouping, and very different CSV results depending on date inference. It reported about 9.1 s for Polars CSV conversion with broad date parsing, about 0.83 s with sample-derived overrides, and about 0.98 s for an unordered DuckDB conversion in a separate comparison. Preserve late type changes, encodings and dates when testing that optimization. A faster parser that changes which fields Excel sees is a product regression. See `docs/benchmarks/engine-comparison-2026-11.md`.

### Compatibility of the SQL Piv emits

The kit contains 9 statements captured directly from Piv and 12 focused dialect/semantic cases. Against the pinned DuckDB driver, **16 of 21 unmodified queries returned the same ordered values and column names, 3 produced differences and 2 failed in Polars**. We compared SQL values and output names on the fixture. Physical Arrow types, peak memory and streamed result lifetimes still require separate tests. A 22nd case tested a specific adaptation.

| Area | Result and implementation consequence |
|---|---|
| Count-ranked lists, nullable group keys, totals, staged depth count | Captured queries matched, including 5,000 ordered count-ranked bucket rows. Retain the captured SQL as a backend contract fixture. |
| SUM-ranked lists | Piv's `AS MATERIALIZED` CTE failed to parse. Removing only the hint matched the DuckDB reference for all **12,006** ordered rows. Put this syntax behind a dialect capability and measure whether the resulting Polars plan repeats the expensive grouping. |
| Schema and measure inference | The catalog queries ran, but the engines reported names such as DuckDB `VARCHAR` and `BIGINT` versus Polars `str` and `i64`. Provide an engine-independent logical type mapping and test inferred dimensions, measures, number formats and date hierarchies. |
| Approximate distinct counts | For 5,000 actual keys, DuckDB estimated 5,788 and Polars 5,136. Only the approximate columns differed in the basic-stats query. Permit different estimates, preserve exact counts when exposed as exact, and test threshold decisions near the cap. |
| CSV ingestion | The pinned engine's `read_csv_auto(..., sample_size=204800)` syntax failed in Polars. Use native Polars CSV scanning with an explicit inference/fallback policy. Compare inferred schema and full values on mixed/late data. Direct `read_parquet` worked. |
| Other focused cases | Grouping sets including a real NULL beside a subtotal, all-NULL SUM, nullable COUNT DISTINCT, null-safe joins, partitioned row numbers, date parts, formatted month, VARCHAR NULL ordering and a sum above 2^53 matched on the test inputs. These are targeted checks, not full-query coverage. |

### What actually changes in the product

| Layer | Work required |
|---|---|
| Go backend and query planning | Implement the contract in `internal/sql/backend.go`: row results, typed columnar results, projected columns, ordinary/approximate/top/search member lookups, plus the optional profiling and batch interfaces. Isolate engine-specific SQL construction, including file ingestion, catalog/type introspection and settings. Do not fork the MDX parser or Excel transport. |
| Go ↔ Polars boundary | For a fast trial, run **one persistent local worker** using pinned Python Polars and a framed protocol over pipes. Use Arrow IPC for data and a small control message for commands, errors and cancellation. Measure bootstrap separately. For shipping, evaluate an embedded Rust library with a narrow C ABI, opaque per-source handles and Arrow C Data/Stream interchange. Pin the Rust revision/features corresponding to the Python release tag and verify behavior with the same fixtures. The version number of the Python package is not a Rust crate version. |
| Columnar handoff | Preserve column aliases/order, validity bitmaps, missing values, decimal precision, timestamps and row counts. Define buffer ownership, callbacks, release on errors, cancellation and backpressure. `ColumnarResult` is Piv's own abstraction. There is no automatic end-to-end zero-copy guarantee. Also check `metadataBackend`: it embeds the base backend interface, which does not expose the optional `ArrowBatchBackend` method. Verify capability forwarding on the actual file-backed entry point for both engines before comparing. |
| File handling and resources | Keep a common generation-aware cache, source locking and model semantics. Decide which engine owns CSV-to-Parquet and derived time columns. Exercise quoted delimiters, headers, empty versus literal NULL, non-UTF-8 inputs including Japanese CSVs, late schema conflicts and direct Parquet. Test several files open, foreground queries during enrichment, worker failure, meaningful cancellation, memory limits/spill and cleanup on Windows. Current settings have DuckDB-specific semantics. |
| Packaging and operations | A Python worker needs a Python runtime and compatible native Polars distribution wherever Piv ships. An embedded Rust build needs a pinned build toolchain plus native library packaging, compatible CPU targets, loader discovery, release signing and installer/uninstaller checks. Compare installed size, idle/peak working set and cold startup. The upstream user guide documents Rust and Python integration. Treat a third-party Go wrapper as a separate dependency to qualify. |

**Prototype sequence for one agent**

1. Use DuckDB ingestion and the existing Parquet cache. Implement an opt-in Polars path only for read-only aggregate Execute requests. Keep query planning and output rendering shared. Start with the per-parent top-N case and one SUM-ranked case. Run unsupported shapes through the existing backend while logging the reason and engine actually used.
2. Replay the 21 unmodified cases and the adapted query; expand to real, captured Excel MDX/SQL for filtered drilldowns, multiple measures and Others. Check per-cell contents, NULLs, unique names, ordering, cell ordinals and totals. Cross-check against direct source aggregates. Explain any estimate differences and apply exact queries where necessary.
3. Benchmark the **full** path on identical data: wrapper and setup overhead, query time, Arrow transfer and decoding, allocation/working set, BINXML, XPRESS and a waited Excel refresh. Include warm small pivots, 1k–10k member results, large Arrow batches and an uncached filtered top-N on a large source. Test concurrent workbooks and forced worker failure. Compute process startup amortization per session, not per query.
4. A proposed go/no-go threshold is **at least 25% lower cold first-query wall time on two SQL-heavy workbook layouts**, equal visible data, and no material regression on common warm pivots. A 54 ms SQL saving can disappear at the process/Arrow boundary. If the prototype clears these gates, test a packaged Rust or bundled-worker build on clean Windows. Only then decide whether to extend Polars to ingestion or replace the full backend. If it misses, keep the benchmark evidence and ship the cache improvements independently.

Upstream references: [Polars 2.2 release notes](https://pola.rs/posts/polars-2-2/), [Python release tag](https://github.com/pola-rs/polars/releases/tag/py-2.2.0), [Rust SQLContext](https://docs.pola.rs/api/rust/dev/polars_sql/struct.SQLContext.html), [Polars installation](https://docs.pola.rs/user-guide/installation/), [Arrow C stream ownership and callbacks](https://arrow.apache.org/docs/format/CStreamInterface.html).

## 7. Reproduction, release checks and handback

The evidence kit is in `lab/first-pivot-review/` in the project and alongside this brief in the portable ZIP. The ZIP does not contain user data, a Go binary, the large CSV or an engine installation. Extract it, open PowerShell in the **Piv repo root**, and set `$kit` to the extracted directory (or the project directory shown here). Choose a fresh output directory for every matrix. The first script refuses to overwrite a prior run. The real Chicago file is optional. Without it the changed-source tests and all synthetic cases still run.

```powershell
$kit = Join-Path (Get-Item .).FullName 'lab\first-pivot-review'
$run = Join-Path (Get-Item .).FullName ('var\benchmarks\first-pivot-' + (Get-Date -Format yyyyMMdd-HHmmss))
$csv = Join-Path $env:USERPROFILE 'Downloads\archive (2)\chicago crimes.csv'
& (Join-Path $kit 'run.ps1') -RunRoot $run -ChicagoCsv $csv
& (Join-Path $kit 'run-engines.ps1') -RunRoot $run
```

The engine script creates its own synthetic data, reads the same Parquet from the matrix, builds the DuckDB reference from the module's pinned dependency and runs the pinned Python package with `uv`. To use a preinstalled environment, pass `-Python <interpreter> -UseInstalledPolars`. For a synthetic-only matrix, omit `-ChicagoCsv $csv`. Results from this review are in `results/first-pivot.jsonl`, `results/column-windows.jsonl`, `results/polars-parity.json` and `results/engine-latency.json`. Counts and durations are machine-specific. The full ordered hashes are intended for comparisons **within** each fixture. The stored SQL corpus is in `engine_cases.json`.

For the optional server-only column sweep, use a matrix run that included Chicago. Run each limit in a fresh probe process, with a previously built stats-only benchmark cache:

```powershell
$env:PIV_EXECUTE_CACHE_SIZE='0'
$env:PIV_EXECUTE_CACHE_PIN_BASE='0'
$env:PIV_EXECUTE_PREWARM_ENABLED='0'
foreach ($limit in 1000,250,100,250,100,1000,100,1000,250) {
    $env:PIV_DATA_LIMIT_VISIBLE_ROWS="$limit"
    & (Join-Path $run 'probe.exe') -run "width/$limit" -input (Join-Path $run 'chicago\sample.csv') -cache (Join-Path $run 'chicago\header') -field 'Case Number' -measures 'Row Count' -wait=false
}
Remove-Item Env:PIV_DATA_LIMIT_VISIBLE_ROWS
```

Use the repo's local `GOCACHE`, `GOTMPDIR`, `TEMP` and `TMP` settings from AGENTS.md in any new shell. The baseline default and DuckDB Go suites passed in the preceding review. The DuckDB-tagged race runs for filecube and execute also passed here despite the two application-level freshness failures.

```powershell
go test -buildvcs=false -count=1 ./...
go test -buildvcs=false -tags duckdb -count=1 ./...
go test -buildvcs=false -tags duckdb -race -count=1 ./internal/filecube ./internal/xmla/execute
```

For Excel, build the binary from the **tested** working tree. Run the documented waited SX+XPRESS `binary_all` path on a Windows desktop with Excel COM access. A working hidden Excel instance is a dependency for this measurement. The standalone serve harness measures a waited refresh; the file-dispatcher probe measures first open. A cached server or already-populated PivotTable cannot establish first-open latency. Example for the historical wide layout:

```powershell
$pivExe=Join-Path $run 'piv-review.exe'
go build -buildvcs=false -tags duckdb -o $pivExe ./cmd/piv
$env:PIV_XMLA_LOG_EXECUTE_STAGES='1'
$env:PIV_XMLA_LOG_HTTP_TIMING='1'
$env:PIV_XMLA_LOG_TRANSPORT_HEADERS='1'
uv run --python 3.11 --extra dev python tools\benchmark_excel_refresh.py `
    --server-exe $pivExe --csv $csv --cube "Chicago Crimes" `
    --row-fields Arrest --column-fields "Case Number" --measures "Row Count" `
    --enable-response-sx 1 --enable-response-xpress 1 --binary-all 1 `
    --log-transport-headers 1 --warmups 0 --passes 3 `
    --server-log (Join-Path $run 'wide.err.log') --output-json (Join-Path $run 'wide.json')
```

**Hand back:** list changes by ticket, show before/after medians and raw runs, identify the exact build and fixture, report results on both changed-source timelines, and state which workbook and migration gates actually ran. Prioritize in this order: fix incorrect data, ship foreground metadata deferral and cheap warm opens, measure the wide default in Excel, then make the engine decision against the improved baseline.

