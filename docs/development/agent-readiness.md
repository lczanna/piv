# Agent Readiness Plan

This document defines what "easy for an agent to work with" means in this repo.

## What Good Looks Like

- One behavior lives in one obvious module.
- Parse, plan, execute, render, and transport stay separated.
- Large compatibility rules are named and tested instead of hidden inside request handlers.
- Generated captures/logs never drown out source search results.
- High-risk protocol, metadata, and Execute behavior has focused tests.

## Current Focus

The Go implementation is the primary path. The highest-value refactor targets are:

- `internal/xmla/execute/mddataset*.go`: large response rendering and cellset layout.
- `internal/xmla/execute/plan.go`: MDX-to-execution planning and cache-key stability.
- `internal/server/transport.go`: Excel transport negotiation and binary/compressed response policy.
- `internal/xmla/soap/binxml*.go`: BINXML encode/decode coverage and direct token streaming.
- `internal/xmla/discover/`: metadata rowsets and member discovery.

## Metrics

Use:

```bash
uv run --python 3.11 python tools/agent_readiness_report.py
```

The report scans Go and Python source, skips generated/local folders, and reports the largest files plus the branchiest runtime functions.

Recommended thresholds:

- Runtime file size: less than 900 LOC.
- Runtime function span: less than 120 lines.
- Runtime function branch nodes: less than 40.
- Test file size: less than 900 LOC.

Use check mode when you want enforcement:

```bash
uv run --python 3.11 python tools/agent_readiness_report.py --check ^
  --max-runtime-file-loc 900 ^
  --max-runtime-func-span 120 ^
  --max-runtime-func-branches 40 ^
  --max-test-file-loc 900
```

## Refactor Sequence

1. Keep transport policy isolated in `internal/server/transport.go` and preserve Excel COM coverage for every change.
2. Split MDDataSet rendering into direct BINXML token writing, axis layout, cell emission, and compression/streaming pieces.
3. Keep discover rowset families in focused files as metadata coverage grows.
4. Add focused tests before extracting shared behavior from compatibility paths.
5. Retire Python implementation code only after Go has stable release CI and real Excel validation coverage.
