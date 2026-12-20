# Two speed improvements for Piv

**One-agent implementation brief · 29 November 2026**

Ship the discovery change first. Prototype workbook-driven aggregate tables behind an opt-in switch. Keep the existing Go, DuckDB and XMLA stack for both. The experiments ran on a private snapshot of the active `speed-usability-pass` checkout based on `20ccddd`, with the in-progress source-generation and split metadata store changes present. Timings describe that snapshot on this Windows machine. The prototype bypasses the extra type queries only when enabled. The aggregate experiments use the repository's Go DuckDB driver directly. No production source was edited by this investigation.

## Implementation assignment

Implement both items in the [workbook speed TODO](../../TODO.md#workbook-speed-improvements) in the existing Go and DuckDB codebase. Read `AGENTS.md` and the current working diff first. Preserve ongoing changes to the metadata store, source invalidation and Excel layout handling. Deliver the following in two independently reviewable changes.

1. **Ship the field-list fix.** Reuse the current file schema in `levelDBType` and `edmType`, with the existing catalog path available for backends or columns the schema cannot resolve. Run the four Discover requests and one populated pivot against both paths. Report the catalog query count, XML and cell parity, and median time across five alternating pairs. Include a same-path source replacement and the model-defined cube fallback.
2. **Implement Move 37 behind a default-off flag.** Observe dimensions, measures and slicer fields through real Execute requests. Build one complete aggregate for a recurring, low-cardinality combination. Route eligible new layouts and slicer values through it. Preserve exact sums, non-null counts, min/max and weighted averages. Fall back to facts for uncovered fields, overlapping distinct counts and unsupported calculations. Bound resource use and discard stale builds on source or model changes.
3. **Prove the feature through Piv.** Train on an initial sequence of workbook interactions, freeze the selected dimensions, then replay a separate sequence. Include a new slicer value, a reordered axis and an unsupported drill. Compare axes, cell ordinals, values, totals and Others with the fact path. Report full replay time with builds and misses included, cache coverage and foreground latency. Distinguish server timing from a waited Excel refresh. If Excel automation is unavailable, record that gap and complete the server replay.

Update the TODO when the corresponding work passes. Return the code changes, tests and raw before/after results, plus a recommendation on the aggregate flag based on the held-out replay. The local experiment kit is `var/benchmarks/piv-workbook-acceleration-2026-11-29.zip`; the sections below give the fixtures, SQL and acceptance criteria.

## 1. Eliminate hundreds of type lookups while opening the field list

Piv already records each physical column's DuckDB type in the basic file metadata. During discovery, `levelDBType` and `edmType` query `information_schema.columns` again, one logical field or measure at a time. A wide file magnifies the cost. The fixture with 64 numeric columns and one text column exposes 257 measure rows, including the row count.

| Warm source, fresh Piv process | Type SQL calls across four discoveries | Four discoveries, current → prototype | Measures discovery + first populated Execute, current → prototype |
| --- | ---: | ---: | ---: |
| Chicago, 120,000 rows | 111 → 0 | 194 → 29 ms | 87 → 49 ms |
| 64 numeric columns + Bucket, 512 rows | 452 → 0 | 713 → 34 ms | 456 → 61 ms |

Five new processes per mode per fixture, alternating order and reusing the seeded on-disk source cache. The four discovery calls were MDSCHEMA_MEASURES, MDSCHEMA_LEVELS, MDSCHEMA_PROPERTIES and DISCOVER_CSDL_METADATA. Each complete XML body matched byte for byte across both modes in every run. The separate first populated pivot used MDSCHEMA_MEASURES and one native Row Count Execute. Ordered member/cell hashes matched in all ten runs per fixture, with grand totals 120,000 and 512. The two timing columns are different request sequences and cannot be added. Neither includes HTTP or the Excel UI.

**Where to edit.** Start in `internal/xmla/discover/helpers.go` (`levelDBType`), `internal/xmla/discover/csdl.go` (`edmType`) and `internal/filecube/metadata.go` (`metadataBackend` and `ColumnMetadata.DataType`). Capture and use one published metadata snapshot when resolving a table and its columns. Reuse the existing case-insensitive, indexed lookup and SQL-type mapping. Provide a small optional backend capability with explicit semantics for a covered complete schema, an unknown physical column and an unavailable or partial schema. Preserve fallback behavior for other backends and model-defined tables. The Row Count pseudo-column has no physical type and retains its existing XML type behavior. Preserve the existing output for dates, timestamps, booleans, signed/unsigned integers, decimals and strings.

**Acceptance.** Run the four public Discover requests on file-backed data. Assert zero point catalog lookups and byte-for-byte parity. In the first populated pivot assert the same ordered tuples, cell ordinals, values, totals and Others. Test model-defined cubes without file metadata, mixed-case and quoted names, incomplete metadata, schema replacement at the same path and a concurrent metadata publish. Re-run the fixture medians. A proposed local gate is under 80 ms for the four wide discoveries and under 100 ms for the wide populated server probe. Run a waited Excel refresh on a desktop with Excel when validating user-visible latency.

## 2. Make a workbook's working dimensions the unit of acceleration

An Excel workbook often revisits a small set of dimensions while changing values, axis order and layout. A FinOps example is month, business unit, service, scenario and region. Observe the fields actually used together. Build a complete, compact GROUP BY over one such set, including unfiltered slicer values, with exact mergeable measure states. Future layouts can query this smaller table when all required fields and measures are covered. A previously unseen month or a new axis order can use the same table. This differs from Piv's existing cached SQL answers, capped member windows and metadata hierarchy counts.

### What the prototype established

One warm-up and five measured rounds, alternating/rotating execution order across six layouts and three sources. Eight DuckDB threads and a single connection. All runs used local Parquet and a warm OS file cache. Elapsed time includes fetching and hashing all returned rows. The following values are medians. Figures that include build use each round's measured total before taking the median.

| Six layouts with changing filters | Chicago, 8,500,901 real records | Synthetic finance, 5,000,000 records |
| --- | ---: | ---: |
| Rows in five-dimension aggregate | 45,102 | 93,312 |
| Source Parquet | 431.1 MB | 66.5 MB |
| Aggregate Parquet | ~0.71 MB | ~2.58 MB |
| Query original facts | 273.4 ms | 218.9 ms |
| Query in-memory aggregate | 17.6 ms | 12.9 ms |
| Query persisted aggregate directly | 37.3 ms | 64.3 ms |
| Build in-memory aggregate | 126.3 ms | 130.0 ms |
| Export that aggregate to Parquet | 17.9 ms | 24.3 ms |
| Build + run all six from memory | 143.9 ms | 142.9 ms |
| Build + export + run all six from Parquet | 182.2 ms | 217.4 ms |

Every ordered result matched the fact query at all three sources in all measured rounds. Chicago grouped year, district, primary type, arrest and domestic status, with nullable Ward as the numeric measure. Queries covered single and multiple filters, a new slicer value, an unfiltered total by year, and a deterministic top ten. Finance used 36 months, 12 business units, 24 services, three scenarios and three regions. All 93,312 combinations occurred. Values were signed, nullable DECIMAL(18,2). Comparisons included row count, non-null count, exact decimal sum, min, max and a weighted average presented to cents. The finance data is generated. It does not establish hit rate on an actual finance workbook.

The in-memory path ran the six covered queries 15.5× as fast on Chicago and 17.0× as fast on finance. On finance, writing the file and immediately querying it finished within 2 ms of the fact path over the first six layouts. Reuse across sessions or serving from memory improves the economics. Unfiltered and lightly filtered raw queries were already tens of milliseconds here. A slower Excel render can absorb most of the improvement.

### One implementation sequence

1. **Measure coverage before building.** At the boundary where Piv still knows the translated dimensions, measures and filters, record a compact shape per source generation and workbook/session when a stable identity is available. Include filter field identities and derived hierarchy dependencies. Count distinct layout shapes and cumulative backend execution time. Repeated refresh of the same cached result gives little evidence of benefit. Keep a history of bounded size. Exclude filter values from persisted learning records when field-level observations suffice.
2. **Start with one candidate.** Choose a small recurring field set per source/model. Estimate benefit from observed eligible work, build cost, aggregate size and expected reuse. Reject near-unique IDs and candidate grains whose expected cardinality resembles the facts. Use existing stats and a bounded estimate. Avoid a full synchronous scan just to decide. Do not construct all dimension combinations. Delay background work while a foreground request needs the engine, and deduplicate in-flight builds.
3. **Use a deliberately small set of exact measures.** Store row count, non-null count per measure, exact widened sum, min and max. Roll AVG up from sum and non-null count. Preserve null semantics on empty groups and decimal precision. Median, exact DISTINCTCOUNT across overlapping groups and unsupported calculated or semi-additive measures go to the existing fact path. Balance snapshots and rates need measure-specific rules. Underlying physical dimensions for a filter or calculation must all be present. Keep access predicates and model/security identity in the compatibility check if that feature exists or is introduced.
4. **Route using structured query information.** Inspect `internal/sql/translator.go` (`TranslatedQuery`), the Execute SQL source selection in `internal/xmla/execute/`, and the staged Data Limit source builders. `WhereSQL` alone is insufficient evidence that a query is covered. Capture filter dependencies during translation if needed. Resolve grouping and slicer fields to physical columns, with a conservative allowlist for predicates. Apply filters before rolling up, and ranking and Top N after aggregation. Preserve tied order, NULL members, grand totals, subtotals, Others, and paged windows. A visible top-N cache is insufficient as a source for a complete aggregate. Initially route whole supported queries or fall back as a unit.
5. **Publish atomically and bound resource use.** Pin source generation, model and measure definitions, and access scope. Query the old fact path throughout the build. Publish a complete immutable artifact only if its generation is still valid. Retire invalidated artifacts when readers finish. A small Parquet artifact can use the existing cache directory and generation-aware lifecycle; an in-memory table needs a connection/lifetime strategy. Prevent cross-connection temporary-table misses. Cap memory, disk space, concurrent builds and per-source candidates. Preserve cancellation and rapid file replacement behavior.
6. **Validate on withheld interactions.** Learn on the first part of recorded workbook activity, freeze the candidate, and evaluate the remaining interactions including previously unseen filter values and layouts. Include unrelated fields, new calculated measures, distinct counts and a high-cardinality drill as deliberate fallback cases. Compare complete XMLA axes, member identities, cell ordinals, types and values with the fact path. Add adversarial fixtures for NULLs, all-NULL and empty selections, ties, returns, large decimals, unequal bucket sizes, and overlapping IDs. Exercise refresh and restart during a build. For production adoption measure hit rate weighted by backend milliseconds, build/idle cost, disk/memory, foreground p50/p95, and time until the actual workbook is usable. Keep the flag off until the held-out run saves wall time including builds and misses, without a material regression in wide or infrequently used workbooks.

### Exact SQL pattern

```sql
CREATE TEMP TABLE summary AS
SELECT month_id, bu, service, scenario, region,
       COUNT(*) AS n, COUNT(amount) AS non_null_n,
       SUM(amount) AS total_amount, MIN(amount) AS low, MAX(amount) AS high
FROM facts
GROUP BY month_id, bu, service, scenario, region;

SELECT service, SUM(n) AS rows, SUM(total_amount) AS amount,
       SUM(total_amount) / NULLIF(SUM(non_null_n), 0) AS avg_amount
FROM summary
WHERE month_id BETWEEN 12 AND 23 AND bu IN (3, 4)
GROUP BY service;
```

The production route must cast results to the existing declared types and apply formatting after aggregation. The probe compares both the underlying sum/count state and the specified average output.

## 3. An attractive optimization that lost the test

I also materialized all physical source columns for one fixed filter before trying five different layouts against the selected rows. These five layouts included an exact distinct count. All ordered results matched.

| Fixed Chicago filter | Matching rows | Five queries against facts | Five queries on ready subset | Build subset + five queries |
| --- | ---: | ---: | ---: | ---: |
| Year 2020 and district 12 | 10,221 | 198 ms | 12 ms | 260 ms |
| District 12 | 430,089 | 292 ms | 44 ms | 543 ms |
| Domestic | 1,468,943 | 342 ms | 134 ms | 807 ms |

Even the most selective case lost once the all-column copy was included. Keep this out of the default path. The workbook summary serves several layouts and slicer values that use the same small set of fields.

## Reproducing the measurements

The adjacent probes directory contains four individually built Go programs. Put them under a disposable copy of this repository (e.g. lab/next-speed-probes), use repository-local Go cache and temp per AGENTS.md, then build each file explicitly from the module root. Use paths to scratch outputs. The finance executable creates or replaces its two Parquet outputs. Use new filenames reserved for the test.

```powershell
go build -tags duckdb -o $schemaExe lab/next-speed-probes/schema.go
go build -tags duckdb -o $sliceExe lab/next-speed-probes/slice.go
go build -tags duckdb -o $chicagoExe lab/next-speed-probes/cuboid.go
go build -tags duckdb -o $financeExe lab/next-speed-probes/finance.go
& $sliceExe $chicagoParquet
& $chicagoExe $chicagoParquet $disposableSummaryParquet
& $financeExe $newFinanceFactsParquet $newFinanceSummaryParquet
```

The schema experiment requires the documented private toggle in discovery-ab.md. The populated-pivot harness is lab/first-pivot-review/probe.go in the Piv checkout. The measurements directory contains the raw JSONL runs and point-lookup counts. Aggregate timings use a read-only existing Chicago Parquet as the input; they do not time CSV conversion. The local Excel COM class factory returned E_ACCESSDENIED, so keep these fresh server and SQL results separate from the historical waited Excel numbers. See docs/benchmarks/first-pivot-agent-handoff.md for the prior first-open and rendering work.
