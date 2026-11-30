import pytest
import subprocess
import sys


pytestmark = pytest.mark.readiness


def test_agent_readiness_thresholds_hold():
    result = subprocess.run(
        [
            sys.executable,
            "tools/agent_readiness_report.py",
            "--check",
            "--max-runtime-file-loc",
            "2000",
            "--max-test-file-loc",
            "2000",
            "--max-runtime-func-span",
            "1000",
            "--max-runtime-func-branches",
            "350",
        ],
        capture_output=True,
        text=True,
        check=False,
    )
    assert result.returncode == 0, result.stdout + result.stderr
