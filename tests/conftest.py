"""Shared pytest fixtures for the test suite."""

from __future__ import annotations

import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
PYTHON_SRC = ROOT / "python"
for path in (PYTHON_SRC, ROOT):
    text = str(path)
    if text not in sys.path:
        sys.path.insert(0, text)

from tests.xmla_integration.common import dispatcher
