# Go XMLA Server Env Compatibility

This matrix tracks environment variable support in the root Go module.

## User settings file

End users should not need environment variables. The tray's **Settings...**
menu opens `%LOCALAPPDATA%\Piv\config.ini` (created with commented defaults),
which maps friendly keys onto the flags below: `data_limit_rows`
(`PIV_DATA_LIMIT_VISIBLE_ROWS`), `cache_dir` (`PIV_CACHE_DIR`), `cache_max_gb`
(`PIV_CACHE_MAX_GB`), `memory_limit` (`PIV_DUCKDB_MEMORY_LIMIT`), `threads`
(`PIV_DUCKDB_THREADS`), and `temp_directory` (`PIV_DUCKDB_TEMP_DIRECTORY`).
Raw `PIV_NAME = value` lines are accepted for the developer flags. An
environment variable that is already set always wins over the file. See
`internal/config`.

## Source generations and metadata enrichment

Every derived artifact is bound to a *source generation*: normalized path,
byte size, precise mtime, and a hash of the first and last 64 KiB of the
file. Parquet copies are named `<hash>.<generation>.parquet`, metadata and
ranking payloads record the generation, and the execute fast paths and
level-count caches reject anything from another generation (falling back to
live SQL). A rewrite during conversion or enrichment discards the result
instead of publishing it. Residual case: an external tool that rewrites a
file in place while preserving its exact size and mtime *and* leaving the
first and last 64 KiB unchanged is not detected.

- `PIV_FILE_METADATA_DEFER`: default `true`; `0` always enriches synchronously.
- `PIV_FILE_METADATA_DEFER_MIN_ROWS`: unset by default. When set it is an
  explicit override for reproducible comparisons: defer iff rows >= N, and
  `0` or negative never defers. When unset the default policy applies: defer
  at >= 250,000 rows, or at >= 10,000 rows when some field's approximate
  cardinality exceeds the Data Limit cap and at least two numeric columns are
  eligible for ranked sums. Background builds run one at a time.
- `PIV_FILE_METADATA_LOG`: logs stats/enrichment timings.

Metadata is stored as a compact index (`<hash>.metadata.json`) plus one
generation-named payload per ranking (`*.count.rank.json`,
`*.sum<N>.rank.json`); opening a file reads only the index.

## Data Limit column window

- `PIV_DATA_LIMIT_VISIBLE_COLUMNS`: opt-in, default `0` (off). A smaller
  default window for the column axis while Data Limit is on its default
  page; explicit Top N / Full data selections always win. Applies to
  column-only layouts and to file-backed cross-axis layouts where depth
  metadata lets the staged builder cap the column axis; the generic
  no-metadata layout still caps one axis per query.

## Cache

- `PIV_CACHE_DIR`: supported, default `%LOCALAPPDATA%\Piv\cache`; Parquet copies of CSV sources plus metadata
- `PIV_CACHE_MAX_GB`: supported, default `10`; least-recently-opened sources are evicted past this size (`0` disables eviction); loaded files and in-flight conversions are never evicted

The 2026-11 cleanup removed 41 settled tuning switches and kill switches that
no test, tool, or user relied on (for example `PIV_XMLA_XPRESS_PIPELINE`,
`PIV_DATA_LIMIT_SQL_PER_PARENT`, `PIV_DISCOVER_CACHE_ENABLED`); their former
defaults are now fixed behavior.

## Execute cache and prewarm

- `PIV_EXECUTE_CACHE_SIZE`: supported, default `8` (`internal/xmla/dispatcher.go`)
- `PIV_EXECUTE_CACHE_PIN_BASE`: supported, default `true`
- `PIV_EXECUTE_PREWARM_ENABLED`: supported, default `true`
- `PIV_EXECUTE_PREWARM_MAX_CANDIDATES`: supported, default `6` (min `0`; `0` disables predictive prewarm)
- `PIV_EXECUTE_PREWARM_MEMBERS_PER_AXIS`: supported, default `3` (min `1`)
- `PIV_EXECUTE_PREWARM_THREADS`: supported, default `2` (min `1`)
- `PIV_EXECUTE_INITIAL_PREWARM_ENABLED`: supported, default `true`
- `PIV_EXECUTE_INITIAL_PREWARM_MAX_STATEMENTS`: supported, default `4`
- `PIV_PRECACHE_DISTINCT_VALUES`: supported, default `false` (`internal/server/server.go` + discover preload cache warmup)

## Execute render internals

- `PIV_AXIS1_FRAGMENT_CACHE_SIZE`: supported, default `2` (`internal/xmla/execute/render_options.go`)
- `PIV_AXIS1_FRAGMENT_CACHE_MAX_BYTES`: supported, default `134217728` (`128 MiB`)
- `PIV_DATA_LIMIT_VISIBLE_ROWS`: supported, default `1000`; `0` disables the synthetic `Data Limit` member-window cap. The visible Excel filter defaults to the hierarchy `All` page member, which Piv treats as the default top-N cap, and exposes leaf choices `Top 1000`, `Top 2000`, `Top 5000`, `Top 10000`, and `Full data`. The All member's display caption is `Default (Top <n>)` following this flag (plain `All` when set to `0`), while its unique name stays `[Data Limit].[Data Limit].[All]` so saved workbooks keep working
- `PIV_DATA_LIMIT_SQL_PUSH`: supported, default `true`; pushes `Data Limit` hierarchy limiting into SQL so high-cardinality drilldowns do not materialize the full leaf result before adding the `Others` row
- `PIV_DATA_LIMIT_SQL_STAGED`: supported, default `true`; for eligible one-axis previews, runs staged source-table aggregate queries by hierarchy depth instead of ranking the full leaf rollup. Additive measures derive `Others` by subtraction, while `AVG`, `MIN`, `MAX`, and `distinctcount` use an exact hidden-window aggregate
- `PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES`: supported, default `5000`; maximum nested visible tuple budget for staged per-parent `Data Limit` drilldowns after the first hierarchy level. Deeper child windows divide this budget across already-visible parents while keeping at least one child per parent. Set `0` to disable the nested budget and use the selected top-N at every parent
- `PIV_DATA_LIMIT_LEVEL_COUNT_CACHE`: supported, default `true`; caches staged `Data Limit` hierarchy level counts by file/source/filter/dimension signature so repeated field changes do not re-scan counts
- `PIV_DATA_LIMIT_LEVEL_COUNT_DISK_CACHE`: supported, default `true`; persists staged level-count cache entries beside the per-file metadata as `*.metadata.json.levelcounts.json`, or at a source-fingerprint cache path for the dev `piv serve` path, so restarted sessions can reuse cold `Data Limit` depth counts without another scan
- `PIV_DATA_LIMIT_QUERY_RESULT_CACHE`: supported, default `true`; caches small staged `Data Limit` aggregate result payloads in-process by source fingerprint and SQL text, so repeated identical Excel Execute requests do not rerun the visible-window aggregate
- `PIV_DATA_LIMIT_PROMOTE_TOPN_CACHE`: supported, default `false`; when enabled, the first staged high-cardinality level fetch is promoted to the largest configured Data Limit window so changing `Top 1000` to `Top 2000`, `Top 5000`, or `Top 10000` can reuse the same first-level aggregate result instead of rerunning the expensive group-by. The production default fetches only the selected window because normal `All`/`Top 1000` page-filter interactions should not pay for larger windows before the user asks for them
- `PIV_DATA_LIMIT_PROMOTED_TOPN_LIMIT`: supported, default `10000`; maximum first-level visible window fetched when `PIV_DATA_LIMIT_PROMOTE_TOPN_CACHE` is enabled
- `PIV_XMLA_DIRECT_AXIS_MEMBER_CACHE_MIN_ROWS`: supported, default `65536`; minimum direct one-axis entry count before the repeated ancestor member cache is used
- `PIV_XMLA_COMPILED_BINXML_DIRECT`: supported, default `true`; uses the compiled direct BINXML byte emitter for the one-axis direct Execute path instead of routing that response through generic XML token events
- `PIV_XMLA_BINXML_PARALLEL_TILES`: supported, default `true`; for large compiled BINXML MDDataSet bodies, encodes complete Axis tuple ranges and CellData ordinal ranges on a bounded worker pool, then appends headerless fragments through one ordered writer using the parent response's immutable qname dictionary
- `PIV_XMLA_BINXML_TILE_MIN_ITEMS`: supported, default `65536`; minimum Axis/CellData item count before body-level BINXML tiling is used. Small capped previews stay on the lower-overhead serial direct writer
- `PIV_XMLA_BINXML_TILE_ITEMS`: supported, default `4096`; target tuple/cell count per BINXML body tile
- `PIV_XMLA_BINXML_TILE_WORKERS`: supported, default `auto`; auto uses roughly one quarter of `GOMAXPROCS`, clamped to 2-4 workers and never above the tile count
- `PIV_XMLA_BINXML_TILE_LOG`: supported, default `false`; logs aggregate body-tile diagnostics. `PIV_XMLA_LOG_EXECUTE_STAGES=1` also enables these lines
- `PIV_NATIVE_BYTES_RESPONSE`: supported, default `true`
- `PIV_ORDER_ALIGNED_LOOKUP`: supported, default `true` (controls context-evaluator fast path)
- `PIV_RAW_AXIS_XML`: supported, default `true`
- `PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE`: supported, default `true`; caches the uncompressed transport envelope of streamed Native Execute responses per dispatcher, keyed by normalized statement, transport mode, and a stat signature of the backing data file (not by session). Excel opens a fresh session per refresh, so hits patch the fixed-length session GUID inside the cached envelope (UTF-8 and UTF-16LE encodings) to the requesting session and replay through the normal transport pipeline: planning, SQL, and rendering are skipped, only XPRESS re-runs. BeginSession and session-less requests are never cached, and envelopes that do not embed the session GUID are not stored
- `PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_MAX_BYTES`: supported, default `67108864` (`64 MiB`); total byte budget before LRU eviction
- `PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_MAX_ENTRY_BYTES`: supported, default `33554432` (`32 MiB`); uncompressed envelopes larger than this are not captured
- `PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_TTL_SECONDS`: supported, default `600`; entry lifetime backstop

## Discover/member behavior

- `PIV_DISCOVER_CACHE_SIZE`: supported, default `128`; maximum cached Discover/schema response bodies per dispatcher before LRU eviction
- `PIV_MEMBER_LOW_CARDINALITY_MAX`: supported for discover member-tier selection (default `1000`)
- `PIV_MEMBER_HIGH_CARDINALITY_MAX`: supported for discover member-tier selection (default `20000`)
- `PIV_MEMBER_MID_CARDINALITY_TOP_LIMIT`: supported for mid-cardinality top-member sampling (default `200`)
- `PIV_MEMBER_SEARCH_LIMIT`: supported, default `200` (`internal/xmla/discover/helpers.go`)
- `PIV_LAST_SCHEMA_UPDATE`: supported, default `2025-01-01T00:00:00` (`internal/xmla/discover/handler.go`)

## Streaming/transport

- `PIV_XMLA_STREAMING_ENABLED`: supported, default `true` (`internal/server/server.go`)
- `PIV_XMLA_STREAMING_MIN_BYTES`: supported, default `262144`
- `PIV_XMLA_MAX_REQUEST_BYTES`: supported, default `67108864`
- `PIV_XMLA_MAX_RESPONSE_BYTES`: supported, default `0` (disabled); set for defensive test runs that should fail before sending very large XMLA responses
- `PIV_EXECUTE_STREAM_CACHE`: supported, default `false` (when disabled, execute responses at/above streaming threshold are not inserted into execute cache)
- `PIV_XMLA_ENABLE_RESPONSE_SX`: supported, default `true`; set `0` only for compatibility debugging of the plain text XMLA path
- `PIV_XMLA_ENABLE_RESPONSE_XPRESS`: supported, default follows `PIV_XMLA_ENABLE_RESPONSE_SX` and is normally `true`; set `0` only for compatibility debugging of uncompressed BINXML
- `PIV_XMLA_BINARY_ALL`: supported, default `true`; uses the Excel-validated Atoti-style SX+XPRESS transport for all post-negotiation responses
- `PIV_XMLA_RESPONSE_TRANSPORT_POLICY`: experimental, default `auto`; can force `sx+xpress`, `sx`, `text_xpress`, or `text` for non-empty Native Execute benchmarking. Excel COM validation on 2026-04-29 still rejected plain `application/sx`, so do not use `sx` as a product default
- `PIV_XMLA_TRANSPORT_ENCODE_CACHE`: supported, default `true`; caches small final transport-encoded response bytes so repeated deterministic Discover/schema responses do not repeatedly pay text-to-BINXML and XPRESS work
- `PIV_XMLA_TRANSPORT_ENCODE_CACHE_MAX_SOURCE_BYTES`: supported, default `1048576`; largest pre-encoded response body eligible for the final transport encode cache
- `PIV_XMLA_TRANSPORT_ENCODE_CACHE_MAX_ENCODED_BYTES`: supported, default `4194304`; largest encoded response body retained in the final transport encode cache
- `PIV_XMLA_XPRESS_PARALLEL`: supported, default `true`; for large streamed SX+XPRESS responses using the default pure-Go spec compressor, compresses independent 64 KB SSAS XPRESS blocks on a bounded worker pool and emits them through one ordered writer. Cabinet/RTL compressor modes stay sequential because their handles/workspaces are stateful
- `PIV_XMLA_XPRESS_PARALLEL_WORKERS`: supported, default `auto`; auto uses roughly one quarter of `GOMAXPROCS`, clamped to 2-4 workers, and disables itself on very small machines
- `PIV_XMLA_XPRESS_PARALLEL_MIN_CHUNKS`: supported, default `16`; number of 64 KB SSAS XPRESS blocks buffered before a streamed response switches from the sequential compressor path to the parallel block path
- `PIV_XMLA_BINXML_OMIT_DIMENSION_PROPS`: supported, default `PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME` for BINXML Native responses; set `0` to echo requested member properties exactly
- `PIV_XMLA_BINXML_OMIT_MEMBER_HIERARCHY_ATTR`: supported, default `true` for BINXML Native responses; set `0` to include each member's redundant `Hierarchy` attribute
- `PIV_XMLA_BINXML_OMIT_MEMBER_LNAME`: supported, default `true` for BINXML Native responses; set `0` to include each member's redundant `LName` element
- `PIV_XMLA_BINXML_OMIT_VALUE_XSI_TYPE`: supported, default `true` for BINXML Native responses; set `0` to include `xsi:type` on cell values
- `PIV_XMLA_BINXML_OMIT_ZERO_DISPLAY_INFO`: supported, default `false`; Excel currently rejects omitting zero `DisplayInfo`, so this should stay disabled outside experiments
- `PIV_XMLA_BINXML_FLUSH_HOT_QNAMES`: experimental, default `false`; emits `FLUSH-DEFINED-NAME-TOKENS` after `OlapInfo` and redefines hot Axis/CellData qnames with compact ids. Excel COM accepted the capped Chicago probe on 2026-04-29, but it was slower and slightly larger than the default, so keep it disabled unless profiling a specific full-data response
- `PIV_XMLA_BINXML_MEMBERS_AXIS`: supported, default `false`; Excel rejected the compact `Members` axis form in the Chicago PivotTable probe, so this remains experimental only
- `PIV_XMLA_COMPACT_MEMBER_UNAMES`: supported, default `false`; experimental session-local surrogate member unique names for Native Execute responses. Excel accepts the tested Chicago layouts and later MDX is rewritten back to original unique names, but the 2026-04-29 uncapped Chicago stress runs reduced compressed bytes while increasing layout/encode time, so this remains off by default
- `PIV_XMLA_COMPACT_MEMBER_UNAMES_AUTO`: supported, default `false`; experimental automatic surrogate unique-name compaction for large direct one-axis responses. It is intentionally disabled because current COM probes did not improve wall-clock latency
- `PIV_XMLA_COMPACT_MEMBER_UNAMES_AUTO_MIN_ROWS`: supported, default `65536`; minimum direct one-axis entry count before the experimental automatic surrogate-name compactor can run

## Diagnostics

- `PIV_XMLA_LOG_EXECUTE_STAGES`: supported, default `false`; logs Execute parse/prepare/translate/sql/fetch/render timings plus `execute_detail` layout, axis, Data Limit, cell-eval, and render-write buckets for streamed Native Execute
- `PIV_XMLA_LOG_HTTP_TIMING`: supported, default `false`; logs request read/dispatch/write/total timings plus `http_stream_detail` encode-or-buffer, XPRESS-compress, and socket-write buckets for streamed Native Execute
- `PIV_XMLA_LOG_TRANSPORT_HEADERS`: supported, default `false`; logs negotiated request/response transport modes and capability flags

## File loading / CLI

- `PIV_FILE_METADATA_DEFER`: supported, default `true`; serves the first request from the cheap single-scan stats metadata and finishes top-value/rollup scans on a background goroutine, atomically swapping the enriched metadata into the serving backend and persisting it when complete. Until enrichment lands, member lookups fall back to live SQL
- `PIV_FILE_METADATA_DEFER_MIN_ROWS`: supported, default `250000`; sources below this row count enrich synchronously since the scans are fast and deterministic tests rely on immediately persisted metadata
- `PIV_FILE_METADATA_LOG`: supported, default `false`; logs metadata stats/enrich stage timings
- `PIV_AUTO_PARQUET_MIN_BYTES`: supported, default `104857600` (`cmd/piv/duckdb_common.go`)
- `PIV_AUTO_SORT_COLUMNS`: supported, default unset; optional CSV load-time `ORDER BY` column list for experimental pre-sort (`cmd/piv/duckdb_common.go`)
- `PIV_AUTO_SORT_PREFIX_BYTES`: supported, default `8`; byte prefix used by experimental CSV load-time sort expressions (`cmd/piv/duckdb_common.go`)
- `CUBE_CONFIG`: supported as fallback for `piv serve` when `--model` is omitted (`cmd/piv/serve.go`)

## SQL formatting

- `PIV_SQL_FMTVALUE`: supported, default `false`; opt in only when testing SQL-side formatted-value projection (`internal/sql/translator.go`)
- `PIV_SQL_FMTVALUE_COUNT_IN_SQL`: supported, default `false`
- `PIV_DUCKDB_LOG_QUERY_MAX_CHARS`: supported, default `4000`; maximum characters from each normalized DuckDB SQL statement written to logs. Set `0` for full SQL logging during focused debugging

## DuckDB runtime and diagnostics

- `PIV_DUCKDB_THREADS`: supported; explicit positive integer or `auto`
- `PIV_DUCKDB_MEMORY_LIMIT`: supported; passed to DuckDB `memory_limit`
- `PIV_DUCKDB_TEMP_DIRECTORY`: supported; passed to DuckDB `temp_directory`
- `PIV_DUCKDB_EXPLAIN_ANALYZE`: supported, default `false` (`internal/sql/backend_duckdb.go`; logs `EXPLAIN ANALYZE` output before query execution)

## Notes

- DuckDB-tagged builds require CGO toolchain setup on Windows.
- Verified local setup (2026-03-02): `go1.26.0` + WinLibs POSIX UCRT GCC (`gcc`/`g++`) for `-tags duckdb`.
- For parity validation, use `piv replay` against Python and Go endpoints with captured SOAP fixtures.
- For quick env-set diffs, run `uv run --python 3.11 python tools/env_compat_report.py --output lab/go_env_compat_report.json`.
