package soap

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"
	"unicode/utf16"
)

// DecodeBinaryXMLToText decodes an MS-BINXML document into textual XML.
func DecodeBinaryXMLToText(payload []byte) ([]byte, error) {
	reader := newBinXMLReader(payload)
	if err := reader.readHeader(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteString(xml.Header)
	enc := xml.NewEncoder(&out)
	for !reader.eof() {
		if err := reader.decodeContent(enc); err != nil {
			return nil, err
		}
	}
	if err := enc.Flush(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type binXMLReader struct {
	payload []byte
	offset  int
	names   []string
	qnames  []binXMLQName
}

func newBinXMLReader(payload []byte) *binXMLReader {
	return &binXMLReader{
		payload: payload,
		names:   []string{""},
		qnames:  []binXMLQName{{}},
	}
}

func (r *binXMLReader) readHeader() error {
	if len(r.payload) < 5 {
		return fmt.Errorf("binxml decode: payload too short")
	}
	if r.payload[0] != binXMLSignatureA || r.payload[1] != binXMLSignatureB {
		limit := len(r.payload)
		if limit > 5 {
			limit = 5
		}
		return fmt.Errorf("binxml decode: invalid signature % X", r.payload[:limit])
	}
	version := r.payload[2]
	if version != 0x01 && version != 0x02 {
		return fmt.Errorf("binxml decode: unsupported version %d", version)
	}
	encoding := binary.LittleEndian.Uint16(r.payload[3:5])
	if encoding != binXMLEncodingUTF16LE {
		return fmt.Errorf("binxml decode: unsupported encoding 0x%04X", encoding)
	}
	r.offset = 5
	return nil
}

func (r *binXMLReader) eof() bool {
	if r.offset >= len(r.payload) {
		return true
	}
	for idx := r.offset; idx < len(r.payload); idx++ {
		if r.payload[idx] != 0x00 {
			return false
		}
	}
	return true
}

func (r *binXMLReader) decodeContent(enc *xml.Encoder) error {
	for !r.eof() {
		switch r.peekByte() {
		case binXMLXMLDecl:
			if err := r.readXMLDecl(); err != nil {
				return err
			}
		case binXMLFlushDefinedNames:
			r.flushDefinedNames()
		case binXMLNameDef:
			if _, err := r.readNameDef(); err != nil {
				return err
			}
		case binXMLQNameDef:
			if _, err := r.readQNameDef(); err != nil {
				return err
			}
		case binXMLElement:
			return r.decodeElement(enc)
		default:
			if !r.isAtomicToken(r.peekByte()) {
				return fmt.Errorf("binxml decode: unsupported top-level token 0x%02X at offset %d", r.peekByte(), r.offset)
			}
			text, err := r.readAtomicString()
			if err != nil {
				return err
			}
			if err := enc.EncodeToken(xml.CharData([]byte(text))); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *binXMLReader) decodeElement(enc *xml.Encoder) error {
	if err := r.expectByte(binXMLElement); err != nil {
		return err
	}
	qnameID, err := r.readMB32()
	if err != nil {
		return err
	}
	qname, err := r.lookupQName(qnameID)
	if err != nil {
		return err
	}
	attrs, err := r.decodeAttributes()
	if err != nil {
		return err
	}
	start := xml.StartElement{Name: xml.Name{Space: qname.NamespaceURI, Local: qname.Local}, Attr: attrs}
	if err := enc.EncodeToken(start); err != nil {
		return err
	}
	for !r.eof() {
		switch r.peekByte() {
		case binXMLFlushDefinedNames:
			r.flushDefinedNames()
		case binXMLNameDef:
			if _, err := r.readNameDef(); err != nil {
				return err
			}
		case binXMLQNameDef:
			if _, err := r.readQNameDef(); err != nil {
				return err
			}
		case binXMLElement:
			if err := r.decodeElement(enc); err != nil {
				return err
			}
		case binXMLEndElement:
			r.offset++
			return enc.EncodeToken(xml.EndElement{Name: start.Name})
		default:
			if !r.isAtomicToken(r.peekByte()) {
				return fmt.Errorf("binxml decode: unsupported element token 0x%02X at offset %d", r.peekByte(), r.offset)
			}
			text, err := r.readAtomicString()
			if err != nil {
				return err
			}
			if err := enc.EncodeToken(xml.CharData([]byte(text))); err != nil {
				return err
			}
		}
	}
	return io.ErrUnexpectedEOF
}

func (r *binXMLReader) decodeAttributes() ([]xml.Attr, error) {
	attrs := []xml.Attr{}
	for !r.eof() {
		switch r.peekByte() {
		case binXMLFlushDefinedNames:
			r.flushDefinedNames()
		case binXMLNameDef:
			if _, err := r.readNameDef(); err != nil {
				return nil, err
			}
		case binXMLQNameDef:
			if _, err := r.readQNameDef(); err != nil {
				return nil, err
			}
		case binXMLAttr:
			r.offset++
			qnameID, err := r.readMB32()
			if err != nil {
				return nil, err
			}
			qname, err := r.lookupQName(qnameID)
			if err != nil {
				return nil, err
			}
			value := ""
			if r.isAtomicToken(r.peekByte()) {
				value, err = r.readAtomicString()
				if err != nil {
					return nil, err
				}
			}
			if isNamespaceDeclQName(qname) {
				continue
			}
			attrs = append(attrs, xml.Attr{
				Name:  xml.Name{Space: qname.NamespaceURI, Local: qname.Local},
				Value: value,
			})
		case binXMLEndAttrs:
			r.offset++
			return attrs, nil
		default:
			return attrs, nil
		}
	}
	return attrs, nil
}

func (r *binXMLReader) readNameDef() (int, error) {
	if err := r.expectByte(binXMLNameDef); err != nil {
		return 0, err
	}
	name, err := r.readUTF16Text()
	if err != nil {
		return 0, err
	}
	r.names = append(r.names, name)
	return len(r.names) - 1, nil
}

func (r *binXMLReader) readQNameDef() (int, error) {
	if err := r.expectByte(binXMLQNameDef); err != nil {
		return 0, err
	}
	nsID, err := r.readMB32()
	if err != nil {
		return 0, err
	}
	prefixID, err := r.readMB32()
	if err != nil {
		return 0, err
	}
	localID, err := r.readMB32()
	if err != nil {
		return 0, err
	}
	qname := binXMLQName{
		NamespaceURI: r.lookupName(nsID),
		Prefix:       r.lookupName(prefixID),
		Local:        r.lookupName(localID),
	}
	r.qnames = append(r.qnames, qname)
	return len(r.qnames) - 1, nil
}

func (r *binXMLReader) readAtomicString() (string, error) {
	if r.eof() {
		return "", io.ErrUnexpectedEOF
	}
	token := r.peekByte()
	r.offset++
	switch token {
	case binXMLSQLSmallInt:
		value, err := r.readInt16LE()
		if err != nil {
			return "", err
		}
		return strconv.FormatInt(int64(value), 10), nil
	case binXMLSQLInt:
		value, err := r.readInt32LE()
		if err != nil {
			return "", err
		}
		return strconv.FormatInt(int64(value), 10), nil
	case binXMLSQLReal:
		value, err := r.readFloat32LE()
		if err != nil {
			return "", err
		}
		return strconv.FormatFloat(float64(value), 'g', -1, 32), nil
	case binXMLSQLFloat:
		value, err := r.readFloat64LE()
		if err != nil {
			return "", err
		}
		return strconv.FormatFloat(value, 'g', -1, 64), nil
	case binXMLSQLMoney:
		value, err := r.readInt64LE()
		if err != nil {
			return "", err
		}
		return formatScaledDecimal(value, 4), nil
	case binXMLSQLBit, binXMLXSDBoolean:
		value, err := r.readByteValue()
		if err != nil {
			return "", err
		}
		return strconv.FormatBool(value != 0), nil
	case binXMLSQLTinyInt, binXMLXSDBYTE:
		value, err := r.readByteValue()
		if err != nil {
			return "", err
		}
		return strconv.FormatUint(uint64(value), 10), nil
	case binXMLSQLBigInt:
		value, err := r.readInt64LE()
		if err != nil {
			return "", err
		}
		return strconv.FormatInt(value, 10), nil
	case binXMLSQLUUID:
		value, err := r.readBytes(16)
		if err != nil {
			return "", err
		}
		return formatUUID(value), nil
	case binXMLSQLBinary, binXMLSQLVarBinary, binXMLSQLImage, binXMLXSDBase64:
		value, err := r.readLengthPrefixedBytes()
		if err != nil {
			return "", err
		}
		return base64.StdEncoding.EncodeToString(value), nil
	case binXMLXSDBinHex:
		value, err := r.readLengthPrefixedBytes()
		if err != nil {
			return "", err
		}
		return hex.EncodeToString(value), nil
	case binXMLSQLChar, binXMLSQLVarChar, binXMLSQLText:
		value, err := r.readLengthPrefixedBytes()
		if err != nil {
			return "", err
		}
		return string(value), nil
	case binXMLSQLNCHAR:
		return r.readUTF16Text()
	case binXMLSQLNVARCHAR:
		return r.readUTF16Text()
	case binXMLSQLNText:
		return r.readUTF16Text()
	case binXMLSQLDateTime:
		return r.readSQLDateTime()
	case binXMLSQLSmallDateTime:
		return r.readSQLSmallDateTime()
	case binXMLSQLSmallMoney:
		value, err := r.readInt32LE()
		if err != nil {
			return "", err
		}
		return formatScaledDecimal(int64(value), 4), nil
	case binXMLXSDUnsignedShort:
		value, err := r.readUint16LE()
		if err != nil {
			return "", err
		}
		return strconv.FormatUint(uint64(value), 10), nil
	case binXMLXSDUnsignedInt:
		value, err := r.readUint32LE()
		if err != nil {
			return "", err
		}
		return strconv.FormatUint(uint64(value), 10), nil
	case binXMLXSDUnsignedLong:
		value, err := r.readUint64LE()
		if err != nil {
			return "", err
		}
		return strconv.FormatUint(value, 10), nil
	default:
		return "", fmt.Errorf("binxml decode: unsupported atomic token 0x%02X at offset %d", token, r.offset-1)
	}
}

func (r *binXMLReader) readXMLDecl() error {
	if err := r.expectByte(binXMLXMLDecl); err != nil {
		return err
	}
	if _, err := r.readUTF16Text(); err != nil {
		return err
	}
	if !r.eof() && r.peekByte() == binXMLEncodingTok {
		r.offset++
		if _, err := r.readUTF16Text(); err != nil {
			return err
		}
	}
	if r.eof() {
		return io.ErrUnexpectedEOF
	}
	// standalone flag: 0=unspecified, 1=yes, 2=no
	r.offset++
	return nil
}

func (r *binXMLReader) readUTF16Text() (string, error) {
	unitCount, err := r.readMB32()
	if err != nil {
		return "", err
	}
	if unitCount < 0 {
		return "", fmt.Errorf("binxml decode: negative utf16 length")
	}
	byteLen := unitCount * 2
	if r.offset+byteLen > len(r.payload) {
		return "", io.ErrUnexpectedEOF
	}
	units := make([]uint16, unitCount)
	for idx := 0; idx < unitCount; idx++ {
		units[idx] = binary.LittleEndian.Uint16(r.payload[r.offset+(idx*2) : r.offset+(idx*2)+2])
	}
	r.offset += byteLen
	return string(utf16.Decode(units)), nil
}

func (r *binXMLReader) readMB32() (int, error) {
	value := 0
	shift := 0
	for {
		if r.eof() {
			return 0, io.ErrUnexpectedEOF
		}
		b := int(r.payload[r.offset])
		r.offset++
		value |= (b & 0x7F) << shift
		if (b & 0x80) == 0 {
			return value, nil
		}
		shift += 7
		if shift > 28 {
			return 0, fmt.Errorf("binxml decode: invalid mb32 value")
		}
	}
}

func (r *binXMLReader) flushDefinedNames() {
	r.offset++
	r.names = []string{""}
	r.qnames = []binXMLQName{{}}
}

func (r *binXMLReader) isAtomicToken(token byte) bool {
	switch token {
	case binXMLSQLSmallInt, binXMLSQLInt, binXMLSQLReal, binXMLSQLFloat, binXMLSQLMoney,
		binXMLSQLBit, binXMLSQLTinyInt, binXMLSQLBigInt, binXMLSQLUUID, binXMLSQLBinary,
		binXMLSQLChar, binXMLSQLNCHAR, binXMLSQLVarBinary, binXMLSQLVarChar, binXMLSQLNVARCHAR,
		binXMLSQLDateTime, binXMLSQLSmallDateTime, binXMLSQLSmallMoney, binXMLSQLText,
		binXMLSQLImage, binXMLSQLNText, binXMLXSDBinHex, binXMLXSDBase64, binXMLXSDBoolean,
		binXMLXSDBYTE, binXMLXSDUnsignedShort, binXMLXSDUnsignedInt, binXMLXSDUnsignedLong:
		return true
	default:
		return false
	}
}

func (r *binXMLReader) readByteValue() (byte, error) {
	if r.eof() {
		return 0, io.ErrUnexpectedEOF
	}
	value := r.payload[r.offset]
	r.offset++
	return value, nil
}

func (r *binXMLReader) readBytes(count int) ([]byte, error) {
	if count < 0 {
		return nil, fmt.Errorf("binxml decode: negative byte count")
	}
	if r.offset+count > len(r.payload) {
		return nil, io.ErrUnexpectedEOF
	}
	value := r.payload[r.offset : r.offset+count]
	r.offset += count
	return value, nil
}

func (r *binXMLReader) readLengthPrefixedBytes() ([]byte, error) {
	count, err := r.readMB32()
	if err != nil {
		return nil, err
	}
	return r.readBytes(count)
}

func (r *binXMLReader) readInt16LE() (int16, error) {
	value, err := r.readBytes(2)
	if err != nil {
		return 0, err
	}
	return int16(binary.LittleEndian.Uint16(value)), nil
}

func (r *binXMLReader) readUint16LE() (uint16, error) {
	value, err := r.readBytes(2)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(value), nil
}

func (r *binXMLReader) readInt32LE() (int32, error) {
	value, err := r.readBytes(4)
	if err != nil {
		return 0, err
	}
	return int32(binary.LittleEndian.Uint32(value)), nil
}

func (r *binXMLReader) readUint32LE() (uint32, error) {
	value, err := r.readBytes(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(value), nil
}

func (r *binXMLReader) readInt64LE() (int64, error) {
	value, err := r.readBytes(8)
	if err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(value)), nil
}

func (r *binXMLReader) readUint64LE() (uint64, error) {
	value, err := r.readBytes(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(value), nil
}

func (r *binXMLReader) readFloat32LE() (float32, error) {
	value, err := r.readUint32LE()
	if err != nil {
		return 0, err
	}
	return math.Float32frombits(value), nil
}

func (r *binXMLReader) readFloat64LE() (float64, error) {
	value, err := r.readUint64LE()
	if err != nil {
		return 0, err
	}
	return math.Float64frombits(value), nil
}

func (r *binXMLReader) readSQLDateTime() (string, error) {
	days, err := r.readInt32LE()
	if err != nil {
		return "", err
	}
	ticks, err := r.readInt32LE()
	if err != nil {
		return "", err
	}
	base := time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC)
	value := base.AddDate(0, 0, int(days)).Add(time.Duration(ticks) * time.Second / 300)
	return value.Format("2006-01-02T15:04:05.9999999"), nil
}

func (r *binXMLReader) readSQLSmallDateTime() (string, error) {
	days, err := r.readUint16LE()
	if err != nil {
		return "", err
	}
	minutes, err := r.readUint16LE()
	if err != nil {
		return "", err
	}
	base := time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC)
	value := base.AddDate(0, 0, int(days)).Add(time.Duration(minutes) * time.Minute)
	return value.Format("2006-01-02T15:04:05"), nil
}

func formatScaledDecimal(value int64, scale int) string {
	if scale <= 0 {
		return strconv.FormatInt(value, 10)
	}
	sign := ""
	if value < 0 {
		sign = "-"
		value = -value
	}
	pow := int64(1)
	for idx := 0; idx < scale; idx++ {
		pow *= 10
	}
	whole := value / pow
	fraction := value % pow
	return fmt.Sprintf("%s%d.%0*d", sign, whole, scale, fraction)
}

func formatUUID(raw []byte) string {
	if len(raw) != 16 {
		return ""
	}
	part1 := binary.LittleEndian.Uint32(raw[0:4])
	part2 := binary.LittleEndian.Uint16(raw[4:6])
	part3 := binary.LittleEndian.Uint16(raw[6:8])
	part4 := hex.EncodeToString(raw[8:10])
	part5 := hex.EncodeToString(raw[10:16])
	return fmt.Sprintf("%08x-%04x-%04x-%s-%s", part1, part2, part3, part4, part5)
}

func (r *binXMLReader) lookupQName(id int) (binXMLQName, error) {
	if id <= 0 || id >= len(r.qnames) {
		return binXMLQName{}, fmt.Errorf("binxml decode: unknown qname id %d", id)
	}
	return r.qnames[id], nil
}

func (r *binXMLReader) lookupName(id int) string {
	if id <= 0 || id >= len(r.names) {
		return ""
	}
	return r.names[id]
}

func (r *binXMLReader) expectByte(want byte) error {
	if r.eof() {
		return io.ErrUnexpectedEOF
	}
	got := r.payload[r.offset]
	if got != want {
		return fmt.Errorf("binxml decode: expected 0x%02X at offset %d, got 0x%02X", want, r.offset, got)
	}
	r.offset++
	return nil
}

func (r *binXMLReader) peekByte() byte {
	if r.eof() {
		return 0
	}
	return r.payload[r.offset]
}

func isNamespaceDeclQName(qname binXMLQName) bool {
	return qname.NamespaceURI == "" && qname.Local == "" && (qname.Prefix == "xmlns" || len(qname.Prefix) > len("xmlns:") && qname.Prefix[:len("xmlns:")] == "xmlns:")
}
