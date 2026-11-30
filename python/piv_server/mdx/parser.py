"""
MDX Parser — Handles the subset of MDX that Excel PivotTables generate.

Patterns: SELECT/ON COLUMNS/ON ROWS, CROSSJOIN, NON EMPTY, WHERE,
DRILLDOWNMEMBER, HIERARCHIZE, .Members
"""
from __future__ import annotations
from dataclasses import dataclass, field
from typing import Optional
import re
import logging

logger = logging.getLogger(__name__)
_CELL_PROPERTIES_SUFFIX_RE = re.compile(r"\s+CELL\s+PROPERTIES\s+.*$", re.IGNORECASE)
_SELECT_KEYWORD_RE = re.compile(r"\bSELECT\b", re.IGNORECASE)
_FROM_CUBE_RE = re.compile(r"FROM\s+\[([^\]]+)\]", re.IGNORECASE)
_WHERE_CLAUSE_RE = re.compile(r"WHERE\s+\((.+?)\)\s*$", re.IGNORECASE)
_SELECT_PREFIX_RE = re.compile(r"^SELECT\s+", re.IGNORECASE)
_FROM_SUBSELECT_RE = re.compile(r"\bFROM\s*\(", re.IGNORECASE)
_SUBSELECT_COLUMNS_RE = re.compile(r"^\s*SELECT\s+(.+?)\s+ON\s+COLUMNS\b", re.IGNORECASE)
_WITH_MEASURE_RE = re.compile(
    r"MEASURE\s+'[^']+'\[([^\]]+)\]\s*=\s*([A-Z]+)\s*\(\s*'[^']+'\[([^\]]+)\]\s*\)",
    re.IGNORECASE,
)
_DIMENSION_PROPERTIES_SUFFIX_RE = re.compile(r"\s+DIMENSION\s+PROPERTIES\s+[\w\s,]+$", re.IGNORECASE)
_DIMENSION_PROPERTIES_RE = re.compile(
    r"DIMENSION\s+PROPERTIES\s+(.+?)\s+ON\s+(COLUMNS|ROWS)",
    re.IGNORECASE | re.DOTALL,
)
_CELL_PROPERTIES_RE = re.compile(r"CELL\s+PROPERTIES\s+(.+)$", re.IGNORECASE)
_DRILLDOWN_EXCLUSION_RE = re.compile(r"\{\s*-\s*\{(.+)\}\s*\}")
_BRACKET_PARTS_RE = re.compile(r"\[([^\]]*)\]")
_MEMBER_KEY_RE = re.compile(r"&\[([^\]]*)\]")


def collapse_mdx_whitespace(text: str) -> str:
    """Collapse whitespace outside bracketed identifiers and quoted literals."""
    if not text:
        return ""
    out: list[str] = []
    pending_space = False
    bracket_depth = 0
    in_quote = False
    i = 0
    n = len(text)
    while i < n:
        ch = text[i]
        if in_quote:
            out.append(ch)
            if ch == "'" and i + 1 < n and text[i + 1] == "'":
                out.append(text[i + 1])
                i += 2
                continue
            if ch == "'":
                in_quote = False
            i += 1
            continue

        if ch == "'":
            if pending_space:
                if out and out[-1] != " ":
                    out.append(" ")
                pending_space = False
            out.append(ch)
            in_quote = True
            i += 1
            continue

        if ch == "[":
            if pending_space:
                if out and out[-1] != " ":
                    out.append(" ")
                pending_space = False
            bracket_depth += 1
            out.append(ch)
            i += 1
            continue

        if ch == "]":
            if bracket_depth > 0:
                bracket_depth -= 1
            if pending_space:
                if out and out[-1] != " ":
                    out.append(" ")
                pending_space = False
            out.append(ch)
            i += 1
            continue

        if ch.isspace() and bracket_depth == 0:
            pending_space = True
            i += 1
            continue

        if pending_space:
            if out and out[-1] != " ":
                out.append(" ")
            pending_space = False
        out.append(ch)
        i += 1
    return "".join(out).strip()

@dataclass
class MemberRef:
    dimension: str
    hierarchy: str = ""
    level: str = ""
    member: str = ""
    has_member_key: bool = False
    @property
    def is_measures(self) -> bool:
        return self.dimension == "Measures"

@dataclass
class MembersFunction:
    member_ref: MemberRef

@dataclass
class ChildrenFunction:
    member_ref: MemberRef

@dataclass
class MeasureRef:
    name: str

@dataclass
class CrossJoin:
    sets: list

@dataclass
class DrillDownMember:
    base_set: object
    expand_member: MemberRef | None = None
    expand_set: object | None = None
    target_hierarchy: MemberRef | None = None
    exclude_members: list[MemberRef] = field(default_factory=list)

@dataclass
class DrillDownLevel:
    base_set: object

@dataclass
class Hierarchize:
    inner_set: object

@dataclass
class SetExpression:
    items: list

@dataclass
class AxisExpression:
    axis: str
    expression: object
    non_empty: bool = False

@dataclass
class MdxQuery:
    columns: AxisExpression = None
    rows: Optional[AxisExpression] = None
    cube: str = ""
    slicer: list[MemberRef] = field(default_factory=list)
    with_measures: dict[str, tuple[str, str]] = field(default_factory=dict)
    raw_columns_expr: str = ""
    raw_rows_expr: str = ""
    dimension_properties: list[str] = field(default_factory=list)
    dimension_property_axes: set[str] = field(default_factory=set)
    cell_properties: list[str] = field(
        default_factory=lambda: ["VALUE", "FORMATTED_VALUE", "FORMAT_STRING"]
    )


class MdxParser:
    def parse(self, mdx: str) -> MdxQuery:
        mdx_clean = collapse_mdx_whitespace(mdx.strip())
        query = MdxQuery()
        query.dimension_properties, query.dimension_property_axes = self._extract_dimension_properties(mdx_clean)
        query.cell_properties = self._extract_cell_properties(mdx_clean)
        # Excel appends CELL PROPERTIES after WHERE; strip it so slicer parsing works.
        mdx_clean = _CELL_PROPERTIES_SUFFIX_RE.sub("", mdx_clean)
        # Support WITH-prefixed MDX by skipping calculated member/set declarations.
        # We currently don't evaluate WITH definitions directly; queries are expected
        # to reference measures that already exist in the cube config.
        if mdx_clean.upper().startswith("WITH "):
            select_match = _SELECT_KEYWORD_RE.search(mdx_clean)
            if select_match:
                with_clause = mdx_clean[:select_match.start()].strip()
                query_with_measures = self._parse_with_measures(with_clause)
                mdx_clean = mdx_clean[select_match.start():].strip()
            else:
                query_with_measures = {}
        else:
            query_with_measures = {}
        query.with_measures = query_with_measures

        query.slicer.extend(self._parse_subselect_slicer(mdx_clean))
        slicer_seen: set[tuple[str, str, str, str]] = {self._slicer_key(ref) for ref in query.slicer}

        from_match = _FROM_CUBE_RE.search(mdx_clean)
        if from_match:
            query.cube = from_match.group(1)

        where_match = _WHERE_CLAUSE_RE.search(mdx_clean)
        if where_match:
            for ref in self._parse_slicer(where_match.group(1)):
                self._append_unique_slicer(query.slicer, ref, seen=slicer_seen)
            mdx_clean = mdx_clean[:where_match.start()].strip()

        if from_match:
            mdx_clean = mdx_clean[:from_match.start()].strip()

        mdx_clean = _SELECT_PREFIX_RE.sub("", mdx_clean).strip()
        axes = self._split_axes(mdx_clean)

        if "COLUMNS" in axes:
            query.raw_columns_expr = axes["COLUMNS"]
            query.columns = self._parse_axis(axes["COLUMNS"], "COLUMNS")
        if "ROWS" in axes:
            query.raw_rows_expr = axes["ROWS"]
            query.rows = self._parse_axis(axes["ROWS"], "ROWS")
        return query

    @staticmethod
    def _slicer_key(ref: MemberRef) -> tuple[str, str, str, str]:
        return ref.dimension, ref.hierarchy, ref.level, ref.member

    @classmethod
    def _append_unique_slicer(
        cls,
        target: list[MemberRef],
        ref: MemberRef,
        *,
        seen: set[tuple[str, str, str, str]] | None = None,
    ) -> None:
        key = cls._slicer_key(ref)
        if seen is not None:
            if key in seen:
                return
            seen.add(key)
            target.append(ref)
            return
        for existing in target:
            if cls._slicer_key(existing) == key:
                return
        target.append(ref)

    @staticmethod
    def _extract_dimension_properties(mdx_text: str) -> tuple[list[str], set[str]]:
        if not mdx_text:
            return [], set()
        axes: set[str] = set()
        seen: set[str] = set()
        out: list[str] = []
        for match in _DIMENSION_PROPERTIES_RE.finditer(mdx_text):
            raw_props = match.group(1)
            axis_keyword = (match.group(2) or "").upper()
            axis_name = "Axis0" if axis_keyword == "COLUMNS" else "Axis1"
            axes.add(axis_name)
            for part in raw_props.split(","):
                name = part.strip().upper()
                if not name or name in seen:
                    continue
                seen.add(name)
                out.append(name)
        return out, axes

    @staticmethod
    def _extract_cell_properties(mdx_text: str) -> list[str]:
        default = ["VALUE", "FORMATTED_VALUE", "FORMAT_STRING"]
        if not mdx_text:
            return list(default)
        match = _CELL_PROPERTIES_RE.search(mdx_text)
        if not match:
            return list(default)
        out: list[str] = []
        for part in (match.group(1) or "").split(","):
            name = part.strip().upper()
            if name:
                out.append(name)
        return out if out else list(default)

    def _parse_subselect_slicer(self, mdx_text: str) -> list[MemberRef]:
        # Handles Excel subcube filters:
        # FROM (SELECT ({set1},{set2}) ON COLUMNS FROM [Model])
        m = _FROM_SUBSELECT_RE.search(mdx_text)
        if not m:
            return []
        start = mdx_text.find("(", m.start())
        if start < 0:
            return []
        depth = 0
        end = -1
        for i in range(start, len(mdx_text)):
            ch = mdx_text[i]
            if ch == "(":
                depth += 1
            elif ch == ")":
                depth -= 1
                if depth == 0:
                    end = i
                    break
        if end <= start:
            return []

        inner = mdx_text[start + 1:end].strip()
        if not inner.upper().startswith("SELECT "):
            return []
        sm = _SUBSELECT_COLUMNS_RE.search(inner)
        if not sm:
            return []
        expr = sm.group(1).strip()
        if expr.startswith("(") and expr.endswith(")"):
            expr = expr[1:-1].strip()

        refs: list[MemberRef] = []
        seen: set[tuple[str, str, str, str]] = set()

        def _append_ref(token: str) -> None:
            token = token.strip()
            if not token:
                return
            if token.startswith("(") and token.endswith(")"):
                for nested in self._split_top_level_commas(token[1:-1].strip()):
                    _append_ref(nested)
                return
            if not token.startswith("["):
                return
            ref = self._parse_member_ref(token)
            if ref.is_measures or not ref.member:
                return
            key = (ref.dimension, ref.hierarchy, ref.level, ref.member)
            if key in seen:
                return
            seen.add(key)
            refs.append(ref)

        for part in self._split_top_level_commas(expr):
            part = part.strip()
            if not part:
                continue
            if part.startswith("{") and part.endswith("}"):
                for item in self._split_top_level_commas(part[1:-1].strip()):
                    _append_ref(item)
            else:
                _append_ref(part)
        return refs

    def _parse_with_measures(self, with_clause: str) -> dict[str, tuple[str, str]]:
        out: dict[str, tuple[str, str]] = {}
        if not with_clause:
            return out
        # Excel-style ad-hoc measures:
        # WITH MEASURE 'table'[CIMSum of COGS] = SUM('table'[COGS]) ...
        for m in _WITH_MEASURE_RE.finditer(with_clause):
            name = (m.group(1) or "").strip()
            agg = (m.group(2) or "").strip().lower()
            column = (m.group(3) or "").strip()
            if not name or not agg or not column:
                continue
            if agg == "average":
                agg = "avg"
            out[name] = (agg, column)
        return out

    def _split_axes(self, body: str) -> dict[str, str]:
        axes: dict[str, str] = {}

        def _normalize_axis(token: str) -> str | None:
            t = token.upper()
            if t in {"COLUMNS", "0"}:
                return "COLUMNS"
            if t in {"ROWS", "1"}:
                return "ROWS"
            return None

        def _find_next_axis(start_idx: int) -> tuple[int, int, str] | None:
            dp = db = ds = 0
            i = start_idx
            n = len(body)
            while i < n:
                ch = body[i]
                if ch == '(':
                    dp += 1
                elif ch == ')':
                    dp -= 1
                elif ch == '{':
                    db += 1
                elif ch == '}':
                    db -= 1
                elif ch == '[':
                    ds += 1
                elif ch == ']':
                    ds -= 1

                # Only match axis markers at top level.
                if dp == 0 and db == 0 and ds == 0:
                    if body[i:i + 2].upper() == "ON":
                        prev_ok = (i == 0) or body[i - 1].isspace()
                        j = i + 2
                        if prev_ok and j < n and body[j].isspace():
                            while j < n and body[j].isspace():
                                j += 1
                            k = j
                            while k < n and (body[k].isalpha() or body[k].isdigit()):
                                k += 1
                            axis_name = _normalize_axis(body[j:k])
                            if axis_name:
                                next_ok = (k == n) or (not (body[k].isalpha() or body[k].isdigit()))
                                if next_ok:
                                    return i, k, axis_name
                i += 1
            return None

        cursor = 0
        while True:
            found = _find_next_axis(cursor)
            if not found:
                break
            on_start, on_end, axis_name = found
            expr = body[cursor:on_start].strip()
            if expr:
                axes[axis_name] = expr
            cursor = on_end
            while cursor < len(body) and body[cursor].isspace():
                cursor += 1
            if cursor < len(body) and body[cursor] == ',':
                cursor += 1
            while cursor < len(body) and body[cursor].isspace():
                cursor += 1

        return axes

    def _parse_axis(self, expr: str, axis_name: str) -> AxisExpression:
        non_empty = expr.upper().startswith("NON EMPTY")
        if non_empty:
            expr = expr[9:].strip()
        # Strip DIMENSION PROPERTIES clause (handled separately in execute.py)
        expr = _DIMENSION_PROPERTIES_SUFFIX_RE.sub("", expr).strip()
        return AxisExpression(axis=axis_name, expression=self._parse_set_expression(expr), non_empty=non_empty)

    def _parse_set_expression(self, expr: str) -> object:
        expr = expr.strip()
        upper = expr.upper()

        if upper.startswith("ADDCALCULATEDMEMBERS"):
            return self._parse_set_expression(self._extract_parens(expr, "ADDCALCULATEDMEMBERS"))

        if upper.startswith("HIERARCHIZE"):
            return Hierarchize(inner_set=self._parse_set_expression(self._extract_parens(expr, "HIERARCHIZE")))
        if upper.startswith("CROSSJOIN"):
            parts = self._split_top_level_commas(self._extract_parens(expr, "CROSSJOIN"))
            return CrossJoin(sets=[self._parse_set_expression(p) for p in parts])
        if upper.startswith("DRILLDOWNMEMBER"):
            parts = self._split_top_level_commas(self._extract_parens(expr, "DRILLDOWNMEMBER"))
            if parts:
                base_set = self._parse_set_expression(parts[0])
                expand_member = None
                expand_set = None
                target_hierarchy = None
                exclude_members: list[MemberRef] = []
                if len(parts) >= 2:
                    arg2 = parts[1].strip()
                    # Common Excel exclusion syntax:
                    #   {-{[Dim].[Level].&[A], [Dim].[Level].&[B]}}
                    m_ex = _DRILLDOWN_EXCLUSION_RE.fullmatch(arg2)
                    if m_ex:
                        inner = m_ex.group(1)
                        for token in self._split_top_level_commas(inner):
                            token = token.strip()
                            if token:
                                exclude_members.append(self._parse_member_ref(token))
                        expand_set = SetExpression(items=exclude_members)
                    elif (arg2.startswith("{") and arg2.endswith("}")) or arg2.upper().startswith("CROSSJOIN("):
                        expand_set = self._parse_set_expression(arg2)
                    else:
                        expand_member = self._parse_member_ref(arg2.strip().strip("{}"))
                if len(parts) >= 3:
                    arg3 = parts[2].strip()
                    if arg3:
                        target_hierarchy = self._parse_member_ref(arg3.strip().strip("{}"))
                return DrillDownMember(
                    base_set=base_set,
                    expand_member=expand_member,
                    expand_set=expand_set,
                    target_hierarchy=target_hierarchy,
                    exclude_members=exclude_members,
                )
        if upper.startswith("DRILLDOWNLEVEL"):
            # Preserve DRILLDOWNLEVEL in AST so execution can distinguish it
            # from a true collapsed {[All]} set.
            parts = self._split_top_level_commas(self._extract_parens(expr, "DRILLDOWNLEVEL"))
            if parts:
                return DrillDownLevel(base_set=self._parse_set_expression(parts[0]))

        if expr.startswith("{") and expr.endswith("}"):
            items = self._split_top_level_commas(expr[1:-1].strip())
            parsed = []
            for item in items:
                item = item.strip()
                # Tuple expression e.g. ([Geography].[Country].[All],[Geography].[Region].[All])
                if item.startswith("(") and item.endswith(")"):
                    tuple_members = self._split_top_level_commas(item[1:-1].strip())
                    for tm in tuple_members:
                        parsed.append(self._parse_member_ref(tm.strip()))
                    continue
                item_upper = item.upper()
                if (
                    item_upper.startswith("ADDCALCULATEDMEMBERS(")
                    or item_upper.startswith("HIERARCHIZE(")
                    or item_upper.startswith("CROSSJOIN(")
                    or item_upper.startswith("DRILLDOWNMEMBER(")
                    or item_upper.startswith("DRILLDOWNLEVEL(")
                ):
                    parsed.append(self._parse_set_expression(item))
                    continue
                if item_upper.endswith(".ALLMEMBERS"):
                    parsed.append(MembersFunction(member_ref=self._parse_member_ref(item[:-11])))
                elif item_upper.endswith(".MEMBERS"):
                    parsed.append(MembersFunction(member_ref=self._parse_member_ref(item[:-8])))
                elif item_upper.endswith(".CHILDREN"):
                    parsed.append(ChildrenFunction(member_ref=self._parse_member_ref(item[:-9])))
                elif item_upper.startswith("[MEASURES]"):
                    parsed.append(MeasureRef(name=self._extract_bracket_name(item, 1)))
                else:
                    parsed.append(self._parse_member_ref(item))
            return SetExpression(items=parsed)

        if expr.startswith("["):
            if upper.endswith(".ALLMEMBERS"):
                return MembersFunction(member_ref=self._parse_member_ref(expr[:-11]))
            if upper.endswith(".MEMBERS"):
                return MembersFunction(member_ref=self._parse_member_ref(expr[:-8]))
            if upper.endswith(".CHILDREN"):
                return ChildrenFunction(member_ref=self._parse_member_ref(expr[:-9]))
            return self._parse_member_ref(expr)
        return expr

    def _parse_member_ref(self, expr: str) -> MemberRef:
        parts = _BRACKET_PARTS_RE.findall(expr.strip())
        ref = MemberRef(dimension=parts[0] if parts else "")
        m = _MEMBER_KEY_RE.search(expr)
        if len(parts) > 1:
            ref.hierarchy = parts[1]
        # Member-key expressions may appear as [Dim].[Hier].&[Member], where the
        # third bracket is member key, not level name.
        if m:
            ref.member = m.group(1)
            ref.has_member_key = True
            if len(parts) > 3:
                ref.level = parts[2]
        elif len(parts) > 2:
            ref.level = parts[2]
        return ref

    def _parse_slicer(self, text: str) -> list[MemberRef]:
        return [self._parse_member_ref(i.strip()) for i in self._split_top_level_commas(text)]

    def _extract_parens(self, expr: str, func: str) -> str:
        start = expr.upper().index(func.upper()) + len(func)
        while start < len(expr) and expr[start] != '(': start += 1
        depth = 0
        for i in range(start, len(expr)):
            if expr[i] == '(': depth += 1
            elif expr[i] == ')':
                depth -= 1
                if depth == 0: return expr[start + 1:i]
        return ""

    def _split_top_level_commas(self, expr: str) -> list[str]:
        parts: list[str] = []
        depth_paren = 0
        depth_brace = 0
        start = 0
        for idx, ch in enumerate(expr):
            if ch == "(":
                depth_paren += 1
            elif ch == ")":
                depth_paren -= 1
            elif ch == "{":
                depth_brace += 1
            elif ch == "}":
                depth_brace -= 1
            elif ch == "," and depth_paren == 0 and depth_brace == 0:
                parts.append(expr[start:idx])
                start = idx + 1
        tail = expr[start:]
        if tail:
            parts.append(tail)
        return parts

    def _extract_bracket_name(self, expr: str, index: int) -> str:
        parts = _BRACKET_PARTS_RE.findall(expr)
        return parts[index] if index < len(parts) else ""
