package execute

import (
	"strings"

	"piv/internal/datalimit"
	"piv/internal/mdx"
	sqlbackend "piv/internal/sql"
)

const dataLimitSyntheticAlias = "__piv_data_limit"

func tryPrepareDataLimitMembersExecute(prepared *preparedExecutePlan) (*preparedExecutePlan, executeSQLResult, bool) {
	if prepared == nil || prepared.Query == nil {
		return nil, executeSQLResult{}, false
	}
	if axis, measureAlias, ok := dataLimitChildrenCountAxis(prepared.Query); ok {
		return buildDataLimitChildrenCountExecute(prepared, axis, measureAlias)
	}
	axis, memberSet, ok := dataLimitMembersAxis(prepared.Query)
	if !ok {
		return nil, executeSQLResult{}, false
	}

	measureAlias := "__PivotExists"
	return buildDataLimitSyntheticExecute(prepared, axis, measureAlias, true, nil, memberSet)
}

func buildDataLimitSyntheticExecute(
	prepared *preparedExecutePlan,
	axis visibleAxisLimitKind,
	measureAlias string,
	presenceMode bool,
	measureDefinitions map[string]sqlbackend.MeasureDefinition,
	memberSet dataLimitSyntheticMemberSet,
) (*preparedExecutePlan, executeSQLResult, bool) {
	if prepared == nil || prepared.Query == nil || measureAlias == "" {
		return nil, executeSQLResult{}, false
	}
	choices := datalimit.MemberChoices()
	if memberSet == dataLimitSyntheticMemberSetAll {
		choices = nil
	} else if memberSet == dataLimitSyntheticMemberSetEmpty {
		choices = nil
	}
	rowCount := len(choices)
	if memberSet == dataLimitSyntheticMemberSetAll {
		rowCount = 1
	}
	rows := make([]sqlbackend.Row, 0, rowCount)
	stringRows := make([]map[string]string, 0, rowCount)
	if memberSet == dataLimitSyntheticMemberSetAll {
		rows = append(rows, sqlbackend.Row{
			dataLimitSyntheticAlias: "",
			measureAlias:            1,
		})
		stringRows = append(stringRows, map[string]string{
			dataLimitSyntheticAlias: "",
			measureAlias:            "1",
		})
	}
	for _, choice := range choices {
		rows = append(rows, sqlbackend.Row{
			dataLimitSyntheticAlias: choice.Name,
			measureAlias:            1,
		})
		stringRows = append(stringRows, map[string]string{
			dataLimitSyntheticAlias: choice.Name,
			measureAlias:            "1",
		})
	}

	level := sqlbackend.DimensionLevel{Dimension: datalimit.DimensionName, Level: datalimit.LevelName}
	translated := &sqlbackend.TranslatedQuery{
		Columns:              []string{dataLimitSyntheticAlias, measureAlias},
		Measures:             []string{measureAlias},
		Dimensions:           []string{dataLimitSyntheticAlias},
		DimensionLevels:      []sqlbackend.DimensionLevel{level},
		PresenceMode:         presenceMode,
		DimensionSQL:         map[string]string{dataLimitSyntheticAlias: qIdent(dataLimitSyntheticAlias)},
		MeasureSQL:           map[string]string{measureAlias: "1"},
		MeasureDisplayNames:  map[string]string{measureAlias: measureAlias},
		MeasureDefinitions:   measureDefinitions,
		MeasureFormatColumns: map[string]string{},
	}
	if translated.MeasureDefinitions == nil {
		translated.MeasureDefinitions = map[string]sqlbackend.MeasureDefinition{}
	}
	layout := LayoutPlan{
		MeasureAliases:              []string{measureAlias},
		MeasureCaptions:             []string{measureAlias},
		SuppressMeasureAxisFallback: memberSet == dataLimitSyntheticMemberSetEmpty,
	}
	if axis == visibleAxisLimitAxis1 {
		translated.RowDimensions = []string{dataLimitSyntheticAlias}
		translated.RowDimensionLevels = []sqlbackend.DimensionLevel{level}
		layout.RowDims = []string{dataLimitSyntheticAlias}
		layout.RowLevels = []sqlbackend.DimensionLevel{level}
	} else {
		translated.ColumnDimensions = []string{dataLimitSyntheticAlias}
		translated.ColumnDimensionLevels = []sqlbackend.DimensionLevel{level}
		layout.ColumnDims = []string{dataLimitSyntheticAlias}
		layout.ColumnLevels = []sqlbackend.DimensionLevel{level}
	}

	synthetic := &preparedExecutePlan{
		Query:      prepared.Query,
		Cube:       prepared.Cube,
		Translated: translated,
		Layout:     layout,
	}
	return synthetic, executeSQLResult{
		RenderSource: dataLimitMembersSource{rows: rows, stringRows: stringRows, measureAlias: measureAlias},
		QueryProfile: sqlbackend.QueryProfile{
			Rows: len(rows),
		},
	}, true
}

func buildDataLimitChildrenCountExecute(
	prepared *preparedExecutePlan,
	axis visibleAxisLimitKind,
	measureAlias string,
) (*preparedExecutePlan, executeSQLResult, bool) {
	if prepared == nil || prepared.Query == nil || measureAlias == "" {
		return nil, executeSQLResult{}, false
	}
	choices := datalimit.MemberChoices()
	rows := make([]sqlbackend.Row, 0, len(choices))
	stringRows := make([]map[string]string, 0, len(choices))
	for _, choice := range choices {
		rows = append(rows, sqlbackend.Row{
			dataLimitSyntheticAlias: choice.Name,
			measureAlias:            1,
		})
		stringRows = append(stringRows, map[string]string{
			dataLimitSyntheticAlias: choice.Name,
			measureAlias:            "1",
		})
	}
	level := sqlbackend.DimensionLevel{Dimension: datalimit.DimensionName, Level: datalimit.LevelName}
	translated := &sqlbackend.TranslatedQuery{
		Columns:              []string{dataLimitSyntheticAlias, measureAlias},
		Measures:             []string{measureAlias},
		Dimensions:           []string{dataLimitSyntheticAlias},
		DimensionLevels:      []sqlbackend.DimensionLevel{level},
		DimensionSQL:         map[string]string{dataLimitSyntheticAlias: qIdent(dataLimitSyntheticAlias)},
		MeasureSQL:           map[string]string{measureAlias: "1"},
		MeasureDisplayNames:  map[string]string{measureAlias: measureAlias},
		MeasureDefinitions:   map[string]sqlbackend.MeasureDefinition{measureAlias: {Agg: "cchildren", Column: dataLimitSyntheticAlias}},
		MeasureFormatColumns: map[string]string{},
	}
	layout := LayoutPlan{
		MeasureAliases:  []string{measureAlias},
		MeasureCaptions: []string{measureAlias},
	}
	if axis == visibleAxisLimitAxis1 {
		translated.RowDimensions = []string{dataLimitSyntheticAlias}
		translated.RowDimensionLevels = []sqlbackend.DimensionLevel{level}
		layout.RowDims = []string{dataLimitSyntheticAlias}
		layout.RowLevels = []sqlbackend.DimensionLevel{level}
	} else {
		translated.ColumnDimensions = []string{dataLimitSyntheticAlias}
		translated.ColumnDimensionLevels = []sqlbackend.DimensionLevel{level}
		layout.ColumnDims = []string{dataLimitSyntheticAlias}
		layout.ColumnLevels = []sqlbackend.DimensionLevel{level}
	}

	synthetic := &preparedExecutePlan{
		Query:      prepared.Query,
		Cube:       prepared.Cube,
		Translated: translated,
		Layout:     layout,
	}
	return synthetic, executeSQLResult{
		RenderSource: dataLimitMembersSource{rows: rows, stringRows: stringRows, measureAlias: measureAlias},
		QueryProfile: sqlbackend.QueryProfile{
			Rows: len(rows),
		},
	}, true
}

func dataLimitChildrenCountAxis(query *mdx.MdxQuery) (visibleAxisLimitKind, string, bool) {
	if query == nil {
		return visibleAxisLimitNone, "", false
	}
	measureAlias := dataLimitChildrenCountMeasure(query.RawStatement)
	if measureAlias == "" {
		return visibleAxisLimitNone, "", false
	}
	if axisExpressionRequestsDataLimitAscendants(query.Columns, queryRawColumns(query)) {
		return visibleAxisLimitAxis0, measureAlias, true
	}
	if axisExpressionRequestsDataLimitAscendants(query.Rows, query.RawRowsExpr) {
		return visibleAxisLimitAxis1, measureAlias, true
	}
	upper := strings.ToUpper(query.RawStatement)
	if strings.Contains(upper, "ASCENDANTS(") && strings.Contains(upper, "[DATA LIMIT]") {
		if strings.Contains(upper, " ON COLUMNS") {
			return visibleAxisLimitAxis0, measureAlias, true
		}
		if strings.Contains(upper, " ON ROWS") {
			return visibleAxisLimitAxis1, measureAlias, true
		}
	}
	return visibleAxisLimitNone, "", false
}

func dataLimitChildrenCountMeasure(statement string) string {
	matches := withMemberChildrenCountRE.FindAllStringSubmatch(statement, -1)
	for _, match := range matches {
		if len(match) < 4 {
			continue
		}
		measureAlias := strings.TrimSpace(match[1])
		dimName := strings.TrimSpace(match[2])
		hierarchyName := strings.TrimSpace(match[3])
		if measureAlias == "" || !datalimit.IsDataLimitRef(dimName, hierarchyName, "") {
			continue
		}
		return measureAlias
	}
	return ""
}

func axisExpressionRequestsDataLimitAscendants(axis *mdx.AxisExpression, raw string) bool {
	if axis == nil {
		return false
	}
	upper := strings.ToUpper(raw)
	if !strings.Contains(upper, "ASCENDANTS(") || !strings.Contains(upper, "[DATA LIMIT]") {
		return false
	}
	return true
}

type dataLimitMembersSource struct {
	rows         []sqlbackend.Row
	stringRows   []map[string]string
	measureAlias string
}

func (s dataLimitMembersSource) RowCount() int {
	return len(s.rows)
}

func (s dataLimitMembersSource) Columns() []string {
	measureAlias := strings.TrimSpace(s.measureAlias)
	if measureAlias == "" {
		measureAlias = "__PivotExists"
	}
	return []string{dataLimitSyntheticAlias, measureAlias}
}

func (s dataLimitMembersSource) DistinctKeys(aliases []string, _ bool) [][]string {
	if len(aliases) == 0 {
		return [][]string{{}}
	}
	out := make([][]string, 0, len(s.stringRows))
	for _, row := range s.stringRows {
		key := make([]string, len(aliases))
		for idx, alias := range aliases {
			value := row[alias]
			if value == "" {
				value = tupleNilSentinel
			}
			key[idx] = value
		}
		out = append(out, key)
	}
	return out
}

func (s dataLimitMembersSource) Value(rowIdx int, alias string) (any, bool) {
	if rowIdx < 0 || rowIdx >= len(s.rows) {
		return nil, false
	}
	value, ok := s.rows[rowIdx][alias]
	return value, ok
}

func (s dataLimitMembersSource) StringValue(rowIdx int, alias string) string {
	if rowIdx < 0 || rowIdx >= len(s.stringRows) {
		return ""
	}
	return s.stringRows[rowIdx][alias]
}

type dataLimitSyntheticMemberSet int

const (
	dataLimitSyntheticMemberSetNone dataLimitSyntheticMemberSet = iota
	dataLimitSyntheticMemberSetAll
	dataLimitSyntheticMemberSetChoices
	dataLimitSyntheticMemberSetEmpty
)

func dataLimitMembersAxis(query *mdx.MdxQuery) (visibleAxisLimitKind, dataLimitSyntheticMemberSet, bool) {
	if query == nil {
		return visibleAxisLimitNone, dataLimitSyntheticMemberSetNone, false
	}
	if memberSet := axisExpressionRequestsDataLimitMembers(query.Rows); memberSet != dataLimitSyntheticMemberSetNone {
		return visibleAxisLimitAxis1, memberSet, true
	}
	if memberSet := axisExpressionRequestsDataLimitMembers(query.Columns); memberSet != dataLimitSyntheticMemberSetNone {
		return visibleAxisLimitAxis0, memberSet, true
	}
	return visibleAxisLimitNone, dataLimitSyntheticMemberSetNone, false
}

func axisExpressionRequestsDataLimitMembers(axis *mdx.AxisExpression) dataLimitSyntheticMemberSet {
	if axis == nil {
		return dataLimitSyntheticMemberSetNone
	}
	return expressionRequestsDataLimitMembers(axis.Expression)
}

func expressionRequestsDataLimitMembers(expr any) dataLimitSyntheticMemberSet {
	found := dataLimitSyntheticMemberSetNone
	var walk func(any)
	walk = func(node any) {
		if found == dataLimitSyntheticMemberSetChoices {
			return
		}
		switch v := node.(type) {
		case mdx.MembersFunction:
			found = mergeDataLimitSyntheticMemberSet(found, dataLimitMembersFunctionSet(v.MemberRef))
		case *mdx.MembersFunction:
			if v != nil {
				found = mergeDataLimitSyntheticMemberSet(found, dataLimitMembersFunctionSet(v.MemberRef))
			}
		case mdx.ChildrenFunction:
			found = mergeDataLimitSyntheticMemberSet(found, dataLimitChildrenFunctionSet(v.MemberRef))
		case *mdx.ChildrenFunction:
			if v != nil {
				found = mergeDataLimitSyntheticMemberSet(found, dataLimitChildrenFunctionSet(v.MemberRef))
			}
		case mdx.MemberRef:
			found = mergeDataLimitSyntheticMemberSet(found, dataLimitMemberRefSet(v))
		case *mdx.MemberRef:
			if v != nil {
				found = mergeDataLimitSyntheticMemberSet(found, dataLimitMemberRefSet(*v))
			}
		case mdx.SetExpression:
			for _, item := range v.Items {
				walk(item)
			}
		case *mdx.SetExpression:
			if v != nil {
				for _, item := range v.Items {
					walk(item)
				}
			}
		case mdx.Hierarchize:
			walk(v.InnerSet)
		case *mdx.Hierarchize:
			if v != nil {
				walk(v.InnerSet)
			}
		case mdx.DrillDownMember:
			walk(v.BaseSet)
			if v.ExpandMember != nil {
				walk(*v.ExpandMember)
			}
			walk(v.ExpandSet)
			if v.TargetHierarchy != nil {
				walk(*v.TargetHierarchy)
			}
		case *mdx.DrillDownMember:
			if v != nil {
				walk(*v)
			}
		case mdx.DrillDownLevel:
			walk(v.BaseSet)
		case *mdx.DrillDownLevel:
			if v != nil {
				walk(v.BaseSet)
			}
		case mdx.CrossJoin:
			for _, set := range v.Sets {
				walk(set)
			}
		case *mdx.CrossJoin:
			if v != nil {
				for _, set := range v.Sets {
					walk(set)
				}
			}
		}
	}
	walk(expr)
	return found
}

func mergeDataLimitSyntheticMemberSet(left, right dataLimitSyntheticMemberSet) dataLimitSyntheticMemberSet {
	if left == dataLimitSyntheticMemberSetChoices || right == dataLimitSyntheticMemberSetChoices {
		return dataLimitSyntheticMemberSetChoices
	}
	if left == dataLimitSyntheticMemberSetEmpty || right == dataLimitSyntheticMemberSetEmpty {
		return dataLimitSyntheticMemberSetEmpty
	}
	if left == dataLimitSyntheticMemberSetAll || right == dataLimitSyntheticMemberSetAll {
		return dataLimitSyntheticMemberSetAll
	}
	return dataLimitSyntheticMemberSetNone
}

func dataLimitMembersFunctionSet(ref mdx.MemberRef) dataLimitSyntheticMemberSet {
	if !dataLimitMemberRef(ref) {
		return dataLimitSyntheticMemberSetNone
	}
	if dataLimitAllLevelMembersRef(ref) {
		return dataLimitSyntheticMemberSetAll
	}
	return dataLimitSyntheticMemberSetChoices
}

func dataLimitChildrenFunctionSet(ref mdx.MemberRef) dataLimitSyntheticMemberSet {
	if !dataLimitMemberRef(ref) {
		return dataLimitSyntheticMemberSetNone
	}
	if _, ok := datalimit.MemberLimit(ref.Member); ok {
		return dataLimitSyntheticMemberSetEmpty
	}
	return dataLimitSyntheticMemberSetChoices
}

func dataLimitMemberRefSet(ref mdx.MemberRef) dataLimitSyntheticMemberSet {
	if !dataLimitMemberRef(ref) {
		return dataLimitSyntheticMemberSetNone
	}
	return dataLimitSyntheticMemberSetChoices
}

func dataLimitMemberRef(ref mdx.MemberRef) bool {
	return datalimit.IsDataLimitRef(ref.Dimension, ref.Hierarchy, ref.Level) ||
		datalimit.IsHierarchyAllMember(ref.Member) ||
		dataLimitRefHasLimitMember(ref)
}

func dataLimitRefHasLimitMember(ref mdx.MemberRef) bool {
	_, ok := datalimit.MemberLimit(ref.Member)
	return ok
}

func dataLimitAllLevelMembersRef(ref mdx.MemberRef) bool {
	if strings.TrimSpace(ref.Member) != "" || ref.HasMemberKey {
		return false
	}
	level := strings.TrimSpace(ref.Level)
	return strings.EqualFold(level, "(All)") || strings.EqualFold(level, "All")
}
