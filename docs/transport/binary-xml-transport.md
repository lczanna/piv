# Binary XML And XPRESS Transport

This note captures the working Excel transport path and the next performance
refactors around XMLA response encoding.

## Current Status

- Plain `text/xml` XMLA works with Excel desktop.
- The supported compressed path is Atoti-style negotiated `binary_all`
  SX+XPRESS, and this path is enabled by default for the product server.
- In that path Excel accepts `application/sx+xpress` Native Execute responses.
- Early no-session negotiation is intentionally special-cased because Excel is
  sensitive to pre-session response shape.
- Native BINXML responses now use an Excel-validated compact tuple shape by
  default: redundant `PARENT_UNIQUE_NAME` / `HIERARCHY_UNIQUE_NAME` echoes,
  per-member `Hierarchy` attributes, per-member `LName`, and cell `xsi:type`
  attributes are omitted. Text XMLA still keeps the fuller MDDataSet shape.
- Streamed XPRESS responses now use a bounded pipeline by default so Native
  response encoding, XPRESS compression, and socket writes can overlap. The
  final socket stage coalesces XPRESS protocol blocks into 8 MiB HTTP writes by
  default; Excel accepts the same wire format with fewer small writes.
- Large streamed SX+XPRESS responses now add a second tile layer inside the
  XPRESS stage. For the default pure-Go spec compressor, each 64 KB SSAS XPRESS
  block is compressed independently on a bounded worker pool and emitted by one
  ordered writer. Small responses stay sequential, and Cabinet/RTL compressor
  modes stay sequential because their handles/workspaces are stateful.
- Large compiled MDDataSet bodies also use ordered BINXML body tiles for Axis
  tuple ranges and CellData ordinal ranges. Tile queues are bounded by both
  tile count and encoded byte budget, so a slow Excel/provider read applies
  backpressure before workers build unbounded in-memory response fragments.
- Uncapped one-axis, Arrow-backed binary Native Execute responses bypass the
  generic axis layout/cell-evaluation renderer and write MDDataSet Axis/CellData
  directly from the grouped Arrow payload.
- High-cardinality visible axes are controlled through the synthetic
  `Data Limit` hierarchy. Excel defaults to the hierarchy `All` member, which
  Piv treats as the default `Top 1000` preview, with `Top 1000`, `Top 2000`,
  `Top 5000`, `Top 10000`, and `Full data` exposed as leaf filter choices.
  Member discovery for this synthetic hierarchy is constant-time: broad
  requests, children-of-`All` requests, selected-member sibling requests, parent
  lookups, current-member lookups, and member-list Execute probes never scan
  source columns. Excel uses strict current-member lookups while opening and
  changing page filters; these `TREE_OP=8` lookups must return only the current
  member, matching normal dimensions. Returning a whole synthetic page-filter
  tree for the current-member request made Excel hang when reopening the
  dropdown after a page change. The Native Execute
  `[(All)].Members` dropdown probe must also match normal dimensions by
  returning only the hierarchy `All` member; Excel then requests
  `[All].Children`, where Piv returns the five selectable leaf choices. The
  uncapped choice is named `Full data` so Excel never sees duplicate hierarchy
  and leaf `All` members in the page-filter tree.
- Streamed Native Execute responses now use a compiled direct BINXML byte
  emitter by default for both the direct one-axis path and the normal layout
  path. The emitter writes response-form BINXML directly, predefines frequent
  qnames, uses typed atomic values for numeric/bool cells, bypasses
  `encoding/xml` start-token objects for hot no-attribute and single-attribute
  elements, avoids caching unique `CellOrdinal` values, and keeps repeated
  short/medium strings in the BINXML text-fragment cache.
- The direct BINXML writer now has guarded support for typed unsigned-int
  attributes, BINXML qname/name-table flushing, and leaf-member text cache
  bypass. Local decode passes for the wire changes, but Excel rejected typed
  `CellOrdinal` attributes in a real SX+XPRESS Execute. Excel accepted
  hot-qname flushing, but the capped Chicago probe was slower and slightly
  larger; the leaf-member cache bypass also regressed the microbenchmark. These
  flags stay off by default.
- The uncapped one-axis direct path can now consume DuckDB Arrow record batches
  into the direct axis-entry builder, avoiding a duplicate full `ColumnarResult`
  materialization before the XMLA response is written.
- Discover/schema response bodies are cached logically by request
  type/restrictions/properties, and small deterministic final transport
  encodings are cached after text-to-BINXML/XPRESS conversion.
- Durable file metadata now includes high-cardinality top-value windows by
  default, and the `piv serve` path attaches that metadata the same way the tray
  path does. Count-only unfiltered `Data Limit` first-level previews can use
  those top values directly; staged cross-axis previews with already-known
  visible top members avoid grouping the full target-by-other-axis space before
  rendering.

Validate the path with:

```powershell
uv run --python 3.11 --extra dev python tools\benchmark_excel_refresh.py `
  --server-exe .\piv.exe `
  --csv .\tests\fixtures\sample_sales.csv `
  --log-transport-headers 1 `
  --warmups 0 `
  --passes 1 `
  --server-log .\var\log\excel_binary.err.log `
  --output-json .\var\log\excel_binary.json
```

## Runtime Files

- [transport.go](../../internal/server/transport.go): transport-cap parsing,
  response mode selection, and Excel compatibility policy.
- [server.go](../../internal/server/server.go): HTTP request/response boundary,
  header logging, and encoded response write path.
- [dispatcher.go](../../internal/xmla/dispatcher.go): XMLA routing, execute
  caching, and response metadata.
- [binxml.go](../../internal/xmla/soap/binxml.go): text XML to BINXML encoder.
- [binxml_decode.go](../../internal/xmla/soap/binxml_decode.go): BINXML request
  decoder.
- [response.go](../../internal/xmla/soap/response.go): SOAP response helpers.
- [mddataset.go](../../internal/xmla/execute/mddataset.go): Native MDDataSet
  response rendering.

## Excel Rules

- Transport selection follows `X-Transport-Caps-Negotiation-Flags`; do not rely
  on generic HTTP `Accept-Encoding`.
- The compressed Excel path must negotiate SX+XPRESS together.
- Pre-session probes and empty Native Execute requests have compatibility rules
  that differ from normal session-bound Native Execute responses.
- Keep `PIV_XMLA_LOG_TRANSPORT_HEADERS=1` enabled during transport changes and
  inspect `response_content_type`, `response_transport`, and `response_caps`.
- Use one waited Excel refresh pass after transport edits; a successful
  `CreatePivotTable` probe is not enough.
- Do not enable `PIV_XMLA_BINXML_MEMBERS_AXIS` by default. It reduces raw
  BINXML size, but Excel rejected the compact `Members` axis response during
  the Chicago `Block` PivotTable probe.

## Performance Direction

The accepted compressed path now avoids the largest safe MDDataSet redundancies.
The current product default keeps high-cardinality axes inside a small member
window first, because Excel still has to parse and render every visible tuple it
receives.

For the much larger uncapped Chicago `FBI Code,Primary Type,Block` drilldown
with 733,756 visible tuples, the latest default validation took `27.5 s` total:
primary server HTTP `21.3 s`, SQL `648 ms`, fetch `870 ms`, render/write
`19.4 s`, BINXML encode/buffer `478 ms`, XPRESS `340 ms`, socket/provider
consumption `18.9 s`, Excel-only remainder `6.2 s`, compressed body `25.1 MB`,
and uncompressed BINXML input `299.4 MB`. This is not primarily a SQL or
serializer problem anymore. Excel/provider consumption of a very large visible
axis is the dominant cost.

Older same-layout probes sometimes showed about `20 s` total when the
socket/provider bucket was much lower. In the current run window, pre-change
and post-change uncapped probes both sat near `28 s`; the latest transport
changes did not explain the difference. The stable engineering conclusion is
that uncapped full-data timing is sensitive to Excel/provider state, while the
server-controlled SQL, encode, and XPRESS buckets are already small.

The same product workflow should normally start at the `Data Limit` hierarchy
`All` page member, which Piv treats as `Top 1000`.
The staged cap now keeps the top N children per displayed parent, so lower-level
detail remains visible for the rows that survived the cap. The latest Chicago
installed-binary post-filter `Case Number -> Block` probe rendered 2,007 body
rows in `312 ms` total with `34 ms` server HTTP while showing Block detail below
the displayed Case Numbers. The companion post-filter `Top 2000` selection
rendered 2,002 body rows in `355 ms` total / `27 ms` server HTTP. The final
installed-binary repeated page-field visual probe completed `Top 1000`,
`Top 2000`, `All`, and `Top 1000` refreshes in about `0.52-0.62 s` while
opening the real Excel dropdown after every change. That is the practical
near-instant interaction path; the built-in PivotTable renderer still must
materialize every row when the user explicitly chooses `Full data`.

For wide high-cardinality columns, the server can now be fast while Excel is
still slow. The Chicago `Arrest` rows by `Case Number` columns probe spends
only about `46-53 ms` in DuckDB SQL for `Top 1000`/`Top 2000` after the
known-visible-member additive plan, but Excel still takes about `3.4-6.4 s` to
consume and render 1000-2000 visible columns.

The 2026-04-29 compiled-BINXML pass added two validation points:

- Microbenchmark on a 4,096-row one-axis MDDataSet: the compiled writer remains
  roughly 2x faster than the generic token encoder and cuts allocations from
  about `414k` to about `90k` per response. Absolute wall time varies under
  Excel/Defender load; the latest long benchtime run was `87.2 ms/op` generic
  versus `39.1 ms/op` compiled.
- Chicago `Block -> Case Number` limited preview, SX+XPRESS: 47,177 visible
  body rows plus `Others`, `1.96 s` Excel total, `0.70 s` primary Native server
  HTTP, `106 ms` BINXML encode/buffer, `99 ms` XPRESS, `308 ms`
  socket/Excel-consumption bucket.
- Chicago full-data `FBI Code -> Primary Type -> Block`, SX+XPRESS: current
  final default is 733,756 visible body rows, `27.5 s` Excel total, `21.3 s`
  primary Native server HTTP, SQL `648 ms`, fetch `870 ms`, BINXML
  encode/buffer `478 ms`, XPRESS `340 ms`, socket/provider consumption
  `18.9 s`, and Excel-only remainder `6.2 s`. Plain `application/sx` was
  rejected by Excel during the real Execute response, so SX+XPRESS remains the
  default.
- Compact surrogate member unique names are Excel-compatible but remain
  experimental. They cut the final stress response from `299.4 MB` to
  `270.5 MB` before XPRESS, but raised encode/buffer time enough to regress
  total latency from `20.7 s` to `29.5 s`.
- Capped Chicago `Block -> Case Number` compatibility probes after the
  wire-byte compiler pass:
  - default text `CellOrdinal`: `709 ms` final Excel total, `174 ms` server
    HTTP, `11 ms` BINXML encode/buffer, `3 ms` XPRESS, `41.6 KB` compressed
    body; an earlier same-path run completed in `288 ms`;
  - typed `CellOrdinal`: local decoder passed, but Excel rejected the Execute
    response with an external data source error;
  - `FLUSH-DEFINED-NAME-TOKENS` hot-qname rebasing: Excel accepted it, but the
    same probe was slower (`363 ms`) and slightly larger (`41.9 KB`), so it
    remains off.
- Streamed XPRESS microbenchmark after the parallel block pass:
  - 16 MB repeated BINXML-like payload, default spec compressor, sequential:
    `46.5 ms/op`, `22.4 MB/op`;
  - same payload, four parallel block workers: `8.2 ms/op`, `40.8 MB/op`.
    The extra memory is from owned in-flight chunks and ordered result buffers;
    the path is enabled only after a streamed response reaches the configured
    block threshold.
- Real Excel COM probe on uncapped Chicago
  `FBI Code -> Primary Type -> Block`, `PIV_DATA_LIMIT_VISIBLE_ROWS=0`:
  - sequential XPRESS control: `29.44 s` total, `16.83 s` primary Native HTTP,
    `1.29 s` XPRESS, `11.29 s` socket/provider consumption;
  - parallel XPRESS default: `20.35 s` total, `14.40 s` primary Native HTTP,
    `331 ms` XPRESS, `4.00 s` socket/provider consumption.
  Both runs produced 733,756 body rows and about `25.1 MB` compressed from
  `299.4 MB` of uncompressed BINXML input.
- Body-level BINXML tiling is now implemented for the compiled MDDataSet path.
  On the synthetic direct one-axis 32k-row benchmark, forced body tiling reduced
  response write time from `86.8 ms/op` to `77.6 ms/op`. On the uncapped Chicago
  Excel probe under current machine load, body tiling reduced the primary Native
  encode/buffer bucket from `527 ms` to `454 ms` while preserving the same
  `25.1 MB` compressed / `299.4 MB` uncompressed response. Total wall time did
  not improve in that run because the request was dominated by Excel/provider
  consumption of the streamed response (`~20 s` socket/write bucket).
- Real Excel COM probe on the default capped Chicago `Block -> Case Number`
  interactive path still stayed near the floor after body tiling stayed below
  its activation threshold: `267.9 ms` total, `13 ms` primary Native HTTP,
  `7 ms` render, 1,002 body rows, SX+XPRESS.
- Real Excel COM probe on the default capped Chicago
  `FBI Code -> Primary Type -> Block` interactive path stayed close to the
  user-perception floor: `250 ms` total, `9 ms` primary Native HTTP,
  `6 ms` render, 2,291 body rows, SX+XPRESS. The larger `Top 10000` member
  window completed in `626 ms` total.

## Compiled BINXML Rewrite

The implemented hot path is now:

```text
DuckDB Arrow record batches
-> direct XMLA axis entries
-> parallel compiled BINXML body tiles for large Axes/CellData
-> parallel SSAS XPRESS blocks
-> ordered socket writes
```

The current emitter compiles the MDDataSet response shape in code rather than at
runtime. It writes stable envelope/axis/cell fragments directly, predefines the
most repeated qnames before the hot body, emits numeric and boolean values as
typed BINXML atoms, reuses the response writer's text-fragment cache for
repeated strings, and leaves the generic token encoder as a compatibility
fallback when the optional MDDataSet schema is requested. For the full-data
one-axis path, DuckDB Arrow batches are consumed directly into the required
axis-entry state; XMLA still requires Axes before CellData, so Piv cannot write
arbitrary row batches to the socket before the axis members are known.

Important rules that remain true:

- assign the most repeated BINXML names/qnames to the smallest ids;
- use typed BINXML atomics for numeric/date/bool values instead of formatting
  strings;
- cache encoded string fragments for repeated low-cardinality members;
- keep deterministic Discover/schema responses eligible for final SX/SX+XPRESS
  byte caching;
- use Windows Compression API XPRESS/XPRESS_HUFF as the baseline before writing
  a custom XPRESS compressor;
- pipeline DuckDB chunks, BINXML tiles, XPRESS blocks, and ordered socket writes
  with large enough tiles to amortize overhead.

The implemented parallelism now covers the two safest transport boundaries:
complete BINXML body tiles and SSAS XPRESS blocks. The response prefix defines
the envelope and hot body qnames once; worker fragment writers borrow that
immutable dictionary and current namespace frame, emit only complete Axis tuple
or CellData ordinal ranges, and return headerless fragments to one ordered
writer. Result queues are bounded by tile count (`workers * 2`) and by encoded
byte budget (`PIV_XMLA_BINXML_TILE_MAX_INFLIGHT_BYTES`), so downstream
socket/Excel stalls apply backpressure instead of letting workers build
unbounded encoded data.

This still is not a magic fix for uncapped PivotTables. XMLA requires Axes
before CellData, and Excel must consume every visible tuple. In the Chicago
733,756-row stress case, body tile encode is now mostly hidden behind the
ordered writer, but the writer blocks on XPRESS/socket/Excel consumption of a
very large response. The next transport wins must either reduce the visible
member window or find an Excel-compatible axis representation with less repeated
parent-member payload.

Not everything from the wire-byte compiler backlog is worth enabling now. Excel
does not accept every MS-BINXML-legal encoding, so typed attributes, qname
flushing, compact axis forms, and plain `application/sx` must stay behind flags
until they win a real COM probe. The remaining transport work is mostly about
reducing visible tuple count, reducing repeated axis payload, and specializing
string/vector/buffer paths; semantic XPRESS and trained Huffman tables are later
experiments only if compression becomes hot again.

The goal is to remove whole classes of work: text formatting, XML escaping,
generic token allocation, text-to-BINXML conversion, and repeated string
transcoding. A custom XPRESS implementation should come only after this direct
BINXML path is measured and compression is still a primary bottleneck.

The remaining high-impact incremental refactors are:

1. Keep visible tuple count small with the first-class `Data Limit` top-N
   workflow; rendering hundreds of thousands of PivotTable members remains the
   dominant user-perceived cost.
2. Find an Excel-compatible hierarchical axis encoding that avoids repeating
   parent members for every child tuple. The compact `Members` axis experiment
   was rejected by Excel, so this needs real COM validation.
3. Continue pooling builders, buffers, token dictionaries, and repeated axis
   metadata where profiling still shows allocator pressure. The streaming
   BINXML writer now pools qname/name dictionaries, text caches, hot buffers,
   and repeated ancestor member templates for large direct one-axis responses.
4. Rewrite or replace XPRESS only if profiling shows compression is still a
   material CPU cost after direct BINXML and visible-row limiting.

Keep transport tests focused around the exact sequences Excel sends; small
synthetic XMLA requests are useful for unit coverage but are not a substitute
for the COM probe.
