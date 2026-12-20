package discover

import (
	"fmt"
	"strings"

	"piv/internal/xmla/soap"
)

func (h *Handler) buildDiscoverSchemaRowsetsResponse(req Request) []byte {
	return soap.BuildEnvelope(h.buildDiscoverSchemaRowsetsResponseBody(req), "")
}

func (h *Handler) buildDiscoverSchemaRowsetsResponseBody(req Request) []byte {
	return soap.BuildDiscoverResponseBody(h.buildDiscoverSchemaRowsetsReturnPayload(req))
}

func (h *Handler) buildDiscoverSchemaRowsetsReturnPayload(req Request) []byte {
	rows := h.discoverSchemaRowsets(req)
	staticData, _ := loadStaticDiscoverData()
	restrictionsByRS := map[string][]restrictionField{}
	if len(staticData.RestrictionsByRS) > 0 {
		restrictionsByRS = staticData.RestrictionsByRS
	}

	var b strings.Builder
	b.WriteString(`<root xmlns="` + soap.RowsetNS + `" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:EX="urn:schemas-microsoft-com:xml-analysis:exception">`)
	b.WriteString(`<xsd:schema xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns="` + soap.RowsetNS + `" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:sql="urn:schemas-microsoft-com:xml-sql" targetNamespace="` + soap.RowsetNS + `" elementFormDefault="qualified">`)
	b.WriteString(`<xsd:element name="root"><xsd:complexType><xsd:sequence><xsd:element name="row" type="row" minOccurs="0" maxOccurs="unbounded"/></xsd:sequence></xsd:complexType></xsd:element>`)
	b.WriteString(`<xsd:simpleType name="uuid"><xsd:restriction base="xsd:string"><xsd:pattern value="[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}"/></xsd:restriction></xsd:simpleType>`)
	b.WriteString(`<xsd:complexType name="row"><xsd:sequence>`)
	b.WriteString(`<xsd:element sql:field="SchemaName" name="SchemaName" type="xsd:string"/>`)
	b.WriteString(`<xsd:element sql:field="SchemaGuid" name="SchemaGuid" type="uuid" minOccurs="0"/>`)
	b.WriteString(`<xsd:element sql:field="Restrictions" name="Restrictions" minOccurs="0" maxOccurs="unbounded"><xsd:complexType><xsd:sequence>`)
	b.WriteString(`<xsd:element sql:field="Name" name="Name" type="xsd:string"/>`)
	b.WriteString(`<xsd:element sql:field="Type" name="Type" type="xsd:string"/>`)
	b.WriteString(`</xsd:sequence></xsd:complexType></xsd:element>`)
	b.WriteString(`<xsd:element sql:field="Description" name="Description" type="xsd:string" minOccurs="0"/>`)
	b.WriteString(`<xsd:element sql:field="RestrictionsMask" name="RestrictionsMask" type="xsd:unsignedLong"/>`)
	b.WriteString(`</xsd:sequence></xsd:complexType></xsd:schema>`)
	for _, row := range rows {
		name := strings.TrimSpace(row["SchemaName"])
		if name == "" {
			continue
		}
		guid := normalizeSchemaRowsetGUID(row["SchemaGuid"])
		description := row["Description"]
		restrictions := restrictionsByRS[name]
		mask := strings.TrimSpace(row["RestrictionsMask"])
		if mask == "" {
			if len(restrictions) == 0 {
				mask = "0"
			} else {
				mask = fmt.Sprintf("%d", (1<<len(restrictions))-1)
			}
		}

		b.WriteString(`<row>`)
		b.WriteString(`<SchemaName>` + soap.XMLEscape(name) + `</SchemaName>`)
		b.WriteString(`<SchemaGuid>` + soap.XMLEscape(guid) + `</SchemaGuid>`)
		for _, restriction := range restrictions {
			restrictionType := strings.TrimSpace(restriction.Type)
			if restrictionType == "" {
				restrictionType = "xsd:string"
			}
			b.WriteString(`<Restrictions><Name>` + soap.XMLEscape(restriction.Name) + `</Name><Type>` + soap.XMLEscape(restrictionType) + `</Type></Restrictions>`)
		}
		b.WriteString(`<Description>` + soap.XMLEscape(description) + `</Description>`)
		b.WriteString(`<RestrictionsMask>` + soap.XMLEscape(mask) + `</RestrictionsMask>`)
		b.WriteString(`</row>`)
	}
	b.WriteString(`</root>`)
	return []byte(b.String())
}

func normalizeSchemaRowsetGUID(value string) string {
	guid := strings.TrimSpace(value)
	guid = strings.TrimPrefix(guid, "{")
	guid = strings.TrimSuffix(guid, "}")
	return strings.ToLower(guid)
}
