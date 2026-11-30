from __future__ import annotations

from pathlib import Path

from tools import loadtest_xmla_sessions


def _write(path: Path, text: str) -> None:
    path.write_text(text, encoding="utf-8")


def test_load_fixtures_excludes_faults_by_default(tmp_path: Path) -> None:
    _write(tmp_path / "req_001_discover.xml", "<soap><xmla:Discover/></soap>")
    _write(tmp_path / "req_002_execute.xml", "<soap><xmla:Execute/></soap>")
    _write(tmp_path / "req_008_execute_unknown_cube.xml", "<soap><xmla:Execute/></soap>")
    _write(tmp_path / "req_022_fault_unknown_action.xml", "<soap><xmla:Foo/></soap>")
    _write(tmp_path / "req_010_begin_session.xml", "<xmla:BeginSession/>")

    fixtures, begin = loadtest_xmla_sessions._load_fixtures(tmp_path)

    assert begin is not None
    names = [name for name, _ in fixtures]
    assert names == ["req_001_discover.xml", "req_002_execute.xml"]


def test_load_fixtures_can_include_faults(tmp_path: Path) -> None:
    _write(tmp_path / "req_001_discover.xml", "<soap><xmla:Discover/></soap>")
    _write(tmp_path / "req_008_execute_unknown_cube.xml", "<soap><xmla:Execute/></soap>")
    _write(tmp_path / "req_022_fault_unknown_action.xml", "<soap><xmla:Foo/></soap>")

    fixtures, begin = loadtest_xmla_sessions._load_fixtures(tmp_path, include_fault_fixtures=True)

    assert begin is None
    names = [name for name, _ in fixtures]
    assert names == [
        "req_001_discover.xml",
        "req_008_execute_unknown_cube.xml",
        "req_022_fault_unknown_action.xml",
    ]


def test_load_fixtures_respects_explicit_excludes(tmp_path: Path) -> None:
    _write(tmp_path / "req_001_discover.xml", "<soap><xmla:Discover/></soap>")
    _write(tmp_path / "req_002_execute.xml", "<soap><xmla:Execute/></soap>")

    fixtures, _ = loadtest_xmla_sessions._load_fixtures(
        tmp_path,
        exclude_names={"req_002_execute.xml"},
    )

    assert [name for name, _ in fixtures] == ["req_001_discover.xml"]
