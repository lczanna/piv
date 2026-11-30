package soap

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
)

const (
	binXMLSignatureA      = 0xDF
	binXMLSignatureB      = 0xFF
	binXMLVersion1        = 0x01
	binXMLEncodingUTF16LE = 0x04B0

	binXMLSQLSmallInt       = 0x01
	binXMLSQLInt            = 0x02
	binXMLSQLReal           = 0x03
	binXMLSQLFloat          = 0x04
	binXMLSQLMoney          = 0x05
	binXMLSQLBit            = 0x06
	binXMLSQLTinyInt        = 0x07
	binXMLSQLBigInt         = 0x08
	binXMLSQLUUID           = 0x09
	binXMLSQLBinary         = 0x0C
	binXMLSQLChar           = 0x0D
	binXMLSQLNCHAR          = 0x0E
	binXMLSQLVarBinary      = 0x0F
	binXMLSQLVarChar        = 0x10
	binXMLSQLNVARCHAR       = 0x11
	binXMLSQLDateTime       = 0x12
	binXMLSQLSmallDateTime  = 0x13
	binXMLSQLSmallMoney     = 0x14
	binXMLSQLText           = 0x16
	binXMLSQLImage          = 0x17
	binXMLSQLNText          = 0x18
	binXMLXSDBinHex         = 0x84
	binXMLXSDBase64         = 0x85
	binXMLXSDBoolean        = 0x86
	binXMLXSDDecimal        = 0x87
	binXMLXSDBYTE           = 0x88
	binXMLXSDUnsignedShort  = 0x89
	binXMLXSDUnsignedInt    = 0x8A
	binXMLXSDUnsignedLong   = 0x8B
	binXMLFlushDefinedNames = 0xE9
	binXMLQNameDef          = 0xEF
	binXMLNameDef           = 0xF0
	binXMLEndAttrs          = 0xF5
	binXMLAttr              = 0xF6
	binXMLEndElement        = 0xF7
	binXMLElement           = 0xF8
	binXMLEncodingTok       = 0xFD
	binXMLXMLDecl           = 0xFE
)

const (
	binXMLSQLNS       = "urn:schemas-microsoft-com:xml-sql"
	binXMLExceptionNS = "urn:schemas-microsoft-com:xml-analysis:exception"
)

type binXMLQName struct {
	NamespaceURI string
	Prefix       string
	Local        string
}

type binXMLNamespaceFrame struct {
	DefaultURI string
	Prefixes   map[string]string
}

type binXMLNamespaceDecl struct {
	Prefix string
	URI    string
}

type binXMLElementFrame struct {
	Namespaces      binXMLNamespaceFrame
	PendingEndAttrs bool
}

type binXMLWriter struct {
	buf           bytes.Buffer
	out           io.Writer
	flushMinBytes int
	writeErr      error
	nameIDs       map[string]int
	qnameIDs      map[binXMLQName]int
	elementPath   []binXMLElementFrame
	nextDynPrefix int
	dynPrefixes   map[string]string
	textCache     map[string][]byte
	declWritten   bool
	strictQNames  bool
	borrowedNames bool
}

// DirectBinXMLFragmentState captures the immutable writer state needed to
// encode ordered response-body fragments outside the main writer. Fragment
// writers reuse the same name/qname ids and namespace frame, so their output can
// be concatenated into the parent document without redefining qnames.
type DirectBinXMLFragmentState struct {
	nameIDs       map[string]int
	qnameIDs      map[binXMLQName]int
	namespace     binXMLNamespaceFrame
	nextDynPrefix int
	dynPrefixes   map[string]string
}

// AtomicToken emits a typed MS-BINXML atomic value directly instead of routing
// through SQL-NVARCHAR text encoding.
type AtomicToken struct {
	token   byte
	payload []byte
}

const (
	binXMLTextCacheMaxEntries = 16384
	binXMLTextCacheMaxLen     = 256
	binXMLPooledBufferMaxCap  = 4 * 1024 * 1024
)

var binXMLStreamWriterPool = sync.Pool{
	New: func() any {
		return &binXMLWriter{}
	},
}

// EncodeTextXMLToBinary encodes a text XML document as MS-BINXML.
func EncodeTextXMLToBinary(payload []byte) ([]byte, error) {
	decoder := xml.NewDecoder(bytes.NewReader(payload))
	return encodeXMLTokensToBinary(func(emit func(xml.Token) error) error {
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return fmt.Errorf("binxml decode: %w", err)
			}
			if err := emit(token); err != nil {
				return err
			}
		}
	})
}

// EncodeTextXMLResponseToBinary encodes a textual XML response as MS-BINXML
// while omitting the XML declaration token. SSAS response examples do not
// require XMLDECL, and omitting it keeps the response path aligned with the
// direct token-stream encoder.
func EncodeTextXMLResponseToBinary(payload []byte) ([]byte, error) {
	return EncodeTextXMLToBinary(stripXMLDeclaration(payload))
}

// EncodeXMLTokenStreamToBinary encodes a streamed XML token sequence as MS-BINXML.
func EncodeXMLTokenStreamToBinary(stream func(func(xml.Token) error) error) ([]byte, error) {
	return encodeXMLTokensToBinary(stream)
}

// EncodeXMLTokenStreamToWriter encodes tokens to MS-BINXML directly into out.
func EncodeXMLTokenStreamToWriter(out io.Writer, stream func(func(xml.Token) error) error) error {
	return encodeXMLTokensToWriter(out, false, stream)
}

// EncodeXMLTokenStreamResponseToWriter writes response-form BINXML directly.
// It includes the UTF-16 XML declaration token that FinalizeBinaryXMLResponse
// would prepend to a materialized BINXML response.
func EncodeXMLTokenStreamResponseToWriter(out io.Writer, stream func(func(xml.Token) error) error) error {
	return encodeXMLTokensToWriter(out, true, stream)
}

// PrependBinaryXMLDeclUTF16 injects an XMLDECL token with UTF-16 encoding if
// the payload is valid BINXML and does not already include one.
func PrependBinaryXMLDeclUTF16(payload []byte) []byte {
	if len(payload) <= 5 {
		return payload
	}
	if payload[0] != binXMLSignatureA || payload[1] != binXMLSignatureB {
		return payload
	}
	if payload[5] == binXMLXMLDecl {
		return payload
	}
	var out bytes.Buffer
	out.Grow(len(payload) + 24)
	out.Write(payload[:5])
	out.WriteByte(binXMLXMLDecl)
	writeUTF16Text(&out, "1.0")
	out.WriteByte(binXMLEncodingTok)
	writeUTF16Text(&out, "UTF-16")
	out.WriteByte(0x00)
	out.Write(payload[5:])
	return out.Bytes()
}

// FinalizeBinaryXMLResponse normalizes a BINXML payload for response transport.
// Prepends a UTF-16 XMLDECL token if missing.
// Atoti (the only known working third-party) does NOT append a trailing 0x00
// sentinel, so we omit it too. The Power BI service does append one, but
// matching the proven-working Atoti behavior takes priority.
func FinalizeBinaryXMLResponse(payload []byte) []byte {
	return PrependBinaryXMLDeclUTF16(payload)
}

func encodeXMLTokensToBinary(stream func(func(xml.Token) error) error) ([]byte, error) {
	writer := newBinXMLWriter()
	if err := stream(func(token xml.Token) error {
		return writer.writeToken(token)
	}); err != nil {
		return nil, err
	}
	return writer.buf.Bytes(), nil
}

func encodeXMLTokensToWriter(out io.Writer, responseDecl bool, stream func(func(xml.Token) error) error) error {
	writer := newBinXMLStreamWriter(out, responseDecl)
	defer writer.release()
	if err := stream(func(token xml.Token) error {
		if err := writer.writeToken(token); err != nil {
			return err
		}
		return writer.flushIfLarge()
	}); err != nil {
		return err
	}
	return writer.flush()
}

func (w *binXMLWriter) writeToken(token xml.Token) error {
	switch tok := token.(type) {
	case xml.StartElement:
		return w.writeStartElement(tok)
	case xml.EndElement:
		w.closePendingEndAttrs()
		w.buf.WriteByte(binXMLEndElement)
		w.popElement()
		return nil
	case xml.CharData:
		if len(tok) == 0 {
			return nil
		}
		w.closePendingEndAttrs()
		return w.writeText(string(tok))
	case AtomicToken:
		w.closePendingEndAttrs()
		w.buf.WriteByte(tok.token)
		w.buf.Write(tok.payload)
		return nil
	case xml.ProcInst:
		if tok.Target == "xml" {
			w.ensureXMLDecl()
			return nil
		}
		return fmt.Errorf("binxml encode: unsupported processing instruction %q", tok.Target)
	case xml.Comment:
		w.ensureXMLDecl()
		return fmt.Errorf("binxml encode: unsupported comment token")
	case xml.Directive:
		w.ensureXMLDecl()
		return fmt.Errorf("binxml encode: unsupported directive token")
	default:
		w.ensureXMLDecl()
		return fmt.Errorf("binxml encode: unsupported token type %T", tok)
	}
}

// AtomicTypedText converts a typed XML text node into the corresponding
// supported MS-BINXML atomic value when possible.
func AtomicTypedText(xsdType string, text string) (AtomicToken, bool, error) {
	switch strings.ToLower(strings.TrimSpace(xsdType)) {
	case "xsd:boolean":
		value, err := parseAtomicBool(text)
		if err != nil {
			return AtomicToken{}, false, err
		}
		payload := byte(0x00)
		if value {
			payload = 0x01
		}
		return AtomicToken{token: binXMLXSDBoolean, payload: []byte{payload}}, true, nil
	case "xsd:double":
		value, err := parseAtomicFloat(text)
		if err != nil {
			return AtomicToken{}, false, err
		}
		buf := make([]byte, 8)
		binary.LittleEndian.PutUint64(buf, math.Float64bits(value))
		return AtomicToken{token: binXMLSQLFloat, payload: buf}, true, nil
	default:
		return AtomicToken{}, false, nil
	}
}

// AtomicUnsignedInt encodes an xsd:unsignedInt-compatible atomic value.
func AtomicUnsignedInt(value uint32) AtomicToken {
	buf := make([]byte, 4)
	binary.LittleEndian.PutUint32(buf, value)
	return AtomicToken{token: binXMLXSDUnsignedInt, payload: buf}
}

func parseAtomicBool(text string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "1", "true":
		return true, nil
	case "0", "false":
		return false, nil
	default:
		return false, fmt.Errorf("binxml encode: unsupported boolean literal %q", text)
	}
}

func parseAtomicFloat(text string) (float64, error) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "nan", "+nan", "-nan":
		return math.NaN(), nil
	case "inf", "+inf", "infinity", "+infinity":
		return math.Inf(1), nil
	case "-inf", "-infinity":
		return math.Inf(-1), nil
	default:
		value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil {
			return 0, fmt.Errorf("binxml encode: unsupported double literal %q: %w", text, err)
		}
		return value, nil
	}
}

func newBinXMLWriter() *binXMLWriter {
	w := &binXMLWriter{
		nameIDs:     map[string]int{},
		qnameIDs:    map[binXMLQName]int{},
		elementPath: []binXMLElementFrame{{Namespaces: binXMLNamespaceFrame{Prefixes: map[string]string{}}}},
		dynPrefixes: map[string]string{},
		textCache:   map[string][]byte{},
	}
	w.buf.Grow(1024)
	w.buf.WriteByte(binXMLSignatureA)
	w.buf.WriteByte(binXMLSignatureB)
	w.buf.WriteByte(binXMLVersion1)
	_ = binary.Write(&w.buf, binary.LittleEndian, uint16(binXMLEncodingUTF16LE))
	return w
}

func newBinXMLStreamWriter(out io.Writer, responseDecl bool) *binXMLWriter {
	w := binXMLStreamWriterPool.Get().(*binXMLWriter)
	w.reset(out)
	w.flushMinBytes = 64 * 1024
	if responseDecl {
		w.writeXMLDecl("UTF-16")
	}
	return w
}

func newBinXMLFragmentStreamWriter(out io.Writer, state DirectBinXMLFragmentState) *binXMLWriter {
	w := binXMLStreamWriterPool.Get().(*binXMLWriter)
	w.resetFragment(out, state)
	w.flushMinBytes = 64 * 1024
	return w
}

func (w *binXMLWriter) reset(out io.Writer) {
	if w.buf.Cap() > binXMLPooledBufferMaxCap {
		w.buf = bytes.Buffer{}
	} else {
		w.buf.Reset()
	}
	w.out = out
	w.flushMinBytes = 0
	w.writeErr = nil
	w.strictQNames = false
	w.borrowedNames = false
	if w.nameIDs == nil || len(w.nameIDs) > 4096 {
		w.nameIDs = map[string]int{}
	} else {
		clear(w.nameIDs)
	}
	if w.qnameIDs == nil || len(w.qnameIDs) > 4096 {
		w.qnameIDs = map[binXMLQName]int{}
	} else {
		clear(w.qnameIDs)
	}
	if w.dynPrefixes == nil || len(w.dynPrefixes) > 1024 {
		w.dynPrefixes = map[string]string{}
	} else {
		clear(w.dynPrefixes)
	}
	if w.textCache == nil || len(w.textCache) > binXMLTextCacheMaxEntries {
		w.textCache = map[string][]byte{}
	} else {
		clear(w.textCache)
	}
	w.elementPath = w.elementPath[:0]
	w.elementPath = append(w.elementPath, binXMLElementFrame{Namespaces: binXMLNamespaceFrame{Prefixes: map[string]string{}}})
	w.nextDynPrefix = 0
	w.declWritten = false
	w.buf.Grow(1024)
	w.buf.WriteByte(binXMLSignatureA)
	w.buf.WriteByte(binXMLSignatureB)
	w.buf.WriteByte(binXMLVersion1)
	_ = binary.Write(&w.buf, binary.LittleEndian, uint16(binXMLEncodingUTF16LE))
}

func (w *binXMLWriter) resetFragment(out io.Writer, state DirectBinXMLFragmentState) {
	if w.buf.Cap() > binXMLPooledBufferMaxCap {
		w.buf = bytes.Buffer{}
	} else {
		w.buf.Reset()
	}
	w.out = out
	w.flushMinBytes = 0
	w.writeErr = nil
	w.strictQNames = true
	w.borrowedNames = true
	w.nameIDs = state.nameIDs
	w.qnameIDs = state.qnameIDs
	w.dynPrefixes = state.dynPrefixes
	if w.textCache == nil || len(w.textCache) > binXMLTextCacheMaxEntries {
		w.textCache = map[string][]byte{}
	} else {
		clear(w.textCache)
	}
	w.elementPath = w.elementPath[:0]
	w.elementPath = append(w.elementPath, binXMLElementFrame{Namespaces: cloneNamespaceFrame(state.namespace)})
	w.nextDynPrefix = state.nextDynPrefix
	w.declWritten = true
	w.buf.Grow(1024)
}

func (w *binXMLWriter) release() {
	if w == nil {
		return
	}
	w.out = nil
	w.writeErr = nil
	if w.buf.Cap() > binXMLPooledBufferMaxCap {
		w.buf = bytes.Buffer{}
	} else {
		w.buf.Reset()
	}
	if w.borrowedNames {
		w.nameIDs = nil
		w.qnameIDs = nil
		w.dynPrefixes = nil
		w.borrowedNames = false
	}
	w.strictQNames = false
	binXMLStreamWriterPool.Put(w)
}

func (w *binXMLWriter) flushIfLarge() error {
	if w.flushMinBytes <= 0 || w.buf.Len() < w.flushMinBytes {
		return w.writeErr
	}
	return w.flush()
}

func (w *binXMLWriter) flush() error {
	if w.writeErr != nil {
		return w.writeErr
	}
	if w.out == nil || w.buf.Len() == 0 {
		return nil
	}
	_, w.writeErr = w.out.Write(w.buf.Bytes())
	w.buf.Reset()
	return w.writeErr
}

func (w *binXMLWriter) writeStartElement(start xml.StartElement) error {
	parent := w.currentNamespaces()
	next := namespaceFrameForStart(parent, start)

	for _, attr := range start.Attr {
		if !isXMLNamespaceAttr(attr) {
			continue
		}
		prefix := namespaceAttrPrefix(attr)
		bindNamespace(&next, prefix, attr.Value)
	}

	elemPrefix := w.prefixForNamespace(start.Name.Space, next, true)
	if elemPrefix != "" || next.DefaultURI != start.Name.Space {
		bindNamespace(&next, elemPrefix, start.Name.Space)
	}

	type encodedAttr struct {
		IsNamespaceDecl bool
		DeclPrefix      string
		NamespaceURI    string
		Prefix          string
		Local           string
		Value           string
	}
	attrs := make([]encodedAttr, 0, len(start.Attr)+2)
	for _, attr := range start.Attr {
		if isXMLNamespaceAttr(attr) {
			attrs = append(attrs, encodedAttr{
				IsNamespaceDecl: true,
				DeclPrefix:      namespaceAttrPrefix(attr),
				Value:           attr.Value,
			})
			continue
		}
		attrPrefix := ""
		if attr.Name.Space != "" {
			attrPrefix = w.prefixForNamespace(attr.Name.Space, next, false)
			bindNamespace(&next, attrPrefix, attr.Name.Space)
		}
		for _, decl := range w.appendLexicalValueNamespaceDecls(nil, &next, attr.Name.Space, attr.Name.Local, attr.Value) {
			attrs = append(attrs, encodedAttr{
				IsNamespaceDecl: true,
				DeclPrefix:      decl.Prefix,
				Value:           decl.URI,
			})
		}
		attrs = append(attrs, encodedAttr{
			NamespaceURI: attr.Name.Space,
			Prefix:       attrPrefix,
			Local:        attr.Name.Local,
			Value:        attr.Value,
		})
	}

	w.closePendingEndAttrs()
	qnameID, err := w.ensureQName(start.Name.Space, elemPrefix, start.Name.Local)
	if err != nil {
		return err
	}
	w.buf.WriteByte(binXMLElement)
	writeMB32(&w.buf, qnameID)

	attrCount := 0
	for _, attr := range attrs {
		if attr.IsNamespaceDecl {
			if err := w.writeNamespaceDeclAttr(binXMLNamespaceDecl{Prefix: attr.DeclPrefix, URI: attr.Value}); err != nil {
				return err
			}
			attrCount++
			continue
		}
		attrQNameID := 0
		if useLexicalAttrQName(attr.NamespaceURI, attr.Prefix, attr.Local) {
			attrQNameID, err = w.ensureQName("", "", attr.Prefix+":"+attr.Local)
		} else {
			attrQNameID, err = w.ensureQName(attr.NamespaceURI, attr.Prefix, attr.Local)
		}
		if err != nil {
			return err
		}
		w.buf.WriteByte(binXMLAttr)
		writeMB32(&w.buf, attrQNameID)
		if err := w.writeText(attr.Value); err != nil {
			return err
		}
		attrCount++
	}
	w.elementPath = append(w.elementPath, binXMLElementFrame{
		Namespaces:      next,
		PendingEndAttrs: attrCount > 0,
	})
	return nil
}

func (w *binXMLWriter) writeStartElementNoAttrs(ns string, local string) error {
	parent := w.currentNamespaces()
	next := namespaceFrameForNamespace(parent, ns)
	elemPrefix := w.prefixForNamespace(ns, next, true)
	if elemPrefix != "" || next.DefaultURI != ns {
		bindNamespace(&next, elemPrefix, ns)
	}
	w.closePendingEndAttrs()
	qnameID, err := w.ensureQName(ns, elemPrefix, local)
	if err != nil {
		return err
	}
	w.buf.WriteByte(binXMLElement)
	writeMB32(&w.buf, qnameID)
	w.elementPath = append(w.elementPath, binXMLElementFrame{Namespaces: next})
	return nil
}

func (w *binXMLWriter) writeStartElementSingleAttr(ns string, local string, attrLocal string, attrValue string) error {
	parent := w.currentNamespaces()
	next := namespaceFrameForNamespace(parent, ns)
	elemPrefix := w.prefixForNamespace(ns, next, true)
	if elemPrefix != "" || next.DefaultURI != ns {
		bindNamespace(&next, elemPrefix, ns)
	}
	w.closePendingEndAttrs()
	qnameID, err := w.ensureQName(ns, elemPrefix, local)
	if err != nil {
		return err
	}
	w.buf.WriteByte(binXMLElement)
	writeMB32(&w.buf, qnameID)
	attrQNameID, err := w.ensureQName("", "", attrLocal)
	if err != nil {
		return err
	}
	w.buf.WriteByte(binXMLAttr)
	writeMB32(&w.buf, attrQNameID)
	if attrLocal == "CellOrdinal" {
		w.writeTextUncached(attrValue)
	} else if err := w.writeText(attrValue); err != nil {
		return err
	}
	w.elementPath = append(w.elementPath, binXMLElementFrame{
		Namespaces:      next,
		PendingEndAttrs: true,
	})
	return nil
}

func (w *binXMLWriter) writeStartElementSingleUnsignedIntAttr(ns string, local string, attrLocal string, attrValue uint32) error {
	parent := w.currentNamespaces()
	next := namespaceFrameForNamespace(parent, ns)
	elemPrefix := w.prefixForNamespace(ns, next, true)
	if elemPrefix != "" || next.DefaultURI != ns {
		bindNamespace(&next, elemPrefix, ns)
	}
	w.closePendingEndAttrs()
	qnameID, err := w.ensureQName(ns, elemPrefix, local)
	if err != nil {
		return err
	}
	w.buf.WriteByte(binXMLElement)
	writeMB32(&w.buf, qnameID)
	attrQNameID, err := w.ensureQName("", "", attrLocal)
	if err != nil {
		return err
	}
	w.buf.WriteByte(binXMLAttr)
	writeMB32(&w.buf, attrQNameID)
	w.buf.WriteByte(binXMLXSDUnsignedInt)
	var payload [4]byte
	binary.LittleEndian.PutUint32(payload[:], attrValue)
	w.buf.Write(payload[:])
	w.elementPath = append(w.elementPath, binXMLElementFrame{
		Namespaces:      next,
		PendingEndAttrs: true,
	})
	return nil
}

func (w *binXMLWriter) writeFlushDefinedNames() {
	w.closePendingEndAttrs()
	w.buf.WriteByte(binXMLFlushDefinedNames)
	if w.nameIDs == nil {
		w.nameIDs = map[string]int{}
	} else {
		clear(w.nameIDs)
	}
	if w.qnameIDs == nil {
		w.qnameIDs = map[binXMLQName]int{}
	} else {
		clear(w.qnameIDs)
	}
}

func namespaceFrameForStart(parent binXMLNamespaceFrame, start xml.StartElement) binXMLNamespaceFrame {
	if start.Name.Space != "" && start.Name.Space == parent.DefaultURI && !startElementNeedsNamespaceClone(start) {
		return parent
	}
	return cloneNamespaceFrame(parent)
}

func namespaceFrameForNamespace(parent binXMLNamespaceFrame, ns string) binXMLNamespaceFrame {
	if ns != "" && ns == parent.DefaultURI {
		return parent
	}
	return cloneNamespaceFrame(parent)
}

func startElementNeedsNamespaceClone(start xml.StartElement) bool {
	for _, attr := range start.Attr {
		if isXMLNamespaceAttr(attr) || attr.Name.Space != "" {
			return true
		}
	}
	return false
}

func (w *binXMLWriter) appendLexicalValueNamespaceDecls(decls []binXMLNamespaceDecl, frame *binXMLNamespaceFrame, attrNS string, attrLocal string, value string) []binXMLNamespaceDecl {
	if frame == nil {
		return decls
	}
	if attrNS != "http://www.w3.org/2001/XMLSchema-instance" || attrLocal != "type" {
		return decls
	}
	prefix, _, ok := strings.Cut(strings.TrimSpace(value), ":")
	if !ok || prefix == "" {
		return decls
	}
	uri, ok := knownLexicalPrefixNamespace(prefix)
	if !ok {
		return decls
	}
	return appendNamespaceDecl(decls, frame, prefix, uri)
}

func (w *binXMLWriter) writeNamespaceDeclAttr(decl binXMLNamespaceDecl) error {
	name := "xmlns"
	if decl.Prefix != "" {
		name += ":" + decl.Prefix
	}
	qnameID, err := w.ensureQName("", name, "")
	if err != nil {
		return err
	}
	w.buf.WriteByte(binXMLAttr)
	writeMB32(&w.buf, qnameID)
	return w.writeText(decl.URI)
}

func useLexicalAttrQName(namespaceURI string, prefix string, local string) bool {
	return namespaceURI == SOAPNS && prefix != "" && local == "encodingStyle"
}

func (w *binXMLWriter) writeText(value string) error {
	if encoded, ok := w.cachedText(value); ok {
		w.buf.Write(encoded)
		return nil
	}
	w.writeTextUncached(value)
	return nil
}

func (w *binXMLWriter) writeTextUncached(value string) {
	appendBinXMLText(&w.buf, value)
}

func (w *binXMLWriter) cachedText(value string) ([]byte, bool) {
	if len(value) == 0 || len(value) > binXMLTextCacheMaxLen {
		return nil, false
	}
	if encoded, ok := w.textCache[value]; ok {
		return encoded, true
	}
	if len(w.textCache) >= binXMLTextCacheMaxEntries {
		return nil, false
	}
	var buf bytes.Buffer
	appendBinXMLText(&buf, value)
	encoded := append([]byte(nil), buf.Bytes()...)
	w.textCache[value] = encoded
	return encoded, true
}

func (w *binXMLWriter) ensureQName(namespaceURI string, prefix string, local string) (int, error) {
	key := binXMLQName{NamespaceURI: namespaceURI, Prefix: prefix, Local: local}
	if id, ok := w.qnameIDs[key]; ok {
		return id, nil
	}
	if w.strictQNames {
		return 0, fmt.Errorf("binxml encode: qname %q:%q in namespace %q was not predefined for fragment", prefix, local, namespaceURI)
	}
	nsID, err := w.ensureName(namespaceURI)
	if err != nil {
		return 0, err
	}
	prefixID, err := w.ensureName(prefix)
	if err != nil {
		return 0, err
	}
	localID, err := w.ensureName(local)
	if err != nil {
		return 0, err
	}
	w.buf.WriteByte(binXMLQNameDef)
	writeMB32(&w.buf, nsID)
	writeMB32(&w.buf, prefixID)
	writeMB32(&w.buf, localID)
	id := len(w.qnameIDs) + 1
	w.qnameIDs[key] = id
	return id, nil
}

func (w *binXMLWriter) ensureName(name string) (int, error) {
	if name == "" {
		return 0, nil
	}
	if id, ok := w.nameIDs[name]; ok {
		return id, nil
	}
	w.buf.WriteByte(binXMLNameDef)
	writeUTF16Text(&w.buf, name)
	id := len(w.nameIDs) + 1
	w.nameIDs[name] = id
	return id, nil
}

func (w *binXMLWriter) preferredPrefix(namespaceURI string, isElement bool) string {
	switch namespaceURI {
	case "":
		return ""
	case SOAPNS:
		return "SOAP-ENV"
	case XMLANS:
		if isElement {
			return ""
		}
		return "xmla"
	case "http://www.w3.org/2001/XMLSchema":
		return "xsd"
	case "http://www.w3.org/2001/XMLSchema-instance":
		return "xsi"
	case binXMLSQLNS:
		return "sql"
	case binXMLExceptionNS:
		return "EX"
	case MDDataSetNS, RowsetNS:
		if isElement {
			return ""
		}
		return ""
	default:
		if prefix, ok := w.dynPrefixes[namespaceURI]; ok {
			return prefix
		}
		w.nextDynPrefix++
		prefix := "ns" + strconv.Itoa(w.nextDynPrefix)
		w.dynPrefixes[namespaceURI] = prefix
		return prefix
	}
}

func (w *binXMLWriter) prefixForNamespace(namespaceURI string, frame binXMLNamespaceFrame, isElement bool) string {
	if namespaceURI == "" {
		return ""
	}
	if isElement && frame.DefaultURI == namespaceURI {
		return ""
	}
	for prefix, uri := range frame.Prefixes {
		if uri == namespaceURI {
			return prefix
		}
	}
	return w.preferredPrefix(namespaceURI, isElement)
}

func knownLexicalPrefixNamespace(prefix string) (string, bool) {
	switch prefix {
	case "soap", "SOAP-ENV":
		return SOAPNS, true
	case "xmla":
		return XMLANS, true
	case "xsd":
		return "http://www.w3.org/2001/XMLSchema", true
	case "xsi":
		return "http://www.w3.org/2001/XMLSchema-instance", true
	case "sql":
		return binXMLSQLNS, true
	case "EX":
		return binXMLExceptionNS, true
	default:
		return "", false
	}
}

func (w *binXMLWriter) currentNamespaces() binXMLNamespaceFrame {
	if len(w.elementPath) == 0 {
		return binXMLNamespaceFrame{Prefixes: map[string]string{}}
	}
	return w.elementPath[len(w.elementPath)-1].Namespaces
}

func (w *binXMLWriter) closePendingEndAttrs() {
	if len(w.elementPath) == 0 {
		return
	}
	idx := len(w.elementPath) - 1
	if !w.elementPath[idx].PendingEndAttrs {
		return
	}
	w.buf.WriteByte(binXMLEndAttrs)
	w.elementPath[idx].PendingEndAttrs = false
}

func (w *binXMLWriter) popElement() {
	if len(w.elementPath) <= 1 {
		return
	}
	w.elementPath = w.elementPath[:len(w.elementPath)-1]
}

func cloneNamespaceFrame(in binXMLNamespaceFrame) binXMLNamespaceFrame {
	out := binXMLNamespaceFrame{
		DefaultURI: in.DefaultURI,
		Prefixes:   map[string]string{},
	}
	for k, v := range in.Prefixes {
		out.Prefixes[k] = v
	}
	return out
}

func bindNamespace(frame *binXMLNamespaceFrame, prefix string, uri string) {
	if frame == nil || uri == "" {
		return
	}
	if prefix == "" {
		frame.DefaultURI = uri
		return
	}
	frame.Prefixes[prefix] = uri
}

func appendNamespaceDecl(decls []binXMLNamespaceDecl, frame *binXMLNamespaceFrame, prefix string, uri string) []binXMLNamespaceDecl {
	if frame == nil {
		return decls
	}
	if prefix == "" {
		if frame.DefaultURI == uri {
			return decls
		}
		frame.DefaultURI = uri
		return append(decls, binXMLNamespaceDecl{Prefix: "", URI: uri})
	}
	if current, ok := frame.Prefixes[prefix]; ok && current == uri {
		return decls
	}
	frame.Prefixes[prefix] = uri
	return append(decls, binXMLNamespaceDecl{Prefix: prefix, URI: uri})
}

func isXMLNamespaceAttr(attr xml.Attr) bool {
	return attr.Name.Space == "xmlns" || (attr.Name.Space == "" && attr.Name.Local == "xmlns")
}

func namespaceAttrPrefix(attr xml.Attr) string {
	if attr.Name.Space == "xmlns" {
		return attr.Name.Local
	}
	return ""
}

func writeUTF16Text(buf *bytes.Buffer, value string) {
	if isASCIIText(value) {
		writeMB32(buf, len(value))
		buf.Grow(len(value) * 2)
		for i := 0; i < len(value); i++ {
			buf.WriteByte(value[i])
			buf.WriteByte(0)
		}
		return
	}
	unitCount := 0
	for _, r := range value {
		unitCount++
		if r > 0xFFFF {
			unitCount++
		}
	}
	writeMB32(buf, unitCount)
	buf.Grow(unitCount * 2)
	for _, r := range value {
		if r <= 0xFFFF {
			unit := uint16(r)
			buf.WriteByte(byte(unit))
			buf.WriteByte(byte(unit >> 8))
			continue
		}
		hi, lo := utf16.EncodeRune(r)
		buf.WriteByte(byte(hi))
		buf.WriteByte(byte(hi >> 8))
		buf.WriteByte(byte(lo))
		buf.WriteByte(byte(lo >> 8))
	}
}

func isASCIIText(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] >= 0x80 {
			return false
		}
	}
	return true
}

func appendBinXMLText(buf *bytes.Buffer, value string) {
	buf.WriteByte(binXMLSQLNCHAR)
	writeUTF16Text(buf, value)
}

func stripXMLDeclaration(payload []byte) []byte {
	trimmed := bytes.TrimLeft(payload, " \t\r\n")
	if !bytes.HasPrefix(trimmed, []byte("<?xml")) {
		return payload
	}
	end := bytes.Index(trimmed, []byte("?>"))
	if end < 0 {
		return payload
	}
	return bytes.TrimLeft(trimmed[end+2:], " \t\r\n")
}

func (w *binXMLWriter) ensureXMLDecl() {
	if w.declWritten {
		return
	}
	w.writeXMLDecl("UTF-8")
}

func (w *binXMLWriter) writeXMLDecl(encoding string) {
	if w.declWritten {
		return
	}
	w.declWritten = true
	w.buf.WriteByte(binXMLXMLDecl)
	writeUTF16Text(&w.buf, "1.0")
	w.buf.WriteByte(binXMLEncodingTok)
	writeUTF16Text(&w.buf, encoding)
	w.buf.WriteByte(0x00)
}

func writeMB32(buf *bytes.Buffer, value int) {
	uv := uint32(value)
	for {
		b := byte(uv & 0x7F)
		uv >>= 7
		if uv != 0 {
			b |= 0x80
		}
		buf.WriteByte(b)
		if uv == 0 {
			return
		}
	}
}
