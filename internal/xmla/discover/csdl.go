package discover

import (
	"strings"

	"piv/internal/xmla/soap"
)

func (h *Handler) discoverCSDL(req Request) []byte {
	return soap.BuildEnvelope(h.discoverCSDLBody(req), "")
}

func (h *Handler) discoverCSDLBody(req Request) []byte {
	catalogFilter := strings.TrimSpace(req.Restrictions["CATALOG_NAME"])
	if catalogFilter != "" && catalogFilter != h.catalogName() {
		return buildDiscoverRowsetResponseBody("DISCOVER_CSDL_METADATA", []map[string]string{})
	}

	var b strings.Builder
	b.WriteString(`<root xmlns="` + soap.RowsetNS + `" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:sql="urn:schemas-microsoft-com:xml-sql">`)
	b.WriteString(`<xsd:schema targetNamespace="` + soap.RowsetNS + `" elementFormDefault="qualified">`)
	b.WriteString(`<xsd:element name="root"><xsd:complexType><xsd:sequence minOccurs="0" maxOccurs="unbounded"><xsd:element name="row" type="row"/></xsd:sequence></xsd:complexType></xsd:element>`)
	b.WriteString(`<xsd:complexType name="row"><xsd:sequence><xsd:element name="Metadata" minOccurs="0"/></xsd:sequence></xsd:complexType>`)
	b.WriteString(`</xsd:schema>`)
	b.WriteString(`<row><Metadata>`)
	b.WriteString(h.edmxMetadata())
	b.WriteString(`</Metadata></row>`)
	b.WriteString(`</root>`)
	return soap.BuildDiscoverResponseBody([]byte(b.String()))
}

func (h *Handler) edmxMetadata() string {
	var b strings.Builder
	b.WriteString(`<edmx:Edmx xmlns:edmx="http://docs.oasis-open.org/odata/ns/edmx" Version="4.0">`)
	b.WriteString(`<edmx:DataServices>`)
	b.WriteString(`<Schema xmlns="http://docs.oasis-open.org/odata/ns/edm" xmlns:bi="http://schemas.microsoft.com/analysisservices/2013/01/bi" Namespace="Model">`)
	b.WriteString(`<EntityContainer Name="Model">`)
	for _, cube := range h.cubes() {
		for _, dim := range cube.Dimensions {
			b.WriteString(`<EntitySet Name="` + soap.XMLEscape(dim.Name) + `" EntityType="Model.` + soap.XMLEscape(dim.Name) + `"/>`)
		}
	}
	b.WriteString(`</EntityContainer>`)

	for _, cube := range h.cubes() {
		table, _ := cube.GetTable("duckdb")
		for _, dim := range cube.Dimensions {
			b.WriteString(`<EntityType Name="` + soap.XMLEscape(dim.Name) + `">`)
			b.WriteString(`<Key><PropertyRef Name="RowNumber"/></Key>`)
			b.WriteString(`<Property Name="RowNumber" Type="Edm.Int64" Nullable="false"/>`)
			seenCols := map[string]struct{}{}
			for _, level := range dim.Hierarchy {
				col := strings.TrimSpace(level.Column)
				if col == "" {
					continue
				}
				if _, ok := seenCols[col]; ok {
					continue
				}
				seenCols[col] = struct{}{}
				b.WriteString(`<Property Name="` + soap.XMLEscape(col) + `" Type="` + soap.XMLEscape(h.edmType(table, col)) + `"/>`)
			}
			b.WriteString(`</EntityType>`)
		}
		explicitMeasureVisibility := false
		for _, candidate := range cube.Measures {
			if candidate.Visible {
				explicitMeasureVisibility = true
				break
			}
		}
		for _, measure := range cube.Measures {
			if !isMeasureVisibleInCube(measure, explicitMeasureVisibility) {
				continue
			}
			b.WriteString(`<Annotations Target="Model.` + soap.XMLEscape(cube.Name) + `">`)
			b.WriteString(`<Annotation Term="Measures"><Record><PropertyValue Property="Name" String="` + soap.XMLEscape(measure.Name) + `"/></Record></Annotation>`)
			b.WriteString(`</Annotations>`)
		}
	}
	b.WriteString(`</Schema></edmx:DataServices></edmx:Edmx>`)
	return b.String()
}

func (h *Handler) edmType(table string, column string) string {
	if h.Backend == nil || strings.TrimSpace(table) == "" {
		return "Edm.String"
	}
	sqlType, ok := h.columnSQLType(table, column)
	if !ok {
		return "Edm.String"
	}
	return sqlToEdmType(sqlType)
}

func sqlToEdmType(sqlType string) string {
	t := strings.ToUpper(strings.TrimSpace(sqlType))
	if t == "" {
		return "Edm.String"
	}
	if strings.Contains(t, "DATE") && !strings.Contains(t, "TIME") {
		return "Edm.Date"
	}
	if strings.Contains(t, "TIME") || strings.Contains(t, "TIMESTAMP") {
		return "Edm.DateTimeOffset"
	}
	if containsAny(t, "INT", "BIGINT", "SMALLINT", "TINYINT", "HUGEINT", "UBIGINT", "UINTEGER", "USMALLINT", "UTINYINT") {
		return "Edm.Int64"
	}
	if containsAny(t, "DECIMAL", "NUMERIC", "DOUBLE", "FLOAT", "REAL") {
		return "Edm.Double"
	}
	if strings.Contains(t, "BOOL") {
		return "Edm.Boolean"
	}
	return "Edm.String"
}
