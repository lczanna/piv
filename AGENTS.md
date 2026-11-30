# AGENTS

## Windows Path And Sandbox Notes

This repository is commonly developed from a OneDrive-backed Windows workspace.
Prefer plain filesystem paths, not provider-qualified or extended paths, when
passing paths to .NET, Go, Python, or external binaries. In PowerShell,
`(Get-Item .).FullName` is safer than `Resolve-Path` for paths passed to tools.

## Repository Layout

- `cmd/`, `internal/`, `testdata/`, `go.mod`: primary Go implementation.
- `python/`: legacy/reference Python CLI and XMLA server.
- `tools/`: repo maintenance, benchmark, replay, and cleanup scripts.
- `lab/`: reusable protocol investigation assets and reference captures.
- `docs/`: architecture, transport, development, and benchmark docs.
- `examples/`: hand-authored example model configs.
- `var/log/`: ignored local logs and generated artifacts.

## Practical Defaults

- Always use `uv` for Python commands.
- Run Go commands from the repository root; `go.mod` is at the root.
- Set repo-local Go cache/temp directories before Go build/test commands:
  - `GOCACHE=<repo>\.tmp_go_cache_*`
  - `GOTMPDIR=<repo>\.tmp_go_tmp_*`
  - set `TEMP` and `TMP` to the same temp directory as `GOTMPDIR`.
- Create those cache/temp directories before using them.
- Use `127.0.0.1` instead of `localhost` for local benchmark clients.
- Expect Git writes such as `git add` and `git commit` to need escalation.
- Git may warn about the user's global excludes file; treat that as sandbox noise if repo output is otherwise valid.
- Winget command aliases can fail; use the real uv binary under `%LOCALAPPDATA%\Microsoft\WinGet\Packages\astral-sh.uv_*\uv.exe` when needed.
- If `apply_patch` fails in this workspace, use PowerShell literal read/replace/write with `[System.Text.UTF8Encoding]::new($false)` and verify with `git diff`.
- Do not use `Set-Content -Encoding UTF8` for source rewrites; Windows PowerShell can inject a UTF-8 BOM.
- Cleanup generated files with `uv run --python 3.11 python tools\clean_workspace.py`.

## Windows Process Notes

- `Start-Process` can fail because both `Path` and `PATH` exist in the process environment.
  Clear the duplicate uppercase variable before launching children:
  `[System.Environment]::SetEnvironmentVariable('PATH', $null, 'Process')`
- `Start-Process -ArgumentList` is fragile with paths containing spaces or parentheses.
  Pass one quoted argument string, for example:
  `serve "C:\Users\you\Downloads\archive (2)\chicago crimes.csv" --port 8106 --no-open`
- If a long PowerShell benchmark wrapper is rejected by shell policy, split the
  steps or use `uv run --python 3.11 python -` with `subprocess.Popen(...)`.

## XMLA And Excel Validation

- For cold-path timing runs, disable execute cache and predictive prewarm:
  - `PIV_EXECUTE_CACHE_SIZE=0`
  - `PIV_EXECUTE_CACHE_PIN_BASE=0`
  - `PIV_EXECUTE_PREWARM_ENABLED=0`
- For timing decomposition, enable:
  - `PIV_XMLA_LOG_EXECUTE_STAGES=1`
  - `PIV_XMLA_LOG_HTTP_TIMING=1`
  - `PIV_XMLA_LOG_TRANSPORT_HEADERS=1`
- For BINXML request/response debugging, also enable:
  - `PIV_XMLA_LOG_DECODED_REQUESTS=1`
- Use `tools/benchmark_execute_breakdown.py` to compare client timing with
  server read/dispatch/write timing.
- Manual XMLA requests are easy to corrupt with PowerShell here-strings. Start
  from known-good SOAP `Execute` envelopes in `tests/test_app_execute_cache.py`
  or `internal/xmla/integration/helpers_duckdb_test.go`, and only replace the
  MDX `Statement` and `Format`.
- A `CreatePivotTable` probe is not enough for transport work. After transport
  changes, run at least one waited refresh pass with
  `tools/benchmark_excel_refresh.py`.
- The currently supported compressed Excel path is Atoti-style negotiated
  `binary_all` SX+XPRESS. Validate it with:
  `tools/benchmark_excel_refresh.py --enable-response-sx 1 --enable-response-xpress 1 --binary-all 1 --warmups 0 --passes 1`

## Known Excel Transport Rules

- Pre-session `DISCOVER_PROPERTIES` stays `text/xml`, but when `binary_all`
  SX+XPRESS is enabled it advertises response SX+XPRESS caps so Excel enters the
  all-binary negotiated sequence.
- Empty Native `Execute` probes are text in direct plain-SX mode, but are binary
  XPRESS in the supported `binary_all` SX+XPRESS path.
- Keep `PIV_XMLA_LOG_TRANSPORT_HEADERS=1` on during transport probes and inspect
  `response_content_type`, `response_transport`, and `response_caps`.
