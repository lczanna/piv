"""Execute helpers for cChildren probe handling and empty tabular responses."""

from __future__ import annotations

from functools import lru_cache
import re
from lxml import etree

from piv_server.models.cube_config import CubeConfig
from piv_server.xmla.execute_schema import add_mddataset_xsd, add_olap_info
from piv_server.xmla.namespaces import (
    SOAP_NS,
    XMLA_NS,
    MDDATASET_NS,
    ROWSET_NS,
    XSD_NS,
    XSI_NS,
    NSMAP,
    MDDATASET_NSMAP,
)

# SQL namespace used in XSD schema blocks.
_SQL_NS = "urn:schemas-microsoft-com:xml-sql"
# Exception namespace (MSOLAP checks for it).
_EX_NS = "urn:schemas-microsoft-com:xml-analysis:exception"
_CCHILDREN_PROBE_RE = re.compile(
    r"WITH\s+MEMBER\s+\[Measures\]\.\[?([^\]\s]+)\]?\s+As\s+"
    r"'AddCalculatedMembers\(\[([^\]]+)\]\.\[([^\]]+)\]\.currentmember\.children\)\.count'",
    re.IGNORECASE,
)
_FILTERED_MEMBERS_SET_RE = re.compile(r"Set\s+FilteredMembers\s+As\s+'\{(.+?)\}'", re.IGNORECASE)


@lru_cache(maxsize=64)
def _measure_ref_pattern(measure_name: str) -> re.Pattern[str]:
    return re.compile(
        rf"SELECT\s+\{{\s*\[Measures\]\.\[?{re.escape(measure_name)}\]?\s*\}}\s+ON\s+ROWS",
        re.IGNORECASE,
    )


def _e(parent, tag_ns, tag_name, text=None, **attribs):
    """Helper: append a sub-element, optionally set text and attributes."""
    el = etree.SubElement(parent, f"{{{tag_ns}}}{tag_name}")
    if text is not None:
        el.text = str(text)
    for key, value in attribs.items():
        el.set(key, str(value))
    return el


class CChildrenProbeMixin:
    def _build_empty_tabular_rowset_response(self) -> etree._Element:
        """Return an empty tabular rowset payload with schema and zero fields."""
        envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
        body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
        exec_resp = etree.SubElement(body, f"{{{XMLA_NS}}}ExecuteResponse")
        return_el = etree.SubElement(exec_resp, f"{{{XMLA_NS}}}return")
        root = etree.SubElement(return_el, f"{{{ROWSET_NS}}}root")

        schema = etree.SubElement(root, f"{{{XSD_NS}}}schema", nsmap={"sql": _SQL_NS})
        schema.set("targetNamespace", ROWSET_NS)
        schema.set("elementFormDefault", "qualified")
        schema.set("xmlns", ROWSET_NS)
        root_el = etree.SubElement(schema, f"{{{XSD_NS}}}element", name="root")
        root_ct = etree.SubElement(root_el, f"{{{XSD_NS}}}complexType")
        root_seq = etree.SubElement(
            root_ct, f"{{{XSD_NS}}}sequence", minOccurs="0", maxOccurs="unbounded"
        )
        etree.SubElement(root_seq, f"{{{XSD_NS}}}element", name="row", type="row")
        row_type = etree.SubElement(schema, f"{{{XSD_NS}}}complexType", name="row")
        etree.SubElement(row_type, f"{{{XSD_NS}}}sequence")
        return envelope

    def _parse_cchildren_probe(
        self, mdx_statement: str, cube: CubeConfig
    ) -> dict | None:
        """Parse Excel cChildren expansion probe and precompute member/value payload."""
        mdx = " ".join((mdx_statement or "").split())

        m = _CCHILDREN_PROBE_RE.search(mdx)
        if not m:
            return None

        measure_name = (m.group(1) or "").strip()
        dim_name = (m.group(2) or "").strip()
        level_name = (m.group(3) or "").strip()
        if not measure_name or not dim_name or not level_name:
            return None

        if not _measure_ref_pattern(measure_name).search(mdx):
            return None

        set_match = _FILTERED_MEMBERS_SET_RE.search(mdx)
        if not set_match:
            return None

        filtered_text = set_match.group(1).strip()
        filtered_non_all: list[str] = []
        seen_non_all: set[str] = set()
        saw_member = False
        for token in self.parser._split_top_level_commas(filtered_text):
            ref = self.parser._parse_member_ref(token.strip())
            ref_hierarchy = (ref.hierarchy or "").strip()
            if ref.dimension != dim_name or ref_hierarchy != level_name:
                continue
            saw_member = True
            if ref.member:
                normalized = self._member_literal(ref.member)
                is_all = normalized in {"All", "(All)"} or str(ref.member).strip() in {"All", "(All)"}
            else:
                normalized = "All"
                is_all = (ref.level or "").strip() in {"All", "(All)"}
            if is_all:
                continue
            if normalized in seen_non_all:
                continue
            seen_non_all.add(normalized)
            filtered_non_all.append(normalized)
        if not saw_member:
            return None

        found = cube.find_level(dim_name, level_name)
        if not found:
            return None
        _dim, level = found
        table = cube.get_table(self.backend_type)
        count_sql = (
            f'SELECT COUNT(DISTINCT "{level.column}") AS __v '
            f'FROM {table} WHERE "{level.column}" IS NOT NULL'
        )
        try:
            count_rows = self._get_backend().execute(count_sql)
        except Exception:
            child_count = 0
        else:
            raw = count_rows[0].get("__v") if count_rows else 0
            try:
                child_count = int(raw or 0)
            except Exception:
                child_count = 0

        all_member_uname = f"[{dim_name}].[{level_name}].[All]"
        members: list[dict[str, object]] = [
            {
                "uname": all_member_uname,
                "caption": "All",
                "lnum": 0,
                "member_type": "2",
                "parent_uname": None,
                "value": child_count,
            }
        ]
        for member in filtered_non_all:
            members.append(
                {
                    "uname": f"[{dim_name}].[{level_name}].&[{member}]",
                    "caption": member,
                    "lnum": 1,
                    "member_type": "1",
                    "parent_uname": all_member_uname,
                    "value": 0,
                }
            )

        return {
            "measure_name": measure_name,
            "dim_name": dim_name,
            "level_name": level_name,
            "members": members,
        }

    def _try_build_cchildren_tabular_response(
        self, mdx_statement: str, cube: CubeConfig
    ) -> etree._Element | None:
        """
        Handle Excel expansion probes:
          WITH MEMBER [Measures].cChildren AS
            'AddCalculatedMembers([Dim].[Level].currentmember.children).count'
        """
        probe = self._parse_cchildren_probe(mdx_statement, cube)
        if probe is None:
            return None

        measure_name = str(probe["measure_name"])
        members = list(probe["members"])
        columns = ["[Measures].[MeasuresLevel].[MEMBER_CAPTION]"]
        columns.extend(str(m["uname"]) for m in members)
        logical_row: list[object] = [measure_name]
        logical_row.extend(m.get("value") for m in members)

        envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
        body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
        exec_resp = etree.SubElement(body, f"{{{XMLA_NS}}}ExecuteResponse")
        return_el = etree.SubElement(exec_resp, f"{{{XMLA_NS}}}return")
        root = etree.SubElement(return_el, f"{{{ROWSET_NS}}}root")

        field_map: dict[str, str] = {}
        used_xml: set[str] = set()
        for idx, col in enumerate(columns):
            xml_name = self._xml_row_field_name(col, idx)
            base = xml_name
            n = 1
            while xml_name in used_xml:
                n += 1
                xml_name = f"{base}_{n}"
            used_xml.add(xml_name)
            field_map[col] = xml_name

        schema = etree.SubElement(root, f"{{{XSD_NS}}}schema", nsmap={"sql": _SQL_NS})
        schema.set("targetNamespace", ROWSET_NS)
        schema.set("elementFormDefault", "qualified")
        schema.set("xmlns", ROWSET_NS)
        root_el = etree.SubElement(schema, f"{{{XSD_NS}}}element", name="root")
        root_ct = etree.SubElement(root_el, f"{{{XSD_NS}}}complexType")
        root_seq = etree.SubElement(root_ct, f"{{{XSD_NS}}}sequence", minOccurs="0", maxOccurs="unbounded")
        etree.SubElement(root_seq, f"{{{XSD_NS}}}element", name="row", type="row")

        row_type = etree.SubElement(schema, f"{{{XSD_NS}}}complexType", name="row")
        row_seq = etree.SubElement(row_type, f"{{{XSD_NS}}}sequence")
        for col in columns:
            field_el = etree.SubElement(
                row_seq,
                f"{{{XSD_NS}}}element",
                name=field_map[col],
                type="xsd:string",
                minOccurs="0",
            )
            field_el.set(f"{{{_SQL_NS}}}field", col)

        row_el = etree.SubElement(root, f"{{{ROWSET_NS}}}row")
        for col, value in zip(columns, logical_row):
            if value is None:
                continue
            etree.SubElement(row_el, f"{{{ROWSET_NS}}}{field_map[col]}").text = str(value)

        return envelope

    def _build_cchildren_mddataset_root(
        self,
        *,
        cube: CubeConfig,
        dim_name: str,
        level_name: str,
        dimension_properties: list[str],
        dim_prop_axes: set[str],
        cell_props: list[str],
    ) -> tuple[etree._Element, etree._Element, str, list[tuple[str, str]]]:
        nsmap = dict(MDDATASET_NSMAP)
        nsmap["EX"] = _EX_NS
        envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
        body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
        exec_resp = etree.SubElement(body, f"{{{XMLA_NS}}}ExecuteResponse")
        return_el = etree.SubElement(exec_resp, f"{{{XMLA_NS}}}return")
        root = etree.SubElement(return_el, f"{{{MDDATASET_NS}}}root", nsmap=nsmap)
        add_mddataset_xsd(root)

        hierarchy_uname = f"[{dim_name}].[{level_name}]"
        used_levels = {(dim_name, level_name)}
        slicer_hiers: list[tuple[str, str]] = []
        for dim in cube.dimensions:
            for level in dim.hierarchy:
                if (dim.name, level.name) in used_levels:
                    continue
                slicer_hiers.append((level.name, f"[{dim.name}].[{level.name}]"))

        axis_hierarchies = [
            ("Axis0", [(level_name, hierarchy_uname)]),
            ("Axis1", [("[Measures]", "[Measures]")]),
            ("SlicerAxis", slicer_hiers),
        ]
        add_olap_info(
            root,
            cube_name=cube.name,
            axis_hierarchies=axis_hierarchies,
            dimension_properties=dimension_properties,
            dim_prop_axes=dim_prop_axes,
            cell_props=cell_props,
        )
        return envelope, root, hierarchy_uname, slicer_hiers

    def _append_cchildren_axis0_members(
        self,
        *,
        axes: etree._Element,
        hierarchy_uname: str,
        level_name: str,
        members: list[dict],
        dimension_properties: list[str],
        dim_prop_axes: set[str],
    ) -> None:
        ns = MDDATASET_NS
        emit_axis0_props = "Axis0" in dim_prop_axes
        axis0 = _e(axes, ns, "Axis", name="Axis0")
        tuples0 = _e(axis0, ns, "Tuples")
        for spec in members:
            t = _e(tuples0, ns, "Tuple")
            m = _e(t, ns, "Member", Hierarchy=hierarchy_uname)
            member_uname = str(spec["uname"])
            caption = str(spec["caption"])
            lnum = int(spec["lnum"])
            parent_uname = spec.get("parent_uname")
            member_type = str(spec["member_type"])
            _e(m, ns, "UName", member_uname)
            _e(m, ns, "Caption", caption)
            _e(m, ns, "LName", f"{hierarchy_uname}.[(All)]" if lnum == 0 else f"{hierarchy_uname}.[{level_name}]")
            _e(m, ns, "LNum", str(lnum))
            _e(m, ns, "DisplayInfo", str(int(spec["value"])) if lnum == 0 else "0")
            if not emit_axis0_props:
                continue
            for prop in dimension_properties:
                if prop == "PARENT_UNIQUE_NAME":
                    if parent_uname:
                        _e(m, ns, "PARENT_UNIQUE_NAME", str(parent_uname))
                elif prop == "HIERARCHY_UNIQUE_NAME":
                    _e(m, ns, "HIERARCHY_UNIQUE_NAME", hierarchy_uname)
                elif prop == "MEMBER_UNIQUE_NAME":
                    _e(m, ns, "MEMBER_UNIQUE_NAME", member_uname)
                elif prop == "MEMBER_CAPTION":
                    _e(m, ns, "MEMBER_CAPTION", caption)
                elif prop == "MEMBER_TYPE":
                    _e(m, ns, "MEMBER_TYPE", member_type)

    @staticmethod
    def _append_cchildren_axis1_measure(axes: etree._Element, measure_name: str) -> None:
        ns = MDDATASET_NS
        axis1 = _e(axes, ns, "Axis", name="Axis1")
        tuples1 = _e(axis1, ns, "Tuples")
        t1 = _e(tuples1, ns, "Tuple")
        m1 = _e(t1, ns, "Member", Hierarchy="[Measures]")
        _e(m1, ns, "UName", f"[Measures].[{measure_name}]")
        _e(m1, ns, "Caption", measure_name)
        _e(m1, ns, "LName", "[Measures].[MeasuresLevel]")
        _e(m1, ns, "LNum", "0")
        _e(m1, ns, "DisplayInfo", "0")

    @staticmethod
    def _append_cchildren_slicer_axis(axes: etree._Element, slicer_hiers: list[tuple[str, str]]) -> None:
        ns = MDDATASET_NS
        slicer = _e(axes, ns, "Axis", name="SlicerAxis")
        slicer_tuples = _e(slicer, ns, "Tuples")
        if not slicer_hiers:
            return
        slicer_tuple = _e(slicer_tuples, ns, "Tuple")
        for _, hier in slicer_hiers:
            sm = _e(slicer_tuple, ns, "Member", Hierarchy=hier)
            _e(sm, ns, "UName", f"{hier}.[All]")
            _e(sm, ns, "Caption", "All")
            _e(sm, ns, "LName", f"{hier}.[(All)]")
            _e(sm, ns, "LNum", "0")
            _e(sm, ns, "DisplayInfo", "0")

    @staticmethod
    def _append_cchildren_cell_data(root: etree._Element, members: list[dict], cell_props: list[str]) -> None:
        ns = MDDATASET_NS
        cell_props_upper = {p.upper() for p in (cell_props or [])}
        emit_value = "VALUE" in cell_props_upper
        emit_fmt = "FORMATTED_VALUE" in cell_props_upper or "FMTVALUE" in cell_props_upper
        cell_data = _e(root, ns, "CellData")
        for ordinal, spec in enumerate(members):
            value = spec.get("value")
            if value is None:
                continue
            cell = _e(cell_data, ns, "Cell", CellOrdinal=str(ordinal))
            if emit_value:
                value_el = _e(cell, ns, "Value", str(value))
                value_el.set(f"{{{XSI_NS}}}type", "xsd:double")
            if emit_fmt:
                _e(cell, ns, "FmtValue", str(value))

    def _try_build_cchildren_mddataset_response(
        self, mdx_statement: str, cube: CubeConfig
    ) -> etree._Element | None:
        """Build Native MDDataSet response for Excel cChildren expansion probes."""
        probe = self._parse_cchildren_probe(mdx_statement, cube)
        if probe is None:
            return None

        measure_name = str(probe["measure_name"])
        dim_name = str(probe["dim_name"])
        level_name = str(probe["level_name"])
        members = list(probe["members"])
        dimension_properties, dim_prop_axes = self._extract_dimension_properties(mdx_statement)
        dim_prop_axes = dim_prop_axes or set()
        cell_props = self._extract_cell_properties(mdx_statement)
        envelope, root, hierarchy_uname, slicer_hiers = self._build_cchildren_mddataset_root(
            cube=cube,
            dim_name=dim_name,
            level_name=level_name,
            dimension_properties=dimension_properties,
            dim_prop_axes=dim_prop_axes,
            cell_props=cell_props,
        )
        axes = _e(root, MDDATASET_NS, "Axes")
        self._append_cchildren_axis0_members(
            axes=axes,
            hierarchy_uname=hierarchy_uname,
            level_name=level_name,
            members=members,
            dimension_properties=dimension_properties,
            dim_prop_axes=dim_prop_axes,
        )
        self._append_cchildren_axis1_measure(axes, measure_name)
        self._append_cchildren_slicer_axis(axes, slicer_hiers)
        self._append_cchildren_cell_data(root, members, cell_props)
        return envelope
