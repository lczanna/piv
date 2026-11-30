# Development Testing Tools

This directory contains the small set of reusable development assets that are worth keeping in git. Generated captures, logs, binaries, workbooks, local certificates, and one-off probe outputs should stay out of the repository.

## Kept In Git

- `compare_xmla.py`: compare key XMLA responses against a local Power BI instance.
- `compare_trace_mdx.py`: replay MDX extracted from a Power BI Desktop Flight Recorder trace.
- `compare_profiler_trace_mdx.py`: replay MDX extracted from SQL Server Profiler XML traces.
- `consolidate_profiler_queries.py`: turn large traces into the compact query corpus.
- `find_pbi_port.py`: locate the active local Power BI Analysis Services port.
- `generate_pbi_win32com_action_mdx.py`: drive Excel PivotTable actions and collect newly emitted MDX.
- `inspect_session.py`, `replay_session_xmla.py`, `tcp_proxy.py`, `xmla_parser.py`, `xmla_proxy.py`: low-level capture and replay tools for protocol debugging.
- `reference/`: compact reference snapshots used by tests.
- `profiler_queries_consolidated.json` and `.mdx`: the reusable MDX regression corpus.
- `financials_model_pbi_compat.cubes.yaml`: the hand-authored compatibility model config.

## Not Kept In Git

- Captured traffic directories such as `recordings/`, `mitm_*`, `raw_proxy_*`, `atoti_capture/`, and `service_mdx_probe_*`.
- Per-run JSON, XML, BIN, RAW, workbook, certificate, and log outputs.
- Local server binaries and benchmark executables.
- Local caches and assistant/tool settings. A repo-root `.venv/` is ignored and may stay in the working directory.

Run `uv run --python 3.11 python tools/clean_workspace.py` from the repository root to restore this directory to the versioned reusable set.

## Main Workflows

Find the local Power BI port:

```bash
uv run --python 3.11 python lab/find_pbi_port.py
```

Compare key XMLA responses against local Power BI:

```bash
uv run --python 3.11 python lab/compare_xmla.py --pbi-port <port> --our-url http://127.0.0.1:8080/xmla
```

Replay a compact query corpus:

```bash
uv run --python 3.11 python lab/compare_profiler_trace_mdx.py ^
  --queries-json lab/profiler_queries_consolidated.json ^
  --pbi-port <port> ^
  --our-xmla-url http://127.0.0.1:8080/xmla ^
  --our-catalog auto ^
  --max-queries 10000 ^
  --skip-pbi-errors
```

Capture a short local TCP session when protocol shape matters:

```bash
uv run --python 3.11 python lab/tcp_proxy.py --auto-detect-pbi --listen-port 5555 --session <name> --force-text-xml
```

Inspect and replay that capture:

```bash
uv run --python 3.11 python lab/inspect_session.py lab/recordings/<session_dir>
uv run --python 3.11 python lab/replay_session_xmla.py lab/recordings/<session_dir> --our-url http://127.0.0.1:8080/xmla
```
