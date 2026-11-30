# Python Reference

This directory contains the original Python CLI and XMLA server. The Go module
at the repository root is the primary implementation; Python remains for:

- parity checks while Go coverage catches up,
- helper code used by development tools,
- reference behavior when debugging protocol regressions.

The package layout is configured in `pyproject.toml`. Run Python checks through
`uv` from the repository root:

```powershell
uv run --python 3.11 --extra dev python -m pytest tests -q
```
