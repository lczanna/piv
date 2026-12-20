# Excel Speed Benchmark Suite

`tools/benchmark_excel_matrix.py` runs a repeatable Excel COM benchmark matrix on
top of `tools/benchmark_excel_refresh.py`.

It varies three things:

- transport: plain text XMLA, explicit `Transport Compression=None`, BINXML, and
  BINXML+XPRESS;
- data shape: deterministic generated CSV fixtures with low, mixed, and high
  cardinality;
- PivotTable layout: row-only pivots, row+column pivots, high-cardinality axes,
  and multi-measure layouts with the Values field on rows or columns.

The suite writes generated data, per-case logs, raw JSON, `summary.json`, and a
human-readable `summary.md` under `var/benchmarks/`.

## Quick Run

Use `uv` for the Python entrypoint:

```powershell
uv run --python 3.11 --extra dev python tools\benchmark_excel_matrix.py --profile smoke
```

Useful profiles:

- `smoke`: very small matrix for checking Excel/transport still works.
- `quick`: default iteration matrix; big enough to reveal obvious transport,
  rendering, and SQL bottlenecks without turning every optimization cycle into a
  long run.
- `full`: larger cross-product for release validation.

The runner builds a Go DuckDB-enabled server binary into the benchmark output
directory by default. To reuse an existing binary:

```powershell
uv run --python 3.11 --extra dev python tools\benchmark_excel_matrix.py `
  --profile quick `
  --server-exe C:\path\to\piv.exe `
  --build-server 0
```

By default the suite uses `--excel-render-mode fast`, which disables hidden
Excel UI/calculation/formatting work that does not change the OLAP result. Use
`--excel-render-mode full` when you want Excel's default PivotTable formatting
path, or `--excel-render-mode minimal` to strip totals, field captions, and
subtotals for a data-only PivotTable variant. Validate it on real cases; Excel
can still spend more time in provider/layout work even when worksheet formatting
is reduced.

The single-case runner also supports `--refresh-method pivot-table`,
`--refresh-method pivot-cache`, and `--refresh-method workbook` for isolating
where Excel spends refresh time.

## Narrow Runs

To isolate one dimension while iterating:

```powershell
uv run --python 3.11 --extra dev python tools\benchmark_excel_matrix.py `
  --profile quick `
  --datasets mixed_80k `
  --scenarios rows_product,multi_measures_rows `
  --transports text_xml,binary_xpress
```

List available keys:

```powershell
uv run --python 3.11 --extra dev python tools\benchmark_excel_matrix.py --list
```

Visible-output stress scenarios are included because Excel cost is driven by
what the PivotTable must draw, not just source-row count:

- `visible_tall_orders`: many body rows on the row axis;
- `visible_wide_city`: many body columns on the column axis.

Run them separately when tuning perception because they can dominate an
iteration cycle:

```powershell
uv run --python 3.11 --extra dev python tools\benchmark_excel_matrix.py `
  --datasets high_card_80k `
  --scenarios visible_tall_orders,visible_wide_city `
  --transports binary_xpress `
  --case-timeout-seconds 300
```

## Reading Results

`summary.md` starts with the slowest cases, then compares every non-text
transport against `text_xml` for the same dataset and pivot scenario.

Important metrics:

- `excel ms`: wall-clock time around `PivotTable.RefreshTable()` plus
  `CalculateUntilAsyncQueriesDone()`;
- `over floor ms`: total latency above the configured perception floor
  (`--excel-floor-ms`, default `150`);
- `excel-only ms`: Excel-side remainder after subtracting server HTTP time;
- `server ms`: total server HTTP time inside the refresh window;
- `render ms`, `sql ms`, `write ms`: primary Native Execute stage components;
- `bytes`: primary Native Execute response size.

The bottleneck labels are heuristic, but useful for triage:

- `excel_render`: Excel is spending most of the time rendering the result;
- `server_render`: Go XMLA rendering dominates server time;
- `layout`: axis tuple construction is a large share of render time;
- `cell_eval`: cell lookup/rollup work is a large share of render time;
- `binxml_encode`: BINXML encoding or buffered payload preparation is material;
- `xpress`: XPRESS compression is material;
- `socket_excel_consumption`: the server is blocked writing to Excel/provider
  consumption;
- `sql`: DuckDB query time dominates;
- `transport_write`: socket/write/compression time is significant;
- `metadata_chatter`: non-Execute XMLA discovery traffic is material;
- `large_response`: response payload is large enough that transport/layout shape
  should be inspected first.

## Excel Floor And Growth

New refresh reports carry `timing_scope=refresh_and_async_wait_excluding_validation`.
The timer ends after the refresh call and Excel's async-query wait.
`validation_ms` separately measures the COM reads for the table shape and last
body row. Older reports included those reads in `excel_total_ms` and
`excel_only_ms`. Reading the last row requires one cell-value lookup per
visible column. Rerun wide layouts before using old timings to choose a column
cap or estimate worksheet rendering time.

The `excel-only ms` metric is:

```text
PivotTable refresh wall time - server HTTP time observed in the XMLA log
```

That remainder includes MSOLAP provider work, XMLA/BINXML parse work, PivotTable
cache updates, layout work, and worksheet rendering. It is not all
server-controllable. For user perception, the useful question is usually not
"can we remove the first ~150 ms?" but "does latency stay close to that floor as
source rows, visible cells, and response bytes grow?"

The report therefore includes:

- a configurable total-time floor, defaulting to 150 ms;
- `over floor ms`, which is the part users start to perceive as growth;
- scale sensitivity tables that compare small and larger datasets for the same
  scenario/transport.

The first-principles limit is:

- once the server has returned the final XMLA response, piv no longer controls
  Excel's PivotTable renderer;
- hidden Excel still pays a fixed refresh/render cost even for small cellsets;
- response compression can reduce transfer/parse cost, but it cannot remove
  Excel's PivotTable layout floor;
- an 80%+ total-time reduction is only realistic when the visible cellset is
  reduced by a similar amount, or when the interactive path uses a renderer
  other than Excel's built-in PivotTable.

Use these modes to quantify the floor and slope:

```powershell
uv run --python 3.11 --extra dev python tools\benchmark_excel_refresh.py `
  --server-exe C:\path\to\piv.exe `
  --csv C:\path\to\data.csv `
  --model C:\path\to\data.cubes.yaml `
  --cube "My Cube" `
  --row-fields product `
  --measures Revenue `
  --excel-render-mode full `
  --refresh-method pivot-table `
  --passes 3 `
  --server-log var\log\render_floor.err.log `
  --output-json var\log\render_floor.json
```

Then compare with `--excel-render-mode fast`, `--excel-render-mode minimal`, and
`--refresh-method pivot-cache`. Use `--excel-floor-ms 0` if you want the report
to use the fastest observed case as the run-specific floor instead of the
default 150 ms perception floor.

## Chicago Visible Stress Check

The Chicago CSV fixture is the real large-source sanity check. A one-pass local
run on 2026-04-26 had 8,500,901 source rows and these selected field
cardinalities:

| field | members |
| --- | ---: |
| `Block` | 65,634 |
| `Description` | 569 |
| `IUCR` | 418 |
| `Beat` | 305 |
| `Location Description` | 219 |

Representative compressed BINXML results:

| layout | body shape | visible cells | total ms | Excel-only ms | server ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| `Arrest,Beat` rows | 613 x 1 | 613 | 252 | 160 | 92 |
| `Year` rows x `Beat` columns | 27 x 306 | 8,262 | 364 | 206 | 158 |
| `Beat` rows x `Description` columns | 306 x 570 | 174,420 | 1,599 | 671 | 928 |
| `Block` rows | 65,635 x 1 | 65,635 | 2,740 | 1,113 | 1,627 |

Transport still matters on large visible outputs:

| layout | transport | response MB | total ms | server render ms |
| --- | --- | ---: | ---: | ---: |
| `Beat` x `Description` | text XML | 6.57 | 1,892 | 920 |
| `Beat` x `Description` | BINXML+XPRESS | 0.72 | 1,599 | 475 |
| `Block` rows | text XML | 29.66 | 4,691 | 3,593 |
| `Block` rows | BINXML+XPRESS | 2.07 | 2,740 | 1,301 |

The conclusion is practical: big source data can still feel instant when the
visible PivotTable stays near the floor. Huge visible axes cannot be made
instantaneous by compression alone. The product path is to keep initial views
small, then expose high-cardinality detail through drilldown, top-N filters, or
member windows.

## Data Limit Filter

The server exposes a synthetic `Data Limit` hierarchy to Excel. It is not a
source column and it does not filter fact rows. Its only job is to cap visible
PivotTable axis members after aggregation has already produced the result
shape.

Default behavior:

- hierarchy `All`: the normal Excel page-field default; Piv treats it as the
  default `Top 1000` preview rather than an uncapped query;
- `Top 1000`: explicit default member-window cap for each visible hierarchy
  level;
- `Top 2000`, `Top 5000`, `Top 10000`: larger explicit windows;
- `Full data`: disable the cap for that PivotTable query;
- `PIV_DATA_LIMIT_VISIBLE_ROWS=0`: disable the feature server-wide.

The cap is parent-aware. Piv keeps the top N children under each displayed
parent at every hierarchy depth, then adds an `Others (N rows not shown)` member
for omitted siblings with the correct aggregate. Nested levels also share a
global visible-tuple budget, so `Top 1000` does not expand into one thousand
children for every displayed parent. This means a layout such as
`Case Number -> Block` still shows Block detail under the displayed Case Number
members without letting deeper levels explode into a huge visible result.

The filter member list is synthetic too. Broad `MDSCHEMA_MEMBERS`,
children-of-`All`, selected-member sibling requests, selected-member parent
requests, current-member lookups, and Native Execute member-list probes do not
scan real source dimensions, so Excel's filter dropdown stays constant-time and
no internal `__PivotExists` presence measure is shown as a selectable member.
The hierarchy `All` member is deliberately separate from the uncapped
`Full data` leaf choice, matching normal OLAP page-field behavior and avoiding
duplicate `All` members in Excel's filter tree.

For staged capped drilldowns, early hierarchy depth counts are cached in memory
and persisted beside the file metadata, or at a source-fingerprint path for
`piv serve` benchmark runs. That turns repeated `Block -> Case Number`-style
previews after a restart from "count the drilled depth again" into a cache read
when the source file has not changed.

The `piv serve` benchmark path builds and attaches the same durable metadata as
the tray/filecube path. That matters because the visual Excel probes should
exercise the same fast path users run after installing Piv, including metadata
top-value windows for high-cardinality fields.

Excel can also issue the same capped Execute more than once while creating and
refreshing a PivotTable. Piv keeps small staged aggregate payloads in an
in-process cache keyed by source fingerprint and SQL text, so those repeated
visible-window aggregates become memory reads during the same tray/server
session.

For the first high-cardinality level, Piv now fetches only the selected window
by default. `PIV_DATA_LIMIT_PROMOTE_TOPN_CACHE=1` can still prefetch the
largest configured window for benchmark experiments, but the production default
keeps normal `All`/`Top 1000` page-filter interactions from paying for a larger
window before the user asks for it. Durable metadata stores up to 10k top
values for eligible high-cardinality columns, so unfiltered count-only
first-level windows can now build root, visible members, and `Others` without a
SQL ranking scan. The remaining cold-path opportunity is a durable
measure-specific top-N aggregate window/common rollup cache for filtered and
non-count previews.

Validated on Chicago, BINXML+XPRESS `binary_all`:

| mode | body rows | total ms | server ms | Excel-only ms | hidden rows |
| --- | ---: | ---: | ---: | ---: | ---: |
| `FBI Code -> Primary Type -> Block`, default `Top 1000` | 2,291 | 250 | 17 | 233 | 732,670 |
| `FBI Code -> Primary Type -> Block`, `Top 10000` | 14,487 | 626 | 172 | 454 | 723,670 |
| `Case Number -> Block`, installed binary, `Data Limit` added to Filters after first refresh, hierarchy `All` default | 2,007 | 312 | 34 | 278 | 8,499,293 |
| `Case Number`, installed binary, `Data Limit` added to Filters after first refresh, `Top 2000` selected | 2,002 | 355 | 27 | 328 | 8,498,293 |
| `Case Number -> Location Description`, local probe, `Top 2000` selected with opt-in promoted-window cache | 4,018 | 406 | 48 | 358 | 8,499,293 |
| `Case Number -> Location Description`, local probe, `Top 5000` selected with opt-in promoted-window cache | 10,018 | 526 | 84 | 442 | 8,495,293 |
| `Block`, normal `Arrest` field moved to Filters, rebuilt binary | 1,002 | 300 | 20 | 280 | 64,634 |
| default `Top 1000` after parallel XPRESS pass | 1,002 | 206 | 13 | 193 | 8,564,932 |
| default `Top 1000` before parallel XPRESS pass | 1,002 | 328 | 119 | 209 | 8,564,932 |
| `Top 2000` | 2,002 | 411 | 152 | 259 | 8,563,932 |
| `Date -> Block` rows, `Arrest` columns, `Row Count` + `Latitude`, installed binary, hierarchy `All`, 2026-05-04 visual probe | n/a | 969 | n/a | n/a | n/a |
| same layout, `Top 2000`, 2026-05-04 visual probe | n/a | 571 | n/a | n/a | n/a |
| same layout, `Top 1000`, 2026-05-04 visual probe | n/a | 613 | n/a | n/a | n/a |
| `Case Number -> Arrest` rows, installed binary, `Data Limit` added after first refresh, `Top 1000 -> Top 2000 -> All -> Top 1000`, 2026-05-04 final visual probe | n/a | 523-624 | n/a | n/a | n/a |
| `Arrest` rows by `Case Number` columns, `Top 1000`, 2026-05-04 visual probe | n/a | 4,011 | n/a | n/a | n/a |
| same wide column-axis layout, `Top 2000`, 2026-05-04 visual probe | n/a | 6,424 | n/a | n/a | n/a |

Representative `Top 2000` primary Native Execute breakdown: SQL `97 ms`, fetch
`1 ms`, layout `0 ms`, cell evaluation `0 ms`, BINXML encode/buffer `21 ms`,
XPRESS `4 ms`, socket write `4 ms`, compressed response `80 KB`, uncompressed
BINXML into XPRESS `557 KB`.

The current hard cross-axis cold path uses two staged axis-window queries and
one additive value-payload query instead of full `GROUPING SETS`: the first
visible `Date` level took about `0.8-0.9 s`, the visible `Block` children took
about `0.2 s`, and the additive row/column value payload took about `1.5-1.7 s`.
Once the source and staged caches were warm, repeated server-side Execute work
for the same visual probe dropped to roughly `80-120 ms`; Excel refresh wall
time stayed under about `1 s` while the real dropdown opened after every
selection change.

For the wide `Arrest` rows by `Case Number` columns case, the staged additive
cross-axis path now reuses the known visible top members. DuckDB joins the
source to those member values and subtracts visible values from root totals for
`Others`, instead of grouping the full `Case Number x Arrest` space first. SQL
for `Top 1000`/`Top 2000` dropped to about `46-53 ms`. The historical
`4-6 s` wall measurement also included Python inspecting the worksheet through
COM, once per visible column. Its Excel/provider share requires a fresh
waited-refresh measurement with validation timed separately.

After the staged count/result cache pass, the repeated Chicago
`Block -> Case Number` + `Latitude` `Top 1000` refresh reuses both the persisted
level counts and the in-process visible-window aggregate payload: primary Native
server HTTP was `65 ms`, with SQL `0 ms`, render `41 ms`,
BINXML encode/buffer `45 ms`, XPRESS `7 ms`, socket write `1 ms`, compressed
response `53 KB`, and uncompressed BINXML input `312 KB`.

The latest `Data Limit` filter regression coverage specifically targets the
crash case where the user moves `Data Limit` into the Filters area and changes
the current page member. The synthetic hierarchy now mirrors normal page fields:
the current page starts at hierarchy `All`, expanding `All` returns the top-N
leaf choices plus `Full data`, and the uncapped choice is not also named `All`.
Excel uses page-field metadata in several ways:
dropdown/tree expansion asks for current members, siblings, children, and parent
members with different `TREE_OP` masks. The root compatibility detail is that
Excel also sends a strict `TREE_OP=8` current-member lookup when opening the
page filter for both the hierarchy `All` page and selected leaf pages such as
`Top 2000`. Those strict current-member lookups must return exactly one row:
the requested current member. Returning a complete synthetic page-filter tree
for `TREE_OP=8` was the root cause of the blank dropdown followed by Excel
becoming unresponsive after changing the page field once. A second compatibility
detail is the Native Execute `[(All)].Members` probe that Excel sends while
constructing the dropdown tree: for `Data Limit` it must return only the
hierarchy `All` member, not the leaf choices. Excel follows that with an
`[All].Children` request, where Piv returns `Top 1000`, `Top 2000`, `Top 5000`,
`Top 10000`, and `Full data`. Parent lookups return the synthetic `All` parent,
all without SQL/source member scans. A companion probe keeps a normal field such
as `Arrest` in Filters to ensure ordinary `[Hierarchy].[All]` lookups are not
routed through the synthetic `Data Limit` path.

The latest repeated-change unit tests exercise the exact metadata sequence
Excel sends while changing the page field through
`All -> Top 2000 -> Top 1000 -> Top 2000 -> All`. The 2026-05-04 hidden COM
probe creates the PivotTable through Excel, adds `Data Limit` to Filters after
the first refresh, applies that same repeated page sequence, and verifies that
Excel emitted the strict Data Limit selection XMLA requests. After the self-only
current-member and All-level Native Execute fixes, the final installed-binary
visual probe using `Case Number -> Arrest` rows and `Row Count`/`Latitude`
measures opened the real dropdown after every selection and completed the
`Top 1000 -> Top 2000 -> All -> Top 1000` sequence in about `0.52-0.62 s` per
refresh. All strict `TREE_OP=8` metadata lookups and page-filter member probes
stayed constant-time instead of scanning source dimensions.

Nullable numeric `SUM` behavior has its own Excel regression probe because
Excel reshapes the same request depending on whether the user has one axis or a
row/column matrix. `tools\probe_excel_sum_null_consistency.py` starts Piv,
builds a real Excel PivotTable, places `Block` on rows, `Year` on columns,
`Community Area` in Values, and `Data Limit=Full data`, then verifies known
Chicago blocks whose `Community Area` source values are all null render as blank
cells. It removes `Year` and checks the same blocks again. This prevents the SQL
translator from reintroducing layout-specific `HAVING SUM(...) IS NOT NULL`
filters that would make all-null groups disappear or show inconsistent values.

Additive measures derive `Others` by subtracting visible values from the total.
`AVG`, `MIN`, `MAX`, and `distinctcount` use an exact hidden-window SQL
aggregate over the omitted groups, so they stay on the capped fast path without
requiring full leaf materialization.

## High-Cardinality Drilldown Pass

The transport stress case uses the Chicago `FBI Code -> Primary Type -> Block`
drilldown because it produces 733,756 display tuples when uncapped and exposes
response-size and Excel-rendering costs.

After the compiled BINXML, direct Arrow, XPRESS streaming, and socket-coalescing
passes, the uncapped full-data case still requires Excel to consume a very large
hierarchical axis response:

| mode | body rows | total ms | primary server HTTP | Excel-only | XPRESS | socket/write | compressed response | BINXML into XPRESS |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `All`, current default after byte-aware tiles | 733,756 | 27,537 | 21,309 | 6,221 | 340 ms | 18,908 ms | 25.1 MB | 299.4 MB |
| `All`, body BINXML tiles + parallel XPRESS | 733,756 | 28,853 | 22,826 | 6,020 | 453 ms | 20,465 ms | 25.1 MB | 299.4 MB |
| `All`, body tiles disabled, same run window | 733,756 | 28,041 | 22,113 | 5,923 | 482 ms | 19,678 ms | 25.1 MB | 299.4 MB |
| `All`, normal unique names, parallel XPRESS | 733,756 | 20,347 | 14,395 | 5,950 | 331 ms | 3,995 ms | 25.1 MB | 299.4 MB |
| `All`, normal unique names, sequential XPRESS control | 733,756 | 29,444 | 16,833 | 12,606 | 1,286 ms | 11,285 ms | 25.1 MB | 299.4 MB |
| `All`, normal unique names before this pass | 733,756 | 20,729 | 14,125 | 6,604 | 1,540 ms | 2,660 ms | 25.1 MB | 299.4 MB |
| `All`, compact unique names experiment | 733,756 | 29,529 | 23,722 | 5,807 | n/a | n/a | 21.9 MB | 270.5 MB |

The compact member unique-name experiment proved Excel-compatible and reduced
payload size, but it regressed server layout/encode time enough to lose overall.
It is kept behind `PIV_XMLA_COMPACT_MEMBER_UNAMES=1` or
`PIV_XMLA_COMPACT_MEMBER_UNAMES_AUTO=1` and is disabled by default.

The parallel XPRESS pass preserves the same SSAS block stream shape and response
size but moves the default spec compressor from a single long block loop to a
bounded worker pool plus ordered writer. A local stream microbenchmark on a
16 MB repeated BINXML-like payload improved from `46.5 ms/op` sequential to
`8.2 ms/op` with four workers. In the real Excel stress probe, the isolated
XPRESS bucket dropped from `1.29 s` to `0.33 s`; total time is still mostly
large-response Excel/provider consumption and body generation, so visible member
windowing remains the primary product strategy.

The body-level BINXML tile pass adds the next ordered stage above XPRESS:
complete Axis tuple ranges and CellData ordinal ranges are encoded by worker
fragment writers that share the parent response's immutable qname dictionary.
The synthetic direct one-axis 32k benchmark improved from `86.8 ms/op` serial
to `77.6 ms/op` with forced body tiling. In the current uncapped Chicago Excel
probe, it lowered the primary Native encode/buffer bucket from `527 ms` to
`454 ms`, but total time was still controlled by the `~20 s` socket/provider
consumption bucket for the same 25.1 MB compressed response. That is expected:
parallel server-side body generation cannot make Excel render 733k visible
members instantly.

The byte-aware tile-backpressure pass is primarily a production-readiness change:
it caps encoded body-tile bytes waiting behind the ordered writer, rather than
trying to make the uncapped response faster. The same uncapped shape remains
controlled by Excel/provider consumption of the 299 MB uncompressed axis payload.

The practical 80%+ user-perceived speed path is the `Data Limit` member window.
The same high-cardinality workflow should start at hierarchy `All`, which Piv
treats as the default `Top 1000` preview, or another small explicit window. The
user should choose `Full data` only when they really want Excel to render every
visible member.

Rejected or experimental transport variants:

- plain `application/sx` without XPRESS was rejected by Excel during the real
  data Execute sequence, so SX+XPRESS remains the product default;
- compact `Members` axis responses reduced repetition but were rejected by
  Excel, so the response still uses tuple-oriented axes;
- compact surrogate member unique names are compatible but slower with the
  current implementation;
- `PIV_XMLA_XPRESS_SOCKET_CHUNK_BYTES=33554432` regressed because the pipeline
  waited too long to accumulate bytes before Excel could consume them;
- native `cabinet-raw` and `rtl-xpress` compressor variants were not suitable
  for the Excel probes;
- omitting zero `DisplayInfo` made Excel reject the rowset.

Discover/schema response bodies are cached logically by request type,
restrictions, and properties. Small deterministic final transport encodings are
also cached after text-to-BINXML/XPRESS conversion, so repeated metadata
responses do not pay the encoder/compressor cost again.

## Perception Strategy

For real PivotTables, the practical path to instantaneous-feeling interaction is
to keep growth above the floor small:

- keep initial pivots collapsed and render high-cardinality fields only after a
  user drills into a smaller member window;
- add top-N/member-window workflows for exploratory use, with clear UI that the
  view is a window rather than the full result;
- avoid putting high-cardinality fields and multi-measure expansions on visible
  axes by default;
- keep optimizing BINXML+XPRESS and streaming because they reduce server and
  transfer cost, but treat them as secondary once `excel-only ms` dominates;
- for truly large interactive results, consider a separate Office add-in or
  server-rendered virtual grid path. Excel can still receive exports, but the
  built-in PivotTable renderer is not designed for sub-150ms large-cellset
  interaction.


## 2026-06 Speed Pass Summary

Measured on a 3M-row / 298 MB synthetic CSV (12 columns, mixed cardinality)
under identical load conditions, tray/filecube path:

| Scenario | Before | After |
| --- | --- | --- |
| Cold first open (streamed conversion + deferred metadata) | ~6.0 s | ~1.1-1.3 s |
| Enriched metadata persisted (background) | blocking | by ~2.0 s |
| Warm first request | - | 50-200 ms |
| Excel refresh, capped order_id preview | - | ~250-280 ms total, ~55 ms server |
| Data Limit page changes (incl. Top 10000) | - | 350-554 ms |
| Repeat-refresh server time (envelope cache + session-GUID patch) | ~168 ms | 11-16 ms |

Mechanisms: bounded CSV type sniff (204800-row sample with full-sniff
fallback), streamed COPY-to-Parquet without a temp table or CSV copy,
single-scan metadata (exact cardinality rides the top-values window),
deferred top-value/rollup enrichment with atomic swap, and the
session-GUID-patched uncompressed envelope cache. Capped cross-axis
correctness is gated by `TestLayoutCombinationMatrix` in
`internal/xmla/execute/cross_axis_duckdb_test.go`.
