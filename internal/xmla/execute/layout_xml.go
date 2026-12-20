// XML rendering of an axisRenderLayout: OlapInfo, axes, member fragments
// (with the pooled fragment cache), cell data, and the tabular flattening.

package execute

import (
	"hash/fnv"
	"strconv"
	"strings"

	"piv/internal/model"
	"piv/internal/xmla/soap"
)

func appendOlapInfoFromLayout(
	b xmlFragmentWriter,
	cube *model.CubeConfig,
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
	cellProps map[string]struct{},
	layout axisRenderLayout,
) {
	b.WriteString(`<OlapInfo><CubeInfo><Cube><CubeName>`)
	if cube != nil {
		b.WriteString(soap.XMLEscape(cube.Name))
	}
	b.WriteString(`</CubeName></Cube></CubeInfo><AxesInfo>`)
	appendAxisInfo(b, "Axis0", layout.Axis0Hierarchies, dimensionProps, dimensionPropAxes)
	if len(layout.Axis1Tuples) > 0 {
		appendAxisInfo(b, "Axis1", layout.Axis1Hierarchies, dimensionProps, dimensionPropAxes)
	}
	if len(layout.SlicerMembers) > 0 {
		appendAxisInfo(b, "SlicerAxis", layout.SlicerHierarchies, dimensionProps, dimensionPropAxes)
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

func appendAxesFromLayout(
	b xmlFragmentWriter,
	layout axisRenderLayout,
	dimensionProps []string,
	renderOpts renderOptions,
) {
	memberCache := borrowMemberFragmentCache()
	defer releaseMemberFragmentCache(memberCache)
	propsKey := dimensionPropsFragmentKey(dimensionProps)

	b.WriteString(`<Axes>`)
	appendAxisTuplesFromLayout(b, "Axis0", layout.Axis0Tuples, dimensionProps, propsKey, memberCache)
	if len(layout.Axis1Tuples) > 0 {
		appendAxis1FromLayout(b, layout, dimensionProps, renderOpts, propsKey, memberCache)
	}
	if len(layout.SlicerMembers) > 0 {
		b.WriteString(`<Axis name="SlicerAxis"><Tuples><Tuple>`)
		for _, member := range layout.SlicerMembers {
			appendMemberFromLayout(b, member, nil, "", memberCache)
		}
		b.WriteString(`</Tuple></Tuples></Axis>`)
	}
	b.WriteString(`</Axes>`)
}

func appendAxis1FromLayout(
	b xmlFragmentWriter,
	layout axisRenderLayout,
	dimensionProps []string,
	renderOpts renderOptions,
	propsKey string,
	memberCache map[memberFragmentCacheKey]memberFragment,
) {
	if len(layout.Axis1Tuples) == 0 {
		return
	}
	if !shouldUseAxis1RawFragments(layout, renderOpts) {
		appendAxisTuplesFromLayout(b, "Axis1", layout.Axis1Tuples, dimensionProps, propsKey, memberCache)
		return
	}

	fragmentKey := axis1FragmentCacheKey(layout.Axis1Tuples, dimensionProps)
	if renderOpts.Axis1FragmentCache != nil {
		if fragment, ok := renderOpts.Axis1FragmentCache.Get(fragmentKey); ok {
			b.WriteString(fragment)
			return
		}
	}

	var axisBuilder strings.Builder
	axisBuilder.Grow(256 + len(layout.Axis1Tuples)*96)
	appendAxisTuplesFromLayout(&axisBuilder, "Axis1", layout.Axis1Tuples, dimensionProps, propsKey, memberCache)
	fragment := axisBuilder.String()
	if renderOpts.Axis1FragmentCache != nil {
		renderOpts.Axis1FragmentCache.Put(fragmentKey, fragment)
	}
	b.WriteString(fragment)
}

func shouldUseAxis1RawFragments(layout axisRenderLayout, renderOpts renderOptions) bool {
	if !renderOpts.NativeBytesResponse || !renderOpts.RawAxisXML {
		return false
	}
	axisMembers := 0
	for _, tuple := range layout.Axis1Tuples {
		axisMembers += len(tuple.Members)
	}
	return axisMembers >= 5_000
}

func axis1FragmentCacheKey(tuples []axisRenderTuple, dimensionProps []string) string {
	hasher := fnv.New64a()
	writeHashToken := func(token string) {
		_, _ = hasher.Write([]byte(token))
		_, _ = hasher.Write([]byte{0})
	}
	writeHashToken("Axis1")
	for _, prop := range dimensionProps {
		writeHashToken(prop)
	}
	for _, tuple := range tuples {
		writeHashToken(tuple.MeasureAlias)
		for _, member := range tuple.Members {
			writeHashToken(member.Hierarchy)
			writeHashToken(member.UName)
			writeHashToken(member.Caption)
			writeHashToken(member.LName)
			writeHashToken(strconv.Itoa(member.LNum))
			writeHashToken(strconv.Itoa(member.DisplayInfo))
		}
	}
	return strconv.FormatUint(hasher.Sum64(), 16)
}

type memberFragmentCacheKey struct {
	DimensionPropsKey string
	Hierarchy         string
	UName             string
	Caption           string
	LName             string
	LNum              int
	IsMeasure         bool
}

type memberFragment struct {
	Prefix string
	Suffix string
}

func borrowMemberFragmentCache() map[memberFragmentCacheKey]memberFragment {
	return memberFragmentCachePool.Get().(map[memberFragmentCacheKey]memberFragment)
}

func releaseMemberFragmentCache(cache map[memberFragmentCacheKey]memberFragment) {
	for key := range cache {
		delete(cache, key)
	}
	memberFragmentCachePool.Put(cache)
}

func dimensionPropsFragmentKey(dimensionProps []string) string {
	if len(dimensionProps) == 0 {
		return ""
	}
	return strings.Join(dimensionProps, "\x1f")
}

func appendAxisTuplesFromLayout(
	b xmlFragmentWriter,
	axisName string,
	tuples []axisRenderTuple,
	dimensionProps []string,
	propsKey string,
	memberCache map[memberFragmentCacheKey]memberFragment,
) {
	b.WriteString(`<Axis name="`)
	b.WriteString(soap.XMLEscape(axisName))
	b.WriteString(`"><Tuples>`)
	for _, tuple := range tuples {
		b.WriteString(`<Tuple>`)
		for _, member := range tuple.Members {
			appendMemberFromLayout(b, member, dimensionProps, propsKey, memberCache)
		}
		b.WriteString(`</Tuple>`)
	}
	b.WriteString(`</Tuples></Axis>`)
}

func appendMemberFromLayout(
	b xmlFragmentWriter,
	member axisRenderMember,
	dimensionProps []string,
	propsKey string,
	memberCache map[memberFragmentCacheKey]memberFragment,
) {
	if memberCache == nil {
		writeMemberFromLayout(b, member, dimensionProps)
		return
	}

	cacheKey := memberFragmentCacheKey{
		DimensionPropsKey: propsKey,
		Hierarchy:         member.Hierarchy,
		UName:             member.UName,
		Caption:           member.Caption,
		LName:             member.LName,
		LNum:              member.LNum,
		IsMeasure:         member.IsMeasure,
	}
	if fragment, ok := memberCache[cacheKey]; ok {
		b.WriteString(fragment.Prefix)
		b.WriteString(strconv.Itoa(member.DisplayInfo))
		b.WriteString(fragment.Suffix)
		return
	}

	fragment := buildMemberFragment(member, dimensionProps)
	memberCache[cacheKey] = fragment
	b.WriteString(fragment.Prefix)
	b.WriteString(strconv.Itoa(member.DisplayInfo))
	b.WriteString(fragment.Suffix)
}

func buildMemberFragment(member axisRenderMember, dimensionProps []string) memberFragment {
	var prefixBuilder strings.Builder
	prefixBuilder.Grow(96)
	prefixBuilder.WriteString(`<Member Hierarchy="`)
	prefixBuilder.WriteString(soap.XMLEscape(member.Hierarchy))
	prefixBuilder.WriteString(`">`)
	prefixBuilder.WriteString(`<UName>`)
	prefixBuilder.WriteString(soap.XMLEscape(member.UName))
	prefixBuilder.WriteString(`</UName>`)
	prefixBuilder.WriteString(`<Caption>`)
	prefixBuilder.WriteString(soap.XMLEscape(member.Caption))
	prefixBuilder.WriteString(`</Caption>`)
	prefixBuilder.WriteString(`<LName>`)
	prefixBuilder.WriteString(soap.XMLEscape(member.LName))
	prefixBuilder.WriteString(`</LName>`)
	prefixBuilder.WriteString(`<LNum>`)
	prefixBuilder.WriteString(strconv.Itoa(member.LNum))
	prefixBuilder.WriteString(`</LNum><DisplayInfo>`)

	var suffixBuilder strings.Builder
	suffixBuilder.Grow(32 + len(dimensionProps)*64)
	suffixBuilder.WriteString(`</DisplayInfo>`)
	if !member.IsMeasure {
		appendRequestedDimensionProps(&suffixBuilder, member, dimensionProps)
	}
	suffixBuilder.WriteString(`</Member>`)

	return memberFragment{
		Prefix: prefixBuilder.String(),
		Suffix: suffixBuilder.String(),
	}
}

func writeMemberFromLayout(b xmlFragmentWriter, member axisRenderMember, dimensionProps []string) {
	b.WriteString(`<Member Hierarchy="`)
	b.WriteString(soap.XMLEscape(member.Hierarchy))
	b.WriteString(`">`)
	b.WriteString(`<UName>`)
	b.WriteString(soap.XMLEscape(member.UName))
	b.WriteString(`</UName>`)
	b.WriteString(`<Caption>`)
	b.WriteString(soap.XMLEscape(member.Caption))
	b.WriteString(`</Caption>`)
	b.WriteString(`<LName>`)
	b.WriteString(soap.XMLEscape(member.LName))
	b.WriteString(`</LName>`)
	b.WriteString(`<LNum>`)
	b.WriteString(strconv.Itoa(member.LNum))
	b.WriteString(`</LNum><DisplayInfo>`)
	b.WriteString(strconv.Itoa(member.DisplayInfo))
	b.WriteString(`</DisplayInfo>`)
	if !member.IsMeasure {
		appendRequestedDimensionProps(b, member, dimensionProps)
	}
	b.WriteString(`</Member>`)
}

func appendRequestedDimensionProps(b xmlFragmentWriter, member axisRenderMember, dimensionProps []string) {
	for _, prop := range dimensionProps {
		switch prop {
		case "PARENT_UNIQUE_NAME":
			if member.LNum > 0 {
				b.WriteString(`<PARENT_UNIQUE_NAME>`)
				b.WriteString(soap.XMLEscape(member.Hierarchy))
				b.WriteString(`.[All]</PARENT_UNIQUE_NAME>`)
			}
		case "HIERARCHY_UNIQUE_NAME":
			b.WriteString(`<HIERARCHY_UNIQUE_NAME>`)
			b.WriteString(soap.XMLEscape(member.Hierarchy))
			b.WriteString(`</HIERARCHY_UNIQUE_NAME>`)
		case "MEMBER_UNIQUE_NAME":
			b.WriteString(`<MEMBER_UNIQUE_NAME>`)
			b.WriteString(soap.XMLEscape(member.UName))
			b.WriteString(`</MEMBER_UNIQUE_NAME>`)
		case "MEMBER_CAPTION":
			b.WriteString(`<MEMBER_CAPTION>`)
			b.WriteString(soap.XMLEscape(member.Caption))
			b.WriteString(`</MEMBER_CAPTION>`)
		case "MEMBER_TYPE":
			memberType := "1"
			if member.LNum == 0 {
				memberType = "2"
			}
			b.WriteString(`<MEMBER_TYPE>`)
			b.WriteString(memberType)
			b.WriteString(`</MEMBER_TYPE>`)
		}
	}
}

func appendCellDataFromLayout(
	b xmlFragmentWriter,
	layout axisRenderLayout,
	cellProps map[string]struct{},
	suppressCells bool,
	renderOpts renderOptions,
) error {
	b.WriteString(`<CellData>`)
	if suppressCells {
		b.WriteString(`</CellData>`)
		return nil
	}

	_, valueRequested := cellProps["VALUE"]
	_, formattedRequested := cellProps["FORMATTED_VALUE"]
	for ordinal, value := range layout.CellValues {
		if ordinal%1024 == 0 {
			if err := renderOpts.checkCancelled(); err != nil {
				return err
			}
		}
		if value == nil {
			continue
		}
		xsdType, valueText := xmlValueTypeAndText(value)
		escapedValueText := ""
		if valueRequested || formattedRequested {
			escapedValueText = soap.XMLEscape(valueText)
		}
		b.WriteString(`<Cell CellOrdinal="`)
		b.WriteString(strconv.Itoa(ordinal))
		b.WriteString(`">`)
		if valueRequested {
			b.WriteString(`<Value xsi:type="`)
			b.WriteString(xsdType)
			b.WriteString(`">`)
			b.WriteString(escapedValueText)
			b.WriteString(`</Value>`)
		}
		if formattedRequested {
			b.WriteString(`<FmtValue>`)
			b.WriteString(escapedValueText)
			b.WriteString(`</FmtValue>`)
		}
		b.WriteString(`</Cell>`)
	}
	b.WriteString(`</CellData>`)
	return nil
}

func flattenTabularFromLayout(layout axisRenderLayout) ([]string, []map[string]any) {
	axis0Fields := make([]string, 0, len(layout.Axis0Tuples))
	for _, tuple := range layout.Axis0Tuples {
		parts := make([]string, 0, len(tuple.Members))
		for _, member := range tuple.Members {
			parts = append(parts, member.UName)
		}
		if len(parts) == 0 {
			continue
		}
		axis0Fields = append(axis0Fields, strings.Join(parts, "."))
	}

	measuresOnlyAxis1 := false
	if len(layout.Axis1Tuples) > 0 {
		measuresOnlyAxis1 = true
		for _, tuple := range layout.Axis1Tuples {
			if len(tuple.Members) != 1 || tuple.Members[0].Hierarchy != "[Measures]" {
				measuresOnlyAxis1 = false
				break
			}
		}
	}

	if measuresOnlyAxis1 {
		captionField := "[Measures].[MeasuresLevel].[MEMBER_CAPTION]"
		columns := append([]string{captionField}, axis0Fields...)
		rows := []map[string]any{}
		axis0Size := len(axis0Fields)
		for rowIdx, tuple := range layout.Axis1Tuples {
			row := map[string]any{}
			for _, col := range columns {
				row[col] = nil
			}
			row[captionField] = tuple.Members[0].Caption
			for colIdx, field := range axis0Fields {
				ordinal := rowIdx*axis0Size + colIdx
				if ordinal < len(layout.CellValues) {
					row[field] = layout.CellValues[ordinal]
				}
			}
			rows = append(rows, row)
		}
		return columns, rows
	}

	prefixes := []string{}
	if len(layout.Axis1Tuples) > 0 {
		for _, member := range layout.Axis1Tuples[0].Members {
			if member.Hierarchy == "[Measures]" {
				prefixes = append(prefixes, "[Measures].[MeasuresLevel]")
				continue
			}
			level := memberLevelName(member)
			if level == "" {
				level = "Level"
			}
			prefixes = append(prefixes, member.Hierarchy+".["+level+"]")
		}
	}

	columns := []string{}
	for _, prefix := range prefixes {
		columns = append(columns, prefix+".[PARENT_UNIQUE_NAME]")
		columns = append(columns, prefix+".[HIERARCHY_UNIQUE_NAME]")
	}
	columns = append(columns, axis0Fields...)

	rows := []map[string]any{}
	if len(layout.Axis1Tuples) == 0 {
		row := map[string]any{}
		for _, col := range columns {
			row[col] = nil
		}
		for idx, field := range axis0Fields {
			if idx < len(layout.CellValues) {
				row[field] = layout.CellValues[idx]
			}
		}
		rows = append(rows, row)
		return columns, rows
	}

	axis0Size := len(axis0Fields)
	for rowIdx, tuple := range layout.Axis1Tuples {
		row := map[string]any{}
		for _, col := range columns {
			row[col] = nil
		}
		for idx, member := range tuple.Members {
			if idx >= len(prefixes) {
				break
			}
			prefix := prefixes[idx]
			if member.Hierarchy != "[Measures]" && member.LNum <= 0 {
				row[prefix+".[PARENT_UNIQUE_NAME]"] = nil
				row[prefix+".[HIERARCHY_UNIQUE_NAME]"] = nil
			} else {
				if member.LNum > 0 {
					row[prefix+".[PARENT_UNIQUE_NAME]"] = member.Hierarchy + ".[All]"
				}
				row[prefix+".[HIERARCHY_UNIQUE_NAME]"] = member.Hierarchy
			}
		}
		for colIdx, field := range axis0Fields {
			ordinal := rowIdx*axis0Size + colIdx
			if ordinal < len(layout.CellValues) {
				row[field] = layout.CellValues[ordinal]
			}
		}
		rows = append(rows, row)
	}
	return columns, rows
}

func memberLevelName(member axisRenderMember) string {
	level := strings.TrimSpace(member.LName)
	if level == "" {
		return ""
	}
	start := strings.LastIndex(level, ".[")
	if start < 0 || !strings.HasSuffix(level, "]") || start+2 >= len(level)-1 {
		return ""
	}
	out := level[start+2 : len(level)-1]
	if out == "(All)" || out == "All" {
		if hierLevel := hierarchyLevelName(member.Hierarchy); hierLevel != "" {
			return hierLevel
		}
		return "All"
	}
	return out
}

func hierarchyLevelName(hierarchy string) string {
	parts := []string{}
	for {
		start := strings.Index(hierarchy, "[")
		if start < 0 {
			break
		}
		hierarchy = hierarchy[start+1:]
		end := strings.Index(hierarchy, "]")
		if end < 0 {
			break
		}
		parts = append(parts, hierarchy[:end])
		hierarchy = hierarchy[end+1:]
	}
	if len(parts) >= 2 {
		return parts[1]
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return ""
}
