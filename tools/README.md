# Tools

Repository maintenance, benchmark, replay, and cleanup scripts live here.

Use `uv` for every Python tool invocation:

```powershell
uv run --python 3.11 python tools\clean_workspace.py --dry-run
uv run --python 3.11 --extra dev python tools\agent_readiness_report.py
uv run --python 3.11 --extra dev python tools\benchmark_excel_matrix.py --profile smoke
```

Tooling should be importable as `tools.<module>` from tests. Keep scripts
deterministic, avoid writing outside the repository by default, and send
generated logs or artifacts to `var/log/`.
