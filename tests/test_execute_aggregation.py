from types import SimpleNamespace

from piv_server.models.cube_config import (
    CubeConfig,
    DimensionConfig,
    LevelConfig,
    MeasureConfig,
    SourceConfig,
)
from piv_server.mdx.parser import MemberRef
from piv_server.xmla.execute_aggregation import MeasureContextEvaluator


class _DummyBackend:
    def execute(self, _sql):
        return [{"__v": 1}]


class _DummyHandler:
    backend_type = "duckdb"

    def _get_backend(self):
        return _DummyBackend()


class _BatchBackend:
    def __init__(self):
        self.sql_calls: list[str] = []

    def execute(self, sql):
        self.sql_calls.append(sql)
        if "GROUP BY GROUPING SETS" in sql:
            return [
                {"__rk0": None, "__grk0": 1, "__m0": 3},
                {"__rk0": "A", "__grk0": 0, "__m0": 2},
                {"__rk0": "B", "__grk0": 0, "__m0": 1},
            ]
        return [{"__v": 0}]


class _BatchHandler:
    backend_type = "duckdb"

    def __init__(self):
        self.backend = _BatchBackend()

    def _get_backend(self):
        return self.backend


class _MatrixBackend:
    def __init__(self):
        self.sql_calls: list[str] = []

    def execute(self, sql):
        self.sql_calls.append(sql)
        if "GROUP BY GROUPING SETS" in sql:
            return [
                {"__rk0": "A", "__grk0": 0, "__ck0": "X", "__gck0": 0, "__m0": 5},
                {"__rk0": "A", "__grk0": 0, "__ck0": None, "__gck0": 1, "__m0": 5},
                {"__rk0": None, "__grk0": 0, "__ck0": "X", "__gck0": 0, "__m0": 2},
                {"__rk0": None, "__grk0": 1, "__ck0": None, "__gck0": 1, "__m0": 7},
            ]
        return [{"__v": 0}]


class _MatrixHandler:
    backend_type = "duckdb"

    def __init__(self):
        self.backend = _MatrixBackend()

    def _get_backend(self):
        return self.backend


class _OverlapBackend:
    def __init__(self):
        self.sql_calls: list[str] = []

    def execute(self, sql):
        self.sql_calls.append(sql)
        if "GROUP BY GROUPING SETS" in sql:
            return [
                {"__uk0": "A", "__guk0": 0, "__m0": 2},
                {"__uk0": "B", "__guk0": 0, "__m0": 1},
                {"__uk0": None, "__guk0": 1, "__m0": 3},
            ]
        return [{"__v": 0}]


class _OverlapHandler:
    backend_type = "duckdb"

    def __init__(self):
        self.backend = _OverlapBackend()

    def _get_backend(self):
        return self.backend


def _sample_cube() -> CubeConfig:
    return CubeConfig(
        name="Model",
        source=SourceConfig(duckdb={"path": ":memory:", "table": "fact"}),
        measures=[
            MeasureConfig(name="Row Count", column="*", aggregation="count"),
            MeasureConfig(name="Amount", column="amount", aggregation="sum"),
        ],
        dimensions=[
            DimensionConfig(
                name="D",
                hierarchy=[LevelConfig(name="K", column="k")],
            )
        ],
    )


def _sample_cube_two_dims() -> CubeConfig:
    return CubeConfig(
        name="Model",
        source=SourceConfig(duckdb={"path": ":memory:", "table": "fact"}),
        measures=[
            MeasureConfig(name="Row Count", column="*", aggregation="count"),
        ],
        dimensions=[
            DimensionConfig(
                name="D",
                hierarchy=[LevelConfig(name="K", column="k")],
            ),
            DimensionConfig(
                name="C",
                hierarchy=[LevelConfig(name="L", column="l")],
            ),
        ],
    )


def test_agg_expr_uses_unquoted_star_for_row_count():
    evaluator = MeasureContextEvaluator(
        handler=_DummyHandler(),
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[],
        col_dims=[],
    )

    assert evaluator._agg_expr_for_measure("Row_Count") == "COUNT(*)"


def test_agg_expr_still_quotes_regular_columns():
    evaluator = MeasureContextEvaluator(
        handler=_DummyHandler(),
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[],
        col_dims=[],
    )

    assert evaluator._agg_expr_for_measure("Amount") == 'SUM("amount")'


def test_slicer_where_handles_mixed_numeric_and_none_members():
    evaluator = MeasureContextEvaluator(
        handler=_DummyHandler(),
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube(),
        mdx_ast=SimpleNamespace(
            slicer=[
                MemberRef(dimension="D", hierarchy="K", member="1.E0"),
                MemberRef(dimension="D", hierarchy="K", member="None"),
            ]
        ),
        row_dims=[],
        col_dims=[],
    )

    where_sql = " AND ".join(evaluator._slicer_where_parts)
    assert '"k" = \'1.E0\'' in where_sql
    assert 'CAST("k" AS VARCHAR) = \'None\'' in where_sql
    assert '"k" IS NULL' in where_sql


def test_batch_values_for_rows_uses_single_rollup_query():
    handler = _BatchHandler()
    evaluator = MeasureContextEvaluator(
        handler=handler,
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[("D", "K", "D_K")],
        col_dims=[],
    )

    values = evaluator.batch_values_for_rows(
        measure_aliases=["Row_Count", "Row_Count"],
        row_tuples=[(None,), ("A",), ("B",)],
        col_tuple=(),
    )

    grouping_calls = [sql for sql in handler.backend.sql_calls if "GROUP BY GROUPING SETS" in sql]
    assert len(grouping_calls) == 1
    assert 'COUNT(*) AS "__m0"' in grouping_calls[0]
    assert values[("Row_Count", (None,))] == 3
    assert values[("Row_Count", ("A",))] == 2
    assert values[("Row_Count", ("B",))] == 1


def test_batch_values_for_matrix_distinguishes_null_member_and_wildcard_context():
    handler = _MatrixHandler()
    evaluator = MeasureContextEvaluator(
        handler=handler,
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube_two_dims(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[("D", "K", "D_K")],
        col_dims=[("C", "L", "C_L")],
    )

    values = evaluator.batch_values_for_matrix(
        measure_aliases=["Row_Count"],
        row_tuples=[("A",), ("None",), (None,)],
        col_tuples=[("X",), (None,)],
    )

    grouping_calls = [sql for sql in handler.backend.sql_calls if "GROUP BY GROUPING SETS" in sql]
    assert len(grouping_calls) == 1
    assert "GROUPING(" in grouping_calls[0]
    # Raw NULL member (grouping=0) is mapped to textual "None".
    assert values[("Row_Count", ("None",), ("X",))] == 2
    # Wildcard row subtotal (grouping=1) stays as None.
    assert values[("Row_Count", (None,), (None,))] == 7
    # Missing count contexts are padded with zero.
    assert values[("Row_Count", (None,), ("X",))] == 0


def test_batch_values_for_matrix_handles_shared_row_col_column_with_one_query():
    handler = _OverlapHandler()
    evaluator = MeasureContextEvaluator(
        handler=handler,
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[("D", "K", "D_K")],
        col_dims=[("D", "K", "D_K")],
    )

    values = evaluator.batch_values_for_matrix(
        measure_aliases=["Row_Count"],
        row_tuples=[("A",), (None,)],
        col_tuples=[("A",), ("B",), (None,)],
    )

    grouping_calls = [sql for sql in handler.backend.sql_calls if "GROUP BY GROUPING SETS" in sql]
    assert len(grouping_calls) == 1
    assert "__uk0" in grouping_calls[0]
    assert values[("Row_Count", ("A",), ("A",))] == 2
    assert values[("Row_Count", ("A",), (None,))] == 2
    assert values[("Row_Count", (None,), ("A",))] == 2
    assert values[("Row_Count", (None,), (None,))] == 3
    # Conflicting contexts resolve to empty intersection for count-like measures.
    assert values[("Row_Count", ("A",), ("B",))] == 0


class _FakeArrowArray:
    def __init__(self, values):
        self._values = list(values)

    def to_pylist(self):
        return list(self._values)


class _FakeArrowTable:
    def __init__(self, columns: dict[str, list]):
        self._columns = {name: list(values) for name, values in columns.items()}
        self.column_names = list(columns.keys())
        self.num_rows = len(next(iter(columns.values()), []))

    def column(self, name: str):
        return _FakeArrowArray(self._columns[name])


class _ArrowValueBackend:
    def __init__(self):
        self.execute_calls = 0
        self.execute_arrow_calls = 0

    def execute(self, _sql):
        self.execute_calls += 1
        raise AssertionError("value() should prefer execute_arrow when available")

    def execute_arrow(self, _sql):
        self.execute_arrow_calls += 1
        return _FakeArrowTable({"__v": [42]})


class _ArrowValueHandler:
    backend_type = "duckdb"

    def __init__(self):
        self.backend = _ArrowValueBackend()

    def _get_backend(self):
        return self.backend


class _ArrowMatrixBackend:
    def __init__(self):
        self.execute_calls = 0
        self.execute_arrow_columns_calls = 0

    def execute(self, _sql):
        self.execute_calls += 1
        raise AssertionError("batch_values_for_matrix() should prefer Arrow column projection")

    def execute_arrow_columns(self, _sql, _columns):
        self.execute_arrow_columns_calls += 1
        return {
            "__rk0": ["A", "A"],
            "__grk0": [0, 0],
            "__ck0": ["X", None],
            "__gck0": [0, 1],
            "__m0": [5, 6],
        }


class _ArrowMatrixHandler:
    backend_type = "duckdb"

    def __init__(self):
        self.backend = _ArrowMatrixBackend()

    def _get_backend(self):
        return self.backend


def test_value_prefers_execute_arrow_when_backend_supports_it():
    handler = _ArrowValueHandler()
    evaluator = MeasureContextEvaluator(
        handler=handler,
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[],
        col_dims=[],
    )

    value = evaluator.value("Row_Count", (), ())

    assert value == 42
    assert handler.backend.execute_arrow_calls == 1
    assert handler.backend.execute_calls == 0


def test_batch_values_for_matrix_prefers_execute_arrow_columns():
    handler = _ArrowMatrixHandler()
    evaluator = MeasureContextEvaluator(
        handler=handler,
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube_two_dims(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[("D", "K", "D_K")],
        col_dims=[("C", "L", "C_L")],
    )

    values = evaluator.batch_values_for_matrix(
        measure_aliases=["Row_Count"],
        row_tuples=[("A",)],
        col_tuples=[("X",), (None,)],
    )

    assert values is not None
    assert values[("Row_Count", ("A",), ("X",))] == 5
    assert values[("Row_Count", ("A",), (None,))] == 6
    assert handler.backend.execute_arrow_columns_calls == 1
    assert handler.backend.execute_calls == 0


class _EmptyStringMemberBackend:
    def __init__(self):
        self.sql_calls: list[str] = []

    def execute(self, sql):
        self.sql_calls.append(sql)
        if "GROUP BY GROUPING SETS" in sql:
            return [
                {"__rk0": "", "__grk0": 0, "__m0": 137867},
                {"__rk0": None, "__grk0": 1, "__m0": 254072},
            ]
        return [{"__v": 0}]


class _EmptyStringMemberHandler:
    backend_type = "duckdb"

    def __init__(self):
        self.backend = _EmptyStringMemberBackend()

    def _get_backend(self):
        return self.backend


class _CaptureSqlBackend:
    def __init__(self):
        self.sql_calls: list[str] = []

    def execute(self, sql):
        self.sql_calls.append(sql)
        return [{"__v": 1}]


class _CaptureSqlHandler:
    backend_type = "duckdb"

    def __init__(self):
        self.backend = _CaptureSqlBackend()

    def _get_backend(self):
        return self.backend


class _PartialLevelBackend:
    def __init__(self):
        self.sql_calls: list[str] = []

    def execute(self, sql):
        self.sql_calls.append(sql)
        if "GROUP BY GROUPING SETS" in sql:
            return [
                {"__rk0": "A", "__grk0": 0, "__ck0": "X", "__gck0": 0, "__m0": 5},
                {"__rk0": "A", "__grk0": 0, "__ck0": None, "__gck0": 1, "__m0": 6},
            ]
        return [{"__v": 0}]


class _PartialLevelHandler:
    backend_type = "duckdb"

    def __init__(self):
        self.backend = _PartialLevelBackend()

    def _get_backend(self):
        return self.backend


def test_batch_values_for_rows_preserves_empty_string_member_vs_wildcard():
    handler = _EmptyStringMemberHandler()
    evaluator = MeasureContextEvaluator(
        handler=handler,
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[("D", "K", "D_K")],
        col_dims=[],
    )

    values = evaluator.batch_values_for_rows(
        measure_aliases=["Row_Count"],
        row_tuples=[("",), (None,)],
        col_tuple=(),
    )

    assert values[("Row_Count", ("",))] == 137867
    assert values[("Row_Count", (None,))] == 254072


def test_value_treats_empty_string_member_as_concrete_filter():
    handler = _CaptureSqlHandler()
    evaluator = MeasureContextEvaluator(
        handler=handler,
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[("D", "K", "D_K")],
        col_dims=[],
    )

    _ = evaluator.value("Row_Count", ("",), ())
    assert handler.backend.sql_calls
    sql = handler.backend.sql_calls[-1]
    assert "\"k\" = ''" in sql


def test_batch_values_for_matrix_ignores_unresolvable_level_columns():
    handler = _PartialLevelHandler()
    evaluator = MeasureContextEvaluator(
        handler=handler,
        translated=SimpleNamespace(measure_definitions={}),
        cube=_sample_cube_two_dims(),
        mdx_ast=SimpleNamespace(slicer=[]),
        row_dims=[("Missing", "Nope", "Missing_Nope"), ("D", "K", "D_K")],
        col_dims=[("C", "L", "C_L"), ("Missing2", "Nope", "Missing2_Nope")],
    )

    values = evaluator.batch_values_for_matrix(
        measure_aliases=["Row_Count"],
        row_tuples=[("left", "A"), ("right", "A")],
        col_tuples=[("X", "c1"), ("X", "c2"), (None, None)],
    )

    assert values is not None
    assert values[("Row_Count", ("left", "A"), ("X", "c1"))] == 5
    assert values[("Row_Count", ("right", "A"), ("X", "c2"))] == 5
    assert values[("Row_Count", ("left", "A"), (None, None))] == 6
    assert values[("Row_Count", ("right", "A"), (None, None))] == 6
    grouping_calls = [sql for sql in handler.backend.sql_calls if "GROUP BY GROUPING SETS" in sql]
    assert len(grouping_calls) == 1
