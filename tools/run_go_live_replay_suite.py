"""
Run live Go endpoint replay/integration checks for both Sample Sales and Model cubes.

This script automates the two-server validation flow used in Phase 6:
1) Start Go server with Sample Sales config and run smoke + fixture + Sample Sales profiler tests.
2) Start Go server with Model config and run Model profiler replay test.

Usage:
    uv run --python 3.11 --extra dev python tools/run_go_live_replay_suite.py
"""

from __future__ import annotations

import argparse
import os
import shutil
import socket
import subprocess
import sys
import time
from dataclasses import dataclass
from pathlib import Path
from urllib import error as url_error
from urllib import request as url_request


DISCOVER_DBSCHEMA_CATALOGS = b"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DBSCHEMA_CATALOGS</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>"""


@dataclass(frozen=True)
class Stage:
    name: str
    port: int
    model_path: str
    data_path: str
    tests: tuple[str, ...]


def _go_serve_command(
    go_bin: str,
    go_module_dir: str,
    host: str,
    port: int,
    model_path: str,
    data_path: str,
) -> list[str]:
    cmd = [
        go_bin,
        "-C",
        go_module_dir,
        "run",
        "-tags",
        "duckdb",
        "./cmd/piv",
        "serve",
        "--host",
        host,
        "--port",
        str(port),
    ]
    if model_path:
        cmd.extend(["--model", model_path])
    cmd.extend([data_path, "--no-open"])
    return cmd


def _wait_for_endpoint(url: str, timeout_sec: float, proc: subprocess.Popen[str]) -> None:
    deadline = time.time() + timeout_sec
    while time.time() < deadline:
        if proc.poll() is not None:
            raise RuntimeError(f"server exited before endpoint became ready (exit={proc.returncode})")
        req = url_request.Request(
            url=url,
            data=DISCOVER_DBSCHEMA_CATALOGS,
            method="POST",
            headers={"Content-Type": "text/xml"},
        )
        try:
            with url_request.urlopen(req, timeout=2.0) as resp:
                if resp.status == 200:
                    return
        except (url_error.URLError, TimeoutError, ConnectionError):
            time.sleep(0.25)
            continue
    raise TimeoutError(f"timed out waiting for endpoint readiness: {url}")


def _find_free_port(host: str) -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind((host, 0))
        return int(sock.getsockname()[1])


def _pick_readable_model_source(primary: Path, logs_dir: Path) -> Path:
    candidates = [primary]
    if logs_dir.exists():
        backups = sorted(
            logs_dir.glob("financials_model_live_go*.duckdb"),
            key=lambda p: p.stat().st_mtime,
            reverse=True,
        )
        candidates.extend(backups)

    for candidate in candidates:
        try:
            with candidate.open("rb") as handle:
                handle.read(1)
            return candidate
        except OSError:
            continue
    raise FileNotFoundError(f"no readable model duckdb file found; checked {len(candidates)} candidate(s)")


def _terminate_process(proc: subprocess.Popen[str]) -> None:
    if proc.poll() is not None:
        return
    proc.terminate()
    try:
        proc.wait(timeout=5)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=5)


def _run_stage(
    stage: Stage,
    *,
    repo_root: Path,
    go_bin: str,
    go_module_dir: str,
    python_bin: str,
    host: str,
    startup_timeout_sec: float,
    pytest_timeout_sec: float,
) -> tuple[int, str]:
    url = f"http://{host}:{stage.port}/xmla"
    serve_cmd = _go_serve_command(
        go_bin=go_bin,
        go_module_dir=go_module_dir,
        host=host,
        port=stage.port,
        model_path=stage.model_path,
        data_path=stage.data_path,
    )
    pytest_cmd = [python_bin, "-m", "pytest", "-q", *stage.tests]

    lines = [
        f"## Stage: {stage.name}",
        f"endpoint={url}",
        f"serve_cmd={' '.join(serve_cmd)}",
        f"pytest_cmd={' '.join(pytest_cmd)}",
    ]

    proc = subprocess.Popen(
        serve_cmd,
        cwd=repo_root,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    exit_code = 1
    error_line = ""
    try:
        _wait_for_endpoint(url=url, timeout_sec=startup_timeout_sec, proc=proc)

        env = os.environ.copy()
        env["PIV_SERVER_URL"] = url
        test_run = subprocess.run(
            pytest_cmd,
            cwd=repo_root,
            env=env,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=pytest_timeout_sec,
            check=False,
        )
        exit_code = test_run.returncode
        lines.append(f"pytest_exit={exit_code}")
        if test_run.stdout.strip():
            lines.append("pytest_stdout:")
            lines.append(test_run.stdout.rstrip())
        if test_run.stderr.strip():
            lines.append("pytest_stderr:")
            lines.append(test_run.stderr.rstrip())
    except Exception as exc:  # pragma: no cover - failure reporting path
        error_line = f"stage_error={type(exc).__name__}: {exc}"
        exit_code = 1
    finally:
        _terminate_process(proc)
        try:
            out, err = proc.communicate(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            out, err = proc.communicate()
        if error_line:
            lines.append(error_line)
        if out.strip():
            lines.append("server_stdout:")
            lines.append(out.rstrip())
        if err.strip():
            lines.append("server_stderr:")
            lines.append(err.rstrip())
    return exit_code, "\n".join(lines) + "\n"


def main() -> None:
    parser = argparse.ArgumentParser(description="Run live Go replay validation suite for Sample Sales + Model cubes.")
    parser.add_argument("--go-bin", default="go", help="Go binary path.")
    parser.add_argument("--go-module-dir", default=".", help="Go module directory containing cmd/piv.")
    parser.add_argument("--python-bin", default=sys.executable, help="Python executable for pytest.")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--sample-port", type=int, default=0, help="Sample Sales server port (0 = auto-pick).")
    parser.add_argument("--model-port", type=int, default=0, help="Model server port (0 = auto-pick).")
    parser.add_argument("--startup-timeout-sec", type=float, default=30.0)
    parser.add_argument("--pytest-timeout-sec", type=float, default=600.0)
    parser.add_argument("--output", default="lab/go_live_replay_suite_phase7h.txt")
    parser.add_argument("--sample-model", default="", help="Optional Sample Sales model config; empty means infer from data.")
    parser.add_argument("--sample-data", default="testdata/sample_sales.csv")
    parser.add_argument("--model-config", default="lab/financials_model_pbi_compat.cubes.yaml")
    parser.add_argument("--model-data", default="lab/financials_model_live.duckdb")
    args = parser.parse_args()

    repo_root = Path(__file__).resolve().parents[1]
    sample_model = str((repo_root / args.sample_model).resolve()) if args.sample_model else ""
    sample_data = str((repo_root / args.sample_data).resolve())
    model_config = str((repo_root / args.model_config).resolve())
    model_data_source = _pick_readable_model_source(
        primary=(repo_root / args.model_data).resolve(),
        logs_dir=(repo_root / "var" / "log").resolve(),
    )
    model_data_temp = (repo_root / "lab" / f"tmp_model_live_replay_{int(time.time() * 1000)}.duckdb").resolve()
    shutil.copy2(model_data_source, model_data_temp)

    sample_port = int(args.sample_port) if int(args.sample_port) > 0 else _find_free_port(args.host)
    model_port = int(args.model_port) if int(args.model_port) > 0 else _find_free_port(args.host)
    stages = (
        Stage(
            name="sample_sales",
            port=sample_port,
            model_path=sample_model,
            data_path=sample_data,
            tests=(
                "tests/test_go_endpoint_smoke.py",
                "tests/test_go_replay_fixtures.py",
                "tests/test_go_replay_profiler_samplesales.py",
            ),
        ),
        Stage(
            name="model",
            port=model_port,
            model_path=model_config,
            data_path=str(model_data_temp),
            tests=("tests/test_go_replay_profiler_model.py",),
        ),
    )

    blocks: list[str] = []
    failed = 0
    try:
        for stage in stages:
            code, block = _run_stage(
                stage,
                repo_root=repo_root,
                go_bin=args.go_bin,
                go_module_dir=args.go_module_dir,
                python_bin=args.python_bin,
                host=args.host,
                startup_timeout_sec=float(args.startup_timeout_sec),
                pytest_timeout_sec=float(args.pytest_timeout_sec),
            )
            blocks.append(block)
            if code != 0:
                failed += 1
    finally:
        if model_data_temp.exists():
            try:
                model_data_temp.unlink()
            except OSError:
                pass

    out_path = (repo_root / args.output).resolve()
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text("\n".join(blocks), encoding="utf-8")

    print(f"wrote live replay suite report: {out_path}")
    if failed:
        print(f"live replay suite failures: {failed}/{len(stages)} stage(s)")
        sys.exit(1)
    print(f"live replay suite passed: {len(stages)}/{len(stages)} stage(s)")


if __name__ == "__main__":
    main()
