"""
Fast parity checks against captured Power BI XMLA metadata reference.
"""

from __future__ import annotations

import json
from pathlib import Path

from piv_server.xmla.discover_static import _ROWSET_COLUMN_TYPES, _SCHEMA_DEFS


_REFERENCE_FILE = Path("lab/reference/powerbi_xmla_reference.json")


def _load_reference() -> dict:
    return json.loads(_REFERENCE_FILE.read_text(encoding="utf-8"))


def test_powerbi_reference_file_exists():
    assert _REFERENCE_FILE.exists()


def test_schema_rowsets_guid_match_reference():
    ref = _load_reference()
    ref_rows = ref["DISCOVER_SCHEMA_ROWSETS"]
    assert ref_rows, "Expected captured DISCOVER_SCHEMA_ROWSETS entries"

    ours = {name: meta[0] for name, meta in _SCHEMA_DEFS.items()}
    missing = []
    mismatched = []

    for row in ref_rows:
        name = row["name"]
        ref_guid = row["guid"]
        our_guid = ours.get(name)
        if our_guid is None:
            missing.append(name)
            continue
        if our_guid != ref_guid:
            mismatched.append((name, ref_guid, our_guid))

    assert not missing, f"Missing schemas from reference: {missing[:10]}"
    assert not mismatched, f"GUID mismatches: {mismatched[:10]}"


def test_core_rowset_columns_cover_reference_fields():
    ref = _load_reference()
    core_rowsets = [
        "MDSCHEMA_CUBES",
        "MDSCHEMA_DIMENSIONS",
        "MDSCHEMA_HIERARCHIES",
        "MDSCHEMA_LEVELS",
        "MDSCHEMA_MEASURES",
    ]

    for rowset in core_rowsets:
        reference_rows = ref.get(rowset, [])
        assert reference_rows, f"Reference missing rows for {rowset}"
        reference_keys = set(reference_rows[0].keys())
        our_keys = set(_ROWSET_COLUMN_TYPES.get(rowset, {}).keys())
        missing = sorted(reference_keys - our_keys)
        assert not missing, f"{rowset} missing typed columns: {missing}"
