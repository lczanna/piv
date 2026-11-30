"""
Schema/OlapInfo builders for XMLA Execute responses.
"""

from __future__ import annotations

import copy
from typing import Iterable

from lxml import etree

from piv_server.xmla.namespaces import MDDATASET_NS, XSD_NS

_SQL_NS = "urn:schemas-microsoft-com:xml-sql"


def _e(
    parent: etree._Element,
    tag_ns: str,
    tag_name: str,
    text: object | None = None,
    **attribs: object,
) -> etree._Element:
    """Append a sub-element, optionally set text and attributes."""
    el = etree.SubElement(parent, f"{{{tag_ns}}}{tag_name}")
    if text is not None:
        el.text = str(text)
    for k, v in attribs.items():
        el.set(k, str(v))
    return el


def _xsd(parent: etree._Element, local: str, **attribs: str) -> etree._Element:
    el = etree.SubElement(parent, f"{{{XSD_NS}}}{local}")
    for k, v in attribs.items():
        el.set(k, v)
    return el


def _add_member_and_tuple_types(schema: etree._Element) -> None:
    mt = _xsd(schema, "complexType", name="MemberType")
    mt_seq = _xsd(mt, "sequence")
    _xsd(mt_seq, "element", name="UName", type="xsd:string", minOccurs="0")
    _xsd(mt_seq, "element", name="Caption", type="xsd:string", minOccurs="0")
    _xsd(mt_seq, "element", name="LName", type="xsd:string", minOccurs="0")
    _xsd(mt_seq, "element", name="LNum", type="xsd:unsignedInt", minOccurs="0")
    _xsd(mt_seq, "element", name="DisplayInfo", type="xsd:unsignedInt", minOccurs="0")
    any_seq = _xsd(mt_seq, "sequence", maxOccurs="unbounded", minOccurs="0")
    _xsd(any_seq, "any", processContents="lax", maxOccurs="unbounded")
    _xsd(mt, "attribute", name="Hierarchy", type="xsd:string")

    pt = _xsd(schema, "complexType", name="PropType")
    pt_seq = _xsd(pt, "sequence")
    _xsd(pt_seq, "element", name="Default", type="xsd:string", minOccurs="0")
    _xsd(pt, "attribute", name="name", type="xsd:string")

    tt = _xsd(schema, "complexType", name="TupleType")
    tt_seq = _xsd(tt, "sequence", maxOccurs="unbounded")
    _xsd(tt_seq, "element", name="Member", type="MemberType", minOccurs="0")

    mst = _xsd(schema, "complexType", name="MembersType")
    mst_seq = _xsd(mst, "sequence", maxOccurs="unbounded")
    _xsd(mst_seq, "element", name="Member", type="MemberType", minOccurs="0")
    _xsd(mst, "attribute", name="Hierarchy", type="xsd:string")

    tst = _xsd(schema, "complexType", name="TuplesType")
    tst_seq = _xsd(tst, "sequence", maxOccurs="unbounded")
    _xsd(tst_seq, "element", name="Tuple", type="TupleType")


def _add_cross_product_type(schema: etree._Element) -> None:
    cpt = _xsd(schema, "complexType", name="CrossProductType")
    cpt_seq = _xsd(cpt, "sequence")
    cpt_choice = _xsd(cpt_seq, "choice", minOccurs="0", maxOccurs="unbounded")
    _xsd(cpt_choice, "element", name="Members", type="MembersType")
    _xsd(cpt_choice, "element", name="Tuples", type="TuplesType")
    _xsd(cpt, "attribute", name="Size", type="xsd:unsignedInt")


def _add_olap_info_type(schema: etree._Element) -> None:
    oi = _xsd(schema, "complexType", name="OlapInfo")
    oi_seq = _xsd(oi, "sequence")

    ci_el = _xsd(oi_seq, "element", name="CubeInfo")
    ci_ct = _xsd(ci_el, "complexType")
    ci_seq = _xsd(ci_ct, "sequence")
    cube_el = _xsd(ci_seq, "element", name="Cube", minOccurs="0", maxOccurs="unbounded")
    cube_ct = _xsd(cube_el, "complexType")
    cube_seq = _xsd(cube_ct, "sequence")
    _xsd(cube_seq, "element", name="CubeName", type="xsd:string", minOccurs="0")

    ai_el = _xsd(oi_seq, "element", name="AxesInfo")
    ai_ct = _xsd(ai_el, "complexType")
    ai_seq = _xsd(ai_ct, "sequence")
    axi_el = _xsd(ai_seq, "element", name="AxisInfo", minOccurs="0", maxOccurs="unbounded")
    axi_ct = _xsd(axi_el, "complexType")
    axi_seq = _xsd(axi_ct, "sequence")
    hi_el = _xsd(axi_seq, "element", name="HierarchyInfo", minOccurs="0", maxOccurs="unbounded")
    hi_ct = _xsd(hi_el, "complexType")
    hi_seq = _xsd(hi_ct, "sequence")
    hi_inner = _xsd(hi_seq, "sequence", maxOccurs="unbounded")
    _xsd(hi_inner, "element", name="UName", type="PropType", minOccurs="0")
    _xsd(hi_inner, "element", name="Caption", type="PropType", minOccurs="0")
    _xsd(hi_inner, "element", name="LName", type="PropType", minOccurs="0")
    _xsd(hi_inner, "element", name="LNum", type="PropType", minOccurs="0")
    _xsd(hi_inner, "element", name="DisplayInfo", type="PropType", minOccurs="0", maxOccurs="unbounded")
    _xsd(
        hi_inner,
        "any",
        namespace="##other",
        processContents="lax",
        minOccurs="0",
        maxOccurs="unbounded",
    )
    _xsd(hi_ct, "attribute", name="name", type="xsd:string", use="required")
    _xsd(axi_ct, "attribute", name="name", type="xsd:string")

    cel_el = _xsd(oi_seq, "element", name="CellInfo")
    cel_ct = _xsd(cel_el, "complexType")
    cel_seq = _xsd(cel_ct, "sequence")
    cel_choice = _xsd(cel_seq, "sequence", minOccurs="0", maxOccurs="unbounded")
    for cp in ("Value", "FmtValue", "FormatString"):
        _xsd(cel_choice, "element", name=cp, type="PropType", minOccurs="0")


def _add_axes_and_cell_data_types(schema: etree._Element) -> None:
    axes_t = _xsd(schema, "complexType", name="Axes")
    axes_seq = _xsd(axes_t, "sequence", maxOccurs="unbounded")
    axis_el = _xsd(axes_seq, "element", name="Axis")
    axis_ct = _xsd(axis_el, "complexType")
    axis_choice = _xsd(axis_ct, "choice", minOccurs="0", maxOccurs="unbounded")
    _xsd(axis_choice, "element", name="CrossProduct", type="CrossProductType")
    _xsd(axis_choice, "element", name="Tuples", type="TuplesType")
    _xsd(axis_choice, "element", name="Members", type="MembersType")
    _xsd(axis_ct, "attribute", name="name", type="xsd:string")

    cd_t = _xsd(schema, "complexType", name="CellData")
    cd_seq = _xsd(cd_t, "sequence")
    cell_el = _xsd(cd_seq, "element", name="Cell", minOccurs="0", maxOccurs="unbounded")
    cell_ct = _xsd(cell_el, "complexType")
    cell_seq = _xsd(cell_ct, "sequence", maxOccurs="unbounded")
    cell_choice = _xsd(cell_seq, "choice", minOccurs="0")
    _xsd(cell_choice, "element", name="Value", minOccurs="0")
    _xsd(cell_choice, "element", name="FmtValue", type="xsd:string", minOccurs="0")
    _xsd(cell_choice, "element", name="FormatString", type="xsd:string", minOccurs="0")
    _xsd(cell_ct, "attribute", name="CellOrdinal", type="xsd:unsignedInt", use="required")


def _add_root_element(schema: etree._Element) -> None:
    root_el = _xsd(schema, "element", name="root")
    root_ct = _xsd(root_el, "complexType")
    root_seq = _xsd(root_ct, "sequence", maxOccurs="unbounded")
    _xsd(
        root_seq,
        "any",
        namespace=XSD_NS,
        processContents="lax",
        minOccurs="0",
        maxOccurs="unbounded",
    )
    _xsd(root_seq, "element", name="OlapInfo", type="OlapInfo", minOccurs="0")
    _xsd(root_seq, "element", name="Axes", type="Axes", minOccurs="0")
    _xsd(root_seq, "element", name="CellData", type="CellData", minOccurs="0")


def _build_mddataset_schema_bytes() -> bytes:
    schema = etree.Element(f"{{{XSD_NS}}}schema", nsmap={"sql": _SQL_NS})
    schema.set("targetNamespace", MDDATASET_NS)
    schema.set("xmlns", MDDATASET_NS)
    schema.set("elementFormDefault", "qualified")
    _add_member_and_tuple_types(schema)
    _add_cross_product_type(schema)
    _add_olap_info_type(schema)
    _add_axes_and_cell_data_types(schema)
    _add_root_element(schema)
    return etree.tostring(schema)


_MDDATASET_XSD_BYTES = _build_mddataset_schema_bytes()
_MDDATASET_XSD_ELEMENT = etree.fromstring(_MDDATASET_XSD_BYTES)
_OLAP_INFO_ELEMENT_CACHE: dict[tuple, etree._Element] = {}


def add_mddataset_xsd(root: etree._Element) -> None:
    """Add the full MDDataSet XSD schema that MSOLAP validates against."""
    root.append(copy.deepcopy(_MDDATASET_XSD_ELEMENT))


def add_olap_info(
    root: etree._Element,
    cube_name: str,
    axis_hierarchies: Iterable[tuple[str, Iterable[tuple[str, str]]]],
    dimension_properties: list[str] | None = None,
    dim_prop_axes: set[str] | None = None,
    cell_props: list[str] | None = None,
) -> None:
    """
    Add OlapInfo section: CubeInfo, AxesInfo, CellInfo.
    axis_hierarchies: list of (axis_name, [(hier_name, hier_uname), ...])
    dim_prop_axes: set of axis names that requested DIMENSION PROPERTIES
                   (e.g. {"Axis0"}). If None, properties apply to all axes.
    cell_props: list of requested cell properties (e.g. ["VALUE"]).
    """
    normalized_axis_hierarchies = tuple(
        (axis_name, tuple(hierarchies))
        for axis_name, hierarchies in axis_hierarchies
    )
    normalized_dim_props = tuple(dimension_properties or [])
    normalized_dim_prop_axes = None if dim_prop_axes is None else tuple(sorted(dim_prop_axes))
    normalized_cell_props = tuple(cell_props or ["VALUE", "FORMATTED_VALUE", "FORMAT_STRING"])
    cache_key = (
        cube_name,
        normalized_axis_hierarchies,
        normalized_dim_props,
        normalized_dim_prop_axes,
        normalized_cell_props,
    )
    cached = _OLAP_INFO_ELEMENT_CACHE.get(cache_key)
    if cached is None:
        holder = etree.Element("holder")
        ns = MDDATASET_NS
        olap_info = _e(holder, ns, "OlapInfo")

        cube_info = _e(olap_info, ns, "CubeInfo")
        cube_el = _e(cube_info, ns, "Cube")
        _e(cube_el, ns, "CubeName", cube_name)

        axes_info = _e(olap_info, ns, "AxesInfo")
        dimension_properties = list(normalized_dim_props)
        dim_prop_axes_set = set(normalized_dim_prop_axes) if normalized_dim_prop_axes is not None else None
        for axis_name, hierarchies in normalized_axis_hierarchies:
            axis_info = _e(axes_info, ns, "AxisInfo", name=axis_name)
            axis_props = (
                dimension_properties
                if (dim_prop_axes_set is None or axis_name in dim_prop_axes_set)
                else []
            )
            for _hier_name, hier_uname in hierarchies:
                hi = _e(axis_info, ns, "HierarchyInfo", name=hier_uname)
                _e(hi, ns, "UName", name=f"{hier_uname}.[MEMBER_UNIQUE_NAME]")
                _e(hi, ns, "Caption", name=f"{hier_uname}.[MEMBER_CAPTION]")
                _e(hi, ns, "LName", name=f"{hier_uname}.[LEVEL_UNIQUE_NAME]")
                _e(hi, ns, "LNum", name=f"{hier_uname}.[LEVEL_NUMBER]")
                _e(hi, ns, "DisplayInfo", name=f"{hier_uname}.[DISPLAY_INFO]")
                if hier_uname != "[Measures]":
                    for prop in axis_props:
                        el = _e(hi, ns, prop, name=f"{hier_uname}.[{prop}]")
                        el.set("type", "xsd:string")

        cell_info = _e(olap_info, ns, "CellInfo")
        cell_props_upper = {p.upper() for p in normalized_cell_props}
        if "VALUE" in cell_props_upper:
            _e(cell_info, ns, "Value", name="VALUE")
        if "FORMATTED_VALUE" in cell_props_upper or "FMTVALUE" in cell_props_upper:
            _e(cell_info, ns, "FmtValue", name="FORMATTED_VALUE")
        if "FORMAT_STRING" in cell_props_upper or "FORMATSTRING" in cell_props_upper:
            fmt = _e(cell_info, ns, "FormatString", name="FORMAT_STRING")
            _e(fmt, ns, "Default", "Standard")

        cached = copy.deepcopy(holder[0])
        _OLAP_INFO_ELEMENT_CACHE[cache_key] = cached

    root.append(copy.deepcopy(cached))
