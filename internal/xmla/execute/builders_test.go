package execute

import (
	"encoding/xml"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"piv/internal/datalimit"
	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

func TestMemberLiteralEscapesBracket(t *testing.T) {
	got := MemberLiteral("A]B")
	if got != "A]]B" {
		t.Fatalf("unexpected escaped literal: %s", got)
	}
}

func TestBuildLayoutPlanUsesDisplayNames(t *testing.T) {
	translated := &sql.TranslatedQuery{
		Measures: []string{"m1", "m1", "m2"},
		MeasureDisplayNames: map[string]string{
			"m1": "Revenue",
			"m2": "Units",
		},
	}
	plan := BuildLayoutPlan(translated)
	if len(plan.MeasureAliases) != 2 {
		t.Fatalf("expected deduped aliases, got %d", len(plan.MeasureAliases))
	}
	if plan.MeasureCaptions[0] != "Revenue" || plan.MeasureCaptions[1] != "Units" {
		t.Fatalf("unexpected measure captions: %#v", plan.MeasureCaptions)
	}
}

func TestBuildTabularRowset(t *testing.T) {
	rows := []sql.Row{
		{"region": "APAC", "sales": 10},
	}
	xmlBytes, err := BuildTabularRowset(nil, rows)
	if err != nil {
		t.Fatalf("BuildTabularRowset error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, "<ExecuteResponse ") || !strings.Contains(xml, "<region>APAC</region>") {
		t.Fatalf("unexpected tabular xml: %s", xml)
	}
}

func TestBuildTabularRowsetUsesMeasureLogicalName(t *testing.T) {
	rows := []sql.Row{
		{"Row_Count": 20},
	}
	translated := &sql.TranslatedQuery{
		Measures: []string{"Row_Count"},
		MeasureDisplayNames: map[string]string{
			"Row_Count": "Row Count",
		},
	}
	xmlBytes, err := BuildTabularRowset(translated, rows)
	if err != nil {
		t.Fatalf("BuildTabularRowset error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, `sql:field="[Measures].[Row Count]"`) {
		t.Fatalf("expected sql:field for measure caption, got: %s", xml)
	}
	if !strings.Contains(xml, `<_Measures___Row_Count_>20</_Measures___Row_Count_>`) {
		t.Fatalf("expected sanitized row element for measure unique name, got: %s", xml)
	}
}

func TestRenderTabularRowsetFromLayoutMatchesFlattenedMeasuresAxis(t *testing.T) {
	layout := axisRenderLayout{
		Axis0Tuples: []axisRenderTuple{
			{Members: []axisRenderMember{{UName: "[Measures].[Sales]"}}},
			{Members: []axisRenderMember{{UName: "[Measures].[Cost]"}}},
		},
		Axis1Tuples: []axisRenderTuple{
			{Members: []axisRenderMember{{Hierarchy: "[Measures]", Caption: "Sales"}}},
			{Members: []axisRenderMember{{Hierarchy: "[Measures]", Caption: "Cost"}}},
		},
		CellValues: []any{10, 20, 30, 40},
	}
	columns, rows := flattenTabularFromLayout(layout)
	want, err := renderTabularRowset(columns, rows)
	if err != nil {
		t.Fatalf("renderTabularRowset error: %v", err)
	}
	got, err := renderTabularRowsetFromLayout(layout)
	if err != nil {
		t.Fatalf("renderTabularRowsetFromLayout error: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("layout render mismatch for measures axis")
	}
}

func TestRenderTabularRowsetFromLayoutMatchesFlattenedGeneralAxis(t *testing.T) {
	layout := axisRenderLayout{
		Axis0Tuples: []axisRenderTuple{
			{Members: []axisRenderMember{{UName: "[Measures].[Row Count]"}}},
		},
		Axis1Tuples: []axisRenderTuple{
			{Members: []axisRenderMember{{Hierarchy: "[Chicago Crimes].[Arrest]", LNum: 0, LName: "[Chicago Crimes].[Arrest].[Arrest]"}}},
			{Members: []axisRenderMember{{Hierarchy: "[Chicago Crimes].[Arrest]", LNum: 1, LName: "[Chicago Crimes].[Arrest].[Arrest]"}}},
		},
		CellValues: []any{1, 2},
	}
	columns, rows := flattenTabularFromLayout(layout)
	want, err := renderTabularRowset(columns, rows)
	if err != nil {
		t.Fatalf("renderTabularRowset error: %v", err)
	}
	got, err := renderTabularRowsetFromLayout(layout)
	if err != nil {
		t.Fatalf("renderTabularRowsetFromLayout error: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("layout render mismatch for general axis")
	}
}

func TestBuildMDDataSet(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Revenue"},
	}
	rows := []sql.Row{
		{"m1": 12},
		{"m1": 13},
	}
	xmlBytes, err := BuildMDDataSet(plan, nil, nil, nil, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, "<Axis name=\"Axis0\">") || !strings.Contains(xml, "<Value xsi:type=\"xsd:double\">12</Value>") || !strings.Contains(xml, "<FmtValue>12</FmtValue>") {
		t.Fatalf("unexpected native xml: %s", xml)
	}
}

func TestAppendAxisInfoSanitizesBracketedDimensionPropertyElements(t *testing.T) {
	props := []string{
		"PARENT_UNIQUE_NAME",
		"[Case Number].[Case Number]KEY0",
		"[Case Number].[Case Number]NAME",
		"[Case Number].[Case Number]MEMBER_VALUE",
	}
	var b strings.Builder
	appendAxisInfo(&b, "Axis0", []string{"[Case Number].[Case Number]"}, props, map[string]struct{}{"Axis0": {}})

	xmlText := `<root xmlns="` + soap.MDDataSetNS + `">` + b.String() + `</root>`
	decoder := xml.NewDecoder(strings.NewReader(xmlText))
	for {
		_, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("axis info must be valid XML: %v\n%s", err, xmlText)
		}
	}
	if strings.Contains(xmlText, "<[") {
		t.Fatalf("expected bracketed MDX property names to be sanitized as XML element names: %s", xmlText)
	}
	for _, want := range []string{
		`name="[Case Number].[Case Number]KEY0"`,
		`name="[Case Number].[Case Number]NAME"`,
		`name="[Case Number].[Case Number]MEMBER_VALUE"`,
	} {
		if !strings.Contains(xmlText, want) {
			t.Fatalf("expected requested property name attribute %s in %s", want, xmlText)
		}
	}
	if _, err := soap.EncodeTextXMLResponseToBinary([]byte(xmlText)); err != nil {
		t.Fatalf("axis info should remain BINXML-convertible: %v\n%s", err, xmlText)
	}
}

func TestBuildMDDataSetWithPayloadMatchesRowSource(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"Sales"},
		MeasureCaptions: []string{"Sales"},
		ColumnDims:      []string{"Product_Product"},
		ColumnLevels: []sql.DimensionLevel{
			{Dimension: "Product", Level: "Product"},
		},
		RowDims: []string{"Country_Country"},
		RowLevels: []sql.DimensionLevel{
			{Dimension: "Country", Level: "Country"},
		},
	}
	rows := []sql.Row{
		{"Country_Country": "US", "Product_Product": "A", "Sales": 10},
		{"Country_Country": "CA", "Product_Product": "B", "Sales": 20},
	}
	payload := map[string][]any{
		"Country_Country": {"US", "CA"},
		"Product_Product": {"A", "B"},
		"Sales":           {10, 20},
	}

	want, err := BuildMDDataSet(plan, nil, nil, nil, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	got, handled, err := buildMDDataSetWithPayload(plan, nil, nil, nil, payload, nil)
	if err != nil {
		t.Fatalf("buildMDDataSetWithPayload error: %v", err)
	}
	if !handled {
		t.Fatalf("expected columnar payload to be handled")
	}
	if string(got) != string(want) {
		t.Fatalf("unexpected columnar native xml:\n got: %s\nwant: %s", string(got), string(want))
	}
}
func TestBuildEmptyMDDataSetMatchesPythonShape(t *testing.T) {
	xml := string(BuildEmptyMDDataSet())
	if strings.Contains(xml, "<xsd:schema") {
		t.Fatalf("expected schema-free empty response by default: %s", xml)
	}
	if !strings.Contains(xml, `<AxisInfo name="SlicerAxis">`) {
		t.Fatalf("expected slicer axis info in empty response: %s", xml)
	}
	if !strings.Contains(xml, `<Axis name="SlicerAxis"><Tuples></Tuples></Axis>`) {
		t.Fatalf("expected empty slicer axis tuple block: %s", xml)
	}
	if !strings.Contains(xml, `<FormatString name="FORMAT_STRING"><Default>Standard</Default></FormatString>`) {
		t.Fatalf("expected default format-string metadata in empty response: %s", xml)
	}
}

func TestBuildEmptyMDDataSetCanIncludeSchemaWhenRequested(t *testing.T) {
	t.Setenv("PIV_XMLA_INCLUDE_MDDATASET_SCHEMA", "1")

	xml := string(BuildEmptyMDDataSet())
	if !strings.Contains(xml, "<xsd:schema") {
		t.Fatalf("expected full MDDataSet schema when explicitly requested: %s", xml)
	}
}

func TestBuildMDDataSetSkipsNilCellsAndKeepsSparseOrdinals(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"Sales"},
		MeasureCaptions: []string{"Sales"},
		ColumnDims:      []string{"Product_Product"},
		ColumnLevels: []sql.DimensionLevel{
			{Dimension: "Product", Level: "Product"},
		},
		RowDims: []string{"Country_Country"},
		RowLevels: []sql.DimensionLevel{
			{Dimension: "Country", Level: "Country"},
		},
	}
	rows := []sql.Row{
		{"Country_Country": "US", "Product_Product": "A", "Sales": 10},
		{"Country_Country": "CA", "Product_Product": "B", "Sales": 20},
	}
	xmlBytes, err := BuildMDDataSet(plan, nil, nil, nil, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if strings.Contains(xml, `<Value xsi:type="xsd:string"></Value>`) {
		t.Fatalf("unexpected blank placeholder cell values in sparse payload: %s", xml)
	}

	re := regexp.MustCompile(`CellOrdinal="(\d+)"`)
	matches := re.FindAllStringSubmatch(xml, -1)
	if len(matches) != 2 {
		t.Fatalf("expected two emitted non-nil cells, got %d: %s", len(matches), xml)
	}

	maxOrdinal := -1
	for _, match := range matches {
		ordinal, convErr := strconv.Atoi(match[1])
		if convErr != nil {
			t.Fatalf("invalid CellOrdinal %q: %v", match[1], convErr)
		}
		if ordinal > maxOrdinal {
			maxOrdinal = ordinal
		}
	}
	if maxOrdinal < len(matches) {
		t.Fatalf("expected sparse (non-renumbered) ordinals for omitted nil cells, ordinals=%v", matches)
	}
}

func TestXMLValueTypeAndTextFormatsFloatLikePython(t *testing.T) {
	cases := []struct {
		value float64
		want  string
	}{
		{value: 7699201.0, want: "7699201.0"},
		{value: 1148547.3899999997, want: "1148547.3899999997"},
		{value: 16893702.26, want: "16893702.26"},
		{value: 5.617910868926712e+68, want: "5.617910868926712e+68"},
	}
	for _, tc := range cases {
		xsdType, text := xmlValueTypeAndText(tc.value)
		if xsdType != "xsd:double" {
			t.Fatalf("unexpected xsd type for %v: %s", tc.value, xsdType)
		}
		if text != tc.want {
			t.Fatalf("unexpected float text for %v: got %s want %s", tc.value, text, tc.want)
		}
	}
}

func TestStringifyValueFormatsFloatLikePython(t *testing.T) {
	cases := []struct {
		value float64
		want  string
	}{
		{value: 482.0, want: "482.0"},
		{value: 1148547.3899999997, want: "1148547.3899999997"},
		{value: 5.617910868926712e+68, want: "5.617910868926712e+68"},
	}
	for _, tc := range cases {
		if got := stringifyValue(tc.value); got != tc.want {
			t.Fatalf("unexpected stringifyValue text for %v: got %s want %s", tc.value, got, tc.want)
		}
	}
}

func TestStringifyValueFormatsSpecialFloats(t *testing.T) {
	cases := []struct {
		name  string
		value float64
		want  string
	}{
		{name: "nan", value: math.NaN(), want: "nan"},
		{name: "pos_inf", value: math.Inf(1), want: "inf"},
		{name: "neg_inf", value: math.Inf(-1), want: "-inf"},
	}
	for _, tc := range cases {
		if got := stringifyValue(tc.value); got != tc.want {
			t.Fatalf("%s: unexpected special float text: got %s want %s", tc.name, got, tc.want)
		}
	}
}

func TestXMLValueTypeAndTextTreatsSpecialFloatStringsAsDouble(t *testing.T) {
	cases := []struct {
		value string
		want  string
	}{
		{value: "inf", want: "inf"},
		{value: "+Inf", want: "inf"},
		{value: "-Infinity", want: "-inf"},
		{value: "NaN", want: "nan"},
	}
	for _, tc := range cases {
		xsdType, text := xmlValueTypeAndText(tc.value)
		if xsdType != "xsd:double" {
			t.Fatalf("expected xsd:double for %q, got %s", tc.value, xsdType)
		}
		if text != tc.want {
			t.Fatalf("unexpected normalized float token for %q: got %s want %s", tc.value, text, tc.want)
		}
	}
}

func TestStringifyValueFormatsTimeWithoutTimezone(t *testing.T) {
	ts := time.Date(2013, time.November, 1, 0, 0, 0, 0, time.FixedZone("JST", 9*60*60))
	if got := stringifyValue(ts); got != "2013-11-01 00:00:00" {
		t.Fatalf("unexpected time stringify: %s", got)
	}
}

func TestApplyRowAxisDisplayInfoUsesPrefixCounts(t *testing.T) {
	rowDims := []dimDef{
		{Dimension: "D0", Level: "L0"},
		{Dimension: "D1", Level: "L1"},
		{Dimension: "D2", Level: "L2"},
	}
	leafKeys := [][]string{
		{"A", "X", "M1"},
		{"A", "X", "M2"},
		{"A", "Y", "M1"},
		{"B", "Z", "M1"},
	}
	tuples := []axisRenderTuple{
		{
			Members: []axisRenderMember{
				makeDimensionRenderMember(rowDims[0], "A", 0),
				makeDimensionRenderMember(rowDims[1], "X", 0),
				makeDimensionRenderMember(rowDims[2], tupleNilSentinel, 0),
			},
			DimValues: []string{"A", "X", tupleNilSentinel},
		},
		{
			Members: []axisRenderMember{
				makeDimensionRenderMember(rowDims[0], tupleNilSentinel, 0),
				makeDimensionRenderMember(rowDims[1], tupleNilSentinel, 0),
				makeDimensionRenderMember(rowDims[2], tupleNilSentinel, 0),
			},
			DimValues: []string{tupleNilSentinel, tupleNilSentinel, tupleNilSentinel},
		},
		{
			Members: []axisRenderMember{
				makeDimensionRenderMember(rowDims[0], "B", 0),
				makeDimensionRenderMember(rowDims[1], "Z", 0),
				makeDimensionRenderMember(rowDims[2], "M1", 0),
			},
			DimValues: []string{"B", "Z", "M1"},
		},
	}
	applyRowAxisDisplayInfo(tuples, rowDims, leafKeys)

	gotTuple0 := []int{tuples[0].Members[0].DisplayInfo, tuples[0].Members[1].DisplayInfo, tuples[0].Members[2].DisplayInfo}
	if gotTuple0[0] != 3 || gotTuple0[1] != 2 || gotTuple0[2] != 0 {
		t.Fatalf("unexpected prefix display info for tuple0: %v", gotTuple0)
	}
	gotTuple1 := []int{tuples[1].Members[0].DisplayInfo, tuples[1].Members[1].DisplayInfo, tuples[1].Members[2].DisplayInfo}
	if gotTuple1[0] != 4 || gotTuple1[1] != 0 || gotTuple1[2] != 0 {
		t.Fatalf("unexpected all display info for tuple1: %v", gotTuple1)
	}
	gotTuple2 := []int{tuples[2].Members[0].DisplayInfo, tuples[2].Members[1].DisplayInfo, tuples[2].Members[2].DisplayInfo}
	if gotTuple2[0] != 1 || gotTuple2[1] != 1 || gotTuple2[2] != 0 {
		t.Fatalf("unexpected prefix display info for tuple2: %v", gotTuple2)
	}
}

func TestMakeCrossJoinRenderTupleAxis0AllDisplayInfoIsZero(t *testing.T) {
	dims := []dimDef{
		{Dimension: "D0", Level: "L0"},
		{Dimension: "D1", Level: "L1"},
	}
	tuple := makeCrossJoinRenderTuple(
		dims,
		[]axisComponentType{axisComponentDimension, axisComponentMeasure, axisComponentDimension},
		[]string{tupleNilSentinel, "M1", tupleNilSentinel},
		[]int{4, 12},
		map[string]string{"M1": "Measure 1"},
		true,
	)
	if len(tuple.Members) != 3 {
		t.Fatalf("expected 3 tuple members, got %d", len(tuple.Members))
	}
	if tuple.Members[0].DisplayInfo != 0 || tuple.Members[2].DisplayInfo != 0 {
		t.Fatalf("expected axis0 [All] display info to be zero, got %d and %d", tuple.Members[0].DisplayInfo, tuple.Members[2].DisplayInfo)
	}
}

func TestBuildAxisTuplesAxis0MeasureCrossjoinDrillAddsAllTuple(t *testing.T) {
	plan := simpleAxisPlan{
		Dims: []dimDef{
			{Dimension: "financials", Level: "Discounts", Alias: "financials_Discounts"},
		},
		HasMeasures: true,
		DrillLevels: []mdx.DrillDownLevel{{}},
	}
	rows := []map[string]string{
		{"financials_Discounts": "482.0"},
		{"financials_Discounts": "765.0"},
	}
	tuples, _ := buildAxisTuples(
		plan,
		nil,
		rows,
		[]string{"CIMSum_of_Gross_Sales"},
		map[string]string{"CIMSum_of_Gross_Sales": "CIMSum of Gross Sales"},
		true,
	)
	if len(tuples) == 0 {
		t.Fatalf("expected axis0 tuples")
	}
	if len(tuples[0].DimValues) == 0 || tuples[0].DimValues[0] != tupleNilSentinel {
		t.Fatalf("expected leading [All] tuple for axis0 measure crossjoin drilldown, got: %#v", tuples[0].DimValues)
	}
}

func TestBuildAxisTuplesAxis0AscendantsPrependsAllTuple(t *testing.T) {
	plan := simpleAxisPlan{
		Dims: []dimDef{
			{Dimension: "countries", Level: "Country", Alias: "countries_Country"},
		},
		Ascendants: true,
	}
	rows := []map[string]string{
		{"countries_Country": "Germany"},
		{"countries_Country": "Mexico"},
	}
	tuples, _ := buildAxisTuples(
		plan,
		nil,
		rows,
		nil,
		nil,
		true,
	)
	if len(tuples) != 3 {
		t.Fatalf("expected [All] + two members, got %d", len(tuples))
	}
	if tuples[0].DimValues[0] != tupleNilSentinel {
		t.Fatalf("expected first ascendants tuple to be [All], got %#v", tuples[0].DimValues)
	}
}

func TestFilteredMembersForAscendantsParsesSetMembers(t *testing.T) {
	query := &mdx.MdxQuery{
		RawStatement: "WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([countries].[Country].currentmember.children).count' Set FilteredMembers As '{[countries].[Country].&[Germany],[countries].[Country].&[Mexico]}' SELECT {[Measures].cChildren} ON ROWS, Hierarchize(Generate(FilteredMembers, Ascendants([countries].[Country].currentmember))) ON COLUMNS FROM [Model]",
	}
	members := filteredMembersForAscendants(query, dimDef{Dimension: "countries", Level: "Country"})
	if len(members) != 2 || members[0] != "Germany" || members[1] != "Mexico" {
		t.Fatalf("unexpected parsed filtered members: %#v", members)
	}
}

func TestFilteredMembersForAscendantsParsesAllMember(t *testing.T) {
	query := &mdx.MdxQuery{
		RawStatement: "WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([Product].[Product Category].currentmember.children).count' Set FilteredMembers As '{[Product].[Product Category].[All]}' SELECT {[Measures].cChildren} ON ROWS, Hierarchize(Generate(FilteredMembers, Ascendants([Product].[Product Category].currentmember))) ON COLUMNS FROM [Model]",
	}
	members := filteredMembersForAscendants(query, dimDef{Dimension: "Product", Level: "Product Category"})
	if len(members) != 1 || members[0] != tupleNilSentinel {
		t.Fatalf("unexpected parsed filtered members for [All]: %#v", members)
	}
}

func TestEvaluateCellValueCChildrenConcreteMemberReturnsZeroWithoutMatches(t *testing.T) {
	translated := &sql.TranslatedQuery{
		MeasureDefinitions: map[string]sql.MeasureDefinition{
			"cChildren": {Agg: "cchildren", Column: "Date"},
		},
	}
	value := evaluateCellValue(
		translated,
		"cChildren",
		nil,
		[]string{"2013-11-01T00:00:00"},
		nil,
		nil,
		nil,
		[]string{"financials_Date"},
	)
	if value != 0 {
		t.Fatalf("expected cchildren concrete member value 0, got %#v", value)
	}
}

func TestEvaluateCellValueCountZeroReturnsNil(t *testing.T) {
	translated := &sql.TranslatedQuery{
		MeasureDefinitions: map[string]sql.MeasureDefinition{
			"countBand": {Agg: "count", Column: "Discount Band"},
		},
	}
	value := evaluateCellValue(
		translated,
		"countBand",
		[]string{"Canada"},
		[]string{"18.41"},
		[]sql.Row{{"countBand": int64(0)}},
		[]map[string]string{{"financials_Country": "Canada", "financials_Discounts": "18.41"}},
		[]string{"financials_Country"},
		[]string{"financials_Discounts"},
	)
	if value != nil {
		t.Fatalf("expected zero count aggregate to be nil for sparse emission parity, got %#v", value)
	}
}

func TestEvaluateCellValueCountZeroAllLevelRemainsZero(t *testing.T) {
	translated := &sql.TranslatedQuery{
		MeasureDefinitions: map[string]sql.MeasureDefinition{
			"countBand": {Agg: "count", Column: "Discount Band"},
		},
	}
	value := evaluateCellValue(
		translated,
		"countBand",
		[]string{tupleNilSentinel},
		[]string{tupleNilSentinel},
		[]sql.Row{{"countBand": int64(0)}},
		[]map[string]string{{"financials_Country": tupleNilSentinel, "financials_Discounts": tupleNilSentinel}},
		[]string{"financials_Country"},
		[]string{"financials_Discounts"},
	)
	if value != int64(0) {
		t.Fatalf("expected all-level zero count aggregate to remain 0, got %#v", value)
	}
}

func TestBuildMDDataSetIncludesSlicerAxisAndOlapInfo(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Row Count"},
	}
	rows := []sql.Row{{"m1": 20}}
	cube := &model.CubeConfig{
		Name: "Sales",
		Dimensions: []model.DimensionConfig{
			{Name: "Geography", Hierarchy: []model.LevelConfig{{Name: "Country", Column: "country"}}},
		},
	}
	query := &mdx.MdxQuery{
		CellProperties: []string{"VALUE", "FORMATTED_VALUE", "FORMAT_STRING"},
	}
	xmlBytes, err := BuildMDDataSet(plan, nil, cube, query, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, "<OlapInfo>") {
		t.Fatalf("expected OlapInfo section: %s", xml)
	}
	if !strings.Contains(xml, "<Axis name=\"SlicerAxis\">") {
		t.Fatalf("expected slicer axis section: %s", xml)
	}
	if !strings.Contains(xml, "[Geography].[Country].[All]") {
		t.Fatalf("expected slicer all-member unique name: %s", xml)
	}
	if !strings.Contains(xml, `<FormatString name="FORMAT_STRING"><Default>Standard</Default></FormatString>`) {
		t.Fatalf("expected format string cell prop: %s", xml)
	}
}

func TestBuildMDDataSetRowsAllMemberAxis(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Row Count"},
	}
	rows := []sql.Row{{"m1": 20}}
	cube := &model.CubeConfig{
		Name: "Sample Sales",
		Dimensions: []model.DimensionConfig{
			{Name: "Sample Sales", Hierarchy: []model.LevelConfig{{Name: "product_category", Column: "product_category"}, {Name: "country", Column: "country"}}},
		},
	}
	query := &mdx.MdxQuery{
		RawRowsExpr: "NON EMPTY Hierarchize(AddCalculatedMembers({[Sample Sales].[product_category].[All]}))",
	}
	xmlBytes, err := BuildMDDataSet(plan, nil, cube, query, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, `<Axis name="Axis1">`) {
		t.Fatalf("expected Axis1 for explicit [All] row member: %s", xml)
	}
	if !strings.Contains(xml, `[Sample Sales].[product_category].[All]`) {
		t.Fatalf("expected Axis1 [All] tuple for product_category: %s", xml)
	}
	start := strings.Index(xml, `<Axis name="SlicerAxis">`)
	end := strings.Index(xml[start:], `</Axis>`)
	if start == -1 || end == -1 {
		t.Fatalf("expected slicer axis section: %s", xml)
	}
	slicer := xml[start : start+end]
	if strings.Contains(slicer, `[Sample Sales].[product_category]`) {
		t.Fatalf("did not expect product_category in slicer axis when used on Axis1: %s", slicer)
	}
	if !strings.Contains(xml, `[Sample Sales].[country].[All]`) {
		t.Fatalf("expected remaining hierarchies on slicer axis: %s", xml)
	}
}

func TestBuildMDDataSetPresenceModeHidesInternalMeasureFromSlicer(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"__PivotExists"},
		MeasureCaptions: []string{"__PivotExists"},
	}
	rows := []sql.Row{
		{"__PivotExists": 1},
		{"__PivotExists": 1},
	}
	cube := &model.CubeConfig{
		Name: "Sample Sales",
		Dimensions: []model.DimensionConfig{
			{Name: "Sample Sales", Hierarchy: []model.LevelConfig{{Name: "country", Column: "country"}, {Name: "region", Column: "region"}}},
		},
	}
	translated := &sql.TranslatedQuery{PresenceMode: true}
	xmlBytes, err := BuildMDDataSet(plan, translated, cube, nil, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	start := strings.Index(xml, `<Axis name="SlicerAxis">`)
	if start == -1 {
		t.Fatalf("expected slicer axis section: %s", xml)
	}
	end := strings.Index(xml[start:], `</Axis>`)
	if end == -1 {
		t.Fatalf("expected slicer axis section: %s", xml)
	}
	slicer := xml[start : start+end]
	if strings.Contains(slicer, `[Measures].[__PivotExists]`) || strings.Contains(slicer, `__PivotExists`) {
		t.Fatalf("did not expect internal presence measure in slicer axis: %s", slicer)
	}
	if !strings.Contains(slicer, datalimit.AllMemberUniqueName()) {
		t.Fatalf("expected Data Limit hierarchy All member in slicer axis: %s", slicer)
	}
}

func TestBuildMDDataSetAppliesDefaultVisibleRowLimit(t *testing.T) {
	plan := LayoutPlan{
		RowDims:         []string{"country"},
		RowLevels:       []sql.DimensionLevel{{Dimension: "Geography", Level: "Country"}},
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Row Count"},
	}
	rows := []sql.Row{
		{"country": "A", "m1": 1},
		{"country": "B", "m1": 2},
		{"country": "C", "m1": 3},
	}
	cube := &model.CubeConfig{
		Name: "Sales",
		Dimensions: []model.DimensionConfig{
			{Name: "Geography", Hierarchy: []model.LevelConfig{{Name: "Country", Column: "country"}}},
		},
	}
	renderOpts := loadRenderOptionsFromEnv(false)
	renderOpts.VisibleRowLimit = 2
	renderOpts.Timing = &renderStageTimings{}

	xmlBytes, err := BuildMDDataSetWithBackend(plan, nil, cube, nil, rows, nil, &renderOpts)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if strings.Contains(xml, `.&amp;[C]`) {
		t.Fatalf("expected default Data Limit to cap row-axis tuple C: %s", xml)
	}
	if strings.Contains(xml, `.&amp;[B]`) {
		t.Fatalf("expected hidden row-axis tuple B to roll into Others: %s", xml)
	}
	if !strings.Contains(xml, `Others (2 rows not shown)`) {
		t.Fatalf("expected final visible row to be an Others aggregate: %s", xml)
	}
	if !strings.Contains(xml, `<Cell CellOrdinal="1"><Value xsi:type="xsd:double">5.0</Value><FmtValue>5.0</FmtValue></Cell>`) {
		t.Fatalf("expected Others row to aggregate hidden values 2+3: %s", xml)
	}
	if !strings.Contains(xml, datalimit.AllMemberUniqueName()) {
		t.Fatalf("expected slicer axis to expose default hierarchy All member: %s", xml)
	}
	if got := strings.Count(xml, `<Member Hierarchy="[Geography].[Country]">`); got != 2 {
		t.Fatalf("expected 2 visible row members, got %d:\n%s", got, xml)
	}
	if !renderOpts.Timing.DataLimitFast {
		t.Fatalf("expected capped row-axis cells to use direct Data Limit path: %#v", renderOpts.Timing)
	}
	if renderOpts.Timing.DataLimitAxis != "axis1" || renderOpts.Timing.HiddenTuples != 2 || renderOpts.Timing.Axis1Visible != 2 {
		t.Fatalf("unexpected row-axis Data Limit timing metadata: %#v", renderOpts.Timing)
	}
}

func TestBuildMDDataSetFullDataSlicerBypassesVisibleRowLimit(t *testing.T) {
	plan := LayoutPlan{
		RowDims:         []string{"country"},
		RowLevels:       []sql.DimensionLevel{{Dimension: "Geography", Level: "Country"}},
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Row Count"},
	}
	rows := []sql.Row{
		{"country": "A", "m1": 1},
		{"country": "B", "m1": 2},
		{"country": "C", "m1": 3},
	}
	query := &mdx.MdxQuery{
		Slicer: []mdx.MemberRef{
			{
				Dimension: datalimit.DimensionName,
				Hierarchy: datalimit.HierarchyName,
				Level:     datalimit.LevelName,
				Member:    datalimit.FullMemberName,
			},
		},
	}
	renderOpts := loadRenderOptionsFromEnv(false)
	renderOpts.VisibleRowLimit = 2

	xmlBytes, err := BuildMDDataSetWithBackend(plan, nil, nil, query, rows, nil, &renderOpts)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, `.&amp;[C]`) {
		t.Fatalf("expected All to keep row-axis tuple C: %s", xml)
	}
	if strings.Contains(xml, `Others (`) {
		t.Fatalf("did not expect Others aggregate when All is selected: %s", xml)
	}
	if !strings.Contains(xml, datalimit.FullMemberName) {
		t.Fatalf("expected slicer axis to expose full-data member: %s", xml)
	}
	if got := strings.Count(xml, `<Member Hierarchy="[Geography].[Country]">`); got != 3 {
		t.Fatalf("expected 3 visible row members, got %d:\n%s", got, xml)
	}
}

func TestBuildMDDataSetLimitsSingleVisibleNonMeasureAxis(t *testing.T) {
	plan := LayoutPlan{
		ColumnDims:      []string{"block"},
		ColumnLevels:    []sql.DimensionLevel{{Dimension: "Crime", Level: "Block"}},
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Row Count"},
	}
	rows := []sql.Row{
		{"block": "A", "m1": 1},
		{"block": "B", "m1": 2},
		{"block": "C", "m1": 3},
	}
	renderOpts := loadRenderOptionsFromEnv(false)
	renderOpts.VisibleRowLimit = 2
	renderOpts.Timing = &renderStageTimings{}

	xmlBytes, err := BuildMDDataSetWithBackend(plan, nil, nil, nil, rows, nil, &renderOpts)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if strings.Contains(xml, `.&amp;[C]`) {
		t.Fatalf("expected default Data Limit to cap single visible axis tuple C: %s", xml)
	}
	if strings.Contains(xml, `.&amp;[B]`) {
		t.Fatalf("expected hidden visible-axis tuple B to roll into Others: %s", xml)
	}
	if !strings.Contains(xml, `Others (2 rows not shown)`) {
		t.Fatalf("expected final visible tuple to be an Others aggregate: %s", xml)
	}
	if !strings.Contains(xml, `<Cell CellOrdinal="1"><Value xsi:type="xsd:double">5.0</Value><FmtValue>5.0</FmtValue></Cell>`) {
		t.Fatalf("expected Others visible-axis tuple to aggregate hidden values 2+3: %s", xml)
	}
	if got := strings.Count(xml, `<Member Hierarchy="[Crime].[Block]">`); got != 2 {
		t.Fatalf("expected 2 visible axis members, got %d:\n%s", got, xml)
	}
	if !renderOpts.Timing.DataLimitFast {
		t.Fatalf("expected capped single visible-axis cells to use direct Data Limit path: %#v", renderOpts.Timing)
	}
	if renderOpts.Timing.DataLimitAxis != "axis0" || renderOpts.Timing.HiddenTuples != 2 || renderOpts.Timing.Axis0Visible != 2 {
		t.Fatalf("unexpected single-axis Data Limit timing metadata: %#v", renderOpts.Timing)
	}
}

func TestBuildMDDataSetEarlyLimitsTwoLevelColumnDrilldown(t *testing.T) {
	plan := LayoutPlan{
		ColumnDims: []string{"block", "case_number"},
		ColumnLevels: []sql.DimensionLevel{
			{Dimension: "Crime", Level: "Block"},
			{Dimension: "Crime", Level: "Case Number"},
		},
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Row Count"},
	}
	rows := []sql.Row{
		{"block": "A", "case_number": "A1", "m1": 1},
		{"block": "A", "case_number": "A2", "m1": 2},
		{"block": "B", "case_number": "B1", "m1": 3},
		{"block": "C", "case_number": "C1", "m1": 4},
	}
	target := mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number"}
	query := &mdx.MdxQuery{
		Columns: &mdx.AxisExpression{
			Axis: "COLUMNS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownMember{
					BaseSet: mdx.CrossJoin{Sets: []any{
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "All"},
							mdx.MembersFunction{MemberRef: mdx.MemberRef{Dimension: "Crime", Hierarchy: "Block", Level: "Block"}},
						}},
						mdx.SetExpression{Items: []any{
							mdx.MemberRef{Dimension: "Crime", Hierarchy: "Case Number", Level: "All"},
						}},
					}},
					TargetHierarchy: &target,
				},
			},
		},
	}
	renderOpts := loadRenderOptionsFromEnv(false)
	renderOpts.VisibleRowLimit = 7
	renderOpts.Timing = &renderStageTimings{}

	xmlBytes, err := BuildMDDataSetWithBackend(plan, &sql.TranslatedQuery{
		MeasureDefinitions: map[string]sql.MeasureDefinition{"m1": {Agg: "count", Column: "*"}},
	}, nil, query, rows, nil, &renderOpts)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, `.&amp;[A1]`) || !strings.Contains(xml, `.&amp;[A2]`) {
		t.Fatalf("expected visible second-level tuples after all parent tuples fit: %s", xml)
	}
	if strings.Contains(xml, `.&amp;[B1]`) || strings.Contains(xml, `.&amp;[C1]`) {
		t.Fatalf("expected overflowing second-level tuples to roll into Others: %s", xml)
	}
	if !strings.Contains(xml, `Others (2 rows not shown)`) {
		t.Fatalf("expected early-capped drilldown Others row: %s", xml)
	}
	if !strings.Contains(xml, `<Value xsi:type="xsd:double">7</Value>`) {
		t.Fatalf("expected Others aggregate 3+4: %s", xml)
	}
	if renderOpts.Timing.Axis0Full != 8 || renderOpts.Timing.Axis0Visible != 7 || renderOpts.Timing.HiddenTuples != 2 {
		t.Fatalf("unexpected early Data Limit timing metadata: %#v", renderOpts.Timing)
	}
	if !renderOpts.Timing.DataLimitFast {
		t.Fatalf("expected early-capped axis cells to use direct Data Limit path: %#v", renderOpts.Timing)
	}
}

func TestBuildMDDataSetEarlyLimitsMultiLevelColumnDrilldown(t *testing.T) {
	plan := LayoutPlan{
		ColumnDims: []string{"region", "country", "city"},
		ColumnLevels: []sql.DimensionLevel{
			{Dimension: "Geo", Level: "Region"},
			{Dimension: "Geo", Level: "Country"},
			{Dimension: "Geo", Level: "City"},
		},
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Row Count"},
	}
	rows := []sql.Row{
		{"region": "R1", "country": "C1", "city": "A", "m1": 1},
		{"region": "R1", "country": "C1", "city": "B", "m1": 2},
		{"region": "R1", "country": "C2", "city": "C", "m1": 3},
		{"region": "R2", "country": "C3", "city": "D", "m1": 4},
	}
	query := &mdx.MdxQuery{
		Columns: &mdx.AxisExpression{
			Axis: "COLUMNS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownLevel{
					BaseSet: mdx.SetExpression{Items: []any{
						mdx.MemberRef{Dimension: "Geo", Hierarchy: "Region", Level: "All"},
					}},
				},
			},
		},
	}
	renderOpts := loadRenderOptionsFromEnv(false)
	renderOpts.VisibleRowLimit = 6
	renderOpts.Timing = &renderStageTimings{}

	xmlBytes, err := BuildMDDataSetWithBackend(plan, &sql.TranslatedQuery{
		MeasureDefinitions: map[string]sql.MeasureDefinition{"m1": {Agg: "count", Column: "*"}},
	}, nil, query, rows, nil, &renderOpts)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, `.&amp;[C1]`) || !strings.Contains(xml, `.&amp;[C2]`) {
		t.Fatalf("expected visible second-level tuples after all first-level tuples fit: %s", xml)
	}
	if strings.Contains(xml, `.&amp;[C3]`) || strings.Contains(xml, `.&amp;[A]`) || strings.Contains(xml, `.&amp;[B]`) || strings.Contains(xml, `.&amp;[C]`) || strings.Contains(xml, `.&amp;[D]`) {
		t.Fatalf("expected hidden city leaves to roll into Others: %s", xml)
	}
	if !strings.Contains(xml, `Others (5 rows not shown)`) {
		t.Fatalf("expected early-capped multi-level column Others row: %s", xml)
	}
	if !strings.Contains(xml, `<Value xsi:type="xsd:double">4</Value>`) {
		t.Fatalf("expected Others aggregate for hidden second-level tuple R2/C3: %s", xml)
	}
	if renderOpts.Timing.Axis0Full != 10 || renderOpts.Timing.Axis0Visible != 6 || renderOpts.Timing.HiddenTuples != 5 {
		t.Fatalf("unexpected early column Data Limit timing metadata: %#v", renderOpts.Timing)
	}
}

func TestBuildMDDataSetEarlyLimitsMultiLevelRowDrilldown(t *testing.T) {
	plan := LayoutPlan{
		RowDims: []string{"region", "country", "city"},
		RowLevels: []sql.DimensionLevel{
			{Dimension: "Geo", Level: "Region"},
			{Dimension: "Geo", Level: "Country"},
			{Dimension: "Geo", Level: "City"},
		},
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Row Count"},
	}
	rows := []sql.Row{
		{"region": "R1", "country": "C1", "city": "A", "m1": 1},
		{"region": "R1", "country": "C1", "city": "B", "m1": 2},
		{"region": "R1", "country": "C2", "city": "C", "m1": 3},
		{"region": "R2", "country": "C3", "city": "D", "m1": 4},
	}
	query := &mdx.MdxQuery{
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownLevel{
					BaseSet: mdx.SetExpression{Items: []any{
						mdx.MemberRef{Dimension: "Geo", Hierarchy: "Region", Level: "All"},
					}},
				},
			},
		},
	}
	renderOpts := loadRenderOptionsFromEnv(false)
	renderOpts.VisibleRowLimit = 6
	renderOpts.Timing = &renderStageTimings{}

	xmlBytes, err := BuildMDDataSetWithBackend(plan, &sql.TranslatedQuery{
		MeasureDefinitions: map[string]sql.MeasureDefinition{"m1": {Agg: "count", Column: "*"}},
	}, nil, query, rows, nil, &renderOpts)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, `.&amp;[C1]`) || !strings.Contains(xml, `.&amp;[C2]`) {
		t.Fatalf("expected visible second-level row tuples after all first-level tuples fit: %s", xml)
	}
	if idxR1, idxC1, idxC2, idxR2 := strings.Index(xml, `.&amp;[R1]`), strings.Index(xml, `.&amp;[C1]`), strings.Index(xml, `.&amp;[C2]`), strings.Index(xml, `.&amp;[R2]`); !(idxR1 >= 0 && idxR1 < idxC1 && idxC1 < idxC2 && idxC2 < idxR2) {
		t.Fatalf("expected early-capped row tuples to stay in hierarchical order: %s", xml)
	}
	if !strings.Contains(xml, `.&amp;[R1]</UName><Caption>R1</Caption><LName>[Geo].[Region].[Region]</LName><LNum>1</LNum><DisplayInfo>2</DisplayInfo>`) {
		t.Fatalf("expected visible row parent R1 to be marked expanded for its two visible children: %s", xml)
	}
	if !strings.Contains(xml, `.&amp;[R2]</UName><Caption>R2</Caption><LName>[Geo].[Region].[Region]</LName><LNum>1</LNum><DisplayInfo>1</DisplayInfo>`) {
		t.Fatalf("expected visible row parent R2 to be marked expanded for the Others child: %s", xml)
	}
	if strings.Contains(xml, `.&amp;[C3]`) || strings.Contains(xml, `.&amp;[A]`) || strings.Contains(xml, `.&amp;[B]`) || strings.Contains(xml, `.&amp;[C]`) || strings.Contains(xml, `.&amp;[D]`) {
		t.Fatalf("expected hidden row-axis leaves to roll into Others: %s", xml)
	}
	if !strings.Contains(xml, `Others (5 rows not shown)`) {
		t.Fatalf("expected early-capped multi-level row Others row: %s", xml)
	}
	if !strings.Contains(xml, `<Value xsi:type="xsd:double">4</Value>`) {
		t.Fatalf("expected row-axis Others aggregate for hidden second-level tuple R2/C3: %s", xml)
	}
	if renderOpts.Timing.Axis1Full != 10 || renderOpts.Timing.Axis1Visible != 6 || renderOpts.Timing.HiddenTuples != 5 {
		t.Fatalf("unexpected early row Data Limit timing metadata: %#v", renderOpts.Timing)
	}
	if !renderOpts.Timing.DataLimitFast {
		t.Fatalf("expected early-capped row cells to use direct Data Limit path: %#v", renderOpts.Timing)
	}
}

func TestBuildMDDataSetPresenceModeRowsMeasureMovesMeasureToAxis1(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"__PivotExists"},
		MeasureCaptions: []string{"__PivotExists"},
	}
	rows := []sql.Row{
		{"__PivotExists": 1},
	}
	cube := &model.CubeConfig{
		Name: "Sample Sales",
		Dimensions: []model.DimensionConfig{
			{Name: "Sample Sales", Hierarchy: []model.LevelConfig{{Name: "country", Column: "country"}, {Name: "region", Column: "region"}}},
		},
	}
	query := &mdx.MdxQuery{
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.SetExpression{
				Items: []any{
					mdx.MemberRef{Dimension: "Measures", Hierarchy: "__PivotExists"},
				},
			},
		},
	}
	translated := &sql.TranslatedQuery{PresenceMode: true}
	xmlBytes, err := BuildMDDataSet(plan, translated, cube, query, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, `<Axis name="Axis1"><Tuples><Tuple><Member Hierarchy="[Measures]">`) {
		t.Fatalf("expected Axis1 measures tuple in presence-mode row measure case: %s", xml)
	}
	slicerStart := strings.Index(xml, `<Axis name="SlicerAxis">`)
	if slicerStart == -1 {
		t.Fatalf("missing SlicerAxis: %s", xml)
	}
	slicerEnd := strings.Index(xml[slicerStart:], `</Axis>`)
	if slicerEnd == -1 {
		t.Fatalf("invalid SlicerAxis: %s", xml)
	}
	slicer := xml[slicerStart : slicerStart+slicerEnd]
	if strings.Contains(slicer, `Hierarchy="[Measures]"`) {
		t.Fatalf("did not expect [Measures] in SlicerAxis when rows already carry measures: %s", slicer)
	}
}

func TestBuildMDDataSetPresenceModeUnresolvedColumnsFallbackAxis0Measure(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"__PivotExists"},
		MeasureCaptions: []string{"__PivotExists"},
	}
	rows := []sql.Row{
		{"__PivotExists": 1},
		{"__PivotExists": 1},
	}
	query := &mdx.MdxQuery{
		Columns: &mdx.AxisExpression{
			Axis: "COLUMNS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.SetExpression{
					Items: []any{
						mdx.MemberRef{Dimension: "Geography", Hierarchy: "Country", Level: "All"},
					},
				},
			},
		},
	}
	xmlBytes, err := BuildMDDataSet(plan, &sql.TranslatedQuery{PresenceMode: true}, nil, query, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, `<Axis name="Axis0"><Tuples><Tuple><Member Hierarchy="[Measures]">`) {
		t.Fatalf("expected fallback measure tuple on Axis0 for unresolved column members: %s", xml)
	}
	if strings.Contains(xml, `<Axis name="Axis1">`) {
		t.Fatalf("did not expect Axis1 for columns-only unresolved presence probe: %s", xml)
	}
	if got := strings.Count(xml, `<Cell CellOrdinal="`); got != 2 {
		t.Fatalf("expected one synthetic cell per resolved row context, got %d: %s", got, xml)
	}
}

func TestBuildMDDataSetPresenceModeRowsMeasureUsesResolvedRowContextsForCells(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"__PivotExists"},
		MeasureCaptions: []string{"__PivotExists"},
	}
	rows := []sql.Row{
		{"__PivotExists": 1},
		{"__PivotExists": 1},
	}
	query := &mdx.MdxQuery{
		Columns: &mdx.AxisExpression{
			Axis: "COLUMNS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.SetExpression{
					Items: []any{
						mdx.MemberRef{Dimension: "Geography", Hierarchy: "Country", Level: "All"},
					},
				},
			},
		},
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.SetExpression{
				Items: []any{
					mdx.MemberRef{Dimension: "Measures", Hierarchy: "__PivotExists"},
				},
			},
		},
	}
	xmlBytes, err := BuildMDDataSet(plan, &sql.TranslatedQuery{PresenceMode: true}, nil, query, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if !strings.Contains(xml, `<Axis name="Axis0"><Tuples><Tuple><Member Hierarchy="[Measures]">`) {
		t.Fatalf("expected fallback measure tuple on Axis0 for unresolved column members: %s", xml)
	}
	if !strings.Contains(xml, `<Axis name="Axis1"><Tuples><Tuple><Member Hierarchy="[Measures]">`) {
		t.Fatalf("expected rows measure tuple on Axis1: %s", xml)
	}
	if got := strings.Count(xml, `<Cell CellOrdinal="`); got != 2 {
		t.Fatalf("expected one synthetic cell per resolved row context, got %d: %s", got, xml)
	}
}

func TestBuildMDDataSetPresenceModeMeasuresOnAxisSkipsDefaultSlicerMeasure(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"__PivotExists"},
		MeasureCaptions: []string{"__PivotExists"},
	}
	rows := []sql.Row{
		{"__PivotExists": 1},
		{"__PivotExists": 1},
	}
	cube := &model.CubeConfig{
		Name: "Sample Sales",
		Dimensions: []model.DimensionConfig{
			{Name: "Sample Sales", Hierarchy: []model.LevelConfig{{Name: "country", Column: "country"}, {Name: "city", Column: "city"}}},
		},
	}
	query := &mdx.MdxQuery{
		Columns: &mdx.AxisExpression{
			Axis: "COLUMNS",
			Expression: mdx.CrossJoin{
				Sets: []any{
					mdx.SetExpression{Items: []any{mdx.MemberRef{Dimension: "Measures", Hierarchy: "Revenue"}}},
					mdx.SetExpression{Items: []any{mdx.MemberRef{Dimension: "Geography", Hierarchy: "City", Level: "All"}}},
				},
			},
		},
	}
	xmlBytes, err := BuildMDDataSet(plan, &sql.TranslatedQuery{PresenceMode: true}, cube, query, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	slicerStart := strings.Index(xml, `<Axis name="SlicerAxis">`)
	if slicerStart == -1 {
		t.Fatalf("missing SlicerAxis: %s", xml)
	}
	slicerEnd := strings.Index(xml[slicerStart:], `</Axis>`)
	if slicerEnd == -1 {
		t.Fatalf("invalid SlicerAxis: %s", xml)
	}
	slicer := xml[slicerStart : slicerStart+slicerEnd]
	if strings.Contains(slicer, `Hierarchy="[Measures]"`) {
		t.Fatalf("did not expect default [Measures] member when measures are already on axis: %s", slicer)
	}
}

func TestBuildMDDataSetPresenceModeExplicitNonMeasureSlicerSkipsDefaultMeasureMember(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"__PivotExists"},
		MeasureCaptions: []string{"__PivotExists"},
	}
	rows := []sql.Row{
		{"__PivotExists": 1},
	}
	cube := &model.CubeConfig{
		Name: "Sample Sales",
		Dimensions: []model.DimensionConfig{
			{Name: "Sample Sales", Hierarchy: []model.LevelConfig{{Name: "country", Column: "country"}}},
		},
	}
	query := &mdx.MdxQuery{
		Columns: &mdx.AxisExpression{
			Axis: "COLUMNS",
			Expression: mdx.SetExpression{
				Items: []any{
					mdx.MemberRef{Dimension: "Measures", Hierarchy: "__PivotExists"},
				},
			},
		},
		Slicer: []mdx.MemberRef{
			{Dimension: "Sample Sales", Hierarchy: "country", Member: "All"},
		},
	}
	xmlBytes, err := BuildMDDataSet(plan, &sql.TranslatedQuery{PresenceMode: true}, cube, query, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	slicerStart := strings.Index(xml, `<Axis name="SlicerAxis">`)
	if slicerStart == -1 {
		t.Fatalf("missing SlicerAxis: %s", xml)
	}
	slicerEnd := strings.Index(xml[slicerStart:], `</Axis>`)
	if slicerEnd == -1 {
		t.Fatalf("invalid SlicerAxis: %s", xml)
	}
	slicer := xml[slicerStart : slicerStart+slicerEnd]
	if strings.Contains(slicer, `Hierarchy="[Measures]"`) {
		t.Fatalf("did not expect default [Measures] member when non-measure slicer is explicit: %s", slicer)
	}
}

func TestBuildMDDataSetPresenceModeRowDrillWithNoResolvedDimsSuppressesCells(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"__PivotExists"},
		MeasureCaptions: []string{"__PivotExists"},
	}
	rows := []sql.Row{
		{"__PivotExists": 1},
		{"__PivotExists": 1},
	}
	query := &mdx.MdxQuery{
		Rows: &mdx.AxisExpression{
			Axis: "ROWS",
			Expression: mdx.Hierarchize{
				InnerSet: mdx.DrillDownMember{
					BaseSet: mdx.SetExpression{
						Items: []any{
							mdx.MemberRef{Dimension: "Geography", Hierarchy: "Region", Level: "All"},
						},
					},
				},
			},
		},
	}
	translated := &sql.TranslatedQuery{PresenceMode: true}
	xmlBytes, err := BuildMDDataSet(plan, translated, nil, query, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if strings.Count(xml, `<Cell CellOrdinal="`) != 0 {
		t.Fatalf("expected no cells for unresolved presence-mode drill rows, got: %s", xml)
	}
}

func TestBuildMDDataSetIgnoresRawRowAllFallbackForComplexRowsExpr(t *testing.T) {
	plan := LayoutPlan{
		MeasureAliases:  []string{"__PivotExists"},
		MeasureCaptions: []string{"__PivotExists"},
	}
	rows := []sql.Row{{"__PivotExists": 1}}
	query := &mdx.MdxQuery{
		RawRowsExpr: `NON EMPTY CrossJoin(CrossJoin(Hierarchize(DrilldownMember(CrossJoin({[Geography].[Region].[All],[Geography].[Region].[Region].AllMembers}, {([Geography].[Country].[All])}), {-{[Geography].[Region].&[West]}}, [Geography].[Country])), {[Measures].[Cost]}), Hierarchize({DrilldownLevel({[Geography].[City].[All]},,,INCLUDE_CALC_MEMBERS)}))`,
	}
	xmlBytes, err := BuildMDDataSet(plan, &sql.TranslatedQuery{PresenceMode: true}, nil, query, rows)
	if err != nil {
		t.Fatalf("BuildMDDataSet error: %v", err)
	}
	xml := string(xmlBytes)
	if strings.Contains(xml, `<AxisInfo name="Axis1"><HierarchyInfo name="[Geography].[Region]">`) {
		t.Fatalf("unexpected Axis1 row-all fallback for complex rows expression: %s", xml)
	}
	if strings.Contains(xml, `<Axis name="Axis1"><Tuples><Tuple><Member Hierarchy="[Geography].[Region]">`) {
		t.Fatalf("unexpected Axis1 row-all tuple for complex rows expression: %s", xml)
	}
}
