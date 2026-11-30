"""
SQL backend abstraction.

Current scope: local DuckDB execution only.
"""

from __future__ import annotations

import logging
import os
from abc import ABC, abstractmethod
from typing import Iterable

logger = logging.getLogger(__name__)


class SqlBackend(ABC):
    @abstractmethod
    def execute(self, sql: str) -> list[dict]:
        raise NotImplementedError

    @abstractmethod
    def get_distinct_values(self, table: str, column: str, limit: int | None = None) -> list[str]:
        raise NotImplementedError

    @abstractmethod
    def get_approx_count_distinct(self, table: str, column: str) -> int:
        raise NotImplementedError

    @abstractmethod
    def get_top_distinct_values(self, table: str, column: str, limit: int) -> list[str]:
        raise NotImplementedError

    @abstractmethod
    def search_distinct_values(
        self,
        table: str,
        column: str,
        term: str,
        *,
        limit: int,
        mode: str = "prefix",
    ) -> list[str]:
        raise NotImplementedError


class DuckDbBackend(SqlBackend):
    def __init__(self, db_path: str = ":memory:", conn=None):
        if conn is not None:
            self.conn = conn
        else:
            import duckdb

            self.conn = duckdb.connect(db_path)

    def execute(self, sql: str) -> list[dict]:
        logger.debug("DuckDB: %s", sql)
        self._log_explain_analyze(sql)
        result = self.conn.execute(sql)
        columns = [desc[0] for desc in result.description]
        try:
            table = result.fetch_arrow_table()
            return self._arrow_table_to_dict_rows(table, columns)
        except Exception:
            return [dict(zip(columns, row)) for row in result.fetchall()]

    def execute_arrow(self, sql: str):
        """Execute SQL and return an Arrow table when Arrow is available."""
        logger.debug("DuckDB (arrow): %s", sql)
        self._log_explain_analyze(sql)
        return self.conn.execute(sql).fetch_arrow_table()

    def execute_arrow_columns(self, sql: str, columns: Iterable[str]) -> dict[str, list]:
        """Execute SQL and materialize only requested Arrow columns as Python lists."""
        logger.debug("DuckDB (arrow columns): %s", sql)
        self._log_explain_analyze(sql)
        table = self.conn.execute(sql).fetch_arrow_table()
        row_count = int(table.num_rows)
        available = set(table.column_names)
        out: dict[str, list] = {}
        for name in columns:
            if name in available:
                out[name] = table.column(name).to_pylist()
            else:
                out[name] = [None] * row_count
        return out

    def get_distinct_tuples_from_query(self, sql: str, aliases: list[str]) -> list[tuple[str, ...]]:
        """Return DISTINCT alias tuples from a translated query, ordered in DuckDB."""
        if not aliases:
            return [()]
        ordered_aliases = [self._qi(alias) for alias in aliases]
        select_list = ", ".join(ordered_aliases)
        distinct_sql = (
            f"SELECT DISTINCT {select_list} "
            f"FROM ({sql}) AS __piv_subquery "
            f"ORDER BY {select_list}"
        )
        result = self.conn.execute(distinct_sql)
        try:
            table = result.fetch_arrow_table()
            return self._arrow_table_to_string_tuples(table, aliases)
        except Exception:
            tuples: list[tuple[str, ...]] = []
            for row in result.fetchall():
                tuples.append(tuple(self._stringify_member(v) for v in row))
            return tuples

    def get_distinct_values(self, table: str, column: str, limit: int | None = None) -> list[str]:
        column_q = self._qi(column)
        sql = f"SELECT DISTINCT {column_q} AS member_value FROM {table} ORDER BY member_value"
        if limit is not None and int(limit) > 0:
            sql += f" LIMIT {int(limit)}"
        result = self.conn.execute(sql)
        return [self._stringify_member(row[0]) for row in result.fetchall()]

    def get_approx_count_distinct(self, table: str, column: str) -> int:
        column_q = self._qi(column)
        sql = f"SELECT approx_count_distinct({column_q}) AS approx_cardinality FROM {table}"
        result = self.conn.execute(sql).fetchone()
        raw = result[0] if result else 0
        try:
            return max(0, int(raw))
        except Exception:
            return 0

    def get_top_distinct_values(self, table: str, column: str, limit: int) -> list[str]:
        row_limit = max(1, int(limit))
        column_q = self._qi(column)
        sql = (
            f"SELECT {column_q} AS member_value, COUNT(*) AS __freq "
            f"FROM {table} "
            f"GROUP BY {column_q} "
            f"ORDER BY __freq DESC, member_value "
            f"LIMIT {row_limit}"
        )
        result = self.conn.execute(sql)
        return [self._stringify_member(row[0]) for row in result.fetchall()]

    def search_distinct_values(
        self,
        table: str,
        column: str,
        term: str,
        *,
        limit: int,
        mode: str = "prefix",
    ) -> list[str]:
        text = str(term or "").strip()
        mode_key = mode.strip().lower()
        if not text and mode_key != "exact":
            return []

        row_limit = max(1, int(limit))
        column_q = self._qi(column)
        column_text = f"CAST({column_q} AS VARCHAR)"
        escaped_term = text.replace("'", "''")

        if mode_key == "exact":
            predicate = f"{column_text} = '{escaped_term}'"
        else:
            if mode_key == "contains":
                pattern = f"'%{escaped_term}%'"
            else:
                pattern = f"'{escaped_term}%'"
            predicate = f"LOWER({column_text}) LIKE LOWER({pattern})"

        sql = (
            f"SELECT DISTINCT {column_q} AS member_value "
            f"FROM {table} "
            f"WHERE {predicate} "
            f"ORDER BY {column_text} "
            f"LIMIT {row_limit}"
        )
        result = self.conn.execute(sql)
        return [self._stringify_member(row[0]) for row in result.fetchall()]

    @staticmethod
    def _qi(name: str) -> str:
        escaped = str(name).replace('"', '""')
        return f'"{escaped}"'

    @staticmethod
    def _stringify_member(value: object) -> str:
        if value is None:
            # Keep null members distinct from empty-string members.
            return "None"
        return str(value)

    def _log_explain_analyze(self, sql: str) -> None:
        if not logger.isEnabledFor(logging.DEBUG):
            return
        if os.getenv("PIV_DUCKDB_EXPLAIN_ANALYZE", "0").strip().lower() not in {"1", "true", "yes", "on"}:
            return
        try:
            plan_rows = self.conn.execute(f"EXPLAIN ANALYZE {sql}").fetchall()
            if not plan_rows:
                return
            plan_text = "\n".join(
                str(row[0]) if len(row) == 1 else " | ".join(str(cell) for cell in row)
                for row in plan_rows
            )
            logger.debug("DuckDB EXPLAIN ANALYZE\n%s", plan_text)
        except Exception:
            logger.debug("DuckDB EXPLAIN ANALYZE failed", exc_info=True)

    def _arrow_table_to_string_tuples(self, table, aliases: Iterable[str]) -> list[tuple[str, ...]]:
        names = list(aliases)
        if not names:
            return [()]
        if table.num_rows == 0:
            return []
        col_values = [
            [self._stringify_member(v) for v in table.column(name).to_pylist()]
            for name in names
        ]
        return [tuple(values) for values in zip(*col_values)]

    def _arrow_table_to_dict_rows(self, table, columns: list[str]) -> list[dict]:
        if table.num_rows == 0 or not columns:
            return []
        col_values = [table.column(col).to_pylist() for col in columns]
        out: list[dict] = []
        for values in zip(*col_values):
            out.append(dict(zip(columns, values)))
        return out


def create_backend(backend_type: str, **kwargs) -> SqlBackend:
    if backend_type == "duckdb":
        return DuckDbBackend(kwargs.get("db_path", ":memory:"), conn=kwargs.get("conn"))
    raise ValueError(f"Unknown backend: {backend_type}")
