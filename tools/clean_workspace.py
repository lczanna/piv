"""Clean generated artifacts while preserving reusable dev assets.

Usage:
    uv run --python 3.11 python tools/clean_workspace.py
    uv run --python 3.11 python tools/clean_workspace.py --dry-run
"""

from __future__ import annotations

import argparse
import os
import shutil
import stat
from pathlib import Path


KEEP_LAB_FILES = {
    "__init__.py",
    "README.md",
    "compare_profiler_trace_mdx.py",
    "compare_trace_mdx.py",
    "compare_xmla.py",
    "consolidate_profiler_queries.py",
    "financials_model_pbi_compat.cubes.yaml",
    "find_pbi_port.py",
    "generate_pbi_win32com_action_mdx.py",
    "inspect_session.py",
    "profiler_queries_consolidated.json",
    "profiler_queries_consolidated.mdx",
    "replay_session_xmla.py",
    "tcp_proxy.py",
    "xmla_parser.py",
    "xmla_proxy.py",
}

KEEP_LAB_DIRS = {
    "reference",
}


class Cleaner:
    def __init__(self, root: Path, dry_run: bool) -> None:
        self.root = root
        self.dry_run = dry_run
        self.deleted: list[Path] = []
        self.skipped: list[tuple[Path, str]] = []

    def _on_rmtree_error(self, func, path, _exc_info) -> None:
        try:
            os.chmod(path, stat.S_IWRITE | stat.S_IREAD)
            func(path)
        except Exception as exc:
            self.skipped.append((Path(path), str(exc)))

    def remove_file(self, path: Path) -> None:
        if not path.exists():
            return
        if self.dry_run:
            self.deleted.append(path)
            return
        try:
            path.unlink()
            self.deleted.append(path)
        except Exception as exc:
            self.skipped.append((path, str(exc)))

    def remove_tree(self, path: Path) -> None:
        if not path.exists():
            return
        if self.dry_run:
            self.deleted.append(path)
            return
        try:
            shutil.rmtree(path, onerror=self._on_rmtree_error)
            if not path.exists():
                self.deleted.append(path)
        except Exception as exc:
            self.skipped.append((path, str(exc)))

    def clean(self) -> None:
        for rel in (".pytest_cache", "piv.egg-info", ".claude"):
            self.remove_tree(self.root / rel)

        for rel in ("piv_bench.exe", "piv_bench_orig.exe", "ms-binxml.pdf"):
            self.remove_file(self.root / rel)

        for pattern in ("*.exe", "*.exe~"):
            for path in self.root.glob(pattern):
                self.remove_file(path)
        for pattern in (".tmp_go_cache*", ".tmp_go_tmp*"):
            for path in self.root.glob(pattern):
                if path.is_dir():
                    self.remove_tree(path)
                else:
                    self.remove_file(path)
        go_testdata_dir = self.root / "testdata"
        self.remove_tree(go_testdata_dir / "replay_diffs")
        for path in go_testdata_dir.glob("*.cubes.yaml"):
            self.remove_file(path)

        for cache_dir in self.root.rglob("__pycache__"):
            if cache_dir.is_dir():
                if ".venv" in cache_dir.relative_to(self.root).parts:
                    continue
                self.remove_tree(cache_dir)

        logs_dir = self.root / "var" / "log"
        if logs_dir.exists():
            for child in logs_dir.iterdir():
                if child.name == ".gitkeep":
                    continue
                if child.is_dir():
                    self.remove_tree(child)
                else:
                    self.remove_file(child)
            if not self.dry_run:
                logs_dir.mkdir(parents=True, exist_ok=True)
                (logs_dir / ".gitkeep").touch(exist_ok=True)

        self.remove_tree(self.root / "var" / "benchmarks")

        lab_dir = self.root / "lab"
        if lab_dir.exists():
            for child in lab_dir.iterdir():
                if child.is_dir():
                    if child.name not in KEEP_LAB_DIRS:
                        self.remove_tree(child)
                elif child.name not in KEEP_LAB_FILES:
                    self.remove_file(child)


def main() -> int:
    parser = argparse.ArgumentParser(description="Clean generated workspace artifacts.")
    parser.add_argument("--dry-run", action="store_true", help="Print what would be deleted.")
    args = parser.parse_args()

    root = Path(__file__).resolve().parents[1]
    cleaner = Cleaner(root=root, dry_run=args.dry_run)
    cleaner.clean()

    mode = "would delete" if args.dry_run else "deleted"
    print(f"{mode}: {len(cleaner.deleted)} path(s)")
    for path in cleaner.deleted:
        print(f"  {path.relative_to(root)}")

    if cleaner.skipped:
        print(f"skipped: {len(cleaner.skipped)} path(s)")
        for path, reason in cleaner.skipped:
            rel = path.relative_to(root) if path.is_absolute() and str(path).startswith(str(root)) else path
            print(f"  {rel}: {reason}")
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
