# Local Artifacts

`var/log/` is the default location for generated logs, Excel workbooks, and
other local artifacts. `var/benchmarks/` is the default location for generated
benchmark matrices, synthetic datasets, built benchmark binaries, and per-case
Excel logs.

Only placeholder files such as `var/log/.gitkeep` should be tracked. Clean this
area with:

```powershell
uv run --python 3.11 python tools\clean_workspace.py
```
