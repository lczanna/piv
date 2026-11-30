"""XMLA integration scenario tests."""

from .common import *

class TestTabularPresenceMode:
    def test_member_literal_formats_numeric_keys_ssas_style(self):
        assert ExecuteHandler._member_literal("918.0") == "9.18E2"
        assert ExecuteHandler._member_literal("900.0") == "9.E2"
        assert ExecuteHandler._member_literal("300000.0") == "3.E5"
        assert ExecuteHandler._member_literal("1101.0") == "1.101E3"
        assert ExecuteHandler._member_literal("2013-09-01 00:00:00") == "2013-09-01T00:00:00"
        # Extremely large numeric-like IDs must not raise decimal overflow.
        assert ExecuteHandler._member_literal("1e1000000") == "1e1000000"

    def test_columns_only_multidim_drilldownmember_tabular_shape(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY Hierarchize(DrilldownMember(CrossJoin("
            "{[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Product].[Product Category].[All])}), "
            "[Geography].[Country].[Country].AllMembers, [Product].[Product Category])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        expected_fields = [
            "[Geography].[Country].[All].[Product].[Product Category].[All]",
            "[Geography].[Country].&[JP].[Product].[Product Category].[All]",
            "[Geography].[Country].&[JP].[Product].[Product Category].&[Clothing]",
            "[Geography].[Country].&[JP].[Product].[Product Category].&[Electronics]",
            "[Geography].[Country].&[JP].[Product].[Product Category].&[Home]",
            "[Geography].[Country].&[US].[Product].[Product Category].[All]",
            "[Geography].[Country].&[US].[Product].[Product Category].&[Clothing]",
            "[Geography].[Country].&[US].[Product].[Product Category].&[Electronics]",
            "[Geography].[Country].&[US].[Product].[Product Category].&[Home]",
        ]
        assert fields == expected_fields
        assert len(rows) == 1
        assert rows[0] == ["1"] * len(expected_fields)

    def test_columns_only_drilldownlevel_presence_returns_ones(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY Hierarchize({DrilldownLevel({[Geography].[Country].[All]},,,INCLUDE_CALC_MEMBERS)}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        assert fields == [
            "[Geography].[Country].[All]",
            "[Geography].[Country].&[JP]",
            "[Geography].[Country].&[US]",
        ]
        assert len(rows) == 1
        assert rows[0] == ["1", "1", "1"]

    def test_columns_only_all_members_probe_returns_null_vector(self, dispatcher):
        mdx = (
            "SELECT {AddCalculatedMembers({[Geography].[Country].[(All)].Members})} "
            "DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES CELL_ORDINAL"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)
        assert fields == ["[Geography].[Country].[All]"]
        assert len(rows) == 1
        assert rows[0] == [None]

    def test_columns_only_children_probe_returns_null_vector(self, dispatcher):
        mdx = (
            "SELECT {AddCalculatedMembers({[Geography].[Country].[All].Children})} "
            "DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS "
            "FROM [Sample Sales] CELL PROPERTIES CELL_ORDINAL"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)
        assert fields == [
            "[Geography].[Country].&[JP]",
            "[Geography].[Country].&[US]",
        ]
        assert len(rows) == 1
        assert rows[0] == [None, None]

    def test_sparse_tabular_drilldownlevel_rows_use_global_presence_vector(self):
        conn = duckdb.connect(":memory:")
        conn.execute("CREATE TABLE sparse_presence(country VARCHAR, category VARCHAR, amount INTEGER)")
        conn.execute("INSERT INTO sparse_presence VALUES ('A','X',1),('B','Y',1)")
        config = ModelBuilder(conn).build("sparse_presence")
        sparse_dispatcher = XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)

        mdx = (
            "SELECT NON EMPTY Hierarchize({DrilldownLevel({[Category].[Category].[All]},,,INCLUDE_CALC_MEMBERS)}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY Hierarchize({DrilldownLevel({[Country].[Country].[All]},,,INCLUDE_CALC_MEMBERS)}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sparse Presence] CELL PROPERTIES VALUE"
        )
        resp = sparse_dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        assert fields == [
            "[Country].[Country].[Country].[PARENT_UNIQUE_NAME]",
            "[Country].[Country].[Country].[HIERARCHY_UNIQUE_NAME]",
            "[Category].[Category].[All]",
            "[Category].[Category].&[X]",
            "[Category].[Category].&[Y]",
        ]
        assert len(rows) == 3
        assert rows[0][2:] == ["1", "1", "1"]
        assert rows[1][2:] == ["1", "1", "1"]
        assert rows[2][2:] == ["1", "1", "1"]

    def test_sparse_columns_crossjoin_uses_global_second_dimension_domain(self):
        conn = duckdb.connect(":memory:")
        conn.execute("CREATE TABLE sparse_presence(country VARCHAR, category VARCHAR, amount INTEGER)")
        conn.execute("INSERT INTO sparse_presence VALUES ('A','X',1),('B','Y',1)")
        config = ModelBuilder(conn).build("sparse_presence")
        sparse_dispatcher = XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)

        mdx = (
            "SELECT NON EMPTY Hierarchize(DrilldownMember(CrossJoin("
            "{[Country].[Country].[All],[Country].[Country].[Country].AllMembers}, "
            "{([Category].[Category].[All])}), "
            "[Country].[Country].[Country].AllMembers, [Category].[Category])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sparse Presence] CELL PROPERTIES VALUE"
        )
        resp = sparse_dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        assert fields == [
            "[Country].[Country].[All].[Category].[Category].[All]",
            "[Country].[Country].&[A].[Category].[Category].[All]",
            "[Country].[Country].&[A].[Category].[Category].&[X]",
            "[Country].[Country].&[A].[Category].[Category].&[Y]",
            "[Country].[Country].&[B].[Category].[Category].[All]",
            "[Country].[Country].&[B].[Category].[Category].&[X]",
            "[Country].[Country].&[B].[Category].[Category].&[Y]",
        ]
        assert len(rows) == 1
        assert rows[0] == ["1"] * len(fields)

    def test_sparse_columns_nested_drilldown_conditions_third_dimension_domain(self):
        conn = duckdb.connect(":memory:")
        conn.execute(
            "CREATE TABLE sparse_presence3(country VARCHAR, category VARCHAR, segment VARCHAR, amount INTEGER)"
        )
        conn.execute(
            "INSERT INTO sparse_presence3 VALUES "
            "('A','X','U',1),('A','Y','V',1),('B','X','U',1),('B','Y','V',1)"
        )
        config = ModelBuilder(conn).build("sparse_presence3")
        sparse_dispatcher = XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)

        mdx = (
            "SELECT NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(CrossJoin("
            "{[Country].[Country].[All],[Country].[Country].[Country].AllMembers}, "
            "{([Category].[Category].[All],[Segment].[Segment].[All])}), "
            "[Country].[Country].[Country].AllMembers, [Category].[Category]), "
            "[Category].[Category].[Category].AllMembers, [Segment].[Segment])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS "
            "FROM [Sparse Presence3] CELL PROPERTIES VALUE"
        )
        resp = sparse_dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        assert fields == [
            "[Country].[Country].[All].[Category].[Category].[All].[Segment].[Segment].[All]",
            "[Country].[Country].&[A].[Category].[Category].[All].[Segment].[Segment].[All]",
            "[Country].[Country].&[A].[Category].[Category].&[X].[Segment].[Segment].[All]",
            "[Country].[Country].&[A].[Category].[Category].&[X].[Segment].[Segment].&[U]",
            "[Country].[Country].&[A].[Category].[Category].&[Y].[Segment].[Segment].[All]",
            "[Country].[Country].&[A].[Category].[Category].&[Y].[Segment].[Segment].&[V]",
            "[Country].[Country].&[B].[Category].[Category].[All].[Segment].[Segment].[All]",
            "[Country].[Country].&[B].[Category].[Category].&[X].[Segment].[Segment].[All]",
            "[Country].[Country].&[B].[Category].[Category].&[X].[Segment].[Segment].&[U]",
            "[Country].[Country].&[B].[Category].[Category].&[Y].[Segment].[Segment].[All]",
            "[Country].[Country].&[B].[Category].[Category].&[Y].[Segment].[Segment].&[V]",
        ]
        assert len(rows) == 1
        assert rows[0] == ["1"] * len(fields)

    def test_sparse_columns_drilldown_exclusion_keeps_excluded_parent_at_all(self):
        conn = duckdb.connect(":memory:")
        conn.execute("CREATE TABLE sparse_presence(country VARCHAR, category VARCHAR, amount INTEGER)")
        conn.execute("INSERT INTO sparse_presence VALUES ('A','X',1),('B','Y',1)")
        config = ModelBuilder(conn).build("sparse_presence")
        sparse_dispatcher = XmlaDispatcher(config=config, backend_type="duckdb", conn=conn)

        mdx = (
            "SELECT NON EMPTY Hierarchize(DrilldownMember(CrossJoin("
            "{[Country].[Country].[All],[Country].[Country].[Country].AllMembers}, "
            "{([Category].[Category].[All])}), "
            "{-{[Country].[Country].&[A]}}, [Category].[Category])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY {[Measures].[Amount]} ON ROWS "
            "FROM [Sparse Presence] CELL PROPERTIES VALUE"
        )
        resp = sparse_dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, _rows = _tabular_fields_and_rows(resp)

        assert "[Country].[Country].&[A].[Category].[Category].[All]" in fields
        assert not any(
            f.startswith("[Country].[Country].&[A].[Category].[Category].&[")
            for f in fields
        )
        assert "[Country].[Country].&[B].[Category].[Category].[All]" in fields
        assert any(
            f.startswith("[Country].[Country].&[B].[Category].[Category].&[")
            for f in fields
        )

    def test_drilldownmember_tabular_presence_repeats_deep_members_per_parent(self, dispatcher):
        """Tabular no-measure drilldown repeats deeper member vectors under each parent row."""
        mdx = (
            "SELECT NON EMPTY Hierarchize("
            "{DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Product].[Product Category].[All])}), "
            "[Geography].[Country].[Country].AllMembers, [Product].[Product Category])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        _fields, rows = _tabular_fields_and_rows(resp)

        country_only = [r for r in rows if r[0] is not None and r[2] is None]
        both = [r for r in rows if r[0] is not None and r[2] is not None]

        assert len(country_only) == 2
        assert len(both) == 6

        country_vectors = {tuple(v is not None for v in r[4:]) for r in country_only}
        assert len(country_vectors) == 1

        both_counts: dict[tuple[bool, ...], int] = {}
        for row in both:
            key = tuple(v is not None for v in row[4:])
            both_counts[key] = both_counts.get(key, 0) + 1
        assert len(both_counts) == 3
        assert set(both_counts.values()) == {2}

    def test_tabular_measure_crossjoin_layout_flattens_axis_tuples(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY CrossJoin("
            "{[Measures].[Revenue],[Measures].[Cost]}, "
            "Hierarchize({DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)})) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY Hierarchize({DrilldownLevel({[Geography].[Country].[All]},,,INCLUDE_CALC_MEMBERS)}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        assert fields[0] == "[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]"
        assert fields[1] == "[Geography].[Country].[Country].[HIERARCHY_UNIQUE_NAME]"
        assert any("[Measures].[Revenue]" in f for f in fields)
        assert any("[Measures].[Cost]" in f for f in fields)
        # Wide rowset: row properties + axis0 tuple columns
        assert len(fields) > 10
        # At least the two base countries should be present.
        assert len(rows) >= 2

    def test_tabular_with_measures_on_rows_uses_axis_flattening(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY {[Geography].[Country].Members} ON COLUMNS, "
            "NON EMPTY {[Measures].[Revenue],[Measures].[Cost]} ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        assert any("[Geography].[Country].&[JP]" in f for f in fields)
        assert any("[Geography].[Country].&[US]" in f for f in fields)
        # Two measure rows (Revenue, Cost).
        assert len(rows) == 2

    def test_tabular_flatten_derived_parent_unique_name_for_row_members(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY {[Geography].[Country].Members} ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        parent_col = "[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]"
        assert parent_col in fields
        pidx = fields.index(parent_col)

        # Flattened tabular rowset should keep the all-parent on member rows.
        member_parent_values = [r[pidx] for r in rows if r[pidx] is not None]
        assert member_parent_values
        assert all(v == "[Geography].[Country].[All]" for v in member_parent_values)

    def test_tabular_row_crossjoin_with_nested_dim_set_expands_rows(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY Hierarchize({DrilldownLevel({[Product].[Product Category].[All]},,,INCLUDE_CALC_MEMBERS)}) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON COLUMNS, "
            "NON EMPTY CrossJoin({[Measures].[Revenue],[Measures].[Cost]}, "
            "Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Order Date].[Month].[All])}), "
            "[Geography].[Country].[Country].AllMembers, [Order Date].[Month]))) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        assert any("[Product].[Product Category]" in f for f in fields)
        # Should not collapse to one synthetic row.
        assert len(rows) > 2

    def test_tabular_row_crossjoin_keeps_all_branch_for_outer_drilldown_set(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY {[Product].[Product Category].[Product Category].Members} ON COLUMNS, "
            "NON EMPTY CrossJoin(CrossJoin("
            "Hierarchize({DrilldownLevel({[Geography].[Country].[All]},,,INCLUDE_CALC_MEMBERS)}), "
            "{[Measures].[Revenue]}), "
            "Hierarchize(DrilldownMember("
            "CrossJoin({[Product].[Product Category].[All],[Product].[Product Category].[Product Category].AllMembers}, "
            "{([Order Date].[Month].[All])}), "
            "[Product].[Product Category].[Product Category].AllMembers, [Order Date].[Month]))) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        c_parent = fields.index("[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]")
        c_hier = fields.index("[Geography].[Country].[Country].[HIERARCHY_UNIQUE_NAME]")
        p_parent = fields.index("[Product].[Product Category].[Product Category].[PARENT_UNIQUE_NAME]")
        p_hier = fields.index("[Product].[Product Category].[Product Category].[HIERARCHY_UNIQUE_NAME]")
        m_parent = fields.index("[Order Date].[Month].[Month].[PARENT_UNIQUE_NAME]")
        m_hier = fields.index("[Order Date].[Month].[Month].[HIERARCHY_UNIQUE_NAME]")

        # Crossjoin should keep the outer [All] branch while preserving deeper members.
        matching_rows = [
            r for r in rows
            if r[c_parent] is None and r[c_hier] is None
            and r[p_parent] is not None and r[p_hier] is not None
            and r[m_parent] is not None and r[m_hier] is not None
        ]
        assert matching_rows

        prop_prefix_len = 0
        for name in fields:
            if name.endswith("[PARENT_UNIQUE_NAME]") or name.endswith("[HIERARCHY_UNIQUE_NAME]"):
                prop_prefix_len += 1
            else:
                break
        # Wildcard row tuples (outer [All]) should still aggregate values for full column tuples.
        assert any(
            any(v is not None for v in r[prop_prefix_len:])
            for r in matching_rows
        )

    def test_tabular_row_crossjoin_keeps_middle_all_with_late_drilldownlevel(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY {[Geography].[Country].[Country].Members} ON COLUMNS, "
            "NON EMPTY CrossJoin(CrossJoin("
            "Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Product].[Product Category].[All])}), "
            "[Geography].[Country].[Country].AllMembers, [Product].[Product Category])), "
            "{[Measures].[Revenue]}), "
            "Hierarchize({DrilldownLevel({[Order Date].[Month].[All]},,,INCLUDE_CALC_MEMBERS)})) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        c_parent = fields.index("[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]")
        p_parent = fields.index("[Product].[Product Category].[Product Category].[PARENT_UNIQUE_NAME]")
        p_hier = fields.index("[Product].[Product Category].[Product Category].[HIERARCHY_UNIQUE_NAME]")
        m_parent = fields.index("[Order Date].[Month].[Month].[PARENT_UNIQUE_NAME]")
        m_hier = fields.index("[Order Date].[Month].[Month].[HIERARCHY_UNIQUE_NAME]")

        mid_all_month_members = [
            r for r in rows
            if r[p_parent] is None and r[p_hier] is None and r[m_parent] is not None and r[m_hier] is not None
        ]
        assert mid_all_month_members
        assert any(r[c_parent] is None for r in mid_all_month_members)
        assert any(r[c_parent] is not None for r in mid_all_month_members)

    def test_tabular_row_drilldown_exclusion_reduces_deep_rows(self, dispatcher):
        base_prefix = (
            "SELECT NON EMPTY {[Geography].[Country].Members} ON COLUMNS, "
            "NON EMPTY CrossJoin({[Measures].[Revenue]}, "
            "Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Order Date].[Month].[All])}), "
        )
        suffix = (
            ", [Order Date].[Month]))) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        mdx_all = base_prefix + "{[Geography].[Country].[Country].AllMembers}" + suffix
        mdx_excl = base_prefix + "{-{[Geography].[Country].&[US]}}" + suffix

        rows_all = _tabular_fields_and_rows(dispatcher.handle(_soap_execute(mdx_all, fmt="Tabular")))[1]
        rows_excl = _tabular_fields_and_rows(dispatcher.handle(_soap_execute(mdx_excl, fmt="Tabular")))[1]
        assert len(rows_excl) < len(rows_all)

    def test_tabular_row_drilldown_emits_subtotals_before_leaf_rows(self, dispatcher):
        mdx = (
            "SELECT NON EMPTY {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Order Date].[Month].[All])}), "
            "[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        parent_cols = [i for i, name in enumerate(fields) if name.endswith("[PARENT_UNIQUE_NAME]")]
        assert len(parent_cols) >= 2
        cidx, midx = parent_cols[0], parent_cols[1]
        depth_flags = [(r[cidx] is not None, r[midx] is not None) for r in rows]

        assert depth_flags[0] == (False, False)
        first_leaf = depth_flags.index((True, True))
        # Before the first leaf row, only grand total + first-level subtotal rows appear.
        assert all(flag in {(False, False), (True, False)} for flag in depth_flags[:first_leaf])
        assert any(flag == (True, False) for flag in depth_flags[1:first_leaf])

    def test_find_drilldown_collects_nested_nodes(self, dispatcher):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember(DrilldownMember(CrossJoin("
            "{[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Order Date].[Month].[All],[Product].[Product Category].[All])}), "
            "{-{[Geography].[Country].&[US]}}, [Order Date].[Month]), "
            "[Order Date].[Month].[Month].AllMembers, [Product].[Product Category])) "
            "ON ROWS FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        ast = dispatcher.execute_handler.parser.parse(mdx)
        nodes = dispatcher.execute_handler._find_drilldown(ast.rows.expression)
        assert len(nodes) == 2

    def test_tabular_row_prop_prefix_uses_level_name_not_all_level(self, dispatcher):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Order Date].[Month].[All])}), "
            "[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, _rows = _tabular_fields_and_rows(resp)

        assert "[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]" in fields
        assert "[Order Date].[Month].[Month].[PARENT_UNIQUE_NAME]" in fields
        assert not any(".[(All)].[PARENT_UNIQUE_NAME]" in f for f in fields)

    def test_tabular_all_placeholders_emit_null_row_properties(self, dispatcher):
        mdx = (
            "SELECT {[Measures].[Revenue]} ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Order Date].[Month].[All])}), "
            "[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        cp = fields.index("[Geography].[Country].[Country].[PARENT_UNIQUE_NAME]")
        ch = fields.index("[Geography].[Country].[Country].[HIERARCHY_UNIQUE_NAME]")
        mp = fields.index("[Order Date].[Month].[Month].[PARENT_UNIQUE_NAME]")
        mh = fields.index("[Order Date].[Month].[Month].[HIERARCHY_UNIQUE_NAME]")

        # Grand total row: both hierarchies are placeholders -> null row properties.
        assert rows[0][cp] is None and rows[0][ch] is None
        assert rows[0][mp] is None and rows[0][mh] is None
        # First-level subtotal row keeps country props but month placeholder stays null.
        assert rows[1][cp] is not None and rows[1][ch] is not None
        assert rows[1][mp] is None and rows[1][mh] is None

    def test_tabular_non_empty_axes_with_no_rows_returns_empty_rowset(self, dispatcher):
        mdx = (
            "WITH MEASURE 'sample_sales'[CIMCount of Quantity] = COUNT('sample_sales'[Quantity]) "
            "SELECT NON EMPTY {[Measures].[CIMCount of Quantity]} ON COLUMNS, "
            "NON EMPTY {[Geography].[Country].[Country].Members} ON ROWS "
            "FROM [Sample Sales] "
            "WHERE ([Geography].[Country].&[ZZ]) "
            "CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)
        assert fields == []
        assert rows == []

    def test_tabular_cchildren_probe_returns_expected_shape_and_counts(self, dispatcher):
        mdx = (
            "WITH MEMBER [Measures].cChildren As "
            "'AddCalculatedMembers([Geography].[Country].currentmember.children).count' "
            "Set FilteredMembers As '{[Geography].[Country].&[JP],[Geography].[Country].&[US]}' "
            "Select {[Measures].cChildren} on ROWS, "
            "Hierarchize(Generate(FilteredMembers, Ascendants([Geography].[Country].currentmember))) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS "
            "FROM [Sample Sales]"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)
        assert fields == [
            "[Measures].[MeasuresLevel].[MEMBER_CAPTION]",
            "[Geography].[Country].[All]",
            "[Geography].[Country].&[JP]",
            "[Geography].[Country].&[US]",
        ]
        assert rows == [["cChildren", "2", "0", "0"]]

    def test_tabular_row_drilldown_subtotals_respect_min_aggregation(self, dispatcher):
        mdx = (
            "WITH MEASURE 'sample_sales'[CIMMin of Revenue] = MIN('sample_sales'[Revenue]) "
            "SELECT {[Measures].[CIMMin of Revenue]} ON COLUMNS, "
            "NON EMPTY Hierarchize(DrilldownMember("
            "CrossJoin({[Geography].[Country].[All],[Geography].[Country].[Country].AllMembers}, "
            "{([Order Date].[Month].[All])}), "
            "[Geography].[Country].[Country].AllMembers, [Order Date].[Month])) "
            "DIMENSION PROPERTIES PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME ON ROWS "
            "FROM [Sample Sales] CELL PROPERTIES VALUE"
        )
        resp = dispatcher.handle(_soap_execute(mdx, fmt="Tabular"))
        fields, rows = _tabular_fields_and_rows(resp)

        expected = dispatcher.execute_handler._get_backend().execute(
            'SELECT MIN("Revenue") AS __v FROM sample_sales'
        )[0]["__v"]

        parent_cols = [
            i for i, name in enumerate(fields)
            if name.endswith("[PARENT_UNIQUE_NAME]") or name.endswith("[HIERARCHY_UNIQUE_NAME]")
        ]
        value_idx = next(
            i for i, name in enumerate(fields)
            if not (
                name.endswith("[PARENT_UNIQUE_NAME]") or name.endswith("[HIERARCHY_UNIQUE_NAME]")
            )
        )
        grand_total_row = next(
            row for row in rows
            if all(row[i] is None for i in parent_cols)
        )
        assert float(grand_total_row[value_idx]) == pytest.approx(float(expected))
