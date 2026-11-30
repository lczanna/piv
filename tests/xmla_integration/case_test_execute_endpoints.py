"""XMLA integration scenario tests."""

from .common import *

class TestExecuteEndpoints:
    def test_simple_query_revenue_by_country(self, dispatcher):
        resp = dispatcher.handle(_soap_execute(
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sample Sales]"
        ))
        # Axis0 has 1 measure
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        assert axis0 is not None
        assert len(axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")) == 1

        # Axis1 has 2 countries (JP, US)
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        assert axis1 is not None
        assert len(axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")) == 2

        # 2 cells (one per country)
        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(cells) == 2
        for cell in cells:
            val = float(cell.findtext(f"{{{MDDATASET_NS}}}Value"))
            assert val > 0

    def test_crossjoin_country_by_category(self, dispatcher):
        resp = dispatcher.handle(_soap_execute(
            "SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS, "
            "NON EMPTY CROSSJOIN({[Geography].[Geography].[Country].MEMBERS}, "
            "{[Product].[Product].[Product Category].MEMBERS}) ON ROWS "
            "FROM [Sample Sales]"
        ))
        # Axis0: 2 measures
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        assert len(axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")) == 2

        # Axis1: cross of countries x categories
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        tuples = axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(tuples) >= 4  # At least 4 combos with data

        # Each tuple has 2 members
        for t in tuples:
            members = t.findall(f"{{{MDDATASET_NS}}}Member")
            assert len(members) == 2

    def test_rows_only_country_query_populates_axis1(self, dispatcher):
        """ROWS-only queries (no explicit COLUMNS axis) should still return row tuples."""
        resp = dispatcher.handle(_soap_execute(
            "SELECT NON EMPTY {[Geography].[Country].Members} ON ROWS FROM [Sample Sales]"
        ))
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        assert axis1 is not None
        tuples = axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(tuples) == 2  # JP, US

    def test_native_cchildren_probe_returns_expected_axis_and_values(self, dispatcher):
        mdx = (
            "WITH MEMBER [Measures].cChildren As "
            "'AddCalculatedMembers([Product].[Product Category].currentmember.children).count' "
            "Set FilteredMembers As '{[Product].[Product Category].[All]}' "
            "Select {[Measures].cChildren} on ROWS, "
            "Hierarchize(Generate(FilteredMembers, Ascendants([Product].[Product Category].currentmember))) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS "
            "FROM [Sample Sales]"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        axis0 = resp.findall(
            f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']/{{{MDDATASET_NS}}}Tuples/{{{MDDATASET_NS}}}Tuple"
        )
        assert len(axis0) == 1
        first_member = axis0[0].find(f"{{{MDDATASET_NS}}}Member")
        assert first_member is not None
        assert first_member.findtext(f"{{{MDDATASET_NS}}}UName") == "[Product].[Product Category].[All]"
        assert first_member.findtext(f"{{{MDDATASET_NS}}}MEMBER_TYPE") == "2"

        axis1 = resp.findall(
            f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']/{{{MDDATASET_NS}}}Tuples/{{{MDDATASET_NS}}}Tuple"
        )
        assert len(axis1) == 1
        row_member = axis1[0].find(f"{{{MDDATASET_NS}}}Member")
        assert row_member is not None
        assert row_member.findtext(f"{{{MDDATASET_NS}}}UName") == "[Measures].[cChildren]"

        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(cells) == 1
        expected_count = dispatcher.execute_handler._get_backend().execute(
            "SELECT COUNT(DISTINCT product_category) AS cnt "
            "FROM sample_sales WHERE product_category IS NOT NULL"
        )[0]["cnt"]
        assert float(cells[0].findtext(f"{{{MDDATASET_NS}}}Value")) == float(expected_count)

    def test_dimension_members_emit_member_type_when_requested(self, dispatcher):
        mdx = (
            "SELECT {AddCalculatedMembers({[Product].[Product Category].[(All)].Members})} "
            "DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES CELL_ORDINAL"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))
        members = resp.findall(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']//{{{MDDATASET_NS}}}Member")
        assert members
        assert [m.findtext(f"{{{MDDATASET_NS}}}UName") for m in members] == [
            "[Product].[Product Category].[All]"
        ]
        assert [m.findtext(f"{{{MDDATASET_NS}}}MEMBER_TYPE") for m in members] == ["2"]
        expected_count = dispatcher.execute_handler._get_backend().execute(
            "SELECT COUNT(DISTINCT product_category) AS cnt "
            "FROM sample_sales WHERE product_category IS NOT NULL"
        )[0]["cnt"]
        assert int(members[0].findtext(f"{{{MDDATASET_NS}}}DisplayInfo")) == int(expected_count)

    def test_slicer_axis_always_present(self, dispatcher):
        """Excel requires SlicerAxis even when empty."""
        resp = dispatcher.handle(_soap_execute(
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sample Sales]"
        ))
        slicer = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='SlicerAxis']")
        assert slicer is not None

    def test_member_uname_format(self, dispatcher):
        """Excel requires consistent hierarchy/member unique name format."""
        resp = dispatcher.handle(_soap_execute(
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sample Sales]"
        ))
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        for member in axis1.findall(f".//{{{MDDATASET_NS}}}Member"):
            uname = member.findtext(f"{{{MDDATASET_NS}}}UName")
            # [Geography].[Country].&[value]
            assert "[Geography].[Country].&[" in uname

    def test_cell_ordinals_sequential(self, dispatcher):
        """CellOrdinal must be sequential starting from 0."""
        resp = dispatcher.handle(_soap_execute(
            "SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS, "
            "{[Geography].[Geography].[Country].MEMBERS} ON ROWS "
            "FROM [Sample Sales]"
        ))
        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        ordinals = [int(c.get("CellOrdinal")) for c in cells]
        assert ordinals == list(range(len(cells)))

    def test_empty_mdx_returns_response(self, dispatcher):
        resp = dispatcher.handle(_soap_execute(""))
        assert resp.tag == f"{{{SOAP_NS}}}Envelope"

    def test_bad_cube_raises_error(self, dispatcher):
        with pytest.raises(ValueError, match="Unknown cube"):
            dispatcher.handle(_soap_execute(
                "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [NonExistent]"
            ))

    def test_columns_only_query(self, dispatcher):
        """Query with only measures on columns, no rows axis."""
        resp = dispatcher.handle(_soap_execute(
            "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sample Sales]"
        ))
        # Should have Axis0 but no Axis1
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        assert axis0 is not None
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        assert axis1 is None
        # Should have 1 cell (the total)
        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(cells) == 1

    def test_response_is_valid_soap(self, dispatcher):
        resp = dispatcher.handle(_soap_execute(
            "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sample Sales]"
        ))
        assert resp.tag == f"{{{SOAP_NS}}}Envelope"
        body = resp.find(f"{{{SOAP_NS}}}Body")
        assert body is not None

    def test_distinctcount_rollup_is_exact_not_additive(self):
        conn = duckdb.connect(":memory:")
        conn.execute(
            "CREATE TABLE distinct_fact(country VARCHAR, city VARCHAR, customer_id VARCHAR)"
        )
        conn.execute(
            "INSERT INTO distinct_fact VALUES "
            "('US','NY','A'),('US','NY','B'),('US','SF','B'),('US','SF','C')"
        )
        config = CatalogConfig(
            catalog="auto",
            cubes=[
                CubeConfig(
                    name="Model",
                    source=SourceConfig(duckdb={"path": ":memory:", "table": "distinct_fact"}),
                    measures=[
                        MeasureConfig(
                            name="Distinct Customers",
                            column="customer_id",
                            aggregation="distinctcount",
                        )
                    ],
                    dimensions=[
                        DimensionConfig(
                            name="geo",
                            hierarchy=[
                                LevelConfig(name="Country", column="country"),
                                LevelConfig(name="City", column="city"),
                            ],
                        )
                    ],
                )
            ],
        )
        local_dispatcher = XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)

        resp_total = local_dispatcher.handle(
            _soap_execute(
                "SELECT {[Measures].[Distinct Customers]} ON COLUMNS, "
                "{[geo].[Country].[All]} ON ROWS "
                "FROM [Model]"
            )
        )
        total_cells = resp_total.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(total_cells) == 1
        total = float(total_cells[0].findtext(f"{{{MDDATASET_NS}}}Value"))

        resp_city = local_dispatcher.handle(
            _soap_execute(
                "SELECT {[Measures].[Distinct Customers]} ON COLUMNS, "
                "{[geo].[City].[City].Members} ON ROWS "
                "FROM [Model]"
            )
        )
        city_vals = [
            float(cell.findtext(f"{{{MDDATASET_NS}}}Value"))
            for cell in resp_city.findall(f".//{{{MDDATASET_NS}}}Cell")
        ]
        assert city_vals == [2.0, 2.0]
        assert total == 3.0
        assert total != sum(city_vals)
