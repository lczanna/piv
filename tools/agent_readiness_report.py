"""Generate codebase metrics useful for agent-oriented refactoring.

Usage:
  uv run --python 3.11 python tools/agent_readiness_report.py
  uv run --python 3.11 python tools/agent_readiness_report.py --json
  uv run --python 3.11 python tools/agent_readiness_report.py --check --max-runtime-file-loc 1200
"""

from __future__ import annotations

import argparse
import ast
import json
import re
from dataclasses import asdict, dataclass
from pathlib import Path


@dataclass
class FunctionMetric:
    path: str
    name: str
    line: int
    span: int
    branches: int
    bucket: str  # runtime | tests


@dataclass
class FileMetric:
    path: str
    loc: int
    bucket: str  # runtime | tests | other


RUNTIME_PREFIXES = ("cmd/", "internal/", "python/piv_server/", "python/piv_cli/")
TEST_PREFIX = "tests/"
SKIP_DIRS = {
    ".git",
    ".github",
    ".pytest_cache",
    ".tmp_go_cache",
    ".tmp_go_tmp",
    ".venv",
    "__pycache__",
    "lab",
    "var",
}
GO_FUNC_RE = re.compile(r"^\s*func\s+(?:\([^)]*\)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\(")
GO_BRANCH_RE = re.compile(r"\b(if|for|switch|case|select|go|defer)\b|&&|\|\|")


def classify_bucket(rel_path: str) -> str:
    if rel_path.startswith(TEST_PREFIX) or rel_path.endswith("_test.go"):
        return "tests"
    if rel_path.startswith(RUNTIME_PREFIXES):
        return "runtime"
    return "other"


def should_skip(path: Path) -> bool:
    for part in path.parts:
        if part in SKIP_DIRS or part.startswith(".tmp_go_cache") or part.startswith(".tmp_go_tmp"):
            return True
    return False


def python_branch_count(node: ast.AST) -> int:
    total = 0
    for sub in ast.walk(node):
        if isinstance(
            sub,
            (
                ast.If,
                ast.For,
                ast.While,
                ast.Try,
                ast.Match,
                ast.With,
                ast.BoolOp,
                ast.IfExp,
                ast.comprehension,
            ),
        ):
            total += 1
    return total


def python_function_metrics(rel: str, text: str, bucket: str) -> list[FunctionMetric]:
    try:
        tree = ast.parse(text)
    except SyntaxError:
        return []

    funcs: list[FunctionMetric] = []
    for node in ast.walk(tree):
        if not isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
            continue
        if not hasattr(node, "end_lineno"):
            continue
        funcs.append(
            FunctionMetric(
                path=rel,
                name=node.name,
                line=node.lineno,
                span=node.end_lineno - node.lineno + 1,
                branches=python_branch_count(node),
                bucket=bucket,
            )
        )
    return funcs


def go_function_metrics(rel: str, text: str, bucket: str) -> list[FunctionMetric]:
    lines = text.splitlines()
    funcs: list[FunctionMetric] = []
    idx = 0
    while idx < len(lines):
        match = GO_FUNC_RE.match(lines[idx])
        if not match:
            idx += 1
            continue

        start = idx
        balance = 0
        seen_body = False
        while idx < len(lines):
            line = lines[idx]
            balance += line.count("{") - line.count("}")
            seen_body = seen_body or "{" in line
            idx += 1
            if seen_body and balance <= 0:
                break

        block = "\n".join(lines[start:idx])
        funcs.append(
            FunctionMetric(
                path=rel,
                name=match.group(1),
                line=start + 1,
                span=idx - start,
                branches=len(GO_BRANCH_RE.findall(block)),
                bucket=bucket,
            )
        )
    return funcs


def load_metrics(root: Path) -> tuple[list[FileMetric], list[FunctionMetric]]:
    files: list[FileMetric] = []
    funcs: list[FunctionMetric] = []

    for path in root.rglob("*"):
        if path.is_dir() or should_skip(path):
            continue
        if path.suffix not in {".go", ".py"}:
            continue

        rel = str(path.relative_to(root)).replace("\\", "/")
        bucket = classify_bucket(rel)
        text = path.read_text(encoding="utf-8-sig", errors="ignore")
        files.append(FileMetric(path=rel, loc=len(text.splitlines()), bucket=bucket))

        if path.suffix == ".py":
            funcs.extend(python_function_metrics(rel, text, bucket))
        elif path.suffix == ".go":
            funcs.extend(go_function_metrics(rel, text, bucket))

    return files, funcs


def check_thresholds(
    files: list[FileMetric],
    funcs: list[FunctionMetric],
    *,
    max_runtime_file_loc: int | None,
    max_test_file_loc: int | None,
    max_runtime_func_span: int | None,
    max_runtime_func_branches: int | None,
) -> list[str]:
    violations: list[str] = []

    if max_runtime_file_loc is not None:
        for metric in files:
            if metric.bucket == "runtime" and metric.loc > max_runtime_file_loc:
                violations.append(f"runtime file too large: {metric.path} ({metric.loc} > {max_runtime_file_loc})")
    if max_test_file_loc is not None:
        for metric in files:
            if metric.bucket == "tests" and metric.loc > max_test_file_loc:
                violations.append(f"test file too large: {metric.path} ({metric.loc} > {max_test_file_loc})")
    if max_runtime_func_span is not None:
        for metric in funcs:
            if metric.bucket == "runtime" and metric.span > max_runtime_func_span:
                violations.append(
                    f"runtime function too long: {metric.path}:{metric.line} {metric.name} "
                    f"({metric.span} > {max_runtime_func_span})"
                )
    if max_runtime_func_branches is not None:
        for metric in funcs:
            if metric.bucket == "runtime" and metric.branches > max_runtime_func_branches:
                violations.append(
                    f"runtime function too branchy: {metric.path}:{metric.line} {metric.name} "
                    f"({metric.branches} > {max_runtime_func_branches})"
                )

    return violations


def main() -> int:
    parser = argparse.ArgumentParser(description="Agent-readiness code metrics report.")
    parser.add_argument("--json", action="store_true", help="Emit machine-readable JSON.")
    parser.add_argument("--top-files", type=int, default=20, help="How many files to show.")
    parser.add_argument("--top-functions", type=int, default=20, help="How many functions to show.")
    parser.add_argument("--check", action="store_true", help="Fail when thresholds are exceeded.")
    parser.add_argument("--max-runtime-file-loc", type=int, default=None)
    parser.add_argument("--max-test-file-loc", type=int, default=None)
    parser.add_argument("--max-runtime-func-span", type=int, default=None)
    parser.add_argument("--max-runtime-func-branches", type=int, default=None)
    args = parser.parse_args()

    root = Path(__file__).resolve().parents[1]
    files, funcs = load_metrics(root)

    top_files = sorted(files, key=lambda item: item.loc, reverse=True)[: args.top_files]
    top_funcs = sorted(
        [m for m in funcs if m.bucket == "runtime"],
        key=lambda item: (item.branches, item.span),
        reverse=True,
    )[: args.top_functions]

    payload = {
        "top_files": [asdict(m) for m in top_files],
        "top_runtime_functions": [asdict(m) for m in top_funcs],
        "summary": {
            "runtime_file_count": sum(1 for f in files if f.bucket == "runtime"),
            "test_file_count": sum(1 for f in files if f.bucket == "tests"),
            "max_runtime_file_loc": max((f.loc for f in files if f.bucket == "runtime"), default=0),
            "max_test_file_loc": max((f.loc for f in files if f.bucket == "tests"), default=0),
            "max_runtime_func_span": max((f.span for f in funcs if f.bucket == "runtime"), default=0),
            "max_runtime_func_branches": max((f.branches for f in funcs if f.bucket == "runtime"), default=0),
        },
    }

    violations = check_thresholds(
        files,
        funcs,
        max_runtime_file_loc=args.max_runtime_file_loc,
        max_test_file_loc=args.max_test_file_loc,
        max_runtime_func_span=args.max_runtime_func_span,
        max_runtime_func_branches=args.max_runtime_func_branches,
    )
    payload["violations"] = violations

    if args.json:
        print(json.dumps(payload, indent=2))
    else:
        print("Top files by LOC:")
        for metric in top_files:
            print(f"  {metric.loc:5d}  {metric.path} [{metric.bucket}]")
        print()
        print("Top runtime functions by branch/span complexity:")
        for metric in top_funcs:
            print(f"  b={metric.branches:3d} span={metric.span:4d} {metric.path}:{metric.line} {metric.name}")
        print()
        print("Summary:")
        for key, value in payload["summary"].items():
            print(f"  {key}: {value}")
        if violations:
            print()
            print("Violations:")
            for msg in violations:
                print(f"  - {msg}")

    if args.check and violations:
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
