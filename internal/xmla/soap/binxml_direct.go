package soap

import (
	"encoding/binary"
	"encoding/xml"
	"io"
	"math"
)

// DirectBinXMLWriter is the low-level response writer for hot XMLA paths.
// It writes response-form MS-BINXML directly, including the XML declaration
// expected by Excel, without routing every node through xml.Token dispatch.
type DirectBinXMLWriter struct {
	w *binXMLWriter
}

// NewDirectBinXMLResponseWriter starts a response-form BINXML document.
func NewDirectBinXMLResponseWriter(out io.Writer) *DirectBinXMLWriter {
	return &DirectBinXMLWriter{w: newBinXMLStreamWriter(out, true)}
}

// NewDirectBinXMLFragmentWriter starts a headerless BINXML fragment writer that
// shares the parent writer's name/qname ids and current namespace frame.
// Fragments are intended for complete response-body child ranges; callers append
// them back to the parent document with WriteRawFragment in sequence.
func NewDirectBinXMLFragmentWriter(out io.Writer, state DirectBinXMLFragmentState) *DirectBinXMLWriter {
	return &DirectBinXMLWriter{w: newBinXMLFragmentStreamWriter(out, state)}
}

// PredefineQName assigns a compact qname id before the hot response body starts.
// Callers should list the most repeated qnames first so small mb32 ids are used
// for high-frequency tags such as Member, UName, Caption, Cell, and Value.
func (d *DirectBinXMLWriter) PredefineQName(ns string, prefix string, local string) error {
	if d == nil || d.w == nil {
		return nil
	}
	_, err := d.w.ensureQName(ns, prefix, local)
	if err != nil {
		return err
	}
	return d.w.flushIfLarge()
}

// StartElement writes a BINXML element start and any attributes.
func (d *DirectBinXMLWriter) StartElement(ns string, local string, attrs ...xml.Attr) error {
	if d == nil || d.w == nil {
		return nil
	}
	if len(attrs) == 0 {
		return d.StartElementNoAttrs(ns, local)
	}
	if len(attrs) == 1 && attrs[0].Name.Space == "" && attrs[0].Name.Local != "xmlns" {
		return d.StartElementAttr(ns, local, attrs[0].Name.Local, attrs[0].Value)
	}
	if err := d.w.writeStartElement(xml.StartElement{Name: xml.Name{Space: ns, Local: local}, Attr: attrs}); err != nil {
		return err
	}
	return d.w.flushIfLarge()
}

// StartElementNoAttrs writes a start element without constructing
// encoding/xml wrapper objects. This is the dominant shape in MDDataSet axes.
func (d *DirectBinXMLWriter) StartElementNoAttrs(ns string, local string) error {
	if d == nil || d.w == nil {
		return nil
	}
	if err := d.w.writeStartElementNoAttrs(ns, local); err != nil {
		return err
	}
	return d.w.flushIfLarge()
}

// StartElementAttr writes a start element with one unqualified attribute.
// The hot Cell/@CellOrdinal and Axis/@name cases use this path.
func (d *DirectBinXMLWriter) StartElementAttr(ns string, local string, attrLocal string, attrValue string) error {
	if d == nil || d.w == nil {
		return nil
	}
	if err := d.w.writeStartElementSingleAttr(ns, local, attrLocal, attrValue); err != nil {
		return err
	}
	return d.w.flushIfLarge()
}

// StartElementUnsignedIntAttr writes a start element with one unqualified
// xsd:unsignedInt attribute. This avoids formatting hot numeric attributes such
// as Cell/@CellOrdinal as UTF-16 text.
func (d *DirectBinXMLWriter) StartElementUnsignedIntAttr(ns string, local string, attrLocal string, attrValue uint32) error {
	if d == nil || d.w == nil {
		return nil
	}
	if err := d.w.writeStartElementSingleUnsignedIntAttr(ns, local, attrLocal, attrValue); err != nil {
		return err
	}
	return d.w.flushIfLarge()
}

// FlushDefinedNames emits MS-BINXML FLUSH-DEFINED-NAME-TOKENS and clears the
// writer's name/qname tables. It is intended for guarded compatibility
// experiments that rebase hot response-body qnames to compact ids.
func (d *DirectBinXMLWriter) FlushDefinedNames() error {
	if d == nil || d.w == nil {
		return nil
	}
	d.w.writeFlushDefinedNames()
	return d.w.flushIfLarge()
}

// FragmentState captures the current qname/name dictionary and namespace frame
// for parallel body-tile writers. It closes any pending attribute list before
// taking the snapshot so a raw child fragment can be appended immediately.
func (d *DirectBinXMLWriter) FragmentState() DirectBinXMLFragmentState {
	if d == nil || d.w == nil {
		return DirectBinXMLFragmentState{}
	}
	d.w.closePendingEndAttrs()
	state := DirectBinXMLFragmentState{
		nameIDs:       make(map[string]int, len(d.w.nameIDs)),
		qnameIDs:      make(map[binXMLQName]int, len(d.w.qnameIDs)),
		namespace:     cloneNamespaceFrame(d.w.currentNamespaces()),
		nextDynPrefix: d.w.nextDynPrefix,
		dynPrefixes:   make(map[string]string, len(d.w.dynPrefixes)),
	}
	for name, id := range d.w.nameIDs {
		state.nameIDs[name] = id
	}
	for qname, id := range d.w.qnameIDs {
		state.qnameIDs[qname] = id
	}
	for ns, prefix := range d.w.dynPrefixes {
		state.dynPrefixes[ns] = prefix
	}
	return state
}

// FlushBuffered writes the current parent buffer without releasing the writer.
// It is used before appending already-encoded ordered body fragments directly to
// the same stream.
func (d *DirectBinXMLWriter) FlushBuffered() error {
	if d == nil || d.w == nil {
		return nil
	}
	d.w.closePendingEndAttrs()
	return d.w.flush()
}

// WriteRawFragment appends a headerless fragment emitted from the same
// FragmentState. The caller is responsible for preserving document order and
// ensuring the fragment contains complete child elements for the current parent.
func (d *DirectBinXMLWriter) WriteRawFragment(fragment []byte) error {
	if d == nil || d.w == nil || len(fragment) == 0 {
		return nil
	}
	if err := d.FlushBuffered(); err != nil {
		return err
	}
	_, d.w.writeErr = d.w.out.Write(fragment)
	return d.w.writeErr
}

// EndElement writes a BINXML element end. The namespace/local values are kept
// at the call site for readability and future validation; BINXML itself only
// needs the end token.
func (d *DirectBinXMLWriter) EndElement(_ string, _ string) error {
	if d == nil || d.w == nil {
		return nil
	}
	d.w.closePendingEndAttrs()
	d.w.buf.WriteByte(binXMLEndElement)
	d.w.popElement()
	return d.w.flushIfLarge()
}

// Text writes SQL-NVARCHAR text. The underlying writer caches repeated encoded
// text fragments, which is important for repeated member captions and unique
// names in PivotTable axes.
func (d *DirectBinXMLWriter) Text(value string) error {
	if d == nil || d.w == nil || value == "" {
		return nil
	}
	d.w.closePendingEndAttrs()
	if err := d.w.writeText(value); err != nil {
		return err
	}
	return d.w.flushIfLarge()
}

// TextUncached writes SQL-NVARCHAR text while bypassing the repeated-fragment
// cache. Use it for high-cardinality leaf member values that are unlikely to
// repeat and would otherwise evict useful parent/member fragments.
func (d *DirectBinXMLWriter) TextUncached(value string) error {
	if d == nil || d.w == nil || value == "" {
		return nil
	}
	d.w.closePendingEndAttrs()
	d.w.writeTextUncached(value)
	return d.w.flushIfLarge()
}

// AtomicInt32 writes a signed SQL INT atom for XMLA member references.
func (d *DirectBinXMLWriter) AtomicInt32(value int32) error {
	return d.writeAtomic4(binXMLSQLInt, uint32(value))
}

// AtomicUnsignedInt writes an xsd:unsignedInt typed atom.
func (d *DirectBinXMLWriter) AtomicUnsignedInt(value uint32) error {
	return d.writeAtomic4(binXMLXSDUnsignedInt, value)
}

// AtomicInt64 writes a SQL BIGINT typed atom.
func (d *DirectBinXMLWriter) AtomicInt64(value int64) error {
	if d == nil || d.w == nil {
		return nil
	}
	d.w.closePendingEndAttrs()
	d.w.buf.WriteByte(binXMLSQLBigInt)
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(value))
	d.w.buf.Write(buf[:])
	return d.w.flushIfLarge()
}

// AtomicFloat64 writes a SQL FLOAT typed atom.
func (d *DirectBinXMLWriter) AtomicFloat64(value float64) error {
	if d == nil || d.w == nil {
		return nil
	}
	d.w.closePendingEndAttrs()
	d.w.buf.WriteByte(binXMLSQLFloat)
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], math.Float64bits(value))
	d.w.buf.Write(buf[:])
	return d.w.flushIfLarge()
}

// AtomicBool writes an xsd:boolean typed atom.
func (d *DirectBinXMLWriter) AtomicBool(value bool) error {
	if d == nil || d.w == nil {
		return nil
	}
	d.w.closePendingEndAttrs()
	d.w.buf.WriteByte(binXMLXSDBoolean)
	if value {
		d.w.buf.WriteByte(0x01)
	} else {
		d.w.buf.WriteByte(0x00)
	}
	return d.w.flushIfLarge()
}

func (d *DirectBinXMLWriter) writeAtomic4(token byte, value uint32) error {
	if d == nil || d.w == nil {
		return nil
	}
	d.w.closePendingEndAttrs()
	d.w.buf.WriteByte(token)
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], value)
	d.w.buf.Write(buf[:])
	return d.w.flushIfLarge()
}

// Flush writes any buffered BINXML bytes to the underlying writer.
func (d *DirectBinXMLWriter) Flush() error {
	if d == nil || d.w == nil {
		return nil
	}
	err := d.w.flush()
	d.w.release()
	d.w = nil
	return err
}
