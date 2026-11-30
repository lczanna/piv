# Go XMLA Cutover Checklist

This checklist defines the release gate and rollback path for switching from Python XMLA to Go XMLA.

## Pre-cutover gate

- `go test ./...` passes in the root Go module.
- `go test -tags duckdb ./...` passes with CGO toolchain configured.
- CI workflow `go-port-ci` is green (Go tests + endpoint integration tests).
- Replay fixture pack passes with zero mismatches:
  - `piv replay --go-url <go> --python-url <py> <fixture_dir>`
- Benchmark gate:
  - MDDataSet 40K rows under 500 ms.
  - MDDataSet 127K rows under 2 s.
  - Python baseline snapshot for 40K/127K captured (`uv run --python 3.11 python tools/benchmark_python_mddataset.py`).
  - Session/cache load harness executed (`uv run --python 3.11 python tools/loadtest_xmla_sessions.py --url <endpoint> --exclude-fixture req_008_execute_unknown_cube.xml`).
- Env-compat gate:
  - `uv run --python 3.11 python tools/env_compat_report.py --output lab/go_env_compat_report.json`
  - Remaining Python-only env flags are reviewed/accepted before cutover.
- Excel manual session smoke completed:
  - connect
  - expand/collapse
  - move fields between rows, columns, and filters/page fields
  - filter member selection, including empty and multi-value member restrictions
  - drill

## Cutover steps

1. Freeze Python and Go revisions (record commit hashes).
2. Deploy Go server with feature flags matching Python defaults.
3. Route initial canary users to Go endpoint.
4. Monitor:
   - request latency p50/p95
   - SOAP fault rates
   - cache hit rate
   - memory growth
5. Expand traffic gradually to 100%.

## Rollback triggers

- Sustained fault-rate regression.
- Critical protocol incompatibility (Excel/Power BI cannot complete session).
- Performance regression beyond agreed SLO.
- Data correctness mismatch confirmed against Python oracle.

## Rollback steps

1. Switch endpoint routing back to Python server.
2. Disable Go prewarm/background routines.
3. Preserve Go logs and replay diffs for postmortem.
4. Re-run replay pack against failing scenario.
5. File parity/perf incident with:
   - request fixture
   - Python response
   - Go response
   - SQL emitted by both implementations

## Post-cutover

- Keep Python reference server available for forensic replay.
- Keep replay fixture pack in CI to prevent regressions.
- Record final env-compat matrix deltas in `docs/development/env-flags.md`.
