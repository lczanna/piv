package soap

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"math"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestEncodeTextXMLToBinarySimpleRootMatchesSpecExample(t *testing.T) {
	out, err := EncodeTextXMLToBinary([]byte(`<?xml version="1.0" encoding="UTF-8"?><root></root>`))
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	var want bytes.Buffer
	want.WriteByte(binXMLSignatureA)
	want.WriteByte(binXMLSignatureB)
	want.WriteByte(binXMLVersion1)
	_ = binary.Write(&want, binary.LittleEndian, uint16(binXMLEncodingUTF16LE))
	want.WriteByte(binXMLXMLDecl)
	writeUTF16Text(&want, "1.0")
	want.WriteByte(binXMLEncodingTok)
	writeUTF16Text(&want, "UTF-8")
	want.WriteByte(0x00)
	want.WriteByte(binXMLNameDef)
	writeUTF16Text(&want, "root")
	want.WriteByte(binXMLQNameDef)
	writeMB32(&want, 0)
	writeMB32(&want, 0)
	writeMB32(&want, 1)
	want.WriteByte(binXMLElement)
	writeMB32(&want, 1)
	want.WriteByte(binXMLEndElement)
	if !bytes.Equal(out, want.Bytes()) {
		t.Fatalf("unexpected binary XML bytes:\n got=% X\nwant=% X", out, want.Bytes())
	}
}

func TestEncodeTextXMLToBinarySupportsNativeExecuteEnvelope(t *testing.T) {
	payload := BuildEnvelope(BuildExecuteResponseBody([]byte(
		`<root xmlns="`+MDDataSetNS+`"><Axes/><CellData/></root>`,
	)), "SID-123")
	out, err := EncodeTextXMLToBinary(payload)
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	if len(out) == 0 || out[0] != 0xDF || out[1] != 0xFF {
		t.Fatalf("expected MS-BINXML header, got % X", out[:min(8, len(out))])
	}
	if bytes.Equal(out, payload) {
		t.Fatalf("expected binary XML bytes to differ from text XML payload")
	}
	if !strings.Contains(strings.ToLower(string(payload)), "executeresponse") {
		t.Fatalf("expected execute response payload")
	}
}

func TestEncodeTextXMLResponseToBinaryOmitsXMLDecl(t *testing.T) {
	payload := BuildEnvelope(BuildExecuteResponseBody([]byte(
		`<root xmlns="`+MDDataSetNS+`"><Axes/><CellData/></root>`,
	)), "SID-123")
	out, err := EncodeTextXMLResponseToBinary(payload)
	if err != nil {
		t.Fatalf("EncodeTextXMLResponseToBinary returned error: %v", err)
	}
	if len(out) <= 5 {
		t.Fatalf("expected BINXML payload larger than header")
	}
	if out[5] == binXMLXMLDecl {
		t.Fatalf("expected BINXML response payload to omit XMLDECL token")
	}
	decoded, err := DecodeBinaryXMLToText(out)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
	}
	if !strings.Contains(string(decoded), "ExecuteResponse") {
		t.Fatalf("expected decoded XMLA envelope, got %q", decoded)
	}
}

func TestPrependBinaryXMLDeclUTF16(t *testing.T) {
	payload := BuildEnvelope(BuildExecuteResponseBody([]byte(
		`<root xmlns="`+MDDataSetNS+`"><Axes/><CellData/></root>`,
	)), "SID-123")
	out, err := EncodeTextXMLResponseToBinary(payload)
	if err != nil {
		t.Fatalf("EncodeTextXMLResponseToBinary returned error: %v", err)
	}
	withDecl := PrependBinaryXMLDeclUTF16(out)
	if len(withDecl) <= 5 {
		t.Fatalf("expected BINXML payload larger than header")
	}
	if withDecl[5] != binXMLXMLDecl {
		t.Fatalf("expected prepended XMLDECL token, got % X", withDecl[:min(16, len(withDecl))])
	}
	decoded, err := DecodeBinaryXMLToText(withDecl)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
	}
	if !strings.Contains(string(decoded), "ExecuteResponse") {
		t.Fatalf("expected decoded XMLA envelope, got %q", decoded)
	}
}

func TestFinalizeBinaryXMLResponsePreprendsDeclNoSentinel(t *testing.T) {
	payload := BuildEnvelope(BuildExecuteResponseBody([]byte(
		`<root xmlns="`+MDDataSetNS+`"><Axes/><CellData/></root>`,
	)), "SID-123")
	out, err := EncodeTextXMLResponseToBinary(payload)
	if err != nil {
		t.Fatalf("EncodeTextXMLResponseToBinary returned error: %v", err)
	}
	finalized := FinalizeBinaryXMLResponse(out)
	if len(finalized) <= 6 {
		t.Fatalf("expected finalized BINXML payload larger than header")
	}
	if finalized[5] != binXMLXMLDecl {
		t.Fatalf("expected finalized BINXML payload to start with XMLDECL, got % X", finalized[:min(16, len(finalized))])
	}
	// Atoti does NOT append a trailing 0x00 sentinel, so we don't either.
	if finalized[len(finalized)-1] == 0x00 {
		t.Fatalf("expected finalized BINXML payload to NOT end with 0x00 sentinel (matching Atoti)")
	}
	decoded, err := DecodeBinaryXMLToText(finalized)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
	}
	if !strings.Contains(string(decoded), "ExecuteResponse") {
		t.Fatalf("expected decoded XMLA envelope, got %q", decoded)
	}
}

func TestEncodeTextXMLToBinaryCarriesRequiredNamespaceDeclarations(t *testing.T) {
	payload := BuildEnvelope(BuildExecuteResponseBody([]byte(
		`<root xmlns="`+MDDataSetNS+`" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><CellData><Cell CellOrdinal="0"><Value xsi:type="xsd:double">1.0</Value></Cell></CellData></root>`,
	)), "SID-123")
	out, err := EncodeTextXMLToBinary(payload)
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	for _, expected := range []string{"xmlns:xsd", "xmlns:xsi"} {
		if !bytes.Contains(out, utf16LE(expected)) {
			t.Fatalf("expected %q declaration in BINXML payload", expected)
		}
	}
}

func TestEncodeTextXMLToBinaryPreservesExplicitDefaultNamespaceDecl(t *testing.T) {
	out, err := EncodeTextXMLToBinary([]byte(`<?xml version="1.0" encoding="UTF-8"?><root xmlns="urn:test"><child/></root>`))
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	if bytes.Contains(out, utf16LE("ns1")) {
		t.Fatalf("expected encoder not to invent ns1 for explicit default namespace: % X", out)
	}
}

func TestEncodeTextXMLToBinaryNamespaceDeclMatchesSpecExample(t *testing.T) {
	out, err := EncodeTextXMLToBinary([]byte(`<prefix:localName xmlns:prefix="ns"/>`))
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}

	var want bytes.Buffer
	want.WriteByte(binXMLSignatureA)
	want.WriteByte(binXMLSignatureB)
	want.WriteByte(binXMLVersion1)
	_ = binary.Write(&want, binary.LittleEndian, uint16(binXMLEncodingUTF16LE))
	want.WriteByte(binXMLNameDef)
	writeUTF16Text(&want, "ns")
	want.WriteByte(binXMLNameDef)
	writeUTF16Text(&want, "prefix")
	want.WriteByte(binXMLNameDef)
	writeUTF16Text(&want, "localName")
	want.WriteByte(binXMLQNameDef)
	writeMB32(&want, 1)
	writeMB32(&want, 2)
	writeMB32(&want, 3)
	want.WriteByte(binXMLElement)
	writeMB32(&want, 1)
	want.WriteByte(binXMLNameDef)
	writeUTF16Text(&want, "xmlns:prefix")
	want.WriteByte(binXMLQNameDef)
	writeMB32(&want, 0)
	writeMB32(&want, 4)
	writeMB32(&want, 0)
	want.WriteByte(binXMLAttr)
	writeMB32(&want, 2)
	want.WriteByte(binXMLSQLNCHAR)
	writeUTF16Text(&want, "ns")
	want.WriteByte(binXMLEndAttrs)
	want.WriteByte(binXMLEndElement)

	if !bytes.Equal(out, want.Bytes()) {
		t.Fatalf("unexpected BINXML bytes for namespace declaration example:\n got=% X\nwant=% X", out, want.Bytes())
	}
}

func TestEncodeTextXMLToBinaryPreservesInheritedXMLAPrefix(t *testing.T) {
	payload := []byte(`<?xml version="1.0" encoding="UTF-8"?><soap:Envelope xmlns:soap="` + SOAPNS + `" xmlns:xmla="` + XMLANS + `"><soap:Header><xmla:Session SessionId="SID-123"/></soap:Header></soap:Envelope>`)
	out, err := EncodeTextXMLToBinary(payload)
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	if !bytes.Contains(out, utf16LE("xmlns:xmla")) {
		t.Fatalf("expected BINXML payload to carry explicit xmlns:xmla declaration, got % X", out)
	}
}

func TestEncodeTextXMLToBinaryClosesParentEndAttrsBeforeChildQName(t *testing.T) {
	payload := []byte(`<?xml version="1.0" encoding="UTF-8"?><soap:Envelope xmlns:soap="` + SOAPNS + `"><soap:Body/></soap:Envelope>`)
	out, err := EncodeTextXMLToBinary(payload)
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}

	bodyNameDef := nameDefBytes("Body")
	bodyNameAt := bytes.Index(out, bodyNameDef)
	if bodyNameAt < 0 {
		t.Fatalf("expected Body NameDef in BINXML payload: % X", out)
	}

	endAttrsAt := bytes.IndexByte(out, binXMLEndAttrs)
	if endAttrsAt < 0 {
		t.Fatalf("expected EndAttrs token in BINXML payload: % X", out)
	}
	if bodyNameAt < endAttrsAt {
		t.Fatalf("expected parent EndAttrs before child Body NameDef, body_at=%d endattrs_at=%d payload=% X", bodyNameAt, endAttrsAt, out)
	}
}

func TestDecodeBinaryXMLToTextRoundTripsEnvelope(t *testing.T) {
	original := BuildEnvelope(BuildExecuteResponseBody([]byte(
		`<root xmlns="`+MDDataSetNS+`"><Axes/><CellData/></root>`,
	)), "SID-123")
	binaryPayload, err := EncodeTextXMLToBinary(original)
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	decoded, err := DecodeBinaryXMLToText(binaryPayload)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
	}
	first, err := xml.NewDecoder(bytes.NewReader(decoded)).Token()
	if err != nil || first == nil {
		t.Fatalf("expected decoded XML to be readable, err=%v", err)
	}
	text := string(decoded)
	for _, expected := range []string{"ExecuteResponse", `SessionId="SID-123"`, "<CellData"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("expected %q in decoded XML %q", expected, text)
		}
	}
}

func TestDecodeBinaryXMLToTextIgnoresTrailingNullSentinel(t *testing.T) {
	original := BuildEnvelope(BuildExecuteResponseBody([]byte(
		`<root xmlns="`+MDDataSetNS+`"><Axes/><CellData/></root>`,
	)), "SID-123")
	binaryPayload, err := EncodeTextXMLToBinary(original)
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	binaryPayload = append(binaryPayload, 0x00)
	decoded, err := DecodeBinaryXMLToText(binaryPayload)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
	}
	if !strings.Contains(string(decoded), "ExecuteResponse") {
		t.Fatalf("expected decoded XMLA envelope, got %q", decoded)
	}
}

func TestEncodeXMLTokenStreamToBinarySupportsTypedAtomicToken(t *testing.T) {
	atom, ok, err := AtomicTypedText("xsd:double", "12")
	if err != nil {
		t.Fatalf("AtomicTypedText returned error: %v", err)
	}
	if !ok {
		t.Fatalf("expected typed double atom")
	}

	out, err := EncodeXMLTokenStreamToBinary(func(emit func(xml.Token) error) error {
		if err := emit(xml.StartElement{Name: xml.Name{Local: "root"}}); err != nil {
			return err
		}
		if err := emit(atom); err != nil {
			return err
		}
		return emit(xml.EndElement{Name: xml.Name{Local: "root"}})
	})
	if err != nil {
		t.Fatalf("EncodeXMLTokenStreamToBinary returned error: %v", err)
	}
	if len(out) <= 5 {
		t.Fatalf("expected BINXML payload larger than header")
	}
	if out[5] == binXMLXMLDecl {
		t.Fatalf("expected streamed BINXML payload to omit XMLDECL token by default")
	}
	if !bytes.Contains(out, append([]byte{binXMLSQLFloat}, le64(math.Float64bits(12))...)) {
		t.Fatalf("expected SQL-FLOAT token payload in BINXML bytes")
	}

	decoded, err := DecodeBinaryXMLToText(out)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
	}
	if !strings.Contains(string(decoded), ">12<") {
		t.Fatalf("expected decoded XML to contain numeric text, got %q", decoded)
	}
}

func TestEncodeXMLTokenStreamResponseToWriterMatchesFinalizedBinary(t *testing.T) {
	stream := func(emit func(xml.Token) error) error {
		if err := emit(xml.StartElement{Name: xml.Name{Local: "root"}}); err != nil {
			return err
		}
		if err := emit(xml.CharData("value")); err != nil {
			return err
		}
		return emit(xml.EndElement{Name: xml.Name{Local: "root"}})
	}

	materialized, err := EncodeXMLTokenStreamToBinary(stream)
	if err != nil {
		t.Fatalf("EncodeXMLTokenStreamToBinary returned error: %v", err)
	}
	var streamed bytes.Buffer
	if err := EncodeXMLTokenStreamResponseToWriter(&streamed, stream); err != nil {
		t.Fatalf("EncodeXMLTokenStreamResponseToWriter returned error: %v", err)
	}
	want := FinalizeBinaryXMLResponse(materialized)
	if !bytes.Equal(streamed.Bytes(), want) {
		t.Fatalf("streamed BINXML response mismatch:\n got=% X\nwant=% X", streamed.Bytes(), want)
	}
}

func TestDirectBinXMLWriterSupportsUnsignedIntAttribute(t *testing.T) {
	var out bytes.Buffer
	w := NewDirectBinXMLResponseWriter(&out)
	if err := w.StartElement(MDDataSetNS, "root", xml.Attr{Name: xml.Name{Local: "xmlns"}, Value: MDDataSetNS}); err != nil {
		t.Fatalf("StartElement root error: %v", err)
	}
	if err := w.StartElementUnsignedIntAttr(MDDataSetNS, "Cell", "CellOrdinal", 42); err != nil {
		t.Fatalf("StartElementUnsignedIntAttr error: %v", err)
	}
	if err := w.EndElement(MDDataSetNS, "Cell"); err != nil {
		t.Fatalf("EndElement Cell error: %v", err)
	}
	if err := w.EndElement(MDDataSetNS, "root"); err != nil {
		t.Fatalf("EndElement root error: %v", err)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush error: %v", err)
	}
	if !bytes.Contains(out.Bytes(), append([]byte{binXMLXSDUnsignedInt}, le32(42)...)) {
		t.Fatalf("expected xsd:unsignedInt attribute payload in BINXML bytes: % X", out.Bytes())
	}
	decoded, err := DecodeBinaryXMLToText(out.Bytes())
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	if !strings.Contains(string(decoded), `CellOrdinal="42"`) {
		t.Fatalf("expected decoded typed attribute, got %s", decoded)
	}
}

func TestDirectBinXMLWriterFlushDefinedNamesRebasesQNameTable(t *testing.T) {
	var out bytes.Buffer
	w := NewDirectBinXMLResponseWriter(&out)
	if err := w.PredefineQName("", "", "cold"); err != nil {
		t.Fatalf("PredefineQName cold error: %v", err)
	}
	if err := w.StartElement("", "root"); err != nil {
		t.Fatalf("StartElement root error: %v", err)
	}
	if err := w.StartElement("", "cold"); err != nil {
		t.Fatalf("StartElement cold error: %v", err)
	}
	if err := w.EndElement("", "cold"); err != nil {
		t.Fatalf("EndElement cold error: %v", err)
	}
	if err := w.FlushDefinedNames(); err != nil {
		t.Fatalf("FlushDefinedNames error: %v", err)
	}
	if err := w.PredefineQName("", "", "hot"); err != nil {
		t.Fatalf("PredefineQName hot error: %v", err)
	}
	if err := w.StartElement("", "hot"); err != nil {
		t.Fatalf("StartElement hot error: %v", err)
	}
	if err := w.Text("value"); err != nil {
		t.Fatalf("Text error: %v", err)
	}
	if err := w.EndElement("", "hot"); err != nil {
		t.Fatalf("EndElement hot error: %v", err)
	}
	if err := w.EndElement("", "root"); err != nil {
		t.Fatalf("EndElement root error: %v", err)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush error: %v", err)
	}
	if !bytes.Contains(out.Bytes(), []byte{binXMLFlushDefinedNames}) {
		t.Fatalf("expected FLUSH-DEFINED-NAME-TOKENS in BINXML bytes: % X", out.Bytes())
	}
	decoded, err := DecodeBinaryXMLToText(out.Bytes())
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	for _, want := range []string{"<root>", "<cold></cold>", "<hot>value</hot>"} {
		if !strings.Contains(string(decoded), want) {
			t.Fatalf("decoded BINXML missing %q:\n%s", want, decoded)
		}
	}
}

func TestAtomicTypedTextEncodesXSDBooleanToken(t *testing.T) {
	atom, ok, err := AtomicTypedText("xsd:boolean", "true")
	if err != nil {
		t.Fatalf("AtomicTypedText returned error: %v", err)
	}
	if !ok {
		t.Fatalf("expected typed boolean atom")
	}
	if atom.token != binXMLXSDBoolean {
		t.Fatalf("expected xsd:boolean to encode as XSD-BOOLEAN, got token 0x%02X", atom.token)
	}
	if len(atom.payload) != 1 || atom.payload[0] != 0x01 {
		t.Fatalf("expected true boolean payload, got % X", atom.payload)
	}
}

func TestDecodeBinaryXMLToTextRoundTripsExecuteRequest(t *testing.T) {
	original := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="` + SOAPNS + `" xmlns:xmla="` + XMLANS + `">
  <soap:Header><xmla:Session SessionId="SID-123"/></soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command><xmla:Statement>SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]</xmla:Statement></xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`)
	binaryPayload, err := EncodeTextXMLToBinary(original)
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	decoded, err := DecodeBinaryXMLToText(binaryPayload)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
	}
	text := string(decoded)
	for _, expected := range []string{
		"<Execute",
		`SessionId="SID-123"`,
		"Native</Format>",
		"SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]",
	} {
		if !strings.Contains(text, expected) {
			t.Fatalf("expected %q in decoded XML %q", expected, text)
		}
	}
}

func TestDecodeBinaryXMLToTextSupportsCoreScalarTokens(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		token    byte
		payload  []byte
		expected string
	}{
		{
			name:     "int",
			token:    binXMLSQLInt,
			payload:  le32(42),
			expected: ">42<",
		},
		{
			name:     "bigint",
			token:    binXMLSQLBigInt,
			payload:  le64(1234567890123),
			expected: ">1234567890123<",
		},
		{
			name:     "bool",
			token:    binXMLSQLBit,
			payload:  []byte{0x01},
			expected: ">true<",
		},
		{
			name:     "unsigned-int",
			token:    binXMLXSDUnsignedInt,
			payload:  []byte{0xFF, 0xFF, 0xFF, 0xFF},
			expected: ">4294967295<",
		},
		{
			name:     "base64-binary",
			token:    binXMLSQLBinary,
			payload:  lengthPrefixedBytes([]byte("abc")),
			expected: ">YWJj<",
		},
		{
			name:     "uuid",
			token:    binXMLSQLUUID,
			payload:  []byte{0x78, 0x56, 0x34, 0x12, 0xBC, 0x9A, 0xF0, 0xDE, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88},
			expected: ">12345678-9abc-def0-1122-334455667788<",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			decoded, err := DecodeBinaryXMLToText(buildAtomicDoc(tc.token, tc.payload))
			if err != nil {
				t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
			}
			if !strings.Contains(string(decoded), tc.expected) {
				t.Fatalf("expected %q in decoded XML %q", tc.expected, decoded)
			}
		})
	}
}

func TestWriteUTF16TextHandlesSupplementaryRunes(t *testing.T) {
	var buf bytes.Buffer
	writeUTF16Text(&buf, "A😀B")
	want := []byte{
		0x04,
		0x41, 0x00,
		0x3D, 0xD8,
		0x00, 0xDE,
		0x42, 0x00,
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("unexpected UTF-16LE payload:\n got=% X\nwant=% X", buf.Bytes(), want)
	}
}

func min(a int, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a int, b int) int {
	if a > b {
		return a
	}
	return b
}

func utf16LE(value string) []byte {
	units := utf16.Encode([]rune(value))
	out := make([]byte, 0, len(units)*2)
	for _, unit := range units {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return out
}

func nameDefBytes(value string) []byte {
	var buf bytes.Buffer
	buf.WriteByte(binXMLNameDef)
	writeUTF16Text(&buf, value)
	return buf.Bytes()
}

func buildAtomicDoc(token byte, payload []byte) []byte {
	var buf bytes.Buffer
	buf.WriteByte(binXMLSignatureA)
	buf.WriteByte(binXMLSignatureB)
	buf.WriteByte(binXMLVersion1)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(binXMLEncodingUTF16LE))
	buf.WriteByte(binXMLNameDef)
	writeUTF16Text(&buf, "root")
	buf.WriteByte(binXMLQNameDef)
	writeMB32(&buf, 0)
	writeMB32(&buf, 0)
	writeMB32(&buf, 1)
	buf.WriteByte(binXMLElement)
	writeMB32(&buf, 1)
	buf.WriteByte(token)
	buf.Write(payload)
	buf.WriteByte(binXMLEndElement)
	return buf.Bytes()
}

func lengthPrefixedBytes(value []byte) []byte {
	var buf bytes.Buffer
	writeMB32(&buf, len(value))
	buf.Write(value)
	return buf.Bytes()
}

func le32(value uint32) []byte {
	buf := make([]byte, 4)
	binary.LittleEndian.PutUint32(buf, value)
	return buf
}

func le64(value uint64) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint64(buf, value)
	return buf
}
