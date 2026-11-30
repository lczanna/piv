package execute

import (
	"encoding/xml"
	"io"
	"strings"
	"time"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

type directAxisEntry struct {
	key         []string
	displayInfo []int
	value       any
}

type directOneAxisMDDataSet struct {
	sessionID string
	cube      *model.CubeConfig

	axis visibleAxisLimitKind
	dims []dimDef

	axis0Tuples       []axisRenderTuple
	axis0Hierarchies  []string
	axis1Hierarchies  []string
	slicerMembers     []axisRenderMember
	slicerHierarchies []string
	entries           []directAxisEntry

	dimensionProps       []string
	dimensionPropAxes    map[string]struct{}
	cellProps            map[string]struct{}
	renderOptions        renderOptions
	memberUNameCompactor *directMemberUNameCompactor
	memberCache          []map[string]axisRenderMember
}

type directOneAxisBuildPlan struct {
	axis             visibleAxisLimitKind
	dims             []dimDef
	targetAxis       *mdx.AxisExpression
	targetPlan       simpleAxisPlan
	measureAlias     string
	measureNames     map[string]string
	axis0Tuples      []axisRenderTuple
	axis0Hierarchies []string
	axis1Hierarchies []string
}

func tryBuildDirectOneAxisMDDataSet(
	prepared *preparedExecutePlan,
	sqlResult executeSQLResult,
	sessionID string,
	cellProps map[string]struct{},
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
	suppressCells bool,
	renderOpts renderOptions,
) (*directOneAxisMDDataSet, bool) {
	if prepared == nil || prepared.Translated == nil || sqlResult.ArrowPayload == nil || suppressCells {
		return nil, false
	}
	started := time.Now()
	build, ok := prepareDirectOneAxisBuildPlan(prepared, suppressCells, renderOpts)
	if !ok {
		return nil, false
	}
	entries, ok := buildDirectAxisEntriesFromArrowPayload(
		sqlResult.ArrowPayload,
		prepared.Translated,
		build.targetPlan,
		build.targetAxis,
		build.measureAlias,
		build.axis == visibleAxisLimitAxis0,
	)
	if !ok || len(entries) == 0 {
		return nil, false
	}
	return build.newDataSet(prepared, sessionID, entries, cellProps, dimensionProps, dimensionPropAxes, renderOpts, started), true
}

func prepareDirectOneAxisBuildPlan(
	prepared *preparedExecutePlan,
	suppressCells bool,
	renderOpts renderOptions,
) (directOneAxisBuildPlan, bool) {
	if prepared == nil || prepared.Translated == nil || suppressCells {
		return directOneAxisBuildPlan{}, false
	}
	if _, active := dataLimitActiveLimit(prepared.Query, renderOpts); active {
		return directOneAxisBuildPlan{}, false
	}

	measureAliases, measureNames := measureAliasesAndNames(prepared.Layout)
	if len(measureAliases) != 1 || !dataLimitSQLSupportsMeasure(measureAliases[0], prepared.Translated) {
		return directOneAxisBuildPlan{}, false
	}
	measureNameByAlias := mapMeasureNames(measureAliases, measureNames)

	colAxis := axisExpression(prepared.Query, false)
	rowAxis := axisExpression(prepared.Query, true)
	colAnalysis := analyzeAxisExpression(colAxis)
	rowAnalysis := analyzeAxisExpression(rowAxis)
	colPlan := simpleAxisPlan{
		Dims:        zipDimDefs(prepared.Layout.ColumnLevels, prepared.Layout.ColumnDims),
		HasMeasures: colAnalysis.hasMeasures,
		HasAllOnly:  colAnalysis.hasAllOnly(),
		HasDrill:    colAnalysis.hasDrill,
		Drilldowns:  collectDrilldowns(axisExpressionValue(colAxis)),
		DrillLevels: collectDrilldownLevels(axisExpressionValue(colAxis)),
	}
	rowPlan := simpleAxisPlan{
		Dims:        zipDimDefs(prepared.Layout.RowLevels, prepared.Layout.RowDims),
		HasMeasures: rowAnalysis.hasMeasures,
		HasAllOnly:  rowAnalysis.hasAllOnly(),
		HasDrill:    rowAnalysis.hasDrill,
		Drilldowns:  collectDrilldowns(axisExpressionValue(rowAxis)),
		DrillLevels: collectDrilldownLevels(axisExpressionValue(rowAxis)),
	}
	upperCols := stringsUpperTrimmed(queryRawColumns(prepared.Query))
	colPlan.Ascendants = strings.Contains(upperCols, "ASCENDANTS(")
	if len(colPlan.Dims) == 1 && len(colPlan.DrillLevels) > 0 && hasMeasureSlicer(prepared.Query) {
		colPlan.IncludeAll = true
	}
	if upperCols != "" && containsAllMembersSelector(upperCols) {
		colPlan.HasAllOnly = true
		colPlan.IncludeAll = true
	}

	var build directOneAxisBuildPlan
	switch {
	case len(rowPlan.Dims) > 0 && len(colPlan.Dims) == 0 && !rowPlan.HasMeasures:
		if groups := rowDimGroupsForAxis(rowAxis, rowPlan.Dims); len(groups) > 1 {
			return directOneAxisBuildPlan{}, false
		}
		build.axis = visibleAxisLimitAxis1
		build.dims = rowPlan.Dims
		build.targetAxis = rowAxis
		build.targetPlan = rowPlan
	case len(colPlan.Dims) > 0 && len(rowPlan.Dims) == 0 && !colPlan.HasMeasures:
		if directColumnAxisUsesUnsupportedTwoLevelDrill(colPlan) {
			return directOneAxisBuildPlan{}, false
		}
		build.axis = visibleAxisLimitAxis0
		build.dims = colPlan.Dims
		build.targetAxis = colAxis
		build.targetPlan = colPlan
	default:
		return directOneAxisBuildPlan{}, false
	}
	if len(build.dims) == 0 || len(build.dims) > 6 {
		return directOneAxisBuildPlan{}, false
	}

	build.measureAlias = measureAliases[0]
	build.measureNames = measureNameByAlias
	build.axis0Hierarchies = axisHierarchyNames(colPlan, colAxis)
	build.axis1Hierarchies = axisHierarchyNames(rowPlan, rowAxis)
	axis0Tuples := []axisRenderTuple(nil)
	if build.axis == visibleAxisLimitAxis1 {
		axis0Tuples = []axisRenderTuple{{
			Members:      []axisRenderMember{makeMeasureRenderMember(build.measureAlias, measureNameByAlias[build.measureAlias])},
			DimValues:    []string{},
			MeasureAlias: build.measureAlias,
		}}
		build.axis0Hierarchies = []string{"[Measures]"}
	}
	if len(build.axis0Hierarchies) == 0 && build.axis == visibleAxisLimitAxis0 {
		build.axis0Hierarchies = axisHierarchyNames(build.targetPlan, build.targetAxis)
	}
	if len(build.axis1Hierarchies) == 0 && build.axis == visibleAxisLimitAxis1 {
		build.axis1Hierarchies = axisHierarchyNames(build.targetPlan, build.targetAxis)
	}
	build.axis0Tuples = axis0Tuples
	return build, true
}

func (build directOneAxisBuildPlan) newDataSet(
	prepared *preparedExecutePlan,
	sessionID string,
	entries []directAxisEntry,
	cellProps map[string]struct{},
	dimensionProps []string,
	dimensionPropAxes map[string]struct{},
	renderOpts renderOptions,
	started time.Time,
) *directOneAxisMDDataSet {
	slicerMembers, slicerHierarchies := buildDefaultSlicerMembers(
		prepared.Cube,
		build.axis0Hierarchies,
		build.axis1Hierarchies,
		build.axis == visibleAxisLimitAxis1,
		false,
		prepared.Query != nil && len(prepared.Query.Slicer) > 0,
		hasMeasureSlicer(prepared.Query),
		defaultSlicerMeasure(prepared.Query, []string{build.measureAlias}, build.measureNames),
		dataLimitSlicerMember(prepared.Query, renderOpts),
	)

	if renderOpts.Timing != nil {
		elapsed := time.Since(started)
		renderOpts.Timing.LayoutTotal += elapsed
		renderOpts.Timing.AxisTupleBuild += elapsed
		switch build.axis {
		case visibleAxisLimitAxis0:
			renderOpts.Timing.Axis0Full = len(entries)
			renderOpts.Timing.Axis0Visible = len(entries)
			renderOpts.Timing.Axis1Full = 0
			renderOpts.Timing.Axis1Visible = 0
		case visibleAxisLimitAxis1:
			renderOpts.Timing.Axis0Full = len(build.axis0Tuples)
			renderOpts.Timing.Axis0Visible = len(build.axis0Tuples)
			renderOpts.Timing.Axis1Full = len(entries)
			renderOpts.Timing.Axis1Visible = len(entries)
		}
	}

	memberPrepStarted := time.Now()
	memberUNameCompactor := newDirectMemberUNameCompactor(sessionID, build.dims, entries)
	memberCache := newDirectAxisMemberCache(build.dims, entries, memberUNameCompactor)
	if renderOpts.Timing != nil {
		elapsed := time.Since(memberPrepStarted)
		renderOpts.Timing.LayoutTotal += elapsed
		renderOpts.Timing.AxisTupleBuild += elapsed
	}
	return &directOneAxisMDDataSet{
		sessionID:            sessionID,
		cube:                 prepared.Cube,
		axis:                 build.axis,
		dims:                 build.dims,
		axis0Tuples:          build.axis0Tuples,
		axis0Hierarchies:     uniqueOrdered(build.axis0Hierarchies),
		axis1Hierarchies:     uniqueOrdered(build.axis1Hierarchies),
		slicerMembers:        slicerMembers,
		slicerHierarchies:    uniqueOrdered(slicerHierarchies),
		entries:              entries,
		dimensionProps:       dimensionProps,
		dimensionPropAxes:    dimensionPropAxes,
		cellProps:            cellProps,
		renderOptions:        renderOpts,
		memberUNameCompactor: memberUNameCompactor,
		memberCache:          memberCache,
	}
}

func newDirectAxisMemberCache(dims []dimDef, entries []directAxisEntry, compactor *directMemberUNameCompactor) []map[string]axisRenderMember {
	if len(dims) < 2 || len(entries) == 0 {
		return nil
	}
	minRows := envInt("PIV_XMLA_DIRECT_AXIS_MEMBER_CACHE_MIN_ROWS", 65536, 1)
	if len(entries) < minRows {
		return nil
	}
	compactDimCount := len(dims) - 1
	counts := make([]map[string]int, compactDimCount)
	for idx := range counts {
		counts[idx] = map[string]int{}
	}
	for _, entry := range entries {
		for dimIdx := 0; dimIdx < compactDimCount && dimIdx < len(entry.key); dimIdx++ {
			value := entry.key[dimIdx]
			if value == "" || value == tupleNilSentinel {
				continue
			}
			counts[dimIdx][value]++
		}
	}
	cache := make([]map[string]axisRenderMember, len(dims))
	for dimIdx := 0; dimIdx < compactDimCount; dimIdx++ {
		dim := dims[dimIdx]
		for value, count := range counts[dimIdx] {
			if count <= 1 {
				continue
			}
			member := makeDimensionRenderMember(dim, value, 0)
			if compactor != nil {
				member = compactor.compact(dimIdx, value, member)
			}
			if cache[dimIdx] == nil {
				cache[dimIdx] = map[string]axisRenderMember{}
			}
			cache[dimIdx][value] = member
		}
	}
	return cache
}

func (d *directOneAxisMDDataSet) directAxisMember(dimIdx int, dim dimDef, value string, displayInfo int) axisRenderMember {
	if d != nil && dimIdx >= 0 && dimIdx < len(d.memberCache) && value != "" && value != tupleNilSentinel {
		if member, ok := d.memberCache[dimIdx][value]; ok {
			return member
		}
	}
	member := makeDimensionRenderMember(dim, value, displayInfo)
	if d != nil && d.memberUNameCompactor != nil {
		return d.memberUNameCompactor.compact(dimIdx, value, member)
	}
	return compactMemberUniqueName(member, d.sessionID)
}

func directColumnAxisUsesUnsupportedTwoLevelDrill(plan simpleAxisPlan) bool {
	return len(plan.Dims) == 2 && (len(plan.Drilldowns) > 0 || len(plan.DrillLevels) > 0)
}

func stringsUpperTrimmed(value string) string {
	return strings.ToUpper(strings.TrimSpace(value))
}

func containsAllMembersSelector(upperCols string) bool {
	return strings.Contains(upperCols, "[(ALL)].MEMBERS")
}

func buildDirectAxisEntriesFromArrowPayload(
	payload *sql.ColumnarResult,
	translated *sql.TranslatedQuery,
	plan simpleAxisPlan,
	axis *mdx.AxisExpression,
	measureAlias string,
	isAxis0 bool,
) ([]directAxisEntry, bool) {
	if payload == nil || payload.RowCount() == 0 || len(plan.Dims) == 0 || plan.HasMeasures || plan.Ascendants {
		return nil, false
	}
	builder, ok := newDirectAxisEntryBuilder(translated, plan, axis, measureAlias, isAxis0)
	if !ok || !builder.AppendPayload(payload) {
		return nil, false
	}
	return builder.Finish()
}

type directAxisEntryBuilder struct {
	translated   *sql.TranslatedQuery
	plan         simpleAxisPlan
	axis         *mdx.AxisExpression
	measureAlias string
	isAxis0      bool

	aliases  []string
	dimCount int
	rules    drilldownPrefixRules

	leafPrefixCounts  map[string]int
	entries           []directAxisEntry
	accs              []aggregateAccumulator
	currentIdxByDepth []int
	prevByDepth       []string
	leaf              []string
	prevLeaf          []string
	totalRows         int
}

func newDirectAxisEntryBuilder(
	translated *sql.TranslatedQuery,
	plan simpleAxisPlan,
	axis *mdx.AxisExpression,
	measureAlias string,
	isAxis0 bool,
) (*directAxisEntryBuilder, bool) {
	if len(plan.Dims) == 0 || plan.HasMeasures || plan.Ascendants {
		return nil, false
	}
	aliases := dimAliases(plan.Dims)
	if len(aliases) != len(plan.Dims) {
		return nil, false
	}
	dimCount := len(aliases)
	builder := &directAxisEntryBuilder{
		translated:        translated,
		plan:              plan,
		axis:              axis,
		measureAlias:      measureAlias,
		isAxis0:           isAxis0,
		aliases:           aliases,
		dimCount:          dimCount,
		rules:             drilldownPrefixRulesForDims(plan.Dims, plan.Drilldowns, keepTargetDepthForAxis(axis)),
		leafPrefixCounts:  map[string]int{},
		entries:           []directAxisEntry{},
		accs:              []aggregateAccumulator{},
		currentIdxByDepth: make([]int, dimCount+1),
		prevByDepth:       make([]string, dimCount+1),
		leaf:              make([]string, dimCount),
		prevLeaf:          make([]string, dimCount),
	}
	for idx := range builder.currentIdxByDepth {
		builder.currentIdxByDepth[idx] = -1
	}
	if plan.HasAllOnly || plan.HasDrill {
		builder.currentIdxByDepth[0] = builder.appendEntry(noneSuffix(dimCount))
	}
	return builder, true
}

func (b *directAxisEntryBuilder) appendEntry(key []string) int {
	copied := append([]string(nil), key...)
	b.entries = append(b.entries, directAxisEntry{key: copied})
	b.accs = append(b.accs, newAggregateAccumulator(b.measureAlias, b.translated))
	return len(b.entries) - 1
}

func (b *directAxisEntryBuilder) AppendPayload(payload *sql.ColumnarResult) bool {
	if b == nil || payload == nil {
		return false
	}
	measureCol := payload.Columns[b.measureAlias]
	if measureCol == nil {
		return false
	}
	dimCols := make([]sql.Column, len(b.aliases))
	for aliasIdx, alias := range b.aliases {
		col := payload.Columns[alias]
		if col == nil {
			return false
		}
		dimCols[aliasIdx] = col
	}
	fillLeaf := func(rowIdx int) {
		for aliasIdx, col := range dimCols {
			value := stringifyValue(col.Value(rowIdx))
			if value == "" {
				value = tupleNilSentinel
			}
			b.leaf[aliasIdx] = value
		}
	}
	for rowIdx := 0; rowIdx < payload.RowCount(); rowIdx++ {
		fillLeaf(rowIdx)
		if b.totalRows > 0 && compareTupleStrings(b.prevLeaf, b.leaf) > 0 {
			return false
		}
		copy(b.prevLeaf, b.leaf)
		for depth := 1; depth <= b.dimCount; depth++ {
			b.leafPrefixCounts[encodeTuple(b.leaf[:depth])]++
		}
		value := measureCol.Value(rowIdx)
		if b.currentIdxByDepth[0] >= 0 {
			b.accs[b.currentIdxByDepth[0]].Add(value)
		}
		if b.plan.HasDrill {
			for depth := 1; depth <= b.dimCount; depth++ {
				if b.rules.skip(b.leaf, depth) {
					b.currentIdxByDepth[depth] = -1
					continue
				}
				encoded := encodeTuple(b.leaf[:depth])
				if encoded != b.prevByDepth[depth] {
					b.prevByDepth[depth] = encoded
					b.currentIdxByDepth[depth] = b.appendEntry(prelimitedPrefixKey(b.leaf, depth, b.dimCount))
				}
				if keptIdx := b.currentIdxByDepth[depth]; keptIdx >= 0 {
					b.accs[keptIdx].Add(value)
				}
			}
			b.totalRows++
			continue
		}
		encoded := encodeTuple(b.leaf)
		if encoded != b.prevByDepth[b.dimCount] {
			b.prevByDepth[b.dimCount] = encoded
			b.currentIdxByDepth[b.dimCount] = b.appendEntry(prelimitedPrefixKey(b.leaf, b.dimCount, b.dimCount))
		}
		b.accs[b.currentIdxByDepth[b.dimCount]].Add(value)
		b.totalRows++
	}
	return true
}

func (b *directAxisEntryBuilder) Finish() ([]directAxisEntry, bool) {
	if b == nil || b.totalRows == 0 || len(b.entries) == 0 {
		return nil, false
	}
	if b.plan.HasAllOnly {
		b.entries[0].displayInfo = directAxisDisplayInfo(b.entries[0].key, b.totalRows, nil, b.isAxis0)
		b.entries[0].value = b.accs[0].Value()
		return b.entries, true
	}

	for idx := range b.entries {
		b.entries[idx].displayInfo = directAxisDisplayInfo(b.entries[idx].key, b.totalRows, b.leafPrefixCounts, b.isAxis0)
		b.entries[idx].value = b.accs[idx].Value()
	}
	return b.entries, true
}

func directAxisDisplayInfo(key []string, leafCount int, prefixCounts map[string]int, isAxis0 bool) []int {
	info := make([]int, len(key))
	if len(key) == 0 {
		return info
	}
	if isAxis0 {
		if key[0] == tupleNilSentinel {
			for idx, value := range key {
				if value == tupleNilSentinel {
					info[idx] = leafCount
				}
			}
		}
		return info
	}
	lastDimIdx := len(key) - 1
	for idx, value := range key {
		if value == tupleNilSentinel || value == "" {
			if idx == 0 && value == tupleNilSentinel {
				info[idx] = leafCount
			}
			continue
		}
		if idx < lastDimIdx {
			info[idx] = prefixCounts[encodeTuple(key[:idx+1])]
		}
	}
	return info
}

func (d *directOneAxisMDDataSet) WriteBinaryEnvelopeTo(w io.Writer) error {
	if envBool("PIV_XMLA_COMPILED_BINXML_DIRECT", true) && !includeMDDataSetSchema() {
		return d.writeCompiledBinaryEnvelopeTo(w)
	}
	return soap.EncodeXMLTokenStreamResponseToWriter(w, func(emit func(xml.Token) error) error {
		return d.emitEnvelopeTokens(emit)
	})
}

func (d *directOneAxisMDDataSet) emitEnvelopeTokens(emit func(xml.Token) error) error {
	if err := emitStartElement(emit, soap.SOAPNS, "Envelope", binarySOAPEnvelopeAttrs()...); err != nil {
		return err
	}
	if err := emitBinaryExecuteSessionHeader(emit, d.sessionID); err != nil {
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
	dimensionProps := filteredBinaryDimensionProps(d.dimensionProps)
	layout := d.layoutForMetadata()
	if err := emitOlapInfoTokens(emit, d.cube, dimensionProps, d.dimensionPropAxes, d.cellProps, layout); err != nil {
		return err
	}
	if err := d.emitAxesTokens(emit, dimensionProps); err != nil {
		return err
	}
	if err := d.emitCellDataTokens(emit); err != nil {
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

func (d *directOneAxisMDDataSet) layoutForMetadata() axisRenderLayout {
	layout := axisRenderLayout{
		Axis0Tuples:       d.axis0Tuples,
		SlicerMembers:     d.slicerMembers,
		Axis0Hierarchies:  d.axis0Hierarchies,
		Axis1Hierarchies:  d.axis1Hierarchies,
		SlicerHierarchies: d.slicerHierarchies,
	}
	if d.axis == visibleAxisLimitAxis1 {
		layout.Axis1Tuples = []axisRenderTuple{{}}
	}
	return layout
}

func (d *directOneAxisMDDataSet) emitAxesTokens(emit func(xml.Token) error, dimensionProps []string) error {
	if err := emitStartElement(emit, soap.MDDataSetNS, "Axes"); err != nil {
		return err
	}
	switch d.axis {
	case visibleAxisLimitAxis0:
		if err := d.emitDirectAxisTokens(emit, "Axis0", dimensionProps); err != nil {
			return err
		}
	case visibleAxisLimitAxis1:
		if err := emitAxisTokens(emit, "Axis0", compactTupleSliceMemberUniqueNames(d.axis0Tuples, d.sessionID), dimensionProps); err != nil {
			return err
		}
		if err := d.emitDirectAxisTokens(emit, "Axis1", dimensionProps); err != nil {
			return err
		}
	default:
		return nil
	}
	if len(d.slicerMembers) > 0 {
		if err := emitStartElement(emit, soap.MDDataSetNS, "Axis", xmlAttr("", "name", "SlicerAxis")); err != nil {
			return err
		}
		if err := emitStartElement(emit, soap.MDDataSetNS, "Tuples"); err != nil {
			return err
		}
		if err := emitStartElement(emit, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		members := compactMemberSliceUniqueNames(d.slicerMembers, d.sessionID)
		for _, member := range members {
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

func (d *directOneAxisMDDataSet) emitDirectAxisTokens(emit func(xml.Token) error, axisName string, dimensionProps []string) error {
	if err := emitStartElement(emit, soap.MDDataSetNS, "Axis", xmlAttr("", "name", axisName)); err != nil {
		return err
	}
	if err := emitStartElement(emit, soap.MDDataSetNS, "Tuples"); err != nil {
		return err
	}
	for _, entry := range d.entries {
		if err := d.renderOptions.checkCancelled(); err != nil {
			return err
		}
		tuple := makeDimensionRenderTuple(d.dims, entry.key, entry.displayInfo)
		tuple.Members = compactMemberSliceUniqueNames(tuple.Members, d.sessionID)
		if err := emitStartElement(emit, soap.MDDataSetNS, "Tuple"); err != nil {
			return err
		}
		for _, member := range tuple.Members {
			if err := emitMemberTokens(emit, member, dimensionProps); err != nil {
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

func (d *directOneAxisMDDataSet) emitCellDataTokens(emit func(xml.Token) error) error {
	if err := emitStartElement(emit, soap.MDDataSetNS, "CellData"); err != nil {
		return err
	}
	for ordinal, entry := range d.entries {
		if ordinal%1024 == 0 {
			if err := d.renderOptions.checkCancelled(); err != nil {
				return err
			}
		}
		if err := emitCellValueTokens(emit, ordinal, entry.value, d.cellProps); err != nil {
			return err
		}
	}
	return emitEndElement(emit, soap.MDDataSetNS, "CellData")
}
