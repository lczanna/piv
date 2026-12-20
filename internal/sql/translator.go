package sql

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"piv/internal/mdx"
	"piv/internal/model"
)

var (
	bracketPartsRE       = regexp.MustCompile(`\[([^\]]+)\]`)
	sqlFunctionCallRE    = regexp.MustCompile(`(?i)^[A-Z_][A-Z0-9_]*\(`)
	numericMemberTokenRE = regexp.MustCompile(`[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?`)
)

// MeasureDefinition tracks one projected measure definition.
type MeasureDefinition struct {
	Agg    string
	Column string
}

// DimensionLevel tracks dimension+level names in projection order.
type DimensionLevel struct {
	Dimension string
	Level     string
}

// TranslatedQuery is SQL plus metadata derived from MDX.
type TranslatedQuery struct {
	SQL string

	SourceSQL         string
	WhereSQL          string
	HavingSQL         string
	FilterExpressions []string // physical expressions used by the translated slicer predicates

	Columns          []string
	Measures         []string
	Dimensions       []string
	RowDimensions    []string
	ColumnDimensions []string

	DimensionLevels       []DimensionLevel
	RowDimensionLevels    []DimensionLevel
	ColumnDimensionLevels []DimensionLevel
	PresenceMode          bool

	DimensionSQL         map[string]string
	MeasureSQL           map[string]string
	MeasureDefinitions   map[string]MeasureDefinition
	MeasureDisplayNames  map[string]string
	MeasureFormatColumns map[string]string
}

type measureSpec struct {
	Name string
	Agg  string
	Col  string
}

type dimLevel struct {
	Dim   string
	Level string
	Col   string
}

// Translator converts parsed MDX into SQL.
type Translator struct {
	Cube    *model.CubeConfig
	Backend string
}

// NewTranslator constructs a new translator.
func NewTranslator(cube *model.CubeConfig, backend string) *Translator {
	if backend == "" {
		backend = "duckdb"
	}
	return &Translator{
		Cube:    cube,
		Backend: backend,
	}
}

// DimensionAlias is shared with speculative drill projections.
func DimensionAlias(dimension, level string) string {
	return strings.ReplaceAll(dimension+"_"+level, " ", "_")
}

// Translate converts one MDX query into SQL and projection metadata.
func (t *Translator) Translate(query *mdx.MdxQuery) (*TranslatedQuery, error) {
	table, err := t.Cube.GetTable(t.Backend)
	if err != nil {
		return nil, err
	}
	return t.translate(query, table, nil), nil
}

// TranslateAggregate uses the same projection, filters, grouping and format
// rules as the fact query. Every requested measure must have a rollup.
func (t *Translator) TranslateAggregate(query *mdx.MdxQuery, table string, rollups map[MeasureDefinition]string) *TranslatedQuery {
	return t.translate(query, table, rollups)
}

func (t *Translator) translate(query *mdx.MdxQuery, table string, rollups map[MeasureDefinition]string) *TranslatedQuery {
	withMeasures := query.WithMeasures
	measures := t.extractMeasures(query.Columns, withMeasures)
	if len(measures) == 0 && query.Rows != nil {
		measures = t.extractMeasures(query.Rows, withMeasures)
	}
	if len(measures) == 0 {
		measures = t.extractSlicerMeasures(query.Slicer, withMeasures)
	}

	presenceMode := false
	if len(measures) == 0 {
		measures = []measureSpec{{Name: "__PivotExists", Agg: "literal", Col: "1"}}
		presenceMode = true
	}

	rowDimLevels := []dimLevel{}
	if query.Rows != nil {
		rowDimLevels = append(rowDimLevels, t.extractDimensions(query.Rows)...)
	}
	colDimLevels := []dimLevel{}
	if query.Columns != nil {
		colDimLevels = append(colDimLevels, t.extractDimensions(query.Columns)...)
	}
	rowDimLevels = dedupeDimLevels(rowDimLevels)
	colDimLevels = dedupeDimLevels(colDimLevels)
	dimLevels := dedupeDimLevels(append(append([]dimLevel{}, rowDimLevels...), colDimLevels...))

	selectParts := []string{}
	resultCols := []string{}
	resultMeasures := []string{}
	resultDims := []string{}
	resultRowDims := []string{}
	resultColDims := []string{}
	seenRowAliases := map[string]struct{}{}
	seenColAliases := map[string]struct{}{}
	dimensionSQL := map[string]string{}

	rowKeys := map[string]struct{}{}
	for _, d := range rowDimLevels {
		rowKeys[dimLevelKey(d)] = struct{}{}
	}
	colKeys := map[string]struct{}{}
	for _, d := range colDimLevels {
		colKeys[dimLevelKey(d)] = struct{}{}
	}

	measureDefs := map[string]MeasureDefinition{}
	measureDisplay := map[string]string{}
	measureFormatCols := map[string]string{}
	measureSQL := map[string]string{}
	emitMeasureFmt := envFlag("PIV_SQL_FMTVALUE", false) && queryRequestsFormattedCellValue(query)
	emitCountFmtInSQL := envFlag("PIV_SQL_FMTVALUE_COUNT_IN_SQL", false)

	for _, d := range dimLevels {
		alias := DimensionAlias(d.Dim, d.Level)
		expr := t.sqlColumnExpr(d.Col)
		dimensionSQL[alias] = expr
		selectParts = append(selectParts, fmt.Sprintf("%s AS %s", expr, t.qi(alias)))
		resultCols = append(resultCols, alias)
		resultDims = append(resultDims, alias)
		dkey := dimLevelKey(d)
		if _, ok := rowKeys[dkey]; ok {
			if _, exists := seenRowAliases[alias]; !exists {
				seenRowAliases[alias] = struct{}{}
				resultRowDims = append(resultRowDims, alias)
			}
		}
		if _, ok := colKeys[dkey]; ok {
			if _, exists := seenColAliases[alias]; !exists {
				seenColAliases[alias] = struct{}{}
				resultColDims = append(resultColDims, alias)
			}
		}
	}

	projectedMeasureSpecs := map[string]measureSpec{}
	projectedMeasureSQL := map[string]string{}
	measureKeyToAlias := map[string]string{}

	for _, m := range measures {
		measureKey := m.Name + "\x1f" + m.Agg + "\x1f" + m.Col
		alias := measureKeyToAlias[measureKey]
		if alias == "" {
			baseAlias := strings.ReplaceAll(m.Name, " ", "_")
			alias = baseAlias

			var aggSQL string
			if m.Agg == "literal" {
				aggSQL = m.Col
			} else {
				aggSQL = t.aggSQL(m.Agg, m.Col)
			}
			if rollups != nil {
				aggSQL = rollups[MeasureDefinition{Agg: m.Agg, Column: m.Col}]
				if aggSQL == "" {
					return nil
				}
			}

			if existing, ok := projectedMeasureSpecs[alias]; ok {
				existingSQL := projectedMeasureSQL[alias]
				if existing.Agg != m.Agg || existing.Col != m.Col || existingSQL != aggSQL {
					suffix := 2
					for {
						candidate := fmt.Sprintf("%s%d", baseAlias, suffix)
						if _, found := projectedMeasureSpecs[candidate]; !found {
							alias = candidate
							break
						}
						suffix++
					}
				}
			}

			if _, ok := projectedMeasureSpecs[alias]; !ok {
				selectParts = append(selectParts, fmt.Sprintf("%s AS %s", aggSQL, t.qi(alias)))
				resultCols = append(resultCols, alias)

				projectedMeasureSpecs[alias] = m
				projectedMeasureSQL[alias] = aggSQL
				measureSQL[alias] = aggSQL
				measureDisplay[alias] = m.Name

				if m.Agg != "literal" {
					measureDefs[alias] = MeasureDefinition{Agg: m.Agg, Column: m.Col}
				}
				if emitMeasureFmt && m.Agg != "literal" {
					if m.Agg != "count" || emitCountFmtInSQL {
						fmtAlias := "__fmt_" + alias
						selectParts = append(selectParts, fmt.Sprintf("FORMAT('{}', %s) AS %s", aggSQL, t.qi(fmtAlias)))
						measureFormatCols[alias] = fmtAlias
					}
				}
			}
			measureKeyToAlias[measureKey] = alias
		}
		resultMeasures = append(resultMeasures, alias)
	}

	whereParts, filterExpressions := t.buildWhere(query.Slicer)
	whereSQL := strings.Join(whereParts, " AND ")
	groupBy := append([]string{}, resultDims...)

	sqlText := ""
	if presenceMode && len(groupBy) == 0 {
		sqlText = fmt.Sprintf("SELECT %s", strings.Join(selectParts, ", "))
		if whereSQL != "" {
			sqlText += fmt.Sprintf("\nFROM %s\nWHERE %s\nLIMIT 1", table, whereSQL)
		}
	} else {
		sqlText = fmt.Sprintf("SELECT %s\nFROM %s", strings.Join(selectParts, ", "), table)
		if whereSQL != "" {
			sqlText += fmt.Sprintf("\nWHERE %s", whereSQL)
		}
		if len(groupBy) > 0 {
			quoted := make([]string, 0, len(groupBy))
			for _, g := range groupBy {
				quoted = append(quoted, t.qi(g))
			}
			sqlText += fmt.Sprintf("\nGROUP BY %s", strings.Join(quoted, ", "))
		}
	}

	if len(groupBy) > 0 && !presenceMode {
		quoted := make([]string, 0, len(groupBy))
		for _, g := range groupBy {
			quoted = append(quoted, t.qi(g))
		}
		sqlText += fmt.Sprintf("\nORDER BY %s", strings.Join(quoted, ", "))
	}

	dimensionLevels := make([]DimensionLevel, 0, len(dimLevels))
	for _, d := range dimLevels {
		dimensionLevels = append(dimensionLevels, DimensionLevel{Dimension: d.Dim, Level: d.Level})
	}
	rowDimensionLevels := make([]DimensionLevel, 0, len(rowDimLevels))
	for _, d := range rowDimLevels {
		rowDimensionLevels = append(rowDimensionLevels, DimensionLevel{Dimension: d.Dim, Level: d.Level})
	}
	colDimensionLevels := make([]DimensionLevel, 0, len(colDimLevels))
	for _, d := range colDimLevels {
		colDimensionLevels = append(colDimensionLevels, DimensionLevel{Dimension: d.Dim, Level: d.Level})
	}

	return &TranslatedQuery{
		SQL:                   sqlText,
		SourceSQL:             table,
		WhereSQL:              whereSQL,
		FilterExpressions:     filterExpressions,
		HavingSQL:             "",
		Columns:               resultCols,
		Measures:              resultMeasures,
		Dimensions:            resultDims,
		RowDimensions:         resultRowDims,
		ColumnDimensions:      resultColDims,
		DimensionLevels:       dimensionLevels,
		RowDimensionLevels:    rowDimensionLevels,
		ColumnDimensionLevels: colDimensionLevels,
		PresenceMode:          presenceMode,
		DimensionSQL:          dimensionSQL,
		MeasureSQL:            measureSQL,
		MeasureDefinitions:    measureDefs,
		MeasureDisplayNames:   measureDisplay,
		MeasureFormatColumns:  measureFormatCols,
	}
}

func envFlag(name string, defaultValue bool) bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv(name)))
	if raw == "" {
		return defaultValue
	}
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return defaultValue
	}
}

func queryRequestsFormattedCellValue(query *mdx.MdxQuery) bool {
	if query == nil {
		return true
	}
	if len(query.CellProperties) == 0 {
		return true
	}
	for _, prop := range query.CellProperties {
		switch strings.ToUpper(strings.TrimSpace(prop)) {
		case "FORMATTED_VALUE", "FMTVALUE", "FORMAT_STRING", "FORMATSTRING":
			return true
		}
	}
	return false
}

func dedupeDimLevels(raw []dimLevel) []dimLevel {
	out := make([]dimLevel, 0, len(raw))
	seen := map[string]struct{}{}
	for _, d := range raw {
		key := dimLevelKey(d)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, d)
	}
	return out
}

func dimLevelKey(d dimLevel) string {
	return d.Dim + "\x1f" + d.Level + "\x1f" + d.Col
}

func (t *Translator) extractMeasures(axis *mdx.AxisExpression, withMeasures map[string]mdx.CalcMeasure) []measureSpec {
	if axis == nil {
		return nil
	}

	measures := []measureSpec{}
	for _, item := range t.flattenSet(axis.Expression) {
		switch v := item.(type) {
		case mdx.MeasureRef:
			if m := t.Cube.FindMeasure(v.Name); m != nil {
				measures = append(measures, measureSpec{Name: m.Name, Agg: m.Aggregation, Col: m.Column})
				continue
			}
			if calc, ok := resolveWithMeasure(v.Name, withMeasures); ok {
				measures = append(measures, measureSpec{Name: v.Name, Agg: calc.Agg, Col: calc.Column})
			}
		case *mdx.MeasureRef:
			if v == nil {
				continue
			}
			if m := t.Cube.FindMeasure(v.Name); m != nil {
				measures = append(measures, measureSpec{Name: m.Name, Agg: m.Aggregation, Col: m.Column})
				continue
			}
			if calc, ok := resolveWithMeasure(v.Name, withMeasures); ok {
				measures = append(measures, measureSpec{Name: v.Name, Agg: calc.Agg, Col: calc.Column})
			}
		case mdx.MemberRef:
			if !strings.EqualFold(strings.TrimSpace(v.Dimension), "Measures") {
				continue
			}
			name := measureNameFromMemberRef(v)
			if name == "" {
				continue
			}
			if m := t.Cube.FindMeasure(name); m != nil {
				measures = append(measures, measureSpec{Name: m.Name, Agg: m.Aggregation, Col: m.Column})
				continue
			}
			if calc, ok := resolveWithMeasure(name, withMeasures); ok {
				measures = append(measures, measureSpec{Name: name, Agg: calc.Agg, Col: calc.Column})
			}
		case *mdx.MemberRef:
			if v == nil || !strings.EqualFold(strings.TrimSpace(v.Dimension), "Measures") {
				continue
			}
			name := measureNameFromMemberRef(*v)
			if name == "" {
				continue
			}
			if m := t.Cube.FindMeasure(name); m != nil {
				measures = append(measures, measureSpec{Name: m.Name, Agg: m.Aggregation, Col: m.Column})
				continue
			}
			if calc, ok := resolveWithMeasure(name, withMeasures); ok {
				measures = append(measures, measureSpec{Name: name, Agg: calc.Agg, Col: calc.Column})
			}
		}
	}
	return measures
}

func measureNameFromMemberRef(ref mdx.MemberRef) string {
	if name := strings.TrimSpace(ref.Member); name != "" {
		return name
	}
	if name := strings.TrimSpace(ref.Level); name != "" {
		return name
	}
	return strings.TrimSpace(ref.Hierarchy)
}

func (t *Translator) extractSlicerMeasures(slicer []mdx.MemberRef, withMeasures map[string]mdx.CalcMeasure) []measureSpec {
	measures := []measureSpec{}
	for _, ref := range slicer {
		if ref.Dimension != "Measures" {
			continue
		}

		measureName := ref.Member
		if measureName == "" {
			measureName = ref.Level
		}
		if measureName == "" {
			measureName = ref.Hierarchy
		}
		if measureName == "" {
			continue
		}

		if strings.EqualFold(strings.TrimSpace(measureName), "__default measure") {
			continue
		}

		if m := t.Cube.FindMeasure(measureName); m != nil {
			measures = append(measures, measureSpec{Name: m.Name, Agg: m.Aggregation, Col: m.Column})
			continue
		}
		if calc, ok := resolveWithMeasure(measureName, withMeasures); ok {
			measures = append(measures, measureSpec{Name: measureName, Agg: calc.Agg, Col: calc.Column})
		}
	}
	return measures
}

func resolveWithMeasure(name string, withMeasures map[string]mdx.CalcMeasure) (mdx.CalcMeasure, bool) {
	if len(withMeasures) == 0 {
		return mdx.CalcMeasure{}, false
	}

	key := strings.TrimSpace(name)
	if key == "" {
		return mdx.CalcMeasure{}, false
	}
	if v, ok := withMeasures[key]; ok {
		return v, true
	}

	norm := strings.ToLower(key)
	alt := strings.ToLower(strings.ReplaceAll(key, "_", " "))
	for k, v := range withMeasures {
		kn := strings.ToLower(k)
		if kn == norm || kn == alt {
			return v, true
		}
	}
	return mdx.CalcMeasure{}, false
}

func resolveLevelFromCandidates(dim *model.DimensionConfig, levelCandidates []string) *dimLevel {
	for _, candidate := range levelCandidates {
		if candidate == "" {
			continue
		}
		for _, lev := range dim.Hierarchy {
			if lev.Name == candidate {
				return &dimLevel{Dim: dim.Name, Level: lev.Name, Col: lev.Column}
			}
		}
	}
	return nil
}

func (t *Translator) resolveDimensionLevel(dimensionName string, levelCandidates []string) *dimLevel {
	for _, candidate := range levelCandidates {
		if candidate == "" {
			continue
		}
		dim, level := t.Cube.FindLevel(dimensionName, candidate)
		if dim != nil && level != nil {
			return &dimLevel{Dim: dim.Name, Level: level.Name, Col: level.Column}
		}
	}

	dim := t.Cube.FindDimension(dimensionName)
	if dim == nil {
		return nil
	}
	return resolveLevelFromCandidates(dim, levelCandidates)
}

func (t *Translator) resolveMemberRefDimension(item mdx.MemberRef) *dimLevel {
	if item.Dimension == "Measures" {
		return nil
	}
	// Explicit [..].[..].[All]/[(All)] members should not trigger SQL GROUP BY.
	if item.Member == "" && (item.Level == "All" || item.Level == "(All)") {
		return nil
	}
	if item.Member == "All" || item.Member == "(All)" {
		return nil
	}
	dim := t.Cube.FindDimension(item.Dimension)
	if dim == nil {
		return nil
	}

	candidates := []string{}
	if item.Level != "" && item.Level != "All" && item.Level != "(All)" {
		candidates = append(candidates, item.Level)
	}
	if item.Hierarchy != "" {
		candidates = append(candidates, item.Hierarchy)
	}
	if item.Level == "All" || item.Level == "(All)" {
		candidates = append(candidates, item.Level)
	}
	return resolveLevelFromCandidates(dim, candidates)
}

func (t *Translator) resolveStringDimension(item string) *dimLevel {
	partsMatches := bracketPartsRE.FindAllStringSubmatch(item, -1)
	if len(partsMatches) == 0 {
		return nil
	}
	parts := make([]string, 0, len(partsMatches))
	for _, m := range partsMatches {
		if len(m) > 1 {
			parts = append(parts, m[1])
		}
	}
	if len(parts) == 0 {
		return nil
	}

	dimName := parts[0]
	if dimName == "Measures" {
		return nil
	}
	dim := t.Cube.FindDimension(dimName)
	if dim == nil {
		return nil
	}

	hierarchy := ""
	level := ""
	if len(parts) > 1 {
		hierarchy = parts[1]
	}
	if len(parts) > 2 {
		level = parts[2]
	}
	if level == "All" || level == "(All)" {
		return nil
	}

	candidates := []string{}
	if level != "" && level != "All" && level != "(All)" {
		candidates = append(candidates, level)
	}
	if hierarchy != "" {
		candidates = append(candidates, hierarchy)
	}
	if level == "All" || level == "(All)" {
		candidates = append(candidates, level)
	}
	return resolveLevelFromCandidates(dim, candidates)
}

func (t *Translator) extractDimensions(axis *mdx.AxisExpression) []dimLevel {
	if axis == nil {
		return nil
	}

	out := []dimLevel{}
	for _, item := range t.flattenSet(axis.Expression) {
		var resolved *dimLevel
		switch v := item.(type) {
		case mdx.MembersFunction:
			ref := v.MemberRef
			resolved = t.resolveDimensionLevel(ref.Dimension, []string{ref.Level, ref.Hierarchy})
		case *mdx.MembersFunction:
			if v != nil {
				ref := v.MemberRef
				resolved = t.resolveDimensionLevel(ref.Dimension, []string{ref.Level, ref.Hierarchy})
			}
		case mdx.ChildrenFunction:
			ref := v.MemberRef
			resolved = t.resolveDimensionLevel(ref.Dimension, []string{ref.Level, ref.Hierarchy})
		case *mdx.ChildrenFunction:
			if v != nil {
				ref := v.MemberRef
				resolved = t.resolveDimensionLevel(ref.Dimension, []string{ref.Level, ref.Hierarchy})
			}
		case mdx.MemberRef:
			resolved = t.resolveMemberRefDimension(v)
		case *mdx.MemberRef:
			if v != nil {
				resolved = t.resolveMemberRefDimension(*v)
			}
		case string:
			resolved = t.resolveStringDimension(v)
		}

		if resolved != nil {
			out = append(out, *resolved)
		}
	}
	return out
}

func (t *Translator) buildWhere(slicer []mdx.MemberRef) ([]string, []string) {
	grouped := map[string][]string{}
	keys := []string{}

	for _, ref := range slicer {
		if ref.Member == "" || ref.Dimension == "Measures" {
			continue
		}

		dim := t.Cube.FindDimension(ref.Dimension)
		if dim == nil {
			continue
		}

		levelName := ref.Level
		if levelName == "" {
			levelName = ref.Hierarchy
		}

		for _, level := range dim.Hierarchy {
			if level.Name != levelName {
				continue
			}
			colExpr := t.sqlColumnExpr(level.Column)
			if _, ok := grouped[colExpr]; !ok {
				grouped[colExpr] = []string{}
				keys = append(keys, colExpr)
			}
			if !stringInSlice(grouped[colExpr], ref.Member) {
				grouped[colExpr] = append(grouped[colExpr], ref.Member)
			}
			break
		}
	}

	conditions := make([]string, 0, len(grouped))
	for _, colExpr := range keys {
		conditions = append(conditions, t.buildMemberFilterCondition(colExpr, grouped[colExpr]))
	}
	return conditions, keys
}

func stringInSlice(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func isNumericMemberToken(value string) bool {
	text := strings.TrimSpace(value)
	if text == "" {
		return false
	}
	return numericMemberTokenRE.MatchString(text) && numericMemberTokenRE.FindString(text) == text
}

func isNullMemberToken(value string) bool {
	return strings.TrimSpace(value) == "None"
}

// DetailPredicate uses the same key and blank-member semantics as the pivot.
// The identifier comes from a resolved model level, never an MDX fragment.
func DetailPredicate(column, key string) string {
	t := Translator{}
	return t.buildMemberFilterCondition(t.qi(column), []string{key})
}

func (t *Translator) buildMemberFilterCondition(colExpr string, members []string) string {
	deduped := []string{}
	seen := map[string]struct{}{}
	for _, member := range members {
		text := member
		if _, ok := seen[text]; ok {
			continue
		}
		seen[text] = struct{}{}
		deduped = append(deduped, text)
	}

	numericTokens := []string{}
	textTokens := []string{}
	includeNull := false
	for _, token := range deduped {
		if isNullMemberToken(token) {
			includeNull = true
			textTokens = append(textTokens, token)
			continue
		}
		if isNumericMemberToken(token) {
			numericTokens = append(numericTokens, token)
		} else {
			textTokens = append(textTokens, token)
		}
	}

	predicates := []string{}
	if len(numericTokens) == 1 {
		predicates = append(predicates, fmt.Sprintf("%s = %s", colExpr, t.qv(numericTokens[0])))
	} else if len(numericTokens) > 1 {
		quoted := make([]string, 0, len(numericTokens))
		for _, token := range numericTokens {
			quoted = append(quoted, t.qv(token))
		}
		predicates = append(predicates, fmt.Sprintf("%s IN (%s)", colExpr, strings.Join(quoted, ", ")))
	}

	if len(textTokens) > 0 {
		textExpr := colExpr
		if len(numericTokens) > 0 || includeNull {
			textExpr = fmt.Sprintf("CAST(%s AS VARCHAR)", colExpr)
		}
		if len(textTokens) == 1 {
			predicates = append(predicates, fmt.Sprintf("%s = %s", textExpr, t.qv(textTokens[0])))
		} else {
			quoted := make([]string, 0, len(textTokens))
			for _, token := range textTokens {
				quoted = append(quoted, t.qv(token))
			}
			predicates = append(predicates, fmt.Sprintf("%s IN (%s)", textExpr, strings.Join(quoted, ", ")))
		}
	}

	if includeNull {
		predicates = append(predicates, fmt.Sprintf("%s IS NULL", colExpr))
	}

	if len(predicates) == 0 {
		return "1=1"
	}
	if len(predicates) == 1 {
		return predicates[0]
	}
	return "(" + strings.Join(predicates, " OR ") + ")"
}

func (t *Translator) flattenSet(expr any) []any {
	switch v := expr.(type) {
	case mdx.SetExpression:
		out := []any{}
		for _, item := range v.Items {
			out = append(out, t.flattenSet(item)...)
		}
		return out
	case *mdx.SetExpression:
		if v == nil {
			return nil
		}
		out := []any{}
		for _, item := range v.Items {
			out = append(out, t.flattenSet(item)...)
		}
		return out
	case mdx.CrossJoin:
		out := []any{}
		for _, s := range v.Sets {
			out = append(out, t.flattenSet(s)...)
		}
		return out
	case *mdx.CrossJoin:
		if v == nil {
			return nil
		}
		out := []any{}
		for _, s := range v.Sets {
			out = append(out, t.flattenSet(s)...)
		}
		return out
	case mdx.Hierarchize:
		return t.flattenSet(v.InnerSet)
	case *mdx.Hierarchize:
		if v == nil {
			return nil
		}
		return t.flattenSet(v.InnerSet)
	case mdx.DrillDownLevel:
		out := t.flattenSet(v.BaseSet)
		out = append(out, drilldownDimensionHints(v.BaseSet)...)
		return out
	case *mdx.DrillDownLevel:
		if v == nil {
			return nil
		}
		out := t.flattenSet(v.BaseSet)
		out = append(out, drilldownDimensionHints(v.BaseSet)...)
		return out
	case mdx.DrillDownMember:
		out := t.flattenSet(v.BaseSet)
		out = append(out, drilldownDimensionHints(v.BaseSet)...)
		if v.TargetHierarchy != nil {
			out = append(out, mdx.MembersFunction{MemberRef: *v.TargetHierarchy})
		}
		if v.ExpandMember != nil {
			out = append(out, mdx.MembersFunction{MemberRef: *v.ExpandMember})
		}
		if v.ExpandSet != nil {
			out = append(out, drilldownDimensionHints(v.ExpandSet)...)
		}
		return out
	case *mdx.DrillDownMember:
		if v == nil {
			return nil
		}
		out := t.flattenSet(v.BaseSet)
		out = append(out, drilldownDimensionHints(v.BaseSet)...)
		if v.TargetHierarchy != nil {
			out = append(out, mdx.MembersFunction{MemberRef: *v.TargetHierarchy})
		}
		if v.ExpandMember != nil {
			out = append(out, mdx.MembersFunction{MemberRef: *v.ExpandMember})
		}
		if v.ExpandSet != nil {
			out = append(out, drilldownDimensionHints(v.ExpandSet)...)
		}
		return out
	default:
		return []any{expr}
	}
}

func drilldownDimensionHints(expr any) []any {
	switch v := expr.(type) {
	case mdx.MemberRef:
		if v.Dimension == "Measures" {
			return nil
		}
		if v.Level == "All" || v.Level == "(All)" || v.Member == "All" || v.Member == "(All)" {
			return []any{mdx.MembersFunction{MemberRef: v}}
		}
		return []any{v}
	case *mdx.MemberRef:
		if v == nil {
			return nil
		}
		return drilldownDimensionHints(*v)
	case mdx.MembersFunction:
		return []any{v}
	case *mdx.MembersFunction:
		if v == nil {
			return nil
		}
		return []any{*v}
	case mdx.ChildrenFunction:
		return []any{v}
	case *mdx.ChildrenFunction:
		if v == nil {
			return nil
		}
		return []any{*v}
	case mdx.SetExpression:
		out := []any{}
		for _, item := range v.Items {
			out = append(out, drilldownDimensionHints(item)...)
		}
		return out
	case *mdx.SetExpression:
		if v == nil {
			return nil
		}
		out := []any{}
		for _, item := range v.Items {
			out = append(out, drilldownDimensionHints(item)...)
		}
		return out
	case mdx.CrossJoin:
		out := []any{}
		for _, item := range v.Sets {
			out = append(out, drilldownDimensionHints(item)...)
		}
		return out
	case *mdx.CrossJoin:
		if v == nil {
			return nil
		}
		out := []any{}
		for _, item := range v.Sets {
			out = append(out, drilldownDimensionHints(item)...)
		}
		return out
	case mdx.Hierarchize:
		return drilldownDimensionHints(v.InnerSet)
	case *mdx.Hierarchize:
		if v == nil {
			return nil
		}
		return drilldownDimensionHints(v.InnerSet)
	case mdx.DrillDownLevel:
		return drilldownDimensionHints(v.BaseSet)
	case *mdx.DrillDownLevel:
		if v == nil {
			return nil
		}
		return drilldownDimensionHints(v.BaseSet)
	case mdx.DrillDownMember:
		out := drilldownDimensionHints(v.BaseSet)
		if v.TargetHierarchy != nil {
			out = append(out, mdx.MembersFunction{MemberRef: *v.TargetHierarchy})
		}
		if v.ExpandMember != nil {
			out = append(out, mdx.MembersFunction{MemberRef: *v.ExpandMember})
		}
		if v.ExpandSet != nil {
			out = append(out, drilldownDimensionHints(v.ExpandSet)...)
		}
		return out
	case *mdx.DrillDownMember:
		if v == nil {
			return nil
		}
		return drilldownDimensionHints(*v)
	default:
		return nil
	}
}

func (t *Translator) aggSQL(agg string, col string) string {
	c := col
	if col != "*" {
		c = t.sqlColumnExpr(col)
	}

	ops := map[string]string{
		"sum":           "SUM",
		"count":         "COUNT",
		"distinctcount": "COUNT(DISTINCT",
		"cchildren":     "COUNT(DISTINCT",
		"min":           "MIN",
		"max":           "MAX",
		"avg":           "AVG",
		"average":       "AVG",
		"product":       "PRODUCT",
	}
	fn, ok := ops[strings.ToLower(agg)]
	if !ok {
		fn = "SUM"
	}
	if strings.Contains(fn, "DISTINCT") {
		return fmt.Sprintf("%s %s)", fn, c)
	}
	return fmt.Sprintf("%s(%s)", fn, c)
}

func (t *Translator) sqlColumnExpr(column string) string {
	col := strings.TrimSpace(column)
	if col == "" {
		return col
	}
	if isSQLColumnExpression(col) {
		return col
	}
	if strings.Contains(col, ".") && !strings.HasPrefix(col, "\"") {
		parts := strings.Split(col, ".")
		quoted := make([]string, 0, len(parts))
		for _, part := range parts {
			part = strings.TrimSpace(part)
			part = strings.Trim(part, "\"")
			if part != "" {
				quoted = append(quoted, t.qi(part))
			}
		}
		return strings.Join(quoted, ".")
	}
	return t.qi(strings.Trim(col, "\""))
}

func isSQLColumnExpression(column string) bool {
	col := strings.TrimSpace(column)
	if col == "" {
		return false
	}
	upper := strings.ToUpper(col)
	if strings.HasPrefix(upper, "CASE ") && strings.Contains(upper, " END") {
		return true
	}
	if sqlFunctionCallRE.MatchString(col) && strings.HasSuffix(col, ")") {
		return true
	}
	if strings.Contains(col, "::") {
		return true
	}
	return false
}

func (t *Translator) qi(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func (t *Translator) qv(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}
