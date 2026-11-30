"""Install repository git hooks by setting core.hooksPath to .githooks."""

from __future__ import annotations

import subprocess
from pathlib import Path


def main() -> int:
    repo_root = Path(__file__).resolve().parents[1]
    hooks_dir = repo_root / ".githooks"
    if not hooks_dir.exists():
        raise SystemExit(f"Missing hooks directory: {hooks_dir}")
    subprocess.run(
        ["git", "config", "core.hooksPath", str(hooks_dir.as_posix())],
        cwd=repo_root,
        check=True,
    )
    print(f"Installed hooks path: {hooks_dir}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

