"""XMLA integration scenario tests."""

from .common import *

class TestTupleParsingAndMultiDimRows:
    """Parser handles tuple expressions like {([Dim1].[All],[Dim2].[All])} in sets."""

    def test_three_geography_dims_on_rows(self, dispatcher):
        """City + Country + Region on rows via CrossJoin with tuple expression."""
        mdx = (
            "SELECT {[Measures].[Revenue],[Measures].[Quantity]} "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember(DrilldownMember("
            "CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, "
            "{([Geography].[Country].[All],[Geography].[Region].[All])}), "
            "[Geography].[City].[City].AllMembers, [Geography].[Country]), "
            "[Geography].[Country].[Country].AllMembers, [Geography].[Region])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        # Axis1 should have City, Country, AND Region hierarchies (flat names)
        axis1_info = resp.find(f".//{{{MDDATASET_NS}}}AxisInfo[@name='Axis1']")
        hiers = [h.get("name") for h in axis1_info.findall(f"{{{MDDATASET_NS}}}HierarchyInfo")]
        assert "[Geography].[City]" in hiers
        assert "[Geography].[Country]" in hiers
        assert "[Geography].[Region]" in hiers

        # Each Axis1 tuple should have 3 members
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        for t in axis1.findall(f".//{{{MDDATASET_NS}}}Tuple"):
            members = t.findall(f"{{{MDDATASET_NS}}}Member")
            assert len(members) == 3

    def test_allmembers_parsed_like_members(self, dispatcher):
        """Parser should handle .AllMembers the same as .Members."""
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY {[Geography].[City].[City].AllMembers} ON ROWS "
            "FROM [Sample Sales]"
        )
        resp = dispatcher.handle(_soap_execute(mdx))
        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        tuples = axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(tuples) == 7  # 7 cities

    def test_drilldownmember_crossjoin_on_columns_has_all_plus_data(self, dispatcher):
        """Excel multi-dim drilldown probe on COLUMNS should emit [All] + data tuples."""
        mdx = (
            "SELECT NON EMPTY Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, "
            "{([Geography].[Country].[All])}), "
            "[Geography].[City].[City].AllMembers, [Geography].[Country])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
        # 1 All tuple + 7 city/country tuples
        assert len(tuples) == 8

        first_members = tuples[0].findall(f"{{{MDDATASET_NS}}}Member")
        assert first_members[0].findtext(f"{{{MDDATASET_NS}}}Caption") == "All"
        assert first_members[1].findtext(f"{{{MDDATASET_NS}}}Caption") == "All"
        assert first_members[0].findtext(f"{{{MDDATASET_NS}}}LNum") == "0"
        assert first_members[1].findtext(f"{{{MDDATASET_NS}}}LNum") == "0"

        second_members = tuples[1].findall(f"{{{MDDATASET_NS}}}Member")
        assert second_members[0].findtext(f"{{{MDDATASET_NS}}}LNum") == "1"
        assert second_members[1].findtext(f"{{{MDDATASET_NS}}}LNum") == "1"

        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(cells) == 8
        ords = [int(c.get("CellOrdinal")) for c in cells]
        assert ords == list(range(8))

    def test_single_dim_drilldownlevel_columns_includes_all_tuple(self, dispatcher):
        """Single-dimension DrilldownLevel columns should include [All] + leaf members."""
        mdx = (
            "SELECT NON EMPTY Hierarchize({DrilldownLevel("
            "{[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sample Sales] WHERE ([Measures].[Revenue]) CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
        # 1 All tuple + 7 cities.
        assert len(tuples) == 8

        first_member = tuples[0].find(f"{{{MDDATASET_NS}}}Member")
        assert first_member.findtext(f"{{{MDDATASET_NS}}}Caption") == "All"
        assert first_member.findtext(f"{{{MDDATASET_NS}}}LNum") == "0"

        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(cells) == 8
        ords = [int(c.get("CellOrdinal")) for c in cells]
        assert ords == list(range(8))

    def test_nested_drilldownmember_columns_exclusion_changes_axis0_without_measures(self, dispatcher):
        """Column collapse exclusions must remove excluded leaf children (no-measure path)."""
        base_mdx = (
            "SELECT NON EMPTY Hierarchize(DrilldownMember(DrilldownMember("
            "CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, "
            "{([Geography].[Country].[All],[Geography].[City].[All])}), "
            "[Geography].[Region].[Region].AllMembers, [Geography].[Country]), "
            "[Geography].[Country].[Country].AllMembers, [Geography].[City])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        excl_mdx = (
            "SELECT NON EMPTY Hierarchize(DrilldownMember(DrilldownMember("
            "CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, "
            "{([Geography].[Country].[All],[Geography].[City].[All])}), "
            "[Geography].[Region].[Region].AllMembers, [Geography].[Country]), "
            "{-{[Geography].[Country].&[US]}}, [Geography].[City])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )

        def _axis0_unames(resp):
            axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
            tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
            out = []
            for t in tuples:
                out.append([m.findtext(f"{{{MDDATASET_NS}}}UName") for m in t.findall(f"{{{MDDATASET_NS}}}Member")])
            return out

        base_resp = dispatcher.handle(_soap_execute(base_mdx, fmt="Native"))
        excl_resp = dispatcher.handle(_soap_execute(excl_mdx, fmt="Native"))

        base_tuples = _axis0_unames(base_resp)
        excl_tuples = _axis0_unames(excl_resp)

        assert len(excl_tuples) < len(base_tuples)
        assert any(
            t[1] == "[Geography].[Country].&[US]" and t[2] == "[Geography].[City].[All]"
            for t in excl_tuples
        )
        assert not any(
            t[1] == "[Geography].[Country].&[US]" and t[2] != "[Geography].[City].[All]"
            for t in excl_tuples
        )

    def test_nested_drilldownmember_columns_exclusion_changes_axis0_with_measures(self, dispatcher):
        """Column collapse exclusions must also work when measures are on COLUMNS."""
        base_mdx = (
            "SELECT NON EMPTY CrossJoin(Hierarchize(DrilldownMember(DrilldownMember("
            "CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, "
            "{([Geography].[Country].[All],[Geography].[City].[All])}), "
            "[Geography].[Region].[Region].AllMembers, [Geography].[Country]), "
            "[Geography].[Country].[Country].AllMembers, [Geography].[City])), "
            "{[Measures].[Revenue],[Measures].[Discount Pct]}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        excl_mdx = (
            "SELECT NON EMPTY CrossJoin(Hierarchize(DrilldownMember(DrilldownMember("
            "CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, "
            "{([Geography].[Country].[All],[Geography].[City].[All])}), "
            "[Geography].[Region].[Region].AllMembers, [Geography].[Country]), "
            "{-{[Geography].[Country].&[US]}}, [Geography].[City])), "
            "{[Measures].[Revenue],[Measures].[Discount Pct]}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )

        def _axis0_unames(resp):
            axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
            tuples = axis0.findall(f".//{{{MDDATASET_NS}}}Tuple")
            out = []
            for t in tuples:
                out.append([m.findtext(f"{{{MDDATASET_NS}}}UName") for m in t.findall(f"{{{MDDATASET_NS}}}Member")])
            return out

        base_resp = dispatcher.handle(_soap_execute(base_mdx, fmt="Native"))
        excl_resp = dispatcher.handle(_soap_execute(excl_mdx, fmt="Native"))

        base_tuples = _axis0_unames(base_resp)
        excl_tuples = _axis0_unames(excl_resp)

        assert len(excl_tuples) < len(base_tuples)
        assert any(
            t[1] == "[Geography].[Country].&[US]" and t[2] == "[Geography].[City].[All]"
            for t in excl_tuples
        )
        assert not any(
            t[1] == "[Geography].[Country].&[US]" and t[2] != "[Geography].[City].[All]"
            for t in excl_tuples
        )

    def test_row_collapse_excluded_city_keeps_country_leaf_tuple(self, dispatcher):
        """Excluded city rows must still include a leaf Country tuple in compact row layouts."""
        mdx = (
            "SELECT NON EMPTY Hierarchize(DrilldownMember("
            "CrossJoin({[Order Date].[Quarter].[All],[Order Date].[Quarter].[Quarter].AllMembers}, "
            "{([Order Date].[Month].[All])}), "
            "{-{[Order Date].[Quarter].&[Q2]}}, [Order Date].[Month])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS , "
            "NON EMPTY CrossJoin(CrossJoin(Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, "
            "{([Geography].[Country].[All])}), "
            "{-{[Geography].[City].&[Boston]}}, [Geography].[Country])), "
            "{[Measures].[Cost],[Measures].[Discount Pct],[Measures].[Quantity]}), "
            "Hierarchize({DrilldownLevel({[Geography].[Region].[All]},,,INCLUDE_CALC_MEMBERS)})) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        tuples = axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert tuples

        def _tuple_caps(t):
            return [m.findtext(f"{{{MDDATASET_NS}}}Caption") for m in t.findall(f"{{{MDDATASET_NS}}}Member")]

        # Regression: excluded city Boston must not be represented only via Country=[All].
        # We require at least one Boston tuple with a concrete Country member.
        assert any(
            caps[0] == "Boston" and caps[1] == "US"
            for caps in (_tuple_caps(t) for t in tuples)
            if len(caps) == 4
        )

    def test_drilldownmember_crossjoin_on_rows_has_all_plus_data(self, dispatcher):
        """Excel multi-dim drilldown probe on ROWS should emit [All] + data tuples."""
        mdx = (
            "SELECT NON EMPTY {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, "
            "{([Geography].[Country].[All])}), "
            "[Geography].[City].[City].AllMembers, [Geography].[City].[City].AllMembers)) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        tuples = axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")
        # Subtotal-prefix tuples are emitted:
        # (All,All) + (City,All) + (City,Country) => 1 + 7 + 7 = 15
        assert len(tuples) == 15

        first_members = tuples[0].findall(f"{{{MDDATASET_NS}}}Member")
        assert first_members[0].findtext(f"{{{MDDATASET_NS}}}Caption") == "All"
        assert first_members[1].findtext(f"{{{MDDATASET_NS}}}Caption") == "All"
        assert first_members[0].findtext(f"{{{MDDATASET_NS}}}LNum") == "0"
        assert first_members[1].findtext(f"{{{MDDATASET_NS}}}LNum") == "0"

        # At least one tuple should be a subtotal prefix with mixed level numbers.
        assert any(
            [m.findtext(f"{{{MDDATASET_NS}}}LNum") for m in t.findall(f"{{{MDDATASET_NS}}}Member")] == ["1", "0"]
            for t in tuples
        )

        cells = resp.findall(f".//{{{MDDATASET_NS}}}Cell")
        assert len(cells) == 15
        ords = [int(c.get("CellOrdinal")) for c in cells]
        assert ords == list(range(15))

    def test_nested_drilldown_rows_emit_prefix_subtotals_with_cells(self, dispatcher):
        """Nested DrilldownMember should emit subtotal-prefix tuples with non-empty cells.

        This is the shape Excel sends for compact rows:
        City x Region x Country x Month with nested DrilldownMember.
        Parent subtotal tuples (e.g. City + [All] + [All] + [All]) must have cell values.
        """
        mdx = (
            "SELECT {[Measures].[Cost],[Measures].[Discount Pct],[Measures].[Quantity]} "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(DrilldownMember("
            "CrossJoin({[Geography].[City].[All],[Geography].[City].[City].AllMembers}, "
            "{([Geography].[Region].[All],[Geography].[Country].[All],[Order Date].[Month].[All])}), "
            "[Geography].[City].[City].AllMembers, [Geography].[Region]), "
            "[Geography].[Region].[Region].AllMembers, [Geography].[Country]), "
            "[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Native"))

        axis1 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis1']")
        tuples = axis1.findall(f".//{{{MDDATASET_NS}}}Tuple")
        assert len(tuples) > 0

        # We need at least one subtotal-prefix tuple: mixed LNum values (1 then trailing 0s).
        subtotal_tuple_idx = None
        for i, t in enumerate(tuples):
            ln = [m.findtext(f"{{{MDDATASET_NS}}}LNum") for m in t.findall(f"{{{MDDATASET_NS}}}Member")]
            if "1" in ln and "0" in ln:
                subtotal_tuple_idx = i
                break
        assert subtotal_tuple_idx is not None, "Expected a subtotal-prefix tuple on Axis1"

        # Axis0 has 3 measures, so cell ordinals are row_idx * 3 + measure_idx.
        axis0 = resp.find(f".//{{{MDDATASET_NS}}}Axis[@name='Axis0']")
        n_measures = len(axis0.findall(f".//{{{MDDATASET_NS}}}Tuple"))
        assert n_measures == 3

        ords = {int(c.get("CellOrdinal")) for c in resp.findall(f".//{{{MDDATASET_NS}}}Cell")}
        for mi in range(n_measures):
            assert subtotal_tuple_idx * n_measures + mi in ords
