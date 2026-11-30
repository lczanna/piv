"""MDDataSet XMLA execute response builders."""

from __future__ import annotations

from lxml import etree

from piv_server.xmla.execute_plan import build_execute_layout
from piv_server.xmla.execute_schema import add_mddataset_xsd
from piv_server.xmla.mddataset_builder import BuilderDeps, MdDatasetResponseBuilder
from piv_server.xmla.namespaces import (
    MDDATASET_NSMAP,
    MDDATASET_NS,
    NSMAP,
    SOAP_NS,
    XMLA_NS,
)

# Exception namespace (MSOLAP checks for it)
_EX_NS = "urn:schemas-microsoft-com:xml-analysis:exception"


def _e(parent, tag_ns, tag_name, text=None, **attribs):
    """Helper: append a sub-element, optionally set text and attributes."""
    el = etree.SubElement(parent, f"{{{tag_ns}}}{tag_name}")
    if text is not None:
        el.text = str(text)
    for key, value in attribs.items():
        el.set(key, str(value))
    return el


class MdDatasetExecuteMixin:
    def _build_mddataset_response(
        self,
        translated,
        cube,
        arrow_table,
        mdx_ast=None,
        dimension_properties=None,
        dim_prop_axes=None,
        cell_props=None,
    ) -> etree._Element | bytes:
        """Build XMLA MDDataSet response with full XSD schema and OlapInfo."""
        plan = build_execute_layout(self, translated, cube, mdx_ast)
        deps = BuilderDeps(
            backend_type=self.backend_type,
            get_backend=self._get_backend,
            axis1_cache=getattr(self, "_axis1_fragment_cache", None),
            axis1_cache_size=int(getattr(self, "_axis1_fragment_cache_size", 0) or 0),
            axis1_cache_max_bytes=int(getattr(self, "_axis1_fragment_cache_max_bytes", 0) or 0),
        )
        return MdDatasetResponseBuilder(
            deps=deps,
            plan=plan,
            translated=translated,
            arrow_table=arrow_table,
            cube=cube,
            mdx_ast=mdx_ast,
            dimension_properties=dimension_properties,
            dim_prop_axes=dim_prop_axes,
            cell_props=cell_props,
        ).build()

    def _build_empty_response(self):
        """Build response for empty Execute (BeginSession handshake).

        MSOLAP validates the full XSD schema + OlapInfo/Axes/CellData structure
        even for empty results. Must match SSAS format exactly.
        """
        nsmap = dict(MDDATASET_NSMAP)
        nsmap["EX"] = _EX_NS

        envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
        body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
        er = etree.SubElement(body, f"{{{XMLA_NS}}}ExecuteResponse")
        ret = etree.SubElement(er, f"{{{XMLA_NS}}}return")
        root = etree.SubElement(ret, f"{{{MDDATASET_NS}}}root", nsmap=nsmap)

        # Full XSD schema (MSOLAP validates this even for empty results)
        add_mddataset_xsd(root)

        ns = MDDATASET_NS

        # OlapInfo (required even when empty)
        olap_info = _e(root, ns, "OlapInfo")
        cube_info = _e(olap_info, ns, "CubeInfo")
        cube_el = _e(cube_info, ns, "Cube")
        _e(cube_el, ns, "CubeName", "")

        axes_info = _e(olap_info, ns, "AxesInfo")
        # SlicerAxis info (always present)
        _e(axes_info, ns, "AxisInfo", name="SlicerAxis")

        cell_info = _e(olap_info, ns, "CellInfo")
        _e(cell_info, ns, "Value", name="VALUE")
        _e(cell_info, ns, "FmtValue", name="FORMATTED_VALUE")
        fmt = _e(cell_info, ns, "FormatString", name="FORMAT_STRING")
        _e(fmt, ns, "Default", "Standard")

        # Axes (empty but present)
        axes = _e(root, ns, "Axes")
        slicer = _e(axes, ns, "Axis", name="SlicerAxis")
        _e(slicer, ns, "Tuples")

        # CellData (empty but present)
        _e(root, ns, "CellData")

        return envelope
