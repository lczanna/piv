"""
Build Python-vs-Go environment variable compatibility report.

Scans `python/piv_server/` + `python/piv_cli/` for Python-side env names and
the root Go module for Go-side env names, then writes a JSON report with
supported/missing sets.
"""
from __future__ import annotations

import argparse
import json
import re
from pathlib import Path


ENV_RE = re.compile(r"\bPIV_[A-Z0-9_]+\b")


def _scan_env_vars(root: Path, suffix: str) -> set[str]:
    out: set[str] = set()
    for path in root.rglob(f"*{suffix}"):
        text = path.read_text(encoding="utf-8", errors="ignore")
        out.update(ENV_RE.findall(text))
    return out


def main() -> None:
    parser = argparse.ArgumentParser(description="Generate env compat report between Python and Go implementations.")
    parser.add_argument("--output", default="lab/go_env_compat_report.json")
    args = parser.parse_args()

    py = _scan_env_vars(Path("python/piv_server"), ".py") | _scan_env_vars(Path("python/piv_cli"), ".py")
    go = _scan_env_vars(Path("cmd"), ".go") | _scan_env_vars(Path("internal"), ".go")

    report = {
        "python_count": len(py),
        "go_count": len(go),
        "python_only_missing_in_go": sorted(py - go),
        "go_only_not_in_python": sorted(go - py),
        "shared": sorted(py & go),
    }

    out_path = Path(args.output)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(report, indent=2), encoding="utf-8")

    print(f"env compat report written: {out_path}")
    print(f"python_count={report['python_count']} go_count={report['go_count']}")
    print(f"missing_in_go={len(report['python_only_missing_in_go'])}")


if __name__ == "__main__":
    main()
