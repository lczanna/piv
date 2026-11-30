package execute

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

var (
	mdDataSetSchemaTokensOnce sync.Once
	mdDataSetSchemaTokens     []xml.Token
	mdDataSetSchemaTokensErr  error
)

const (
	binarySOAPPrefix        = "SOAP-ENV"
	binarySOAPEncodingStyle = "http://schemas.xmlsoap.org/soap/encoding/"
	emptyExecuteRootNS      = "urn:schemas-microsoft-com:xml-analysis:empty"
)

func buildMDDataSetBinaryEnvelopeWithPayload(
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	payload any,
	backend sql.Backend,
	sessionID string,
	renderOverrides ...*renderOptions,
) ([]byte, bool, error) {
	source, ok := newRenderResultSource(payload)
	if !ok {
		return nil, false, nil
	}
	resp, err := buildMDDataSetBinaryEnvelopeWithSource(plan, translated, cube, query, source, backend, sessionID, renderOverrides...)
	return resp, true, err
}

func buildMDDataSetBinaryEnvelopeWithSource(
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	source renderResultSource,
	backend sql.Backend,
	sessionID string,
	renderOverrides ...*renderOptions,
) ([]byte, error) {
	if len(plan.MeasureAliases) == 0 {
		return soap.EncodeXMLTokenStreamToBinary(func(emit func(xml.Token) error) error {
			return emitEmptyMDDataSetEnvelopeTokens(emit, sessionID)
		})
	}
	if source == nil {
		source = newRowRenderResultSource(nil)
	}
	renderOpts := resolveRenderOptions(renderOverrides)

	rowAxis := analyzeAxisExpression(axisExpression(query, true))
	suppressCells := shouldSuppressCellData(plan, translated, rowAxis)
	cellProps := requestedCellProps(query)
	dimProps, dimPropAxes := requestedDimensionProps(query)
	layout := buildAxisRenderLayoutWithSource(plan, translated, cube, query, source, backend, renderOpts)
	if err := renderOpts.checkCancelled(); err != nil {
		return nil, err
	}
	layout = compactLayoutMemberUniqueNames(layout, sessionID)

	return soap.EncodeXMLTokenStreamToBinary(func(emit func(xml.Token) error) error {
		return emitMDDataSetEnvelopeTokens(emit, sessionID, cube, dimProps, dimPropAxes, cellProps, layout, suppressCells, renderOpts)
	})
}

func emitMDDataSetEnvelopeTokens(
	emit func(xml.Token) error,
	sessionID string,
	cube *model.CubeConfig,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
	cellProps map[string]struct{},
	layout axisRenderLayout,
	suppressCells bool,
	renderOpts renderOptions,
) error {
	if err := emitStartElement(emit, soap.SOAPNS, "Envelope", binarySOAPEnvelopeAttrs()...); err != nil {
		return err
	}
	if err := emitBinaryExecuteSessionHeader(emit, sessionID); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.SOAPNS, "Body"); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.XMLANS, "ExecuteResponse", xmlNSAttr("", soap.XMLANS)); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.XMLANS, "return"); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "root", mdDataSetRootNamespaceAttrs()...); err != nil {
		return err
	}
	if includeMDDataSetSchema() {
		if err := emitMDDataSetSchemaTokens(emit); err != nil {
			return err
		}
	}
	dimensionProps = filteredBinaryDimensionProps(dimensionProps)
	if err := emitOlapInfoTokens(emit, cube, dimensionProps, dimensionPropAxes, cellProps, layout); err != nil {
		return err
	}
	if err := emitAxesTokens(emit, layout, dimensionProps); err != nil {
		return err
	}
	if err := emitCellDataTokens(emit, layout, cellProps, suppressCells, renderOpts); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.MDDataSetNS, "root"); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.XMLANS, "return"); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.XMLANS, "ExecuteResponse"); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.SOAPNS, "Body"); err != nil {
		return err
	}
	return emitEndElement(emit, soap.SOAPNS, "Envelope")
}

func emitEmptyMDDataSetEnvelopeTokens(emit func(xml.Token) error, sessionID string) error {
	if err := emitStartElement(emit, soap.SOAPNS, "Envelope", binarySOAPEnvelopeAttrs()...); err != nil {
		return err
	}
	if err := emitBinaryExecuteSessionHeader(emit, sessionID); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.SOAPNS, "Body"); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.XMLANS, "ExecuteResponse", xmlNSAttr("", soap.XMLANS)); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.XMLANS, "return"); err != nil {
		return err
	}
	if err := emitStartElement(emit, emptyExecuteRootNS, "root", xmlNSAttr("", emptyExecuteRootNS)); err != nil {
		return err
	}
	if err := emitEndElement(emit, emptyExecuteRootNS, "root"); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.XMLANS, "return"); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.XMLANS, "ExecuteResponse"); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.SOAPNS, "Body"); err != nil {
		return err
	}
	return emitEndElement(emit, soap.SOAPNS, "Envelope")
}

func emitMDDataSetSchemaTokens(emit func(xml.Token) error) error {
	mdDataSetSchemaTokensOnce.Do(func() {
		wrapped := `<wrap xmlns:xsd="` + xmlSchemaNS + `">` + fullMDDataSetSchema + `</wrap>`
		decoder := xml.NewDecoder(bytes.NewBufferString(wrapped))
		skipDepth := 0
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				mdDataSetSchemaTokensErr = fmt.Errorf("parse mddataset schema tokens: %w", err)
				return
			}
			switch tok := token.(type) {
			case xml.StartElement:
				if skipDepth == 0 && tok.Name.Local == "wrap" {
					skipDepth = 1
					continue
				}
				if skipDepth > 0 {
					skipDepth++
				}
				mdDataSetSchemaTokens = append(mdDataSetSchemaTokens, tok)
			case xml.EndElement:
				if skipDepth == 1 && tok.Name.Local == "wrap" {
					skipDepth = 0
					continue
				}
				if skipDepth > 0 {
					skipDepth--
				}
				mdDataSetSchemaTokens = append(mdDataSetSchemaTokens, tok)
			case xml.CharData:
				if skipDepth > 0 {
					mdDataSetSchemaTokens = append(mdDataSetSchemaTokens, xml.CharData(append([]byte(nil), tok...)))
				}
			}
		}
	})
	if mdDataSetSchemaTokensErr != nil {
		return mdDataSetSchemaTokensErr
	}
	for _, token := range mdDataSetSchemaTokens {
		if err := emit(token); err != nil {
			return err
		}
	}
	return nil
}

func emitOlapInfoTokens(
	emit func(xml.Token) error,
	cube *model.CubeConfig,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
	cellProps map[string]struct{},
	layout axisRenderLayout,
) error {
	if err := emitStartElement(emit, soap.MDDataSetNS, "OlapInfo"); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "CubeInfo"); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "Cube"); err != nil {
		return err
	}
	if err := emitSimpleElement(emit, soap.MDDataSetNS, "CubeName", func() string {
		if cube == nil {
			return ""
		}
		return cube.Name
	}()); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.MDDataSetNS, "Cube"); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.MDDataSetNS, "CubeInfo"); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "AxesInfo"); err != nil {
		return err
	}
	if err := emitAxisInfoTokens(emit, "Axis0", layout.Axis0Hierarchies, dimensionProps, dimensionPropAxes); err != nil {
		return err
	}
	if len(layout.Axis1Tuples) > 0 {
		if err := emitAxisInfoTokens(emit, "Axis1", layout.Axis1Hierarchies, dimensionProps, dimensionPropAxes); err != nil {
			return err
		}
	}
	if len(layout.SlicerMembers) > 0 {
		if err := emitAxisInfoTokens(emit, "SlicerAxis", layout.SlicerHierarchies, dimensionProps, dimensionPropAxes); err != nil {
			return err
		}
	}
	if err := emitEndElement(emit, soap.MDDataSetNS, "AxesInfo"); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "CellInfo"); err != nil {
		return err
	}
	if _, ok := cellProps["VALUE"]; ok {
		if err := emitStartElement(emit, soap.MDDataSetNS, "Value", xmlAttr("", "name", "VALUE")); err != nil {
			return err
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "Value"); err != nil {
			return err
		}
	}
	if _, ok := cellProps["FORMATTED_VALUE"]; ok {
		if err := emitStartElement(emit, soap.MDDataSetNS, "FmtValue", xmlAttr("", "name", "FORMATTED_VALUE")); err != nil {
			return err
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "FmtValue"); err != nil {
			return err
		}
	}
	if _, ok := cellProps["FORMAT_STRING"]; ok {
		if err := emitStartElement(emit, soap.MDDataSetNS, "FormatString", xmlAttr("", "name", "FORMAT_STRING")); err != nil {
			return err
		}
		if err := emitSimpleElement(emit, soap.MDDataSetNS, "Default", "Standard"); err != nil {
			return err
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "FormatString"); err != nil {
			return err
		}
	}
	if err := emitEndElement(emit, soap.MDDataSetNS, "CellInfo"); err != nil {
		return err
	}
	return emitEndElement(emit, soap.MDDataSetNS, "OlapInfo")
}

func emitAxisInfoTokens(
	emit func(xml.Token) error,
	axisName string,
	hierarchies []string,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
) error {
	if err := emitStartElement(emit, soap.MDDataSetNS, "AxisInfo", xmlAttr("", "name", axisName)); err != nil {
		return err
	}
	for _, hierarchy := range uniqueOrdered(hierarchies) {
		if err := emitStartElement(emit, soap.MDDataSetNS, "HierarchyInfo", xmlAttr("", "name", hierarchy)); err != nil {
			return err
		}
		props := []struct {
			local string
			name  string
		}{
			{"UName", hierarchy + ".[MEMBER_UNIQUE_NAME]"},
			{"Caption", hierarchy + ".[MEMBER_CAPTION]"},
			{"LName", hierarchy + ".[LEVEL_UNIQUE_NAME]"},
			{"LNum", hierarchy + ".[LEVEL_NUMBER]"},
			{"DisplayInfo", hierarchy + ".[DISPLAY_INFO]"},
		}
		for _, prop := range props {
			if err := emitStartElement(emit, soap.MDDataSetNS, prop.local, xmlAttr("", "name", prop.name)); err != nil {
				return err
			}
			if err := emitEndElement(emit, soap.MDDataSetNS, prop.local); err != nil {
				return err
			}
		}
		if hierarchy != "[Measures]" && shouldEmitDimensionPropsForAxis(axisName, dimensionPropAxes) {
			for _, prop := range dimensionProps {
				propDef := axisInfoDimensionProperty(prop, hierarchy)
				if err := emitStartElement(emit, soap.MDDataSetNS, propDef.local, xmlAttr("", "name", propDef.name), xmlAttr("", "type", "xsd:string")); err != nil {
					return err
				}
				if err := emitEndElement(emit, soap.MDDataSetNS, propDef.local); err != nil {
					return err
				}
			}
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "HierarchyInfo"); err != nil {
			return err
		}
	}
	return emitEndElement(emit, soap.MDDataSetNS, "AxisInfo")
}

func emitAxesTokens(emit func(xml.Token) error, layout axisRenderLayout, dimensionProps []string) error {
	if err := emitStartElement(emit, soap.MDDataSetNS, "Axes"); err != nil {
		return err
	}
	if err := emitAxisTokens(emit, "Axis0", layout.Axis0Tuples, dimensionProps); err != nil {
		return err
	}
	if len(layout.Axis1Tuples) > 0 {
		if err := emitAxisTokens(emit, "Axis1", layout.Axis1Tuples, dimensionProps); err != nil {
			return err
		}
	}
	if len(layout.SlicerMembers) > 0 {
		if err := emitStartElement(emit, soap.MDDataSetNS, "Axis", xmlAttr("", "name", "SlicerAxis")); err != nil {
			return err
		}
		if err := emitStartElement(emit, soap.MDDataSetNS, "Tuples"); err != nil {
			return err
		}
		if err := emitStartElement(emit, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		for _, member := range layout.SlicerMembers {
			if err := emitMemberTokens(emit, member, nil); err != nil {
				return err
			}
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "Tuples"); err != nil {
			return err
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "Axis"); err != nil {
			return err
		}
	}
	return emitEndElement(emit, soap.MDDataSetNS, "Axes")
}

func emitAxisTokens(emit func(xml.Token) error, axisName string, tuples []axisRenderTuple, dimensionProps []string) error {
	if shouldEmitMembersAxis(tuples) {
		return emitAxisMembersTokens(emit, axisName, tuples, dimensionProps)
	}
	return emitAxisTuplesTokens(emit, axisName, tuples, dimensionProps)
}

func shouldEmitMembersAxis(tuples []axisRenderTuple) bool {
	if !envBool("PIV_XMLA_BINXML_MEMBERS_AXIS", false) || len(tuples) == 0 {
		return false
	}
	hierarchy := ""
	for _, tuple := range tuples {
		if len(tuple.Members) != 1 {
			return false
		}
		memberHierarchy := strings.TrimSpace(tuple.Members[0].Hierarchy)
		if memberHierarchy == "" {
			return false
		}
		if hierarchy == "" {
			hierarchy = memberHierarchy
			continue
		}
		if hierarchy != memberHierarchy {
			return false
		}
	}
	return true
}

func filteredBinaryDimensionProps(dimensionProps []string) []string {
	if len(dimensionProps) == 0 {
		return dimensionProps
	}
	omitRaw := strings.TrimSpace(os.Getenv("PIV_XMLA_BINXML_OMIT_DIMENSION_PROPS"))
	if omitRaw == "" {
		omitRaw = "PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME"
	}
	omitAll := false
	omit := map[string]struct{}{}
	for _, item := range strings.FieldsFunc(omitRaw, func(r rune) bool {
		return r == ',' || r == ';' || r == '|' || r == ' '
	}) {
		item = strings.ToUpper(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		switch item {
		case "1", "TRUE", "YES", "ON", "ALL", "*":
			omitAll = true
		case "0", "FALSE", "NO", "OFF", "NONE":
			return dimensionProps
		default:
			omit[item] = struct{}{}
		}
	}
	if !omitAll && len(omit) == 0 {
		return dimensionProps
	}
	filtered := make([]string, 0, len(dimensionProps))
	for _, prop := range dimensionProps {
		if omitAll {
			continue
		}
		if _, skip := omit[strings.ToUpper(strings.TrimSpace(prop))]; skip {
			continue
		}
		filtered = append(filtered, prop)
	}
	return filtered
}

func emitAxisMembersTokens(emit func(xml.Token) error, axisName string, tuples []axisRenderTuple, dimensionProps []string) error {
	hierarchy := strings.TrimSpace(tuples[0].Members[0].Hierarchy)
	if err := emitStartElement(emit, soap.MDDataSetNS, "Axis", xmlAttr("", "name", axisName)); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "Members", xmlAttr("", "Hierarchy", hierarchy)); err != nil {
		return err
	}
	for _, tuple := range tuples {
		if err := emitMemberTokens(emit, tuple.Members[0], dimensionProps, false); err != nil {
			return err
		}
	}
	if err := emitEndElement(emit, soap.MDDataSetNS, "Members"); err != nil {
		return err
	}
	return emitEndElement(emit, soap.MDDataSetNS, "Axis")
}

func emitAxisTuplesTokens(emit func(xml.Token) error, axisName string, tuples []axisRenderTuple, dimensionProps []string) error {
	if err := emitStartElement(emit, soap.MDDataSetNS, "Axis", xmlAttr("", "name", axisName)); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "Tuples"); err != nil {
		return err
	}
	for _, tuple := range tuples {
		if err := emitStartElement(emit, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		for _, member := range tuple.Members {
			if err := emitMemberTokens(emit, member, dimensionProps, true); err != nil {
				return err
			}
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
	}
	if err := emitEndElement(emit, soap.MDDataSetNS, "Tuples"); err != nil {
		return err
	}
	return emitEndElement(emit, soap.MDDataSetNS, "Axis")
}

func emitMemberTokens(emit func(xml.Token) error, member axisRenderMember, dimensionProps []string, includeHierarchyAttr ...bool) error {
	includeHierarchy := true
	if len(includeHierarchyAttr) > 0 {
		includeHierarchy = includeHierarchyAttr[0]
	}
	if envBool("PIV_XMLA_BINXML_OMIT_MEMBER_HIERARCHY_ATTR", true) {
		includeHierarchy = false
	}
	attrs := []xml.Attr(nil)
	if includeHierarchy {
		attrs = append(attrs, xmlAttr("", "Hierarchy", member.Hierarchy))
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "Member", attrs...); err != nil {
		return err
	}
	if err := emitSimpleElement(emit, soap.MDDataSetNS, "UName", member.UName); err != nil {
		return err
	}
	if err := emitSimpleElement(emit, soap.MDDataSetNS, "Caption", member.Caption); err != nil {
		return err
	}
	if !envBool("PIV_XMLA_BINXML_OMIT_MEMBER_LNAME", true) {
		if err := emitSimpleElement(emit, soap.MDDataSetNS, "LName", member.LName); err != nil {
			return err
		}
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "LNum"); err != nil {
		return err
	}
	if err := emit(soap.AtomicUnsignedInt(uint32(member.LNum))); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.MDDataSetNS, "LNum"); err != nil {
		return err
	}
	if member.DisplayInfo != 0 || !envBool("PIV_XMLA_BINXML_OMIT_ZERO_DISPLAY_INFO", false) {
		if err := emitStartElement(emit, soap.MDDataSetNS, "DisplayInfo"); err != nil {
			return err
		}
		if err := emit(soap.AtomicUnsignedInt(uint32(member.DisplayInfo))); err != nil {
			return err
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "DisplayInfo"); err != nil {
			return err
		}
	}
	if !member.IsMeasure {
		for _, prop := range dimensionProps {
			switch prop {
			case "PARENT_UNIQUE_NAME":
				if member.LNum > 0 {
					if err := emitSimpleElement(emit, soap.MDDataSetNS, "PARENT_UNIQUE_NAME", member.Hierarchy+".[All]"); err != nil {
						return err
					}
				}
			case "HIERARCHY_UNIQUE_NAME":
				if err := emitSimpleElement(emit, soap.MDDataSetNS, "HIERARCHY_UNIQUE_NAME", member.Hierarchy); err != nil {
					return err
				}
			case "MEMBER_UNIQUE_NAME":
				if err := emitSimpleElement(emit, soap.MDDataSetNS, "MEMBER_UNIQUE_NAME", member.UName); err != nil {
					return err
				}
			case "MEMBER_CAPTION":
				if err := emitSimpleElement(emit, soap.MDDataSetNS, "MEMBER_CAPTION", member.Caption); err != nil {
					return err
				}
			case "MEMBER_TYPE":
				memberType := "1"
				if member.LNum == 0 {
					memberType = "2"
				}
				if err := emitStartElement(emit, soap.MDDataSetNS, "MEMBER_TYPE"); err != nil {
					return err
				}
				if err := emit(soap.AtomicUnsignedInt(uint32(parseMemberType(memberType)))); err != nil {
					return err
				}
				if err := emitEndElement(emit, soap.MDDataSetNS, "MEMBER_TYPE"); err != nil {
					return err
				}
			}
		}
	}
	return emitEndElement(emit, soap.MDDataSetNS, "Member")
}

func parseMemberType(text string) uint32 {
	if text == "2" {
		return 2
	}
	return 1
}

func emitCellDataTokens(emit func(xml.Token) error, layout axisRenderLayout, cellProps map[string]struct{}, suppressCells bool, renderOpts renderOptions) error {
	if err := emitStartElement(emit, soap.MDDataSetNS, "CellData"); err != nil {
		return err
	}
	if suppressCells {
		return emitEndElement(emit, soap.MDDataSetNS, "CellData")
	}
	_, valueRequested := cellProps["VALUE"]
	_, formattedRequested := cellProps["FORMATTED_VALUE"]
	for ordinal, value := range layout.CellValues {
		if ordinal%1024 == 0 {
			if err := renderOpts.checkCancelled(); err != nil {
				return err
			}
		}
		if err := emitCellValueTokensWithRequests(emit, ordinal, value, valueRequested, formattedRequested); err != nil {
			return err
		}
	}
	return emitEndElement(emit, soap.MDDataSetNS, "CellData")
}

func emitCellValueTokens(emit func(xml.Token) error, ordinal int, value any, cellProps map[string]struct{}) error {
	_, valueRequested := cellProps["VALUE"]
	_, formattedRequested := cellProps["FORMATTED_VALUE"]
	return emitCellValueTokensWithRequests(emit, ordinal, value, valueRequested, formattedRequested)
}

func emitCellValueTokensWithRequests(emit func(xml.Token) error, ordinal int, value any, valueRequested bool, formattedRequested bool) error {
	if value == nil {
		return nil
	}
	xsdType, valueText := xmlValueTypeAndText(value)
	if err := emitStartElement(emit, soap.MDDataSetNS, "Cell", xmlAttr("", "CellOrdinal", strconv.Itoa(ordinal))); err != nil {
		return err
	}
	if valueRequested {
		attrs := []xml.Attr(nil)
		if !envBool("PIV_XMLA_BINXML_OMIT_VALUE_XSI_TYPE", true) {
			attrs = append(attrs, xmlAttr(xmlSchemaInstanceNS, "type", xsdType))
		}
		if err := emitStartElement(emit, soap.MDDataSetNS, "Value", attrs...); err != nil {
			return err
		}
		if atom, ok, err := soap.AtomicTypedText(xsdType, valueText); err != nil {
			return err
		} else if ok {
			if err := emit(atom); err != nil {
				return err
			}
		} else if err := emitText(emit, valueText); err != nil {
			return err
		}
		if err := emitEndElement(emit, soap.MDDataSetNS, "Value"); err != nil {
			return err
		}
	}
	if formattedRequested {
		if err := emitSimpleElement(emit, soap.MDDataSetNS, "FmtValue", valueText); err != nil {
			return err
		}
	}
	return emitEndElement(emit, soap.MDDataSetNS, "Cell")
}

func emitStartElement(emit func(xml.Token) error, ns string, local string, attrs ...xml.Attr) error {
	return emit(xml.StartElement{Name: xml.Name{Space: ns, Local: local}, Attr: attrs})
}

func emitEndElement(emit func(xml.Token) error, ns string, local string) error {
	return emit(xml.EndElement{Name: xml.Name{Space: ns, Local: local}})
}

func emitSimpleElement(emit func(xml.Token) error, ns string, local string, text string, attrs ...xml.Attr) error {
	if err := emitStartElement(emit, ns, local, attrs...); err != nil {
		return err
	}
	if text != "" {
		if err := emitText(emit, text); err != nil {
			return err
		}
	}
	return emitEndElement(emit, ns, local)
}

func emitText(emit func(xml.Token) error, text string) error {
	return emit(xml.CharData([]byte(text)))
}

func emitBinaryExecuteSessionHeader(emit func(xml.Token) error, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	if err := emitStartElement(emit, soap.SOAPNS, "Header"); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.XMLANS, "Session", xmlAttr("", "SessionId", sessionID), xmlNSAttr("", soap.XMLANS)); err != nil {
		return err
	}
	if err := emitEndElement(emit, soap.XMLANS, "Session"); err != nil {
		return err
	}
	return emitEndElement(emit, soap.SOAPNS, "Header")
}

func xmlAttr(ns string, local string, value string) xml.Attr {
	return xml.Attr{Name: xml.Name{Space: ns, Local: local}, Value: value}
}

func xmlNSAttr(prefix string, value string) xml.Attr {
	if prefix == "" {
		return xml.Attr{Name: xml.Name{Local: "xmlns"}, Value: value}
	}
	return xml.Attr{Name: xml.Name{Space: "xmlns", Local: prefix}, Value: value}
}

func mdDataSetRootNamespaceAttrs() []xml.Attr {
	return []xml.Attr{
		xmlNSAttr("", soap.MDDataSetNS),
		xmlNSAttr("EX", mdDatasetExceptionNS),
		xmlNSAttr("xsd", xmlSchemaNS),
		xmlNSAttr("xsi", xmlSchemaInstanceNS),
	}
}

func binarySOAPEnvelopeAttrs() []xml.Attr {
	return []xml.Attr{
		xmlNSAttr(binarySOAPPrefix, soap.SOAPNS),
		xmlAttr(soap.SOAPNS, "encodingStyle", binarySOAPEncodingStyle),
	}
}
