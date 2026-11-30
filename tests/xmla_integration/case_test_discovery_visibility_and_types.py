"""XMLA integration scenario tests."""

from .common import *

class TestDiscoveryVisibilityAndTypes:
    def test_hidden_measure_not_listed_in_measure_members(self, dispatcher):
        cube = dispatcher.config.cubes[0]
        hidden_name = "Hidden Revenue"
        cube.measures.append(
            MeasureConfig(
                name=hidden_name,
                column=cube.measures[0].column,
                aggregation="sum",
                visible=False,
            )
        )

        resp_measures = dispatcher.handle(_soap_discover("MDSCHEMA_MEASURES"))
        measure_rows = resp_measures.findall(f".//{{{ROWSET_NS}}}row")
        hidden_rows = [
            r for r in measure_rows if r.findtext(f"{{{ROWSET_NS}}}MEASURE_NAME") == hidden_name
        ]
        assert not hidden_rows

        resp_members = dispatcher.handle(_soap_discover("MDSCHEMA_MEMBERS"))
        member_rows = resp_members.findall(f".//{{{ROWSET_NS}}}row")
        member_names = [r.findtext(f"{{{ROWSET_NS}}}MEMBER_NAME") for r in member_rows]
        assert hidden_name not in member_names

    def test_level_dbtype_infers_numeric_date_and_text(self):
        conn = duckdb.connect(":memory:")
        conn.execute(
            "CREATE TABLE typed_fact (country VARCHAR, month_num BIGINT, amount DOUBLE, tx_date DATE)"
        )
        conn.execute(
            "INSERT INTO typed_fact VALUES "
            "('US', 1, 10.5, DATE '2024-01-01'), "
            "('CA', 2, 20.75, DATE '2024-02-01')"
        )
        config = CatalogConfig(
            catalog="auto",
            cubes=[
                CubeConfig(
                    name="Model",
                    source=SourceConfig(duckdb={"path": ":memory:", "table": "typed_fact"}),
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
                            name="typed",
                            hierarchy=[
                                LevelConfig(name="Country", column="country"),
                                LevelConfig(name="MonthNum", column="month_num"),
                                LevelConfig(name="Amount", column="amount"),
                                LevelConfig(name="TxDate", column="tx_date"),
                            ],
                        )
                    ],
                )
            ],
        )
        local_dispatcher = XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)
        resp = local_dispatcher.handle(_soap_discover("MDSCHEMA_LEVELS"))
        rows = resp.findall(f".//{{{ROWSET_NS}}}row")

        def _dbtype(hier: str, level_name: str) -> str:
            for row in rows:
                if (
                    row.findtext(f"{{{ROWSET_NS}}}HIERARCHY_UNIQUE_NAME") == hier
                    and row.findtext(f"{{{ROWSET_NS}}}LEVEL_NAME") == level_name
                ):
                    return row.findtext(f"{{{ROWSET_NS}}}LEVEL_DBTYPE")
            raise AssertionError(f"missing level row for {hier}::{level_name}")

        assert _dbtype("[typed].[Country]", "Country") == "130"
        assert _dbtype("[typed].[MonthNum]", "MonthNum") == "20"
        assert _dbtype("[typed].[Amount]", "Amount") == "5"
        assert _dbtype("[typed].[TxDate]", "TxDate") == "7"

    def test_hidden_level_not_listed_in_default_hierarchies_or_members(self, dispatcher):
        cube = dispatcher.config.cubes[0]
        dim = cube.dimensions[0]
        hidden_level = dim.hierarchy[0]
        hidden_level.visible = False
        hidden_hier = f"[{dim.name}].[{hidden_level.name}]"

        resp_h = dispatcher.handle(_soap_discover("MDSCHEMA_HIERARCHIES"))
        hier_rows = resp_h.findall(f".//{{{ROWSET_NS}}}row")
        hier_unames = [r.findtext(f"{{{ROWSET_NS}}}HIERARCHY_UNIQUE_NAME") for r in hier_rows]
        assert hidden_hier not in hier_unames

        resp_m = dispatcher.handle(_soap_discover("MDSCHEMA_MEMBERS"))
        member_rows = resp_m.findall(f".//{{{ROWSET_NS}}}row")
        member_hiers = [r.findtext(f"{{{ROWSET_NS}}}HIERARCHY_UNIQUE_NAME") for r in member_rows]
        assert hidden_hier not in member_hiers

    def test_hidden_only_measures_do_not_emit_default_measure_groups(self):
        conn = duckdb.connect(":memory:")
        conn.execute("CREATE TABLE tiny_fact(country VARCHAR, amount DOUBLE)")
        conn.execute("INSERT INTO tiny_fact VALUES ('US', 10.0), ('CA', 20.0)")
        config = CatalogConfig(
            catalog="auto",
            cubes=[
                CubeConfig(
                    name="Model",
                    source=SourceConfig(duckdb={"path": ":memory:", "table": "tiny_fact"}),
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
                            name="tiny",
                            hierarchy=[LevelConfig(name="Country", column="country")],
                        )
                    ],
                )
            ],
        )
        local_dispatcher = XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)

        resp_groups = local_dispatcher.handle(_soap_discover("MDSCHEMA_MEASUREGROUPS"))
        group_rows = resp_groups.findall(f".//{{{ROWSET_NS}}}row")
        assert not group_rows

        resp_dims = local_dispatcher.handle(_soap_discover("MDSCHEMA_DIMENSIONS"))
        dim_rows = resp_dims.findall(f".//{{{ROWSET_NS}}}row")
        dim_names = [r.findtext(f"{{{ROWSET_NS}}}DIMENSION_NAME") for r in dim_rows]
        assert "Measures" not in dim_names

    def test_csdl_uses_sql_types_and_skips_hidden_measures(self):
        conn = duckdb.connect(":memory:")
        conn.execute(
            "CREATE TABLE typed_fact(country VARCHAR, month_num BIGINT, amount DOUBLE, tx_date DATE)"
        )
        conn.execute(
            "INSERT INTO typed_fact VALUES "
            "('US', 1, 10.5, DATE '2024-01-01'), "
            "('CA', 2, 20.75, DATE '2024-02-01')"
        )
        config = CatalogConfig(
            catalog="auto",
            cubes=[
                CubeConfig(
                    name="Model",
                    source=SourceConfig(duckdb={"path": ":memory:", "table": "typed_fact"}),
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
                            name="typed",
                            hierarchy=[
                                LevelConfig(name="Country", column="country"),
                                LevelConfig(name="MonthNum", column="month_num"),
                                LevelConfig(name="Amount", column="amount"),
                                LevelConfig(name="TxDate", column="tx_date"),
                            ],
                        )
                    ],
                )
            ],
        )
        local_dispatcher = XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)

        resp = local_dispatcher.handle(_soap_discover("DISCOVER_CSDL_METADATA"))
        props = resp.xpath(
            "//*[local-name()='EntityType' and @Name='typed']/*[local-name()='Property']"
        )
        prop_types = {p.get("Name"): p.get("Type") for p in props}
        assert prop_types["country"] == "Edm.String"
        assert prop_types["month_num"] == "Edm.Int64"
        assert prop_types["amount"] == "Edm.Double"
        assert prop_types["tx_date"] == "Edm.Date"

        measure_names = resp.xpath(
            "//*[local-name()='PropertyValue' and @Property='Name']/@String"
        )
        assert "__Default measure" not in measure_names
