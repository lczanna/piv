package execute

import (
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

const mdDatasetExceptionNS = "urn:schemas-microsoft-com:xml-analysis:exception"
const xmlSchemaNS = "http://www.w3.org/2001/XMLSchema"
const xmlSchemaInstanceNS = "http://www.w3.org/2001/XMLSchema-instance"

var rowAllHierarchyRE = regexp.MustCompile(`\[\s*([^\]]+)\]\.\[\s*([^\]]+)\]\.\[(?:All|\(All\))\]`)

const fullMDDataSetSchema = `<xsd:schema xmlns:sql="urn:schemas-microsoft-com:xml-sql" targetNamespace="urn:schemas-microsoft-com:xml-analysis:mddataset" elementFormDefault="qualified"><xsd:complexType name="MemberType"><xsd:sequence><xsd:element name="UName" type="xsd:string" minOccurs="0"/><xsd:element name="Caption" type="xsd:string" minOccurs="0"/><xsd:element name="LName" type="xsd:string" minOccurs="0"/><xsd:element name="LNum" type="xsd:unsignedInt" minOccurs="0"/><xsd:element name="DisplayInfo" type="xsd:unsignedInt" minOccurs="0"/><xsd:sequence maxOccurs="unbounded" minOccurs="0"><xsd:any processContents="lax" maxOccurs="unbounded"/></xsd:sequence></xsd:sequence><xsd:attribute name="Hierarchy" type="xsd:string"/></xsd:complexType><xsd:complexType name="PropType"><xsd:sequence><xsd:element name="Default" type="xsd:string" minOccurs="0"/></xsd:sequence><xsd:attribute name="name" type="xsd:string"/></xsd:complexType><xsd:complexType name="TupleType"><xsd:sequence maxOccurs="unbounded"><xsd:element name="Member" type="MemberType" minOccurs="0"/></xsd:sequence></xsd:complexType><xsd:complexType name="MembersType"><xsd:sequence maxOccurs="unbounded"><xsd:element name="Member" type="MemberType" minOccurs="0"/></xsd:sequence><xsd:attribute name="Hierarchy" type="xsd:string"/></xsd:complexType><xsd:complexType name="TuplesType"><xsd:sequence maxOccurs="unbounded"><xsd:element name="Tuple" type="TupleType"/></xsd:sequence></xsd:complexType><xsd:complexType name="CrossProductType"><xsd:sequence><xsd:choice minOccurs="0" maxOccurs="unbounded"><xsd:element name="Members" type="MembersType"/><xsd:element name="Tuples" type="TuplesType"/></xsd:choice></xsd:sequence><xsd:attribute name="Size" type="xsd:unsignedInt"/></xsd:complexType><xsd:complexType name="OlapInfo"><xsd:sequence><xsd:element name="CubeInfo"><xsd:complexType><xsd:sequence><xsd:element name="Cube" minOccurs="0" maxOccurs="unbounded"><xsd:complexType><xsd:sequence><xsd:element name="CubeName" type="xsd:string" minOccurs="0"/></xsd:sequence></xsd:complexType></xsd:element></xsd:sequence></xsd:complexType></xsd:element><xsd:element name="AxesInfo"><xsd:complexType><xsd:sequence><xsd:element name="AxisInfo" minOccurs="0" maxOccurs="unbounded"><xsd:complexType><xsd:sequence><xsd:element name="HierarchyInfo" minOccurs="0" maxOccurs="unbounded"><xsd:complexType><xsd:sequence><xsd:sequence maxOccurs="unbounded"><xsd:element name="UName" type="PropType" minOccurs="0"/><xsd:element name="Caption" type="PropType" minOccurs="0"/><xsd:element name="LName" type="PropType" minOccurs="0"/><xsd:element name="LNum" type="PropType" minOccurs="0"/><xsd:element name="DisplayInfo" type="PropType" minOccurs="0" maxOccurs="unbounded"/><xsd:any namespace="##other" processContents="lax" minOccurs="0" maxOccurs="unbounded"/></xsd:sequence></xsd:sequence><xsd:attribute name="name" type="xsd:string" use="required"/></xsd:complexType></xsd:element></xsd:sequence><xsd:attribute name="name" type="xsd:string"/></xsd:complexType></xsd:element></xsd:sequence></xsd:complexType></xsd:element><xsd:element name="CellInfo"><xsd:complexType><xsd:sequence><xsd:sequence minOccurs="0" maxOccurs="unbounded"><xsd:element name="Value" type="PropType" minOccurs="0"/><xsd:element name="FmtValue" type="PropType" minOccurs="0"/><xsd:element name="FormatString" type="PropType" minOccurs="0"/></xsd:sequence></xsd:sequence></xsd:complexType></xsd:element></xsd:sequence></xsd:complexType><xsd:complexType name="Axes"><xsd:sequence maxOccurs="unbounded"><xsd:element name="Axis"><xsd:complexType><xsd:choice minOccurs="0" maxOccurs="unbounded"><xsd:element name="CrossProduct" type="CrossProductType"/><xsd:element name="Tuples" type="TuplesType"/><xsd:element name="Members" type="MembersType"/></xsd:choice><xsd:attribute name="name" type="xsd:string"/></xsd:complexType></xsd:element></xsd:sequence></xsd:complexType><xsd:complexType name="CellData"><xsd:sequence><xsd:element name="Cell" minOccurs="0" maxOccurs="unbounded"><xsd:complexType><xsd:sequence maxOccurs="unbounded"><xsd:choice minOccurs="0"><xsd:element name="Value" minOccurs="0"/><xsd:element name="FmtValue" type="xsd:string" minOccurs="0"/><xsd:element name="FormatString" type="xsd:string" minOccurs="0"/></xsd:choice></xsd:sequence><xsd:attribute name="CellOrdinal" type="xsd:unsignedInt" use="required"/></xsd:complexType></xsd:element></xsd:sequence></xsd:complexType><xsd:element name="root"><xsd:complexType><xsd:sequence maxOccurs="unbounded"><xsd:any namespace="http://www.w3.org/2001/XMLSchema" processContents="lax" minOccurs="0" maxOccurs="unbounded"/><xsd:element name="OlapInfo" type="OlapInfo" minOccurs="0"/><xsd:element name="Axes" type="Axes" minOccurs="0"/><xsd:element name="CellData" type="CellData" minOccurs="0"/></xsd:sequence></xsd:complexType></xsd:element></xsd:schema>`

// BuildMDDataSet renders a Native MDDataSet response.
func BuildMDDataSet(
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rows []sql.Row,
) ([]byte, error) {
	return BuildMDDataSetWithBackend(plan, translated, cube, query, rows, nil)
}

// BuildMDDataSetWithBackend renders a Native MDDataSet response with optional
// backend support for context-aware aggregation parity.
func BuildMDDataSetWithBackend(
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rows []sql.Row,
	backend sql.Backend,
	renderOverrides ...*renderOptions,
) ([]byte, error) {
	body, err := buildMDDataSetBodyWithSource(plan, translated, cube, query, newRowRenderResultSource(rows), backend, renderOverrides...)
	if err != nil {
		return nil, err
	}
	return soap.BuildEnvelope(body, ""), nil
}

func buildMDDataSetWithPayload(
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	payload any,
	backend sql.Backend,
	renderOverrides ...*renderOptions,
) ([]byte, bool, error) {
	source, ok := newRenderResultSource(payload)
	if !ok {
		return nil, false, nil
	}
	resp, err := buildMDDataSetBodyWithSource(plan, translated, cube, query, source, backend, renderOverrides...)
	if err != nil {
		return nil, true, err
	}
	return soap.BuildEnvelope(resp, ""), true, nil
}

func buildMDDataSetBodyWithPayload(
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	payload any,
	backend sql.Backend,
	renderOverrides ...*renderOptions,
) ([]byte, bool, error) {
	source, ok := newRenderResultSource(payload)
	if !ok {
		return nil, false, nil
	}
	resp, err := buildMDDataSetBodyWithSource(plan, translated, cube, query, source, backend, renderOverrides...)
	return resp, true, err
}

func buildMDDataSetBodyWithSource(
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	source renderResultSource,
	backend sql.Backend,
	renderOverrides ...*renderOptions,
) ([]byte, error) {
	if len(plan.MeasureAliases) == 0 {
		return BuildEmptyMDDataSetBody(), nil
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

	b := borrowStringBuilder()
	defer releaseStringBuilder(b)
	b.Grow(4096 + source.RowCount()*(len(plan.MeasureAliases)*128+128))
	appendMDDataSetRootStart(b)
	if includeMDDataSetSchema() {
		appendMDDataSetSchema(b)
	}
	appendOlapInfoFromLayout(b, cube, dimProps, dimPropAxes, cellProps, layout)
	appendAxesFromLayout(b, layout, dimProps, renderOpts)
	if err := appendCellDataFromLayout(b, layout, cellProps, suppressCells, renderOpts); err != nil {
		return nil, err
	}
	b.WriteString(`</root>`)
	return soap.BuildExecuteResponseBody([]byte(b.String())), nil
}

func writeMDDataSetBodyFromLayout(
	out io.Writer,
	cube *model.CubeConfig,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
	cellProps map[string]struct{},
	layout axisRenderLayout,
	suppressCells bool,
	renderOpts renderOptions,
) error {
	return soap.WriteExecuteResponseBody(out, func(payloadWriter io.Writer) error {
		b := newStreamingXMLWriter(payloadWriter)
		appendMDDataSetRootStart(b)
		if includeMDDataSetSchema() {
			appendMDDataSetSchema(b)
		}
		appendOlapInfoFromLayout(b, cube, dimensionProps, dimensionPropAxes, cellProps, layout)
		appendAxesFromLayout(b, layout, dimensionProps, renderOpts)
		if err := appendCellDataFromLayout(b, layout, cellProps, suppressCells, renderOpts); err != nil {
			return err
		}
		b.WriteString(`</root>`)
		return b.Err()
	})
}

// BuildEmptyMDDataSet builds an empty Native payload.
func BuildEmptyMDDataSet() []byte {
	return soap.BuildEnvelope(BuildEmptyMDDataSetBody(), "")
}

// BuildEmptyMDDataSetBody builds an empty Native XMLA response body.
func BuildEmptyMDDataSetBody() []byte {
	return buildEmptyMDDataSetBody(includeMDDataSetSchema())
}

// BuildEmptyMDDataSetBodyWithoutSchema builds an empty Native XMLA response body
// without the inline MDDataSet schema section.
func BuildEmptyMDDataSetBodyWithoutSchema() []byte {
	return buildEmptyMDDataSetBody(false)
}

func buildEmptyMDDataSetBody(includeSchema bool) []byte {
	b := borrowStringBuilder()
	defer releaseStringBuilder(b)
	b.Grow(1024)
	appendMDDataSetRootStart(b)
	if includeSchema {
		appendMDDataSetSchema(b)
	}
	b.WriteString(`<OlapInfo><CubeInfo><Cube><CubeName></CubeName></Cube></CubeInfo>`)
	b.WriteString(`<AxesInfo><AxisInfo name="SlicerAxis"></AxisInfo></AxesInfo>`)
	b.WriteString(`<CellInfo><Value name="VALUE"/><FmtValue name="FORMATTED_VALUE"/>`)
	b.WriteString(`<FormatString name="FORMAT_STRING"><Default>Standard</Default></FormatString></CellInfo></OlapInfo>`)
	b.WriteString(`<Axes><Axis name="SlicerAxis"><Tuples></Tuples></Axis></Axes>`)
	b.WriteString(`<CellData></CellData>`)
	b.WriteString(`</root>`)
	return soap.BuildExecuteResponseBody([]byte(b.String()))
}

func appendMDDataSetRootStart(b xmlFragmentWriter) {
	b.WriteString(`<root xmlns="`)
	b.WriteString(soap.MDDataSetNS)
	b.WriteString(`" xmlns:EX="`)
	b.WriteString(mdDatasetExceptionNS)
	b.WriteString(`" xmlns:xsd="`)
	b.WriteString(xmlSchemaNS)
	b.WriteString(`" xmlns:xsi="`)
	b.WriteString(xmlSchemaInstanceNS)
	b.WriteString(`">`)
}

// EstimateCellCount returns rows * measure-count, used for future buffer sizing.
func EstimateCellCount(plan LayoutPlan, rowCount int) int {
	if rowCount < 1 || len(plan.MeasureAliases) == 0 {
		return 0
	}
	return rowCount * len(plan.MeasureAliases)
}

func appendMDDataSetSchema(b xmlFragmentWriter) {
	b.WriteString(fullMDDataSetSchema)
}

func includeMDDataSetSchema() bool {
	if envBool("PIV_XMLA_INCLUDE_MDDATASET_SCHEMA", false) {
		return true
	}
	return !envBool("PIV_XMLA_BINXML_OMIT_MDDATASET_SCHEMA", true)
}

func appendOlapInfo(
	b *strings.Builder,
	cube *model.CubeConfig,
	plan LayoutPlan,
	axis1IsMeasuresOnly bool,
	slicerHierarchies []string,
	presenceSlicerMeasure string,
	rowAllHierarchy string,
	hasRowAllHierarchy bool,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
	cellProps map[string]struct{},
) {
	b.WriteString(`<OlapInfo><CubeInfo><Cube><CubeName>`)
	if cube != nil {
		b.WriteString(soap.XMLEscape(cube.Name))
	}
	b.WriteString(`</CubeName></Cube></CubeInfo><AxesInfo>`)

	axis0Hierarchies := []string{"[Measures]"}
	for _, level := range plan.ColumnLevels {
		axis0Hierarchies = append(axis0Hierarchies, hierarchyForLevel(level))
	}
	appendAxisInfo(b, "Axis0", axis0Hierarchies, dimensionProps, dimensionPropAxes)

	if len(plan.RowLevels) > 0 {
		axis1Hierarchies := make([]string, 0, len(plan.RowLevels))
		for _, level := range plan.RowLevels {
			axis1Hierarchies = append(axis1Hierarchies, hierarchyForLevel(level))
		}
		appendAxisInfo(b, "Axis1", axis1Hierarchies, dimensionProps, dimensionPropAxes)
	} else if axis1IsMeasuresOnly {
		appendAxisInfo(b, "Axis1", []string{"[Measures]"}, dimensionProps, dimensionPropAxes)
	} else if hasRowAllHierarchy {
		appendAxisInfo(b, "Axis1", []string{rowAllHierarchy}, dimensionProps, dimensionPropAxes)
	}

	if len(slicerHierarchies) > 0 || strings.TrimSpace(presenceSlicerMeasure) != "" {
		slicerAxisHierarchies := append([]string{}, slicerHierarchies...)
		if strings.TrimSpace(presenceSlicerMeasure) != "" {
			slicerAxisHierarchies = append([]string{"[Measures]"}, slicerAxisHierarchies...)
		}
		appendAxisInfo(b, "SlicerAxis", slicerAxisHierarchies, dimensionProps, dimensionPropAxes)
	}

	b.WriteString(`</AxesInfo><CellInfo>`)
	if _, ok := cellProps["VALUE"]; ok {
		b.WriteString(`<Value name="VALUE"/>`)
	}
	if _, ok := cellProps["FORMATTED_VALUE"]; ok {
		b.WriteString(`<FmtValue name="FORMATTED_VALUE"/>`)
	}
	if _, ok := cellProps["FORMAT_STRING"]; ok {
		b.WriteString(`<FormatString name="FORMAT_STRING"><Default>Standard</Default></FormatString>`)
	}
	b.WriteString(`</CellInfo></OlapInfo>`)
}

func appendAxisInfo(
	b xmlFragmentWriter,
	axisName string,
	hierarchies []string,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
) {
	b.WriteString(`<AxisInfo name="`)
	b.WriteString(soap.XMLEscape(axisName))
	b.WriteString(`">`)
	for _, hierarchy := range uniqueOrdered(hierarchies) {
		b.WriteString(`<HierarchyInfo name="`)
		b.WriteString(soap.XMLEscape(hierarchy))
		b.WriteString(`">`)
		b.WriteString(`<UName name="`)
		b.WriteString(soap.XMLEscape(hierarchy))
		b.WriteString(`.[MEMBER_UNIQUE_NAME]"/>`)
		b.WriteString(`<Caption name="`)
		b.WriteString(soap.XMLEscape(hierarchy))
		b.WriteString(`.[MEMBER_CAPTION]"/>`)
		b.WriteString(`<LName name="`)
		b.WriteString(soap.XMLEscape(hierarchy))
		b.WriteString(`.[LEVEL_UNIQUE_NAME]"/>`)
		b.WriteString(`<LNum name="`)
		b.WriteString(soap.XMLEscape(hierarchy))
		b.WriteString(`.[LEVEL_NUMBER]"/>`)
		b.WriteString(`<DisplayInfo name="`)
		b.WriteString(soap.XMLEscape(hierarchy))
		b.WriteString(`.[DISPLAY_INFO]"/>`)

		if hierarchy != "[Measures]" && shouldEmitDimensionPropsForAxis(axisName, dimensionPropAxes) {
			for _, prop := range dimensionProps {
				propDef := axisInfoDimensionProperty(prop, hierarchy)
				b.WriteString(`<`)
				b.WriteString(propDef.local)
				b.WriteString(` name="`)
				b.WriteString(soap.XMLEscape(propDef.name))
				b.WriteString(`" type="xsd:string"/>`)
			}
		}

		b.WriteString(`</HierarchyInfo>`)
	}
	b.WriteString(`</AxisInfo>`)
}

type axisInfoDimensionPropertyDef struct {
	local string
	name  string
}

func axisInfoDimensionProperty(prop string, hierarchy string) axisInfoDimensionPropertyDef {
	prop = strings.TrimSpace(prop)
	name := hierarchy + ".[" + prop + "]"
	if strings.HasPrefix(prop, "[") {
		name = prop
	}
	return axisInfoDimensionPropertyDef{
		local: xmlRowFieldName(prop, 0),
		name:  name,
	}
}

func shouldEmitDimensionPropsForAxis(axisName string, dimPropAxes map[string]struct{}) bool {
	if len(dimPropAxes) == 0 {
		return true
	}
	_, ok := dimPropAxes[axisName]
	return ok
}

func appendAxes(
	b *strings.Builder,
	_ *model.CubeConfig,
	plan LayoutPlan,
	axis1IsMeasuresOnly bool,
	slicerHierarchies []string,
	presenceSlicerMeasure string,
	rowAllHierarchy string,
	hasRowAllHierarchy bool,
	rows []sql.Row,
) {
	b.WriteString(`<Axes>`)
	b.WriteString(`<Axis name="Axis0"><Tuples>`)
	for i, caption := range plan.MeasureCaptions {
		alias := caption
		if i < len(plan.MeasureAliases) && strings.TrimSpace(alias) == "" {
			alias = plan.MeasureAliases[i]
		}
		b.WriteString(`<Tuple><Member Hierarchy="[Measures]">`)
		b.WriteString(`<UName>[Measures].[`)
		b.WriteString(soap.XMLEscape(alias))
		b.WriteString(`]</UName>`)
		b.WriteString(`<Caption>`)
		b.WriteString(soap.XMLEscape(alias))
		b.WriteString(`</Caption>`)
		b.WriteString(`<LName>[Measures].[MeasuresLevel]</LName><LNum>0</LNum><DisplayInfo>0</DisplayInfo>`)
		b.WriteString(`</Member></Tuple>`)
	}
	b.WriteString(`</Tuples></Axis>`)

	if len(plan.RowDims) > 0 {
		b.WriteString(`<Axis name="Axis1"><Tuples>`)
		for _, row := range rows {
			b.WriteString(`<Tuple>`)
			for i, alias := range plan.RowDims {
				value := stringifyValue(row[alias])
				level := dimensionLevelAt(plan.RowLevels, i)
				hierarchy := hierarchyForLevel(level)
				levelName := level.Level
				if strings.TrimSpace(levelName) == "" {
					levelName = level.Dimension
				}
				b.WriteString(`<Member Hierarchy="`)
				b.WriteString(soap.XMLEscape(hierarchy))
				b.WriteString(`">`)
				b.WriteString(`<UName>`)
				b.WriteString(soap.XMLEscape(hierarchy))
				b.WriteString(`.&amp;[`)
				b.WriteString(soap.XMLEscape(MemberLiteral(value)))
				b.WriteString(`]</UName>`)
				b.WriteString(`<Caption>`)
				b.WriteString(soap.XMLEscape(value))
				b.WriteString(`</Caption>`)
				b.WriteString(`<LName>`)
				b.WriteString(soap.XMLEscape(hierarchy))
				b.WriteString(`.[`)
				b.WriteString(soap.XMLEscape(levelName))
				b.WriteString(`]</LName>`)
				b.WriteString(`<LNum>1</LNum><DisplayInfo>0</DisplayInfo></Member>`)
			}
			b.WriteString(`</Tuple>`)
		}
		b.WriteString(`</Tuples></Axis>`)
	} else if axis1IsMeasuresOnly {
		b.WriteString(`<Axis name="Axis1"><Tuples>`)
		for i, caption := range plan.MeasureCaptions {
			alias := caption
			if i < len(plan.MeasureAliases) && strings.TrimSpace(alias) == "" {
				alias = plan.MeasureAliases[i]
			}
			b.WriteString(`<Tuple><Member Hierarchy="[Measures]">`)
			b.WriteString(`<UName>[Measures].[`)
			b.WriteString(soap.XMLEscape(alias))
			b.WriteString(`]</UName>`)
			b.WriteString(`<Caption>`)
			b.WriteString(soap.XMLEscape(alias))
			b.WriteString(`</Caption>`)
			b.WriteString(`<LName>[Measures].[MeasuresLevel]</LName><LNum>0</LNum><DisplayInfo>0</DisplayInfo>`)
			b.WriteString(`</Member></Tuple>`)
		}
		b.WriteString(`</Tuples></Axis>`)
	} else if hasRowAllHierarchy {
		b.WriteString(`<Axis name="Axis1"><Tuples><Tuple>`)
		b.WriteString(`<Member Hierarchy="`)
		b.WriteString(soap.XMLEscape(rowAllHierarchy))
		b.WriteString(`">`)
		b.WriteString(`<UName>`)
		b.WriteString(soap.XMLEscape(rowAllHierarchy))
		b.WriteString(`.[All]</UName>`)
		b.WriteString(`<Caption>All</Caption>`)
		b.WriteString(`<LName>`)
		b.WriteString(soap.XMLEscape(rowAllHierarchy))
		b.WriteString(`.[(All)]</LName><LNum>0</LNum><DisplayInfo>3</DisplayInfo>`)
		b.WriteString(`</Member></Tuple></Tuples></Axis>`)
	}

	if len(slicerHierarchies) > 0 || strings.TrimSpace(presenceSlicerMeasure) != "" {
		b.WriteString(`<Axis name="SlicerAxis"><Tuples><Tuple>`)
		if strings.TrimSpace(presenceSlicerMeasure) != "" {
			b.WriteString(`<Member Hierarchy="[Measures]">`)
			b.WriteString(`<UName>[Measures].[`)
			b.WriteString(soap.XMLEscape(presenceSlicerMeasure))
			b.WriteString(`]</UName>`)
			b.WriteString(`<Caption>`)
			b.WriteString(soap.XMLEscape(presenceSlicerMeasure))
			b.WriteString(`</Caption>`)
			b.WriteString(`<LName>[Measures].[MeasuresLevel]</LName><LNum>0</LNum><DisplayInfo>0</DisplayInfo>`)
			b.WriteString(`</Member>`)
		}
		for _, hierarchy := range slicerHierarchies {
			b.WriteString(`<Member Hierarchy="`)
			b.WriteString(soap.XMLEscape(hierarchy))
			b.WriteString(`">`)
			b.WriteString(`<UName>`)
			b.WriteString(soap.XMLEscape(hierarchy))
			b.WriteString(`.[All]</UName>`)
			b.WriteString(`<Caption>All</Caption>`)
			b.WriteString(`<LName>`)
			b.WriteString(soap.XMLEscape(hierarchy))
			b.WriteString(`.[(All)]</LName><LNum>0</LNum><DisplayInfo>0</DisplayInfo>`)
			b.WriteString(`</Member>`)
		}
		b.WriteString(`</Tuple></Tuples></Axis>`)
	}

	b.WriteString(`</Axes>`)
}

func appendCellData(
	b *strings.Builder,
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	rows []sql.Row,
	cellProps map[string]struct{},
	suppressCells bool,
) {
	b.WriteString(`<CellData>`)
	if suppressCells {
		b.WriteString(`</CellData>`)
		return
	}

	ordinal := 0
	for _, row := range rows {
		for _, measureAlias := range plan.MeasureAliases {
			value := row[measureAlias]
			if value == nil {
				ordinal++
				continue
			}
			xsdType, valueText := xmlValueTypeAndText(value)
			b.WriteString(`<Cell CellOrdinal="`)
			b.WriteString(strconv.Itoa(ordinal))
			b.WriteString(`">`)

			if _, ok := cellProps["VALUE"]; ok {
				b.WriteString(`<Value xsi:type="`)
				b.WriteString(xsdType)
				b.WriteString(`">`)
				b.WriteString(soap.XMLEscape(valueText))
				b.WriteString(`</Value>`)
			}

			if _, ok := cellProps["FORMATTED_VALUE"]; ok {
				formatted := formattedCellValue(measureAlias, value, translated)
				b.WriteString(`<FmtValue>`)
				b.WriteString(soap.XMLEscape(formatted))
				b.WriteString(`</FmtValue>`)
			}

			b.WriteString(`</Cell>`)
			ordinal++
		}
	}
	b.WriteString(`</CellData>`)
}

func formattedCellValue(alias string, rawValue any, translated *sql.TranslatedQuery) string {
	if translated != nil {
		if fmtAlias := translated.MeasureFormatColumns[alias]; fmtAlias != "" {
			_, valueText := xmlValueTypeAndText(rawValue)
			return valueText
		}
	}
	_, valueText := xmlValueTypeAndText(rawValue)
	return valueText
}

func requestedCellProps(query *mdx.MdxQuery) map[string]struct{} {
	props := map[string]struct{}{
		"VALUE":           {},
		"FORMATTED_VALUE": {},
	}
	if query == nil {
		return props
	}
	if len(query.CellProperties) == 0 {
		return props
	}

	props = map[string]struct{}{}
	for _, prop := range query.CellProperties {
		normalized := normalizeCellProp(prop)
		if normalized == "" {
			continue
		}
		props[normalized] = struct{}{}
	}
	if len(props) == 0 {
		props["VALUE"] = struct{}{}
		props["FORMATTED_VALUE"] = struct{}{}
	}
	return props
}

func normalizeCellProp(prop string) string {
	upper := strings.ToUpper(strings.TrimSpace(prop))
	switch upper {
	case "VALUE":
		return "VALUE"
	case "FORMATTED_VALUE", "FMTVALUE":
		return "FORMATTED_VALUE"
	case "FORMAT_STRING", "FORMATSTRING":
		return "FORMAT_STRING"
	default:
		return upper
	}
}

func requestedDimensionProps(query *mdx.MdxQuery) ([]string, map[string]struct{}) {
	if query == nil || len(query.DimensionProperties) == 0 {
		return nil, map[string]struct{}{}
	}
	props := make([]string, 0, len(query.DimensionProperties))
	seen := map[string]struct{}{}
	for _, prop := range query.DimensionProperties {
		name := strings.ToUpper(strings.TrimSpace(prop))
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		props = append(props, name)
	}
	axes := map[string]struct{}{}
	for axis := range query.DimensionPropertyAxes {
		key := strings.TrimSpace(axis)
		if key == "" {
			continue
		}
		axes[key] = struct{}{}
	}
	return props, axes
}

func detectRowAllHierarchy(query *mdx.MdxQuery, rowAxis axisAnalysis, axis1IsMeasuresOnly bool) (string, bool) {
	if axis1IsMeasuresOnly {
		return "", false
	}
	if rowAxis.hasAllOnly() && strings.TrimSpace(rowAxis.allHierarchy) != "" {
		return rowAxis.allHierarchy, true
	}
	if query == nil || strings.TrimSpace(query.RawRowsExpr) == "" {
		return "", false
	}

	upperRowsExpr := strings.ToUpper(query.RawRowsExpr)
	if strings.Contains(upperRowsExpr, "CROSSJOIN(") || strings.Contains(upperRowsExpr, "DRILLDOWN") {
		return "", false
	}

	matches := rowAllHierarchyRE.FindAllStringSubmatch(query.RawRowsExpr, -1)
	if len(matches) != 1 || len(matches[0]) < 3 {
		return "", false
	}
	dimension := strings.TrimSpace(matches[0][1])
	hierarchy := strings.TrimSpace(matches[0][2])
	if dimension == "" || hierarchy == "" {
		return "", false
	}
	return "[" + dimension + "].[" + hierarchy + "]", true
}

func detectPresenceSlicerMeasure(plan LayoutPlan, translated *sql.TranslatedQuery, measuresOnAxis bool) string {
	if translated == nil || !translated.PresenceMode {
		return ""
	}
	if measuresOnAxis {
		return ""
	}
	if len(plan.MeasureCaptions) > 0 && strings.TrimSpace(plan.MeasureCaptions[0]) != "" {
		return plan.MeasureCaptions[0]
	}
	if len(plan.MeasureAliases) > 0 {
		return plan.MeasureAliases[0]
	}
	return "__PivotExists"
}

func buildSlicerHierarchies(cube *model.CubeConfig, plan LayoutPlan, rowAllHierarchy string) []string {
	if cube == nil {
		return nil
	}

	usedHierarchies := map[string]struct{}{}
	if strings.TrimSpace(rowAllHierarchy) != "" {
		usedHierarchies[rowAllHierarchy] = struct{}{}
	}
	for _, level := range plan.RowLevels {
		name := hierarchyForLevel(level)
		if strings.TrimSpace(name) != "" {
			usedHierarchies[name] = struct{}{}
		}
	}
	for _, level := range plan.ColumnLevels {
		name := hierarchyForLevel(level)
		if strings.TrimSpace(name) != "" {
			usedHierarchies[name] = struct{}{}
		}
	}

	out := []string{}
	for _, dim := range cube.Dimensions {
		if len(dim.Hierarchy) == 0 {
			hierarchy := hierarchyUniqueName(dim.Name, "")
			if _, onAxis := usedHierarchies[hierarchy]; onAxis {
				continue
			}
			out = append(out, hierarchy)
			continue
		}
		for _, level := range dim.Hierarchy {
			hierarchy := hierarchyUniqueName(dim.Name, level.Name)
			if _, onAxis := usedHierarchies[hierarchy]; onAxis {
				continue
			}
			out = append(out, hierarchy)
		}
	}
	return uniqueOrdered(out)
}

func hierarchyUniqueName(dimension string, level string) string {
	dimension = strings.TrimSpace(dimension)
	level = strings.TrimSpace(level)
	if dimension == "" && level == "" {
		return ""
	}
	if level == "" {
		return "[" + dimension + "]"
	}
	return "[" + dimension + "].[" + level + "]"
}

func hierarchyForLevel(level sql.DimensionLevel) string {
	dimension := strings.TrimSpace(level.Dimension)
	name := strings.TrimSpace(level.Level)
	if dimension == "" && name == "" {
		return ""
	}
	if dimension == "" {
		return "[" + name + "]"
	}
	if name == "" || strings.EqualFold(name, dimension) {
		return "[" + dimension + "]"
	}
	return hierarchyUniqueName(dimension, name)
}

func dimensionLevelAt(levels []sql.DimensionLevel, idx int) sql.DimensionLevel {
	if idx >= 0 && idx < len(levels) {
		return levels[idx]
	}
	return sql.DimensionLevel{}
}

type axisAnalysis struct {
	hasMeasures        bool
	hasAllMember       bool
	hasNonAllDimMember bool
	hasDrill           bool
	allHierarchy       string
}

func (a axisAnalysis) hasAllOnly() bool {
	return a.hasAllMember && !a.hasNonAllDimMember && !a.hasDrill
}

func axisExpression(query *mdx.MdxQuery, rows bool) *mdx.AxisExpression {
	if query == nil {
		return nil
	}
	if rows {
		return query.Rows
	}
	return query.Columns
}

func analyzeAxisExpression(axis *mdx.AxisExpression) axisAnalysis {
	var analysis axisAnalysis
	if axis == nil {
		return analysis
	}
	visitAxisNode(axis.Expression, &analysis)
	return analysis
}

func visitAxisNode(expr any, analysis *axisAnalysis) {
	if analysis == nil || expr == nil {
		return
	}

	switch v := expr.(type) {
	case mdx.DrillDownMember:
		analysis.hasDrill = true
		visitAxisNode(v.BaseSet, analysis)
		if v.ExpandSet != nil {
			visitAxisNode(v.ExpandSet, analysis)
		}
	case *mdx.DrillDownMember:
		if v == nil {
			return
		}
		analysis.hasDrill = true
		visitAxisNode(v.BaseSet, analysis)
		if v.ExpandSet != nil {
			visitAxisNode(v.ExpandSet, analysis)
		}
	case mdx.DrillDownLevel:
		analysis.hasDrill = true
		visitAxisNode(v.BaseSet, analysis)
	case *mdx.DrillDownLevel:
		if v == nil {
			return
		}
		analysis.hasDrill = true
		visitAxisNode(v.BaseSet, analysis)
	case mdx.Hierarchize:
		visitAxisNode(v.InnerSet, analysis)
	case *mdx.Hierarchize:
		if v != nil {
			visitAxisNode(v.InnerSet, analysis)
		}
	case mdx.SetExpression:
		for _, item := range v.Items {
			visitAxisNode(item, analysis)
		}
	case *mdx.SetExpression:
		if v == nil {
			return
		}
		for _, item := range v.Items {
			visitAxisNode(item, analysis)
		}
	case mdx.CrossJoin:
		for _, setExpr := range v.Sets {
			visitAxisNode(setExpr, analysis)
		}
	case *mdx.CrossJoin:
		if v == nil {
			return
		}
		for _, setExpr := range v.Sets {
			visitAxisNode(setExpr, analysis)
		}
	case mdx.MeasureRef, *mdx.MeasureRef:
		analysis.hasMeasures = true
	case mdx.MembersFunction:
		analyzeMemberRef(v.MemberRef, analysis)
	case *mdx.MembersFunction:
		if v != nil {
			analyzeMemberRef(v.MemberRef, analysis)
		}
	case mdx.ChildrenFunction:
		ref := v.MemberRef
		if ref.Dimension == "Measures" {
			analysis.hasMeasures = true
			return
		}
		analysis.hasNonAllDimMember = true
	case *mdx.ChildrenFunction:
		if v == nil {
			return
		}
		ref := v.MemberRef
		if ref.Dimension == "Measures" {
			analysis.hasMeasures = true
			return
		}
		analysis.hasNonAllDimMember = true
	case mdx.MemberRef:
		analyzeMemberRef(v, analysis)
	case *mdx.MemberRef:
		if v != nil {
			analyzeMemberRef(*v, analysis)
		}
	}
}

func analyzeMemberRef(ref mdx.MemberRef, analysis *axisAnalysis) {
	if analysis == nil {
		return
	}
	dimension := strings.TrimSpace(ref.Dimension)
	if dimension == "" {
		return
	}
	if dimension == "Measures" {
		analysis.hasMeasures = true
		return
	}

	level := strings.TrimSpace(ref.Level)
	member := strings.TrimSpace(ref.Member)
	if level == "All" || level == "(All)" || member == "All" || member == "(All)" {
		analysis.hasAllMember = true
		if analysis.allHierarchy == "" {
			hierarchy := strings.TrimSpace(ref.Hierarchy)
			if hierarchy == "" {
				hierarchy = level
			}
			if hierarchy != "" && hierarchy != "All" && hierarchy != "(All)" {
				analysis.allHierarchy = "[" + dimension + "].[" + hierarchy + "]"
			}
		}
		return
	}
	analysis.hasNonAllDimMember = true
}

func shouldSuppressCellData(plan LayoutPlan, translated *sql.TranslatedQuery, rowAxis axisAnalysis) bool {
	if translated == nil || !translated.PresenceMode {
		return false
	}
	if len(plan.RowLevels) > 0 {
		return false
	}
	return rowAxis.hasDrill
}

func xmlValueTypeAndText(value any) (string, string) {
	switch v := value.(type) {
	case int, int8, int16, int32, int64:
		return "xsd:double", stringifyValue(value)
	case uint, uint8, uint16, uint32, uint64:
		return "xsd:double", stringifyValue(value)
	case float32, float64:
		switch v := value.(type) {
		case float32:
			return "xsd:double", formatXMLFloat(float64(v))
		case float64:
			return "xsd:double", formatXMLFloat(v)
		}
		return "xsd:double", stringifyValue(value)
	case string:
		trimmed := strings.TrimSpace(v)
		if token, ok := normalizeSpecialFloatToken(v); ok {
			return "xsd:double", token
		}
		if trimmed != "" {
			if parsed, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
				return "xsd:double", trimmed
			}
		}
		return "xsd:string", v
	case []byte:
		text := string(v)
		if token, ok := normalizeSpecialFloatToken(text); ok {
			return "xsd:double", token
		}
		trimmed := strings.TrimSpace(text)
		if trimmed != "" {
			if parsed, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
				return "xsd:double", trimmed
			}
		}
		return "xsd:string", text
	case bool:
		return "xsd:boolean", strings.ToLower(stringifyValue(value))
	default:
		text := stringifyValue(value)
		if token, ok := normalizeSpecialFloatToken(text); ok {
			return "xsd:double", token
		}
		trimmed := strings.TrimSpace(text)
		if trimmed != "" {
			if parsed, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
				return "xsd:double", trimmed
			}
		}
		return "xsd:string", text
	}
}

func formatXMLFloat(value float64) string {
	if math.IsNaN(value) {
		return "nan"
	}
	if math.IsInf(value, 1) {
		return "inf"
	}
	if math.IsInf(value, -1) {
		return "-inf"
	}
	abs := math.Abs(value)
	format := byte('f')
	// Align with Python's float text thresholds: fixed form for normal ranges,
	// scientific notation for very small/very large magnitudes.
	if abs != 0 && (abs >= 1e16 || abs < 1e-4) {
		format = 'g'
	}
	text := strconv.FormatFloat(value, format, -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return text
}

func normalizeSpecialFloatToken(text string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "nan", "+nan", "-nan":
		return "nan", true
	case "inf", "+inf", "infinity", "+infinity":
		return "inf", true
	case "-inf", "-infinity":
		return "-inf", true
	default:
		return "", false
	}
}
