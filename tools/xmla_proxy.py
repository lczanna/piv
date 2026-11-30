"""
Compatibility wrapper for XMLA HTTP proxy tooling.

Use lab/xmla_proxy.py directly for development workflows.
"""

from __future__ import annotations

import runpy
from pathlib import Path


if __name__ == "__main__":
    target = Path(__file__).resolve().parents[1] / "lab" / "xmla_proxy.py"
    runpy.run_path(str(target), run_name="__main__")
