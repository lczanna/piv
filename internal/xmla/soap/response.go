package soap

import (
	"bytes"
	"fmt"
	"io"
	"strings"
)

const xmlEscapedChars = "&<>\"'"

var xmlEscapeReplacer = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&apos;",
)

type ResponseEnvelope struct {
	Body      []byte
	SessionID string
}

func (e ResponseEnvelope) Bytes() []byte {
	return BuildEnvelope(e.Body, e.SessionID)
}

func BuildEnvelope(body []byte, sessionID string) []byte {
	var b strings.Builder
	b.Grow(len(body) + 256)
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(`<SOAP-ENV:Envelope xmlns:SOAP-ENV="` + SOAPNS + `" SOAP-ENV:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`)
	sessionID = strings.TrimSpace(sessionID)
	if sessionID != "" {
		b.WriteString(`<SOAP-ENV:Header><Session xmlns="` + XMLANS + `" SessionId="`)
		b.WriteString(XMLEscape(sessionID))
		b.WriteString(`"/></SOAP-ENV:Header>`)
	}
	b.WriteString(`<SOAP-ENV:Body>`)
	_, _ = b.Write(body)
	b.WriteString(`</SOAP-ENV:Body></SOAP-ENV:Envelope>`)
	return []byte(b.String())
}

// WriteEnvelope writes a SOAP envelope around a streamed XMLA body fragment.
func WriteEnvelope(w io.Writer, sessionID string, writeBody func(io.Writer) error) error {
	if _, err := io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`); err != nil {
		return err
	}
	if _, err := io.WriteString(w, `<SOAP-ENV:Envelope xmlns:SOAP-ENV="`+SOAPNS+`" SOAP-ENV:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID != "" {
		if _, err := io.WriteString(w, `<SOAP-ENV:Header><Session xmlns="`+XMLANS+`" SessionId="`); err != nil {
			return err
		}
		if _, err := io.WriteString(w, XMLEscape(sessionID)); err != nil {
			return err
		}
		if _, err := io.WriteString(w, `"/></SOAP-ENV:Header>`); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(w, `<SOAP-ENV:Body>`); err != nil {
		return err
	}
	if writeBody != nil {
		if err := writeBody(w); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, `</SOAP-ENV:Body></SOAP-ENV:Envelope>`)
	return err
}

func BuildDiscoverResponseBody(returnPayload []byte) []byte {
	return buildXMLAResponseBody("DiscoverResponse", returnPayload)
}

func BuildExecuteResponseBody(returnPayload []byte) []byte {
	return buildXMLAResponseBody("ExecuteResponse", returnPayload)
}

func WriteExecuteResponseBody(w io.Writer, writeReturnPayload func(io.Writer) error) error {
	if _, err := io.WriteString(w, `<ExecuteResponse xmlns="`+XMLANS+`"><return>`); err != nil {
		return err
	}
	if writeReturnPayload != nil {
		if err := writeReturnPayload(w); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, `</return></ExecuteResponse>`)
	return err
}

func BuildSOAPFaultBody(message string) []byte {
	var b strings.Builder
	b.Grow(len(message) + 96)
	b.WriteString(`<SOAP-ENV:Fault><faultcode>SOAP-ENV:Server</faultcode><faultstring>`)
	b.WriteString(XMLEscape(message))
	b.WriteString(`</faultstring></SOAP-ENV:Fault>`)
	return []byte(b.String())
}

func buildXMLAResponseBody(action string, returnPayload []byte) []byte {
	var b strings.Builder
	b.Grow(len(returnPayload) + len(action) + 48)
	b.WriteString(`<`)
	b.WriteString(action)
	b.WriteString(` xmlns="` + XMLANS + `"><return>`)
	_, _ = b.Write(returnPayload)
	b.WriteString(`</return></`)
	b.WriteString(action)
	b.WriteString(`>`)
	return []byte(b.String())
}

// BuildDiscoverResponse builds a standard Discover SOAP response.
func BuildDiscoverResponse(rows []map[string]string) []byte {
	var b strings.Builder
	b.WriteString(`<root xmlns="` + RowsetNS + `">`)
	for _, row := range rows {
		b.WriteString(`<row>`)
		for key, value := range row {
			b.WriteString(`<` + XMLEscapeTag(key) + `>` + XMLEscape(value) + `</` + XMLEscapeTag(key) + `>`)
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</root>`)
	return BuildEnvelope(BuildDiscoverResponseBody([]byte(b.String())), "")
}

// BuildExecuteTabularResponse builds ExecuteResponse with rowset payload.
func BuildExecuteTabularResponse(rows []map[string]string) []byte {
	var b strings.Builder
	b.WriteString(`<root xmlns="` + RowsetNS + `">`)
	for _, row := range rows {
		b.WriteString(`<row>`)
		for key, value := range row {
			b.WriteString(`<` + XMLEscapeTag(key) + `>` + XMLEscape(value) + `</` + XMLEscapeTag(key) + `>`)
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</root>`)
	return BuildEnvelope(BuildExecuteResponseBody([]byte(b.String())), "")
}

// BuildExecuteNativeResponse builds a minimal MDDataSet ExecuteResponse.
func BuildExecuteNativeResponse(measureNames []string, rows []map[string]string, valueCols []string) []byte {
	var b strings.Builder
	b.WriteString(`<root xmlns="` + MDDataSetNS + `">`)
	b.WriteString(`<Axes>`)
	b.WriteString(`<Axis name="Axis0"><Tuples>`)
	for _, name := range measureNames {
		b.WriteString(`<Tuple><Member><UName>[Measures].[` + XMLEscape(name) + `]</UName><Caption>` + XMLEscape(name) + `</Caption></Member></Tuple>`)
	}
	b.WriteString(`</Tuples></Axis>`)
	b.WriteString(`<Axis name="Axis1"><Tuples>`)
	for i := range rows {
		b.WriteString(`<Tuple><Member><UName>[Rows].&[` + fmt.Sprintf("%d", i) + `]</UName><Caption>` + fmt.Sprintf("%d", i+1) + `</Caption></Member></Tuple>`)
	}
	b.WriteString(`</Tuples></Axis>`)
	b.WriteString(`</Axes>`)

	b.WriteString(`<CellData>`)
	ordinal := 0
	for _, row := range rows {
		for _, valueCol := range valueCols {
			b.WriteString(`<Cell CellOrdinal="` + fmt.Sprintf("%d", ordinal) + `">`)
			b.WriteString(`<Value>` + XMLEscape(row[valueCol]) + `</Value>`)
			b.WriteString(`</Cell>`)
			ordinal++
		}
	}
	b.WriteString(`</CellData>`)
	b.WriteString(`</root>`)
	return BuildEnvelope(BuildExecuteResponseBody([]byte(b.String())), "")
}

// BuildEmptyExecuteResponse builds an empty ExecuteResponse.
func BuildEmptyExecuteResponse() []byte {
	return BuildEnvelope(BuildExecuteResponseBody([]byte(
		`<root xmlns="`+MDDataSetNS+`"><Axes/><CellData/></root>`,
	)), "")
}

// BuildSOAPFault builds a generic SOAP fault response.
func BuildSOAPFault(message string) []byte {
	return BuildEnvelope(BuildSOAPFaultBody(message), "")
}

// AddSessionHeader injects XMLA Session header if absent.
func AddSessionHeader(payload []byte, sessionID string) []byte {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return payload
	}
	bodyIdx := bytes.Index(payload, []byte("<SOAP-ENV:Body"))
	if bodyIdx <= 0 {
		return payload
	}
	if bytes.Contains(payload[:bodyIdx], []byte("<SOAP-ENV:Header>")) {
		return payload
	}
	header := []byte(`<SOAP-ENV:Header><Session xmlns="` + XMLANS + `" SessionId="` + XMLEscape(sessionID) + `"/></SOAP-ENV:Header>`)
	out := make([]byte, 0, len(payload)+len(header))
	out = append(out, payload[:bodyIdx]...)
	out = append(out, header...)
	out = append(out, payload[bodyIdx:]...)
	return out
}

// XMLEscape escapes character data.
func XMLEscape(value string) string {
	if strings.IndexAny(value, xmlEscapedChars) == -1 {
		return value
	}
	return xmlEscapeReplacer.Replace(value)
}

// XMLEscapeTag normalizes field names into XML-safe tags.
func XMLEscapeTag(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return "Field"
	}
	var b strings.Builder
	for i, r := range tag {
		ok := (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r == '_') || (i > 0 && r >= '0' && r <= '9')
		if ok {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "Field"
	}
	return out
}
