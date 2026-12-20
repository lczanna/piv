package execute

import (
	"fmt"
	"sort"
	"strings"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

// BuildTabularRowset renders Tabular rowset responses.
func BuildTabularRowset(translated *sql.TranslatedQuery, rows []sql.Row) ([]byte, error) {
	return buildTabularRowsetWithSource(translated, newRowRenderResultSource(rows))
}

func buildTabularRowsetWithSource(translated *sql.TranslatedQuery, source renderResultSource) ([]byte, error) {
	body, err := buildTabularRowsetWithSourceBody(translated, source)
	if err != nil {
		return nil, err
	}
	return soap.BuildEnvelope(body, ""), nil
}

func buildTabularRowsetWithSourceBody(translated *sql.TranslatedQuery, source renderResultSource) ([]byte, error) {
	if source == nil {
		source = newRowRenderResultSource(nil)
	}
	layout := buildTabularLayout(translated, source)
	logicalRows := make([]map[string]any, 0, source.RowCount())
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		logical := map[string]any{}
		for _, col := range layout.Columns {
			if value, ok := source.Value(rowIdx, col.Source); ok {
				logical[col.Logical] = value
			}
		}
		logicalRows = append(logicalRows, logical)
	}
	columns := make([]string, 0, len(layout.Columns))
	for _, col := range layout.Columns {
		columns = append(columns, col.Logical)
	}
	return renderTabularRowsetBody(columns, logicalRows)
}

// BuildTabularRowsetForExecute renders tabular output using full axis semantics.
func BuildTabularRowsetForExecute(
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rows []sql.Row,
) ([]byte, error) {
	return BuildTabularRowsetForExecuteWithOptions(translated, cube, query, rows, nil)
}

func BuildTabularRowsetForExecuteWithPayload(
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	payload any,
	renderOverride *renderOptions,
) ([]byte, bool, error) {
	source, ok := newRenderResultSource(payload)
	if !ok {
		return nil, false, nil
	}
	resp, err := buildTabularRowsetForExecuteWithSourceBody(translated, cube, query, source, renderOverride)
	if err != nil {
		return nil, true, err
	}
	return soap.BuildEnvelope(resp, ""), true, nil
}

func BuildTabularRowsetForExecuteBodyWithPayload(
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	payload any,
	renderOverride *renderOptions,
) ([]byte, bool, error) {
	source, ok := newRenderResultSource(payload)
	if !ok {
		return nil, false, nil
	}
	resp, err := buildTabularRowsetForExecuteWithSourceBody(translated, cube, query, source, renderOverride)
	return resp, true, err
}

func BuildTabularRowsetForExecuteWithOptions(
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rows []sql.Row,
	renderOverride *renderOptions,
) ([]byte, error) {
	body, err := buildTabularRowsetForExecuteWithSourceBody(translated, cube, query, newRowRenderResultSource(rows), renderOverride)
	if err != nil {
		return nil, err
	}
	return soap.BuildEnvelope(body, ""), nil
}

func buildTabularRowsetForExecuteWithSourceBody(
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	source renderResultSource,
	renderOverride *renderOptions,
) ([]byte, error) {
	if source == nil {
		source = newRowRenderResultSource(nil)
	}
	if translated == nil {
		return buildTabularRowsetWithSource(nil, source)
	}
	renderOpts := resolveRenderOptions([]*renderOptions{renderOverride})
	colAxis := analyzeAxisExpression(axisExpression(query, false))
	rowAxis := analyzeAxisExpression(axisExpression(query, true))
	colHasMeasures := colAxis.hasMeasures
	rowHasMeasures := rowAxis.hasMeasures
	layoutPlan := BuildLayoutPlan(translated)
	colDims := zipDimDefs(layoutPlan.ColumnLevels, layoutPlan.ColumnDims)
	rowDims := zipDimDefs(layoutPlan.RowLevels, layoutPlan.RowDims)

	if source.RowCount() == 0 &&
		(colHasMeasures || rowHasMeasures) &&
		query != nil &&
		query.Columns != nil &&
		query.Rows != nil &&
		query.Columns.NonEmpty &&
		query.Rows.NonEmpty {
		return renderTabularRowsetBody(nil, nil)
	}

	if translated.PresenceMode && !colHasMeasures && !rowHasMeasures {
		if columns, logicalRows, ok := buildPresenceProbeTabularRows(query, source, colDims, rowDims); ok {
			return renderTabularRowsetBody(columns, logicalRows)
		}
	}

	if colHasMeasures || rowHasMeasures {
		layout := buildAxisRenderLayoutWithSource(layoutPlan, translated, cube, query, source, nil, renderOpts)
		if columns, logicalRows, ok := buildCChildrenTabularRows(layout, translated, source, colDims); ok {
			return renderTabularRowsetBody(columns, logicalRows)
		}
		return renderTabularRowsetBodyFromLayout(layout)
	}

	return buildTabularRowsetWithSourceBody(translated, source)
}

func buildCChildrenTabularRows(
	layout axisRenderLayout,
	translated *sql.TranslatedQuery,
	source renderResultSource,
	colDims []dimDef,
) ([]string, []map[string]any, bool) {
	if translated == nil || len(layout.Axis1Tuples) == 0 || len(layout.Axis0Tuples) == 0 {
		return nil, nil, false
	}
	if len(translated.Measures) != 1 {
		return nil, nil, false
	}
	alias := translated.Measures[0]
	def, ok := translated.MeasureDefinitions[alias]
	if !ok || strings.ToLower(strings.TrimSpace(def.Agg)) != "cchildren" {
		return nil, nil, false
	}
	for _, tuple := range layout.Axis1Tuples {
		if len(tuple.Members) != 1 || tuple.Members[0].Hierarchy != "[Measures]" {
			return nil, nil, false
		}
	}

	captionField := "[Measures].[MeasuresLevel].[MEMBER_CAPTION]"
	allField := ""
	memberFields := []string{}
	for _, tuple := range layout.Axis0Tuples {
		if len(tuple.Members) == 0 {
			continue
		}
		member := tuple.Members[0]
		if member.LNum == 0 {
			allField = member.UName
			continue
		}
		memberFields = append(memberFields, member.UName)
	}
	memberFields = uniqueOrdered(memberFields)
	if len(memberFields) == 0 && len(colDims) > 0 {
		hier := hierarchyUniqueName(colDims[0].Dimension, colDims[0].Level)
		seen := map[string]struct{}{}
		for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
			raw, ok := source.Value(rowIdx, colDims[0].Alias)
			if !ok || raw == nil {
				continue
			}
			value := strings.TrimSpace(stringifyValue(raw))
			if value == "" {
				continue
			}
			field := hier + ".&[" + MemberLiteral(value) + "]"
			if _, ok := seen[field]; ok {
				continue
			}
			seen[field] = struct{}{}
			memberFields = append(memberFields, field)
		}
		memberFields = orderedSortedUnique(memberFields)
	}
	if allField == "" && len(layout.Axis0Tuples) > 0 && len(layout.Axis0Tuples[0].Members) > 0 {
		allField = layout.Axis0Tuples[0].Members[0].Hierarchy + ".[All]"
	}
	if allField == "" {
		return nil, nil, false
	}

	columns := []string{captionField, allField}
	columns = append(columns, memberFields...)
	logicalRows := []map[string]any{}
	for _, tuple := range layout.Axis1Tuples {
		row := map[string]any{}
		for _, col := range columns {
			row[col] = nil
		}
		row[captionField] = tuple.Members[0].Caption
		row[allField] = len(memberFields)
		for _, field := range memberFields {
			row[field] = 0
		}
		logicalRows = append(logicalRows, row)
	}
	return columns, logicalRows, true
}

func renderTabularRowset(columns []string, rows []map[string]any) ([]byte, error) {
	body, err := renderTabularRowsetBody(columns, rows)
	if err != nil {
		return nil, err
	}
	return soap.BuildEnvelope(body, ""), nil
}

func renderTabularRowsetBody(columns []string, rows []map[string]any) ([]byte, error) {
	tabularColumns := buildTabularColumns(columns)
	return renderTabularRowsetWithColumnsBody(tabularColumns, len(rows), func(b *strings.Builder, cols []tabularColumn) {
		for _, row := range rows {
			b.WriteString(`<row>`)
			for _, col := range cols {
				value, ok := row[col.Logical]
				if !ok || value == nil {
					continue
				}
				appendTabularRowValue(b, col, value)
			}
			b.WriteString(`</row>`)
		}
	})
}

func renderTabularRowsetFromLayout(layout axisRenderLayout) ([]byte, error) {
	body, err := renderTabularRowsetBodyFromLayout(layout)
	if err != nil {
		return nil, err
	}
	return soap.BuildEnvelope(body, ""), nil
}

func renderTabularRowsetBodyFromLayout(layout axisRenderLayout) ([]byte, error) {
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
		logicalColumns := append([]string{captionField}, axis0Fields...)
		columns := buildTabularColumns(logicalColumns)
		axis0Columns := columns[1:]
		return renderTabularRowsetWithColumnsBody(columns, len(layout.Axis1Tuples), func(b *strings.Builder, cols []tabularColumn) {
			axis0Size := len(axis0Columns)
			for rowIdx, tuple := range layout.Axis1Tuples {
				b.WriteString(`<row>`)
				appendTabularRowValue(b, cols[0], tuple.Members[0].Caption)
				for colIdx, col := range axis0Columns {
					ordinal := rowIdx*axis0Size + colIdx
					if ordinal < len(layout.CellValues) {
						appendTabularRowValue(b, col, layout.CellValues[ordinal])
					}
				}
				b.WriteString(`</row>`)
			}
		})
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

	logicalColumns := make([]string, 0, len(prefixes)*2+len(axis0Fields))
	for _, prefix := range prefixes {
		logicalColumns = append(logicalColumns, prefix+".[PARENT_UNIQUE_NAME]", prefix+".[HIERARCHY_UNIQUE_NAME]")
	}
	logicalColumns = append(logicalColumns, axis0Fields...)
	columns := buildTabularColumns(logicalColumns)
	prefixColumnPairs := make([][2]tabularColumn, 0, len(prefixes))
	colIdx := 0
	for range prefixes {
		prefixColumnPairs = append(prefixColumnPairs, [2]tabularColumn{columns[colIdx], columns[colIdx+1]})
		colIdx += 2
	}
	axis0Columns := columns[colIdx:]
	if len(layout.Axis1Tuples) == 0 {
		return renderTabularRowsetWithColumnsBody(columns, 1, func(b *strings.Builder, cols []tabularColumn) {
			b.WriteString(`<row>`)
			for idx, col := range axis0Columns {
				if idx < len(layout.CellValues) {
					appendTabularRowValue(b, col, layout.CellValues[idx])
				}
			}
			b.WriteString(`</row>`)
		})
	}

	return renderTabularRowsetWithColumnsBody(columns, len(layout.Axis1Tuples), func(b *strings.Builder, cols []tabularColumn) {
		axis0Size := len(axis0Columns)
		for rowIdx, tuple := range layout.Axis1Tuples {
			b.WriteString(`<row>`)
			for idx, member := range tuple.Members {
				if idx >= len(prefixColumnPairs) {
					break
				}
				pair := prefixColumnPairs[idx]
				if member.Hierarchy != "[Measures]" && member.LNum <= 0 {
					continue
				}
				if member.LNum > 0 {
					appendTabularRowValue(b, pair[0], member.Hierarchy+".[All]")
				}
				appendTabularRowValue(b, pair[1], member.Hierarchy)
			}
			for valueIdx, col := range axis0Columns {
				ordinal := rowIdx*axis0Size + valueIdx
				if ordinal < len(layout.CellValues) {
					appendTabularRowValue(b, col, layout.CellValues[ordinal])
				}
			}
			b.WriteString(`</row>`)
		}
	})
}

func renderTabularRowsetWithColumns(columns []tabularColumn, rowCount int, appendRows func(*strings.Builder, []tabularColumn)) ([]byte, error) {
	body, err := renderTabularRowsetWithColumnsBody(columns, rowCount, appendRows)
	if err != nil {
		return nil, err
	}
	return soap.BuildEnvelope(body, ""), nil
}

func renderTabularRowsetWithColumnsBody(columns []tabularColumn, rowCount int, appendRows func(*strings.Builder, []tabularColumn)) ([]byte, error) {
	b := borrowStringBuilder()
	defer releaseStringBuilder(b)
	width := len(columns)
	if width < 1 {
		width = 1
	}
	b.Grow(1024 + rowCount*width*64)
	b.WriteString(`<root xmlns="urn:schemas-microsoft-com:xml-analysis:rowset" xmlns:xsd="http://www.w3.org/2001/XMLSchema">`)
	b.WriteString(`<xsd:schema xmlns:sql="urn:schemas-microsoft-com:xml-sql" targetNamespace="urn:schemas-microsoft-com:xml-analysis:rowset" elementFormDefault="qualified" xmlns="urn:schemas-microsoft-com:xml-analysis:rowset">`)
	b.WriteString(`<xsd:element name="root"><xsd:complexType><xsd:sequence minOccurs="0" maxOccurs="unbounded"><xsd:element name="row" type="row"/></xsd:sequence></xsd:complexType></xsd:element>`)
	b.WriteString(`<xsd:complexType name="row"><xsd:sequence>`)
	for _, col := range columns {
		b.WriteString(`<xsd:element name="`)
		b.WriteString(col.XMLName)
		if col.Numeric {
			b.WriteString(`" type="xsd:double" minOccurs="0" sql:field="`)
		} else {
			b.WriteString(`" type="xsd:string" minOccurs="0" sql:field="`)
		}
		b.WriteString(escapeAttr(col.Logical))
		b.WriteString(`"/>`)
	}
	b.WriteString(`</xsd:sequence></xsd:complexType></xsd:schema>`)
	appendRows(b, columns)
	b.WriteString(`</root>`)
	return soap.BuildExecuteResponseBody([]byte(b.String())), nil
}

func buildTabularColumns(logicalColumns []string) []tabularColumn {
	columns := make([]tabularColumn, 0, len(logicalColumns))
	usedXMLNames := map[string]struct{}{}
	for idx, logical := range logicalColumns {
		base := xmlRowFieldName(logical, idx)
		name := base
		suffix := 2
		for {
			if _, exists := usedXMLNames[name]; !exists {
				break
			}
			name = fmt.Sprintf("%s_%d", base, suffix)
			suffix++
		}
		usedXMLNames[name] = struct{}{}
		columns = append(columns, tabularColumn{Logical: logical, XMLName: name})
	}
	return columns
}

func appendTabularRowValue(b *strings.Builder, col tabularColumn, value any) {
	if value == nil {
		return
	}
	text := stringifyValue(value)
	if col.Numeric {
		switch text {
		case "inf":
			text = "INF"
		case "-inf":
			text = "-INF"
		case "nan":
			text = "NaN"
		}
	}
	b.WriteString(`<`)
	b.WriteString(col.XMLName)
	b.WriteString(`>`)
	b.WriteString(escapeText(text))
	b.WriteString(`</`)
	b.WriteString(col.XMLName)
	b.WriteString(`>`)
}

type tabularColumn struct {
	Numeric bool
	Source  string
	Logical string
	XMLName string
}

type tabularLayout struct {
	Columns []tabularColumn
}

func buildTabularLayout(translated *sql.TranslatedQuery, source renderResultSource) tabularLayout {
	sourceToLogical := map[string]string{}
	orderedSources := []string{}

	if translated != nil {
		for i, alias := range translated.Dimensions {
			logical := alias
			if i < len(translated.DimensionLevels) {
				dl := translated.DimensionLevels[i]
				if strings.TrimSpace(dl.Dimension) != "" && strings.TrimSpace(dl.Level) != "" {
					logical = fmt.Sprintf("[%s].[%s]", dl.Dimension, dl.Level)
				}
			}
			if _, exists := sourceToLogical[alias]; !exists {
				sourceToLogical[alias] = logical
				orderedSources = append(orderedSources, alias)
			}
		}
		for _, alias := range uniqueOrdered(translated.Measures) {
			caption := strings.TrimSpace(translated.MeasureDisplayNames[alias])
			if caption == "" {
				caption = alias
			}
			logical := fmt.Sprintf("[Measures].[%s]", caption)
			if _, exists := sourceToLogical[alias]; !exists {
				sourceToLogical[alias] = logical
				orderedSources = append(orderedSources, alias)
			}
		}
	}

	extras := collectUnknownSourceKeys(source, sourceToLogical)
	for _, key := range extras {
		sourceToLogical[key] = key
		orderedSources = append(orderedSources, key)
	}

	columns := make([]tabularColumn, 0, len(orderedSources))
	usedXMLNames := map[string]struct{}{}
	for idx, sourceName := range orderedSources {
		logical := sourceToLogical[sourceName]
		base := xmlRowFieldName(logical, idx)
		name := base
		suffix := 2
		for {
			if _, exists := usedXMLNames[name]; !exists {
				break
			}
			name = fmt.Sprintf("%s_%d", base, suffix)
			suffix++
		}
		usedXMLNames[name] = struct{}{}
		columns = append(columns, tabularColumn{
			Source:  sourceName,
			Logical: logical,
			XMLName: name,
		})
	}
	return tabularLayout{Columns: columns}
}

func collectUnknownSourceKeys(source renderResultSource, known map[string]string) []string {
	if source == nil {
		return nil
	}
	seen := map[string]struct{}{}
	keys := []string{}
	for _, key := range source.Columns() {
		if _, exists := known[key]; exists {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func buildPresenceProbeTabularRows(
	query *mdx.MdxQuery,
	source renderResultSource,
	colDims []dimDef,
	rowDims []dimDef,
) ([]string, []map[string]any, bool) {
	stringRows := stringRowsFromSource(source)

	if len(colDims) == 1 && len(rowDims) == 0 {
		columns, logicalRows := buildSingleDimPresenceProbe(query, stringRows, colDims[0])
		return columns, logicalRows, true
	}
	if len(colDims) > 1 && len(rowDims) == 0 {
		columns, logicalRows := buildMultiDimPresenceProbe(stringRows, colDims)
		return columns, logicalRows, true
	}
	if len(colDims) == 1 && len(rowDims) > 0 {
		columns, logicalRows := buildPresencePivotMatrix(query, stringRows, colDims[0], rowDims)
		return columns, logicalRows, true
	}
	return nil, nil, false
}

func stringRowsFromSource(source renderResultSource) []map[string]string {
	if source == nil || source.RowCount() == 0 {
		return nil
	}
	aliases := source.Columns()
	rows := make([]map[string]string, 0, source.RowCount())
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		row := make(map[string]string, len(aliases))
		for _, alias := range aliases {
			row[alias] = source.StringValue(rowIdx, alias)
		}
		rows = append(rows, row)
	}
	return rows
}

func buildSingleDimPresenceProbe(query *mdx.MdxQuery, rows []map[string]string, dim dimDef) ([]string, []map[string]any) {
	hier := hierarchyUniqueName(dim.Dimension, dim.Level)
	allCol := hier + ".[All]"
	mode := singleDimProbeMode(query)
	includeAll := mode == "all_plus_members" || mode == "all_only"
	includeMembers := mode == "all_plus_members" || mode == "members_only"

	memberValues := orderedSortedUnique(aliasValues(rows, dim.Alias))
	memberCols := []string{}
	for _, value := range memberValues {
		memberCols = append(memberCols, hier+".&["+MemberLiteral(value)+"]")
	}

	columns := []string{}
	if includeAll {
		columns = append(columns, allCol)
	}
	if includeMembers {
		columns = append(columns, memberCols...)
	}
	row := map[string]any{}
	for _, col := range columns {
		row[col] = nil
	}
	presentValue := any(nil)
	if len(rows) > 0 && mode == "all_plus_members" {
		presentValue = 1
	}
	if includeAll {
		row[allCol] = presentValue
	}
	if includeMembers {
		for _, col := range memberCols {
			row[col] = presentValue
		}
	}
	return columns, []map[string]any{row}
}

func singleDimProbeMode(query *mdx.MdxQuery) string {
	raw := strings.ToUpper(strings.TrimSpace(queryRawColumns(query)))
	if strings.Contains(raw, "DRILLDOWNLEVEL(") || strings.Contains(raw, "DRILLDOWNMEMBER(") {
		return "all_plus_members"
	}
	if strings.Contains(raw, "[(ALL)].MEMBERS") {
		return "all_only"
	}
	if strings.Contains(raw, ".CHILDREN") {
		return "members_only"
	}
	return "all_plus_members"
}

func buildMultiDimPresenceProbe(rows []map[string]string, colDims []dimDef) ([]string, []map[string]any) {
	first := colDims[0]
	rest := colDims[1:]
	firstHier := hierarchyUniqueName(first.Dimension, first.Level)
	firstValues := orderedSortedUnique(aliasValues(rows, first.Alias))

	restAliases := make([]string, 0, len(rest))
	restHiers := make([]string, 0, len(rest))
	for _, dim := range rest {
		restAliases = append(restAliases, dim.Alias)
		restHiers = append(restHiers, hierarchyUniqueName(dim.Dimension, dim.Level))
	}
	restRows := uniqueStringTuples(rows, restAliases)

	allParts := []string{firstHier + ".[All]"}
	for _, hier := range restHiers {
		allParts = append(allParts, hier+".[All]")
	}
	columns := []string{strings.Join(allParts, ".")}
	seen := map[string]struct{}{columns[0]: {}}

	appendUnique := func(col string) {
		if _, ok := seen[col]; ok {
			return
		}
		seen[col] = struct{}{}
		columns = append(columns, col)
	}

	var emitDeep func(prefixMembers []string, depth int, prefixVals []string)
	emitDeep = func(prefixMembers []string, depth int, prefixVals []string) {
		if depth >= len(rest) {
			return
		}
		values := restProbeValues(restRows, depth, prefixVals)
		if len(values) == 0 {
			return
		}
		remainingHiers := restHiers[depth+1:]
		dim := rest[depth]
		for _, value := range values {
			member := hierarchyUniqueName(dim.Dimension, dim.Level) + ".&[" + MemberLiteral(value) + "]"
			currentMembers := append(append([]string{}, prefixMembers...), member)
			parts := append([]string{}, currentMembers...)
			for _, hier := range remainingHiers {
				parts = append(parts, hier+".[All]")
			}
			appendUnique(strings.Join(parts, "."))
			if depth+1 < len(rest) {
				nextPrefixVals := append(append([]string{}, prefixVals...), value)
				emitDeep(currentMembers, depth+1, nextPrefixVals)
			}
		}
	}

	for _, firstValue := range firstValues {
		firstMember := firstHier + ".&[" + MemberLiteral(firstValue) + "]"
		parts := []string{firstMember}
		for _, hier := range restHiers {
			parts = append(parts, hier+".[All]")
		}
		appendUnique(strings.Join(parts, "."))
		emitDeep([]string{firstMember}, 0, []string{})
	}

	row := map[string]any{}
	present := any(nil)
	if len(rows) > 0 {
		present = 1
	}
	for _, col := range columns {
		row[col] = present
	}
	return columns, []map[string]any{row}
}

func restProbeValues(restRows [][]string, depth int, prefix []string) []string {
	values := []string{}
	for _, row := range restRows {
		if depth >= len(row) {
			continue
		}
		match := true
		for i := 0; i < len(prefix) && i < len(row); i++ {
			if row[i] != prefix[i] {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		values = append(values, row[depth])
	}
	return orderedSortedUnique(values)
}

func buildPresencePivotMatrix(
	query *mdx.MdxQuery,
	rows []map[string]string,
	colDim dimDef,
	rowDims []dimDef,
) ([]string, []map[string]any) {
	colHier := hierarchyUniqueName(colDim.Dimension, colDim.Level)
	allCol := colHier + ".[All]"
	colValues := orderedSortedUnique(aliasValues(rows, colDim.Alias))
	memberCols := make([]string, 0, len(colValues))
	for _, v := range colValues {
		memberCols = append(memberCols, colHier+".&["+MemberLiteral(v)+"]")
	}

	rowPropCols := []string{}
	for _, rowDim := range rowDims {
		hier := hierarchyUniqueName(rowDim.Dimension, rowDim.Level)
		rowPropCols = append(rowPropCols, hier+".["+rowDim.Level+"]"+".[PARENT_UNIQUE_NAME]")
		rowPropCols = append(rowPropCols, hier+".["+rowDim.Level+"]"+".[HIERARCHY_UNIQUE_NAME]")
	}
	columns := append(append(append([]string{}, rowPropCols...), allCol), memberCols...)

	existsByCol := map[string][][]string{}
	rowAliases := dimAliases(rowDims)
	for _, row := range rows {
		rowKey := make([]string, 0, len(rowAliases))
		for _, alias := range rowAliases {
			rowKey = append(rowKey, row[alias])
		}
		colKey := row[colDim.Alias]
		existsByCol[colKey] = append(existsByCol[colKey], rowKey)
	}

	ignorePrefix := len(rowDims)
	if len(collectDrilldowns(axisExpressionValue(axisExpression(query, true)))) > 0 {
		if len(rowDims) > 1 {
			ignorePrefix = len(rowDims) - 1
		} else {
			ignorePrefix = 0
		}
	}

	rowValueLists := [][]string{}
	for idx, rowDim := range rowDims {
		values := orderedSortedUnique(aliasValues(rows, rowDim.Alias))
		if idx > 0 {
			values = append([]string{""}, values...)
		}
		rowValueLists = append(rowValueLists, values)
	}

	logicalRows := []map[string]any{}
	total := map[string]any{}
	for _, col := range columns {
		total[col] = nil
	}
	if len(rows) > 0 {
		total[allCol] = 1
		for _, memberCol := range memberCols {
			total[memberCol] = 1
		}
	}
	logicalRows = append(logicalRows, total)

	for _, rowKey := range cartesianProduct(rowValueLists) {
		out := map[string]any{}
		for _, col := range columns {
			out[col] = nil
		}
		for idx, rowDim := range rowDims {
			if idx >= len(rowKey) || rowKey[idx] == "" {
				continue
			}
			hier := hierarchyUniqueName(rowDim.Dimension, rowDim.Level)
			out[rowPropCols[idx*2]] = hier + ".[All]"
			out[rowPropCols[idx*2+1]] = hier
		}

		hasAny := false
		for colIdx, colValue := range colValues {
			memberCol := memberCols[colIdx]
			for _, actual := range existsByCol[colValue] {
				if tupleTemplateMatches(rowKey, actual, ignorePrefix) {
					out[memberCol] = 1
					hasAny = true
					break
				}
			}
		}
		if hasAny {
			out[allCol] = 1
		}
		logicalRows = append(logicalRows, out)
	}
	return columns, logicalRows
}

func tupleTemplateMatches(template []string, actual []string, ignorePrefix int) bool {
	limit := len(template)
	if len(actual) < limit {
		limit = len(actual)
	}
	for idx := 0; idx < limit; idx++ {
		if idx < ignorePrefix {
			continue
		}
		if template[idx] == "" {
			continue
		}
		if template[idx] != actual[idx] {
			return false
		}
	}
	return true
}

func aliasValues(rows []map[string]string, alias string) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if alias == "" {
			continue
		}
		out = append(out, row[alias])
	}
	return out
}

func uniqueStringTuples(rows []map[string]string, aliases []string) [][]string {
	if len(aliases) == 0 {
		return [][]string{{}}
	}
	out := [][]string{}
	seen := map[string]struct{}{}
	for _, row := range rows {
		item := make([]string, 0, len(aliases))
		for _, alias := range aliases {
			item = append(item, row[alias])
		}
		key := encodeTuple(item)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}

func cartesianProduct(lists [][]string) [][]string {
	if len(lists) == 0 {
		return [][]string{{}}
	}
	out := [][]string{{}}
	for _, list := range lists {
		if len(list) == 0 {
			return nil
		}
		next := [][]string{}
		for _, prefix := range out {
			for _, value := range list {
				item := make([]string, 0, len(prefix)+1)
				item = append(item, prefix...)
				item = append(item, value)
				next = append(next, item)
			}
		}
		out = next
	}
	return out
}

func xmlRowFieldName(name string, idx int) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Sprintf("F%d", idx)
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	out := b.String()
	if out == "" {
		return fmt.Sprintf("F%d", idx)
	}
	if out[0] >= '0' && out[0] <= '9' {
		return "F_" + out
	}
	return out
}

func escapeText(value string) string {
	repl := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
	)
	return repl.Replace(value)
}

func escapeAttr(value string) string {
	repl := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
	)
	return repl.Replace(value)
}
