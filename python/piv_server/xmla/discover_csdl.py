"""
DISCOVER_CSDL_METADATA response builder.
"""

from __future__ import annotations

from typing import Callable, Mapping

from lxml import etree

from piv_server.models.cube_config import CatalogConfig
from piv_server.xmla.namespaces import NSMAP, ROWSET_NSMAP, ROWSET_NS, SOAP_NS, XMLA_NS, XSD_NS


def _sql_to_edm_type(sql_type: str | None) -> str:
    t = (sql_type or "").strip().upper()
    if not t:
        return "Edm.String"
    if any(x in t for x in ("DATE",)):
        return "Edm.Date"
    if any(x in t for x in ("TIME", "TIMESTAMP")):
        return "Edm.DateTimeOffset"
    if any(
        x in t
        for x in (
            "INT",
            "BIGINT",
            "SMALLINT",
            "TINYINT",
            "HUGEINT",
            "UBIGINT",
            "UINTEGER",
            "USMALLINT",
            "UTINYINT",
        )
    ):
        return "Edm.Int64"
    if any(x in t for x in ("DECIMAL", "NUMERIC", "DOUBLE", "FLOAT", "REAL")):
        return "Edm.Double"
    if "BOOL" in t:
        return "Edm.Boolean"
    return "Edm.String"


def build_csdl_response(
    config: CatalogConfig,
    restrictions: Mapping[str, str | list[str] | None],
    column_type_lookup: Callable[[str, str, str], str | None] | None = None,
) -> etree._Element:
    """Build DISCOVER_CSDL_METADATA response envelope with embedded EDMX CSDL."""
    edm_x_ns = "http://docs.oasis-open.org/odata/ns/edmx"
    edm_ns = "http://docs.oasis-open.org/odata/ns/edm"
    bi_ns = "http://schemas.microsoft.com/analysisservices/2013/01/bi"
    sql_ns = "urn:schemas-microsoft-com:xml-sql"

    cat_filter = restrictions.get("CATALOG_NAME")
    if isinstance(cat_filter, list):
        if config.catalog not in cat_filter:
            return _empty_csdl_response()
    elif cat_filter and cat_filter != config.catalog:
        return _empty_csdl_response()

    envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
    body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
    discover_response = etree.SubElement(body, f"{{{XMLA_NS}}}DiscoverResponse")
    return_el = etree.SubElement(discover_response, f"{{{XMLA_NS}}}return")
    root = etree.SubElement(return_el, f"{{{ROWSET_NS}}}root", nsmap=ROWSET_NSMAP)

    schema = etree.SubElement(root, f"{{{XSD_NS}}}schema", nsmap={"sql": sql_ns})
    schema.set("targetNamespace", ROWSET_NS)
    schema.set("elementFormDefault", "qualified")

    root_xsd = etree.SubElement(schema, f"{{{XSD_NS}}}element", name="root")
    root_ct = etree.SubElement(root_xsd, f"{{{XSD_NS}}}complexType")
    root_seq = etree.SubElement(root_ct, f"{{{XSD_NS}}}sequence", minOccurs="0", maxOccurs="unbounded")
    etree.SubElement(root_seq, f"{{{XSD_NS}}}element", name="row", type="row")

    row_ct = etree.SubElement(schema, f"{{{XSD_NS}}}complexType", name="row")
    row_seq = etree.SubElement(row_ct, f"{{{XSD_NS}}}sequence")
    etree.SubElement(row_seq, f"{{{XSD_NS}}}element", name="Metadata", minOccurs="0")

    row = etree.SubElement(root, f"{{{ROWSET_NS}}}row")
    metadata_col = etree.SubElement(row, f"{{{ROWSET_NS}}}Metadata")

    edmx = etree.SubElement(metadata_col, f"{{{edm_x_ns}}}Edmx", nsmap={"edmx": edm_x_ns})
    edmx.set("Version", "4.0")
    data_services = etree.SubElement(edmx, f"{{{edm_x_ns}}}DataServices")
    edm_schema = etree.SubElement(
        data_services,
        f"{{{edm_ns}}}Schema",
        nsmap={None: edm_ns, "bi": bi_ns},
        Namespace="Model",
    )

    container = etree.SubElement(edm_schema, f"{{{edm_ns}}}EntityContainer", Name="Model")

    for cube in config.cubes:
        for dim in cube.dimensions:
            entity_set = etree.SubElement(container, f"{{{edm_ns}}}EntitySet")
            entity_set.set("Name", dim.name)
            entity_set.set("EntityType", f"Model.{dim.name}")

        for dim in cube.dimensions:
            entity_type = etree.SubElement(edm_schema, f"{{{edm_ns}}}EntityType", Name=dim.name)
            key = etree.SubElement(entity_type, f"{{{edm_ns}}}Key")
            etree.SubElement(key, f"{{{edm_ns}}}PropertyRef", Name="RowNumber")

            etree.SubElement(
                entity_type,
                f"{{{edm_ns}}}Property",
                Name="RowNumber",
                Type="Edm.Int64",
                Nullable="false",
            )

            seen_cols: set[str] = set()
            for level in dim.hierarchy:
                if not getattr(level, "visible", True):
                    continue
                if level.column in seen_cols:
                    continue
                seen_cols.add(level.column)
                sql_type = None
                if column_type_lookup is not None:
                    sql_type = column_type_lookup(cube.name, dim.name, level.column)
                etree.SubElement(
                    entity_type,
                    f"{{{edm_ns}}}Property",
                    Name=level.column,
                    Type=_sql_to_edm_type(sql_type),
                )

        for measure in cube.measures:
            if not getattr(measure, "visible", True):
                continue
            annotations = etree.SubElement(edm_schema, f"{{{edm_ns}}}Annotations", Target=f"Model.{cube.name}")
            annotation = etree.SubElement(annotations, f"{{{edm_ns}}}Annotation", Term="Measures")
            record = etree.SubElement(annotation, f"{{{edm_ns}}}Record")
            etree.SubElement(record, f"{{{edm_ns}}}PropertyValue", Property="Name", String=measure.name)

    return envelope


def _empty_csdl_response() -> etree._Element:
    envelope = etree.Element(f"{{{SOAP_NS}}}Envelope", nsmap=NSMAP)
    body = etree.SubElement(envelope, f"{{{SOAP_NS}}}Body")
    discover_response = etree.SubElement(body, f"{{{XMLA_NS}}}DiscoverResponse")
    return_el = etree.SubElement(discover_response, f"{{{XMLA_NS}}}return")
    etree.SubElement(return_el, f"{{{ROWSET_NS}}}root", nsmap=ROWSET_NSMAP)
    return envelope
