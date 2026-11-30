import duckdb
import pytest
from lxml import etree

from piv_server.models.cube_config import (
    CatalogConfig,
    CubeConfig,
    DimensionConfig,
    LevelConfig,
    MeasureConfig,
    SourceConfig,
)
from piv_server.xmla.dispatcher import XmlaDispatcher
from piv_server.xmla.namespaces import ROWSET_NS


def _soap_members(restrictions: dict[str, str]) -> etree._Element:
    restriction_xml = "".join(f"<{k}>{v}</{k}>" for k, v in restrictions.items())
    xml = f"""<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>MDSCHEMA_MEMBERS</xmla:RequestType>
      <xmla:Restrictions>
        <xmla:RestrictionList>{restriction_xml}</xmla:RestrictionList>
      </xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>"""
    return etree.fromstring(xml.encode("utf-8"))


def _member_rows(resp: etree._Element) -> list[dict[str, str]]:
    out: list[dict[str, str]] = []
    for row in resp.findall(f".//{{{ROWSET_NS}}}row"):
        out.append(
            {
                "HIERARCHY_UNIQUE_NAME": row.findtext(f"{{{ROWSET_NS}}}HIERARCHY_UNIQUE_NAME") or "",
                "MEMBER_NAME": row.findtext(f"{{{ROWSET_NS}}}MEMBER_NAME") or "",
                "MEMBER_UNIQUE_NAME": row.findtext(f"{{{ROWSET_NS}}}MEMBER_UNIQUE_NAME") or "",
                "LEVEL_NUMBER": row.findtext(f"{{{ROWSET_NS}}}LEVEL_NUMBER") or "",
                "CHILDREN_CARDINALITY": row.findtext(f"{{{ROWSET_NS}}}CHILDREN_CARDINALITY") or "",
            }
        )
    return out


@pytest.fixture
def policy_dispatcher(monkeypatch):
    monkeypatch.setenv("PIV_MEMBER_LOW_CARDINALITY_MAX", "5")
    monkeypatch.setenv("PIV_MEMBER_HIGH_CARDINALITY_MAX", "20")
    monkeypatch.setenv("PIV_MEMBER_MID_CARDINALITY_TOP_LIMIT", "4")
    monkeypatch.setenv("PIV_MEMBER_SEARCH_LIMIT", "3")

    conn = duckdb.connect(":memory:")
    conn.execute(
        "CREATE TABLE policy_fact(low_col VARCHAR, mid_col VARCHAR, high_col VARCHAR, amount DOUBLE)"
    )

    mid_counts = {
        "M0": 20,
        "M1": 18,
        "M2": 16,
        "M3": 14,
        "M4": 12,
        "M5": 10,
        "M6": 8,
        "M7": 6,
        "M8": 5,
        "M9": 4,
        "M10": 3,
        "M11": 2,
    }
    rows: list[tuple[str, str, str, float]] = []
    high_index = 0
    low_values = ("A", "B", "C")
    for mid_value, freq in mid_counts.items():
        for _ in range(freq):
            rows.append(
                (
                    low_values[high_index % len(low_values)],
                    mid_value,
                    f"H{high_index % 50:02d}",
                    1.0,
                )
            )
            high_index += 1
    conn.executemany("INSERT INTO policy_fact VALUES (?, ?, ?, ?)", rows)

    config = CatalogConfig(
        catalog="auto",
        cubes=[
            CubeConfig(
                name="Model",
                source=SourceConfig(duckdb={"path": ":memory:", "table": "policy_fact"}),
                measures=[
                    MeasureConfig(
                        name="__Default measure",
                        column="amount",
                        aggregation="sum",
                        visible=False,
                    )
                ],
                dimensions=[
                    DimensionConfig(
                        name="Policy",
                        hierarchy=[
                            LevelConfig(name="Low", column="low_col"),
                            LevelConfig(name="Mid", column="mid_col"),
                            LevelConfig(name="High", column="high_col"),
                        ],
                    )
                ],
            )
        ],
    )
    return XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)


def test_low_and_mid_cardinality_tiers(policy_dispatcher):
    low_resp = policy_dispatcher.handle(
        _soap_members(
            {
                "CUBE_NAME": "Model",
                "DIMENSION_UNIQUE_NAME": "[Policy]",
                "HIERARCHY_UNIQUE_NAME": "[Policy].[Low]",
            }
        )
    )
    low_rows = _member_rows(low_resp)
    low_leaf = [r["MEMBER_NAME"] for r in low_rows if r["LEVEL_NUMBER"] == "1"]
    assert low_leaf == ["A", "B", "C"]

    mid_resp = policy_dispatcher.handle(
        _soap_members(
            {
                "CUBE_NAME": "Model",
                "DIMENSION_UNIQUE_NAME": "[Policy]",
                "HIERARCHY_UNIQUE_NAME": "[Policy].[Mid]",
            }
        )
    )
    mid_rows = _member_rows(mid_resp)
    mid_leaf = [r["MEMBER_NAME"] for r in mid_rows if r["LEVEL_NUMBER"] == "1"]
    assert len(mid_leaf) == 4
    assert set(mid_leaf) == {"M0", "M1", "M2", "M3"}
    mid_all = next(r for r in mid_rows if r["MEMBER_UNIQUE_NAME"] == "[Policy].[Mid].[All]")
    assert int(mid_all["CHILDREN_CARDINALITY"]) > len(mid_leaf)


def test_high_cardinality_requires_search(policy_dispatcher):
    high_resp = policy_dispatcher.handle(
        _soap_members(
            {
                "CUBE_NAME": "Model",
                "DIMENSION_UNIQUE_NAME": "[Policy]",
                "HIERARCHY_UNIQUE_NAME": "[Policy].[High]",
            }
        )
    )
    high_rows = _member_rows(high_resp)
    high_leaf = [r for r in high_rows if r["LEVEL_NUMBER"] == "1"]
    assert high_leaf == []

    high_all = next(r for r in high_rows if r["MEMBER_UNIQUE_NAME"] == "[Policy].[High].[All]")
    assert int(high_all["CHILDREN_CARDINALITY"]) > 20

    search_resp = policy_dispatcher.handle(
        _soap_members(
            {
                "CUBE_NAME": "Model",
                "DIMENSION_UNIQUE_NAME": "[Policy]",
                "HIERARCHY_UNIQUE_NAME": "[Policy].[High]",
                "MEMBER_NAME": "H1",
            }
        )
    )
    search_rows = _member_rows(search_resp)
    search_leaf = [r["MEMBER_NAME"] for r in search_rows if r["LEVEL_NUMBER"] == "1"]
    assert search_leaf == ["H10", "H11", "H12"]


def test_high_cardinality_path_skips_distinct_materialization(policy_dispatcher, monkeypatch):
    backend = policy_dispatcher.discover_handler._get_backend()
    calls = {"distinct": 0, "top": 0}

    original_distinct = backend.get_distinct_values
    original_top = backend.get_top_distinct_values

    def _distinct_proxy(*args, **kwargs):
        calls["distinct"] += 1
        return original_distinct(*args, **kwargs)

    def _top_proxy(*args, **kwargs):
        calls["top"] += 1
        return original_top(*args, **kwargs)

    monkeypatch.setattr(backend, "get_distinct_values", _distinct_proxy)
    monkeypatch.setattr(backend, "get_top_distinct_values", _top_proxy)

    _ = policy_dispatcher.handle(
        _soap_members(
            {
                "CUBE_NAME": "Model",
                "DIMENSION_UNIQUE_NAME": "[Policy]",
                "HIERARCHY_UNIQUE_NAME": "[Policy].[High]",
            }
        )
    )

    assert calls["distinct"] == 0
    assert calls["top"] == 0
