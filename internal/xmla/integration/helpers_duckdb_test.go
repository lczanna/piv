//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla"
	"piv/internal/xmla/soap"
)

const (
	xsdNS = "http://www.w3.org/2001/XMLSchema"
	sqlNS = "urn:schemas-microsoft-com:xml-sql"
)

type xmlNode struct {
	XMLName  xml.Name
	Attrs    []xml.Attr `xml:",any,attr"`
	Text     string     `xml:",chardata"`
	Children []*xmlNode `xml:",any"`
}

type tabularResult struct {
	Fields []string
	Rows   [][]*string
}

func mustNewSampleSalesDispatcher(t *testing.T) *xmla.Dispatcher {
	t.Helper()
	backend := mustNewBackend(t)
	mustLoadCSVIntoTable(t, backend, "sample_sales", sampleSalesCSVPath(t))
	return xmla.NewDispatcher(sampleSalesCatalogConfig(), backend)
}

func mustNewBackend(t *testing.T) sql.Backend {
	t.Helper()
	backend, err := sql.NewBackend("duckdb", ":memory:")
	if err != nil {
		t.Fatalf("NewBackend failed: %v", err)
	}
	if closer, ok := backend.(interface{ Close() error }); ok {
		t.Cleanup(func() {
			_ = closer.Close()
		})
	}
	return backend
}

func mustExecSQL(t *testing.T, backend sql.Backend, statement string) {
	t.Helper()
	if _, err := backend.Execute(statement); err != nil {
		t.Fatalf("Execute failed for %q: %v", statement, err)
	}
}

func mustLoadCSVIntoTable(t *testing.T, backend sql.Backend, table string, csvPath string) {
	t.Helper()
	p := filepath.ToSlash(csvPath)
	p = strings.ReplaceAll(p, "'", "''")
	sqlText := fmt.Sprintf(
		"CREATE TABLE %s AS SELECT * FROM read_csv_auto('%s', nullstr='NULL', sample_size=-1)",
		table,
		p,
	)
	mustExecSQL(t, backend, sqlText)
}

func sampleSalesCSVPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(workspaceRoot(t), "tests", "fixtures", "sample_sales.csv")
}

func workspaceRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	// .../internal/xmla/integration/helpers_duckdb_test.go
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func sampleSalesCatalogConfig() *model.CatalogConfig {
	return &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Sample Sales",
				Source: model.SourceConfig{
					DuckDB: map[string]any{
						"path":  ":memory:",
						"table": "sample_sales",
					},
				},
				Measures: []model.MeasureConfig{
					{Name: "Revenue", Column: "revenue", Aggregation: "sum", FormatString: "#,##0.00", Visible: true},
					{Name: "Quantity", Column: "quantity", Aggregation: "sum", FormatString: "#,##0", Visible: true},
					{Name: "Cost", Column: "cost", Aggregation: "sum", FormatString: "#,##0.00", Visible: true},
					{Name: "Discount Pct", Column: "discount_pct", Aggregation: "sum", FormatString: "0.0%", Visible: true},
				},
				Dimensions: []model.DimensionConfig{
					{
						Name: "Geography",
						Type: "regular",
						Hierarchy: []model.LevelConfig{
							{Name: "Country", Column: "country", Visible: true},
							{Name: "Region", Column: "region", Visible: true},
							{Name: "City", Column: "city", Visible: true},
						},
					},
					{
						Name: "Product",
						Type: "regular",
						Hierarchy: []model.LevelConfig{
							{Name: "Product Category", Column: "product_category", Visible: true},
							{Name: "Product Subcategory", Column: "product_subcategory", Visible: true},
							{Name: "Product Name", Column: "product_name", Visible: true},
						},
					},
					{
						Name: "Order Date",
						Type: "time",
						Hierarchy: []model.LevelConfig{
							{Name: "Year", Column: `EXTRACT(YEAR FROM "order_date")::INTEGER`, Visible: true},
							{Name: "Quarter", Column: `'Q' || EXTRACT(QUARTER FROM "order_date")::VARCHAR`, Visible: true},
							{Name: "Month", Column: `STRFTIME("order_date", '%Y-%m')`, Visible: true},
						},
					},
				},
			},
		},
	}
}

func mustDispatchDiscover(t *testing.T, d *xmla.Dispatcher, requestType string) *xmlNode {
	t.Helper()
	return mustDispatchDiscoverWithRestrictions(t, d, requestType, nil)
}

func mustDispatchDiscoverWithRestrictions(t *testing.T, d *xmla.Dispatcher, requestType string, restrictions map[string]string) *xmlNode {
	t.Helper()
	payload := buildDiscoverSOAP(requestType, restrictions)
	return mustDispatchNoFault(t, d, payload)
}

func mustDispatchExecute(t *testing.T, d *xmla.Dispatcher, mdx string, format string) *xmlNode {
	t.Helper()
	payload := buildExecuteSOAP(mdx, format)
	return mustDispatchNoFault(t, d, payload)
}

func mustDispatch(t *testing.T, d *xmla.Dispatcher, payload []byte) *xmlNode {
	t.Helper()
	resp, err := d.Handle(payload)
	if err != nil {
		t.Fatalf("dispatcher.Handle failed: %v", err)
	}
	return mustParseXML(t, resp)
}

func mustDispatchNoFault(t *testing.T, d *xmla.Dispatcher, payload []byte) *xmlNode {
	t.Helper()
	root := mustDispatch(t, d, payload)
	if fault := root.firstDescendant(soap.SOAPNS, "Fault"); fault != nil {
		t.Fatalf("unexpected SOAP fault: %s", fault.childText("", "faultstring"))
	}
	return root
}

func buildDiscoverSOAP(requestType string, restrictions map[string]string) []byte {
	keys := make([]string, 0, len(restrictions))
	for k := range restrictions {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(`<soap:Envelope xmlns:soap="` + soap.SOAPNS + `" xmlns:xmla="` + soap.XMLANS + `">`)
	b.WriteString(`<soap:Body><xmla:Discover>`)
	b.WriteString(`<xmla:RequestType>` + xmlEscape(requestType) + `</xmla:RequestType>`)
	b.WriteString(`<xmla:Restrictions><xmla:RestrictionList>`)
	for _, k := range keys {
		b.WriteString(`<` + k + `>` + xmlEscape(restrictions[k]) + `</` + k + `>`)
	}
	b.WriteString(`</xmla:RestrictionList></xmla:Restrictions>`)
	b.WriteString(`<xmla:Properties><xmla:PropertyList/></xmla:Properties>`)
	b.WriteString(`</xmla:Discover></soap:Body></soap:Envelope>`)
	return []byte(b.String())
}

func buildExecuteSOAP(mdx string, format string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(`<soap:Envelope xmlns:soap="` + soap.SOAPNS + `" xmlns:xmla="` + soap.XMLANS + `">`)
	b.WriteString(`<soap:Body><xmla:Execute><xmla:Command>`)
	b.WriteString(`<xmla:Statement>` + xmlEscape(mdx) + `</xmla:Statement>`)
	b.WriteString(`</xmla:Command><xmla:Properties><xmla:PropertyList>`)
	if strings.TrimSpace(format) != "" {
		b.WriteString(`<Format>` + xmlEscape(format) + `</Format>`)
	}
	b.WriteString(`</xmla:PropertyList></xmla:Properties></xmla:Execute></soap:Body></soap:Envelope>`)
	return []byte(b.String())
}

func xmlEscape(value string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(value))
	return b.String()
}

func mustParseXML(t *testing.T, payload []byte) *xmlNode {
	t.Helper()
	var root xmlNode
	if err := xml.Unmarshal(payload, &root); err != nil {
		t.Fatalf("xml.Unmarshal failed: %v\npayload=%s", err, string(payload))
	}
	return &root
}

func (n *xmlNode) attr(local string) string {
	for _, attr := range n.Attrs {
		if attr.Name.Local == local {
			return attr.Value
		}
	}
	return ""
}

func (n *xmlNode) attrNS(space string, local string) string {
	for _, attr := range n.Attrs {
		if attr.Name.Space == space && attr.Name.Local == local {
			return attr.Value
		}
	}
	return ""
}

func (n *xmlNode) child(space string, local string) *xmlNode {
	for _, c := range n.Children {
		if c.XMLName.Space == space && c.XMLName.Local == local {
			return c
		}
	}
	return nil
}

func (n *xmlNode) childLocal(local string) *xmlNode {
	for _, c := range n.Children {
		if c.XMLName.Local == local {
			return c
		}
	}
	return nil
}

func (n *xmlNode) children(space string, local string) []*xmlNode {
	out := []*xmlNode{}
	for _, c := range n.Children {
		if c.XMLName.Space == space && c.XMLName.Local == local {
			out = append(out, c)
		}
	}
	return out
}

func (n *xmlNode) childrenLocal(local string) []*xmlNode {
	out := []*xmlNode{}
	for _, c := range n.Children {
		if c.XMLName.Local == local {
			out = append(out, c)
		}
	}
	return out
}

func (n *xmlNode) childText(space string, local string) string {
	c := n.child(space, local)
	if c == nil {
		return ""
	}
	return c.innerText()
}

func (n *xmlNode) innerText() string {
	var b strings.Builder
	n.writeInnerText(&b)
	return strings.TrimSpace(b.String())
}

func (n *xmlNode) writeInnerText(b *strings.Builder) {
	if strings.TrimSpace(n.Text) != "" {
		b.WriteString(strings.TrimSpace(n.Text))
	}
	for _, c := range n.Children {
		c.writeInnerText(b)
	}
}

func (n *xmlNode) descendants(space string, local string) []*xmlNode {
	out := []*xmlNode{}
	n.collectDescendants(space, local, &out)
	return out
}

func (n *xmlNode) collectDescendants(space string, local string, out *[]*xmlNode) {
	for _, c := range n.Children {
		if c.XMLName.Space == space && c.XMLName.Local == local {
			*out = append(*out, c)
		}
		c.collectDescendants(space, local, out)
	}
}

func (n *xmlNode) descendantsLocal(local string) []*xmlNode {
	out := []*xmlNode{}
	n.collectDescendantsLocal(local, &out)
	return out
}

func (n *xmlNode) collectDescendantsLocal(local string, out *[]*xmlNode) {
	for _, c := range n.Children {
		if c.XMLName.Local == local {
			*out = append(*out, c)
		}
		c.collectDescendantsLocal(local, out)
	}
}

func (n *xmlNode) firstDescendant(space string, local string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.XMLName.Space == space && c.XMLName.Local == local {
			return c
		}
		if hit := c.firstDescendant(space, local); hit != nil {
			return hit
		}
	}
	return nil
}

func (n *xmlNode) firstDescendantLocal(local string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.XMLName.Local == local {
			return c
		}
		if hit := c.firstDescendantLocal(local); hit != nil {
			return hit
		}
	}
	return nil
}

func (n *xmlNode) firstDescendantWithAttr(space string, local string, attr string, value string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.XMLName.Space == space && c.XMLName.Local == local && c.attr(attr) == value {
			return c
		}
		if hit := c.firstDescendantWithAttr(space, local, attr, value); hit != nil {
			return hit
		}
	}
	return nil
}

func axis(root *xmlNode, name string) *xmlNode {
	return root.firstDescendantWithAttr(soap.MDDataSetNS, "Axis", "name", name)
}

func axisInfo(root *xmlNode, name string) *xmlNode {
	return root.firstDescendantWithAttr(soap.MDDataSetNS, "AxisInfo", "name", name)
}

func tabularFieldsAndRows(root *xmlNode) tabularResult {
	type fieldPair struct {
		xmlName string
		logical string
	}

	pairs := []fieldPair{}
	for _, el := range root.descendants(xsdNS, "element") {
		logical := ""
		for _, attr := range el.Attrs {
			if attr.Name.Local == "field" && (attr.Name.Space == sqlNS || attr.Name.Space == "") {
				logical = attr.Value
				break
			}
		}
		if logical == "" {
			continue
		}
		pairs = append(pairs, fieldPair{
			xmlName: el.attr("name"),
			logical: logical,
		})
	}

	rows := [][]*string{}
	for _, rowNode := range root.descendants(soap.RowsetNS, "row") {
		row := make([]*string, 0, len(pairs))
		for _, pair := range pairs {
			var value *string
			for _, c := range rowNode.Children {
				if c.XMLName.Space == soap.RowsetNS && c.XMLName.Local == pair.xmlName {
					v := c.innerText()
					value = &v
					break
				}
			}
			row = append(row, value)
		}
		rows = append(rows, row)
	}

	fields := make([]string, 0, len(pairs))
	for _, p := range pairs {
		fields = append(fields, p.logical)
	}
	return tabularResult{
		Fields: fields,
		Rows:   rows,
	}
}

func asStrings(row []*string) []string {
	out := make([]string, 0, len(row))
	for _, v := range row {
		if v == nil {
			out = append(out, "<nil>")
			continue
		}
		out = append(out, *v)
	}
	return out
}

func mustIndex(fields []string, target string) int {
	for i, f := range fields {
		if f == target {
			return i
		}
	}
	return -1
}
