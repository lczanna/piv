package execute

import "piv/internal/xmla/soap"

// BuildSchemaSection builds a minimal schema fragment for tabular responses.
func BuildSchemaSection(columns []string) ([]byte, error) {
	if len(columns) == 0 {
		return []byte(`<xsd:schema xmlns:xsd="http://www.w3.org/2001/XMLSchema"/>`), nil
	}

	b := borrowStringBuilder()
	defer releaseStringBuilder(b)
	b.WriteString(`<xsd:schema xmlns:xsd="http://www.w3.org/2001/XMLSchema">`)
	b.WriteString(`<xsd:element name="root"><xsd:complexType><xsd:sequence>`)
	b.WriteString(`<xsd:element name="row" minOccurs="0" maxOccurs="unbounded"><xsd:complexType><xsd:sequence>`)
	for _, col := range columns {
		name := soap.XMLEscapeTag(col)
		b.WriteString(`<xsd:element name="` + name + `" type="xsd:string" minOccurs="0"/>`)
	}
	b.WriteString(`</xsd:sequence></xsd:complexType></xsd:element>`)
	b.WriteString(`</xsd:sequence></xsd:complexType></xsd:element>`)
	b.WriteString(`</xsd:schema>`)
	return append([]byte(nil), b.String()...), nil
}
