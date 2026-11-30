// Layout assembly for Native Execute MDDataSet responses: the shared axis
// render types and the entry points that turn a translated query plus SQL
// source into axes, slicer members, and cell values.
package execute

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
)

var memberFragmentCachePool = sync.Pool{
	New: func() any {
		return map[memberFragmentCacheKey]memberFragment{}
	},
}

type axisRenderMember struct {
	Hierarchy   string
	UName       string
	Caption     string
	LName       string
	LNum        int
	DisplayInfo int

	IsMeasure    bool
	MeasureAlias string
}

type axisRenderTuple struct {
	Members      []axisRenderMember
	DimValues    []string
	MeasureAlias string
}

type axisRenderLayout struct {
	Axis0Tuples       []axisRenderTuple
	Axis1Tuples       []axisRenderTuple
	SlicerMembers     []axisRenderMember
	Axis0Hierarchies  []string
	Axis1Hierarchies  []string
	SlicerHierarchies []string
	CellValues        []any
}

type visibleAxisLimitKind int

const (
	visibleAxisLimitNone visibleAxisLimitKind = iota
	visibleAxisLimitAxis0
	visibleAxisLimitAxis1
)

func (kind visibleAxisLimitKind) name() string {
	switch kind {
	case visibleAxisLimitAxis0:
		return "axis0"
	case visibleAxisLimitAxis1:
		return "axis1"
	default:
		return ""
	}
}

type visibleAxisLimit struct {
	axis         visibleAxisLimitKind
	visibleCount int
	hiddenCount  int

	// visibleContextKeys is populated by early-capped builders that avoid
	// materializing every hidden axis tuple. Keys identify visible tuples at
	// visibleContextDepth; hidden aggregation excludes source rows covered by
	// those visible prefixes.
	visibleContextKeys  map[string]struct{}
	visibleContextDepth int
}

func (limit visibleAxisLimit) applied() bool {
	return limit.axis != visibleAxisLimitNone && limit.hiddenCount > 0
}

type simpleAxisPlan struct {
	Dims             []dimDef
	HasMeasures      bool
	HasAllOnly       bool
	IncludeAll       bool
	Ascendants       bool
	AscendantMembers []string
	HasDrill         bool
	Drilldowns       []mdx.DrillDownMember
	DrillLevels      []mdx.DrillDownLevel
}

type axisComponentType int

const (
	axisComponentDimension axisComponentType = iota
	axisComponentMeasure
)

var (
	filteredMembersSetRE = regexp.MustCompile(`(?is)\bSET\s+FILTEREDMEMBERS\s+AS\s+'?\s*\{([^}]*)\}\s*'?`)
	filteredMemberRefRE  = regexp.MustCompile(`\[\s*([^\]]+)\]\.\[\s*([^\]]+)\]\.\&\[\s*([^\]]*)\]`)
	filteredMemberAllRE  = regexp.MustCompile(`\[\s*([^\]]+)\]\.\[\s*([^\]]+)\]\.\[\s*([^\]]*)\]`)
)

func buildAxisRenderLayout(
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	rows []sql.Row,
	backend sql.Backend,
	renderOpts renderOptions,
) axisRenderLayout {
	return buildAxisRenderLayoutWithSource(plan, translated, cube, query, newRowRenderResultSource(rows), backend, renderOpts)
}

func buildAxisRenderLayoutWithSource(
	plan LayoutPlan,
	translated *sql.TranslatedQuery,
	cube *model.CubeConfig,
	query *mdx.MdxQuery,
	source renderResultSource,
	backend sql.Backend,
	renderOpts renderOptions,
) axisRenderLayout {
	layoutStarted := time.Now()
	if source == nil {
		source = newRowRenderResultSource(nil)
	}
	colAxis := axisExpression(query, false)
	rowAxis := axisExpression(query, true)
	colAnalysis := analyzeAxisExpression(colAxis)
	rowAnalysis := analyzeAxisExpression(rowAxis)

	colPlan := simpleAxisPlan{
		Dims:        zipDimDefs(plan.ColumnLevels, plan.ColumnDims),
		HasMeasures: colAnalysis.hasMeasures,
		HasAllOnly:  colAnalysis.hasAllOnly(),
		HasDrill:    colAnalysis.hasDrill,
		Drilldowns:  collectDrilldowns(axisExpressionValue(colAxis)),
		DrillLevels: collectDrilldownLevels(axisExpressionValue(colAxis)),
	}
	rowPlan := simpleAxisPlan{
		Dims:        zipDimDefs(plan.RowLevels, plan.RowDims),
		HasMeasures: rowAnalysis.hasMeasures,
		HasAllOnly:  rowAnalysis.hasAllOnly(),
		HasDrill:    rowAnalysis.hasDrill,
		Drilldowns:  collectDrilldowns(axisExpressionValue(rowAxis)),
		DrillLevels: collectDrilldownLevels(axisExpressionValue(rowAxis)),
	}
	if (query == nil || (query.Columns == nil && query.Rows == nil && strings.TrimSpace(query.RawColumnsExpr) == "" && strings.TrimSpace(query.RawRowsExpr) == "")) &&
		!colPlan.HasMeasures && !rowPlan.HasMeasures && len(plan.MeasureAliases) > 0 {
		colPlan.HasMeasures = true
	}
	upperCols := strings.ToUpper(strings.TrimSpace(queryRawColumns(query)))
	if strings.Contains(upperCols, "[(ALL)].MEMBERS") {
		if strings.Contains(upperCols, "[DATA LIMIT].[DATA LIMIT]") {
			colPlan.HasAllOnly = false
			colPlan.IncludeAll = false
		} else {
			colPlan.HasAllOnly = true
			colPlan.IncludeAll = true
		}
	}
	colPlan.Ascendants = strings.Contains(upperCols, "ASCENDANTS(")
	if colPlan.Ascendants && len(colPlan.Dims) == 1 {
		colPlan.AscendantMembers = filteredMembersForAscendants(query, colPlan.Dims[0])
	}
	if len(colPlan.Dims) == 1 && len(colPlan.DrillLevels) > 0 && hasMeasureSlicer(query) {
		colPlan.IncludeAll = true
	}

	measureAliases, measureNames := measureAliasesAndNames(plan)
	nameByAlias := mapMeasureNames(measureAliases, measureNames)

	axisBuildStarted := time.Now()
	preAppliedLimit := visibleAxisLimit{}
	axis1Tuples, rowLeafKeys := []axisRenderTuple(nil), [][]string(nil)
	axis1EarlyBuilt := false
	if limit, ok := dataLimitActiveLimit(query, renderOpts); ok {
		axis1Tuples, rowLeafKeys, preAppliedLimit, axis1EarlyBuilt = buildAxisTuplesWithEarlyVisibleLimit(
			rowPlan,
			rowAxis,
			source,
			measureAliases,
			nameByAlias,
			false,
			len(colPlan.Dims) > 0,
			limit,
		)
	}
	if !axis1EarlyBuilt {
		axis1Tuples, rowLeafKeys = buildAxisTuplesWithSource(rowPlan, rowAxis, source, measureAliases, nameByAlias, false)
	}

	axis0Tuples, colLeafKeys := []axisRenderTuple(nil), [][]string(nil)
	axis0EarlyBuilt := false
	if limit, ok := dataLimitActiveLimitForAxis(query, renderOpts, visibleAxisLimitAxis0, len(rowPlan.Dims) > 0); ok && !preAppliedLimit.applied() {
		axis0Tuples, colLeafKeys, preAppliedLimit, axis0EarlyBuilt = buildAxisTuplesWithEarlyVisibleLimit(
			colPlan,
			colAxis,
			source,
			measureAliases,
			nameByAlias,
			true,
			len(rowPlan.Dims) > 0,
			limit,
		)
	}
	if !axis0EarlyBuilt {
		axis0Tuples, colLeafKeys = buildAxisTuplesWithSource(colPlan, colAxis, source, measureAliases, nameByAlias, true)
	}
	if len(axis0Tuples) == 0 && len(measureAliases) > 0 && !plan.SuppressMeasureAxisFallback {
		// Probe/drill statements can parse into unresolved column dimensions while still
		// producing synthetic presence-mode measures in Python output.
		axis0Tuples, _ = buildAxisTuplesWithSource(
			simpleAxisPlan{HasMeasures: true},
			nil,
			source,
			measureAliases,
			nameByAlias,
			true,
		)
	}
	if renderOpts.Timing != nil {
		renderOpts.Timing.AxisTupleBuild += time.Since(axisBuildStarted)
		renderOpts.Timing.Axis0Full = len(axis0Tuples)
		if preAppliedLimit.axis == visibleAxisLimitAxis0 {
			renderOpts.Timing.Axis0Full = preAppliedLimit.visibleCount + preAppliedLimit.hiddenCount
		}
		renderOpts.Timing.Axis1Full = len(axis1Tuples)
		if preAppliedLimit.axis == visibleAxisLimitAxis1 {
			renderOpts.Timing.Axis1Full = preAppliedLimit.visibleCount + preAppliedLimit.hiddenCount
		}
	}

	axis0Hierarchies := axisHierarchyNames(colPlan, colAxis)
	axis1Hierarchies := axisHierarchyNames(rowPlan, rowAxis)
	if len(axis0Hierarchies) == 0 && axisTuplesContainMeasures(axis0Tuples) {
		axis0Hierarchies = []string{"[Measures]"}
	}
	if len(axis1Hierarchies) == 0 && axisTuplesContainMeasures(axis1Tuples) {
		axis1Hierarchies = []string{"[Measures]"}
	}

	rowAllHierarchy, hasRowAllHierarchy := detectRowAllHierarchy(query, rowAnalysis, rowPlan.HasMeasures && len(rowPlan.Dims) == 0)
	if hasRowAllHierarchy && len(axis1Tuples) == 0 {
		axis1Tuples = []axisRenderTuple{
			{
				Members: []axisRenderMember{
					{
						Hierarchy:   rowAllHierarchy,
						UName:       rowAllHierarchy + ".[All]",
						Caption:     "All",
						LName:       rowAllHierarchy + ".[(All)]",
						LNum:        0,
						DisplayInfo: 3,
					},
				},
				DimValues: []string{tupleNilSentinel},
			},
		}
		axis1Hierarchies = []string{rowAllHierarchy}
	}
	if !rowPlan.HasMeasures && preAppliedLimit.axis != visibleAxisLimitAxis1 {
		rowDisplayStarted := time.Now()
		applyRowAxisDisplayInfo(axis1Tuples, rowPlan.Dims, rowLeafKeys)
		if renderOpts.Timing != nil {
			renderOpts.Timing.RowDisplayInfo += time.Since(rowDisplayStarted)
		}
	}
	axis0FullTuples := axis0Tuples
	axis1FullTuples := axis1Tuples
	limitStarted := time.Now()
	visibleLimit := preAppliedLimit
	if !visibleLimit.applied() {
		axis0Tuples, axis1Tuples, visibleLimit = applyVisibleAxisLimit(axis0FullTuples, axis1FullTuples, query, renderOpts)
	}
	if renderOpts.Timing != nil {
		renderOpts.Timing.DataLimitApply += time.Since(limitStarted)
		renderOpts.Timing.Axis0Visible = len(axis0Tuples)
		renderOpts.Timing.Axis1Visible = len(axis1Tuples)
		renderOpts.Timing.HiddenTuples = visibleLimit.hiddenCount
		renderOpts.Timing.DataLimitAxis = visibleLimit.axis.name()
	}

	slicerMembers, slicerHierarchies := buildDefaultSlicerMembers(
		cube,
		axis0Hierarchies,
		axis1Hierarchies,
		colPlan.HasMeasures || rowPlan.HasMeasures,
		rowPlan.HasMeasures,
		query != nil && len(query.Slicer) > 0,
		hasMeasureSlicer(query),
		defaultSlicerMeasure(query, measureAliases, nameByAlias),
		dataLimitSlicerMember(query, renderOpts),
	)

	cellValues := []any(nil)
	cellStarted := time.Now()
	if visibleLimit.applied() {
		rowAliases := dimAliases(rowPlan.Dims)
		colAliases := dimAliases(colPlan.Dims)
		if fastCellValues, ok := evaluateCellsForVisibleLimit(
			backend,
			translated,
			cube,
			query,
			rowPlan.Dims,
			colPlan.Dims,
			source,
			axis0FullTuples,
			axis1FullTuples,
			axis0Tuples,
			axis1Tuples,
			rowAliases,
			colAliases,
			measureAliases,
			renderOpts,
			visibleLimit,
		); ok {
			cellValues = fastCellValues
			if renderOpts.Timing != nil {
				renderOpts.Timing.DataLimitFast = true
			}
		} else {
			fullEvalStarted := time.Now()
			fullCellValues := evaluateCellsForLayout(
				backend,
				translated,
				cube,
				query,
				rowPlan.Dims,
				colPlan.Dims,
				source,
				axis0FullTuples,
				axis1FullTuples,
				rowAliases,
				colAliases,
				measureAliases,
				renderOpts,
			)
			if renderOpts.Timing != nil {
				renderOpts.Timing.FullCellEval += time.Since(fullEvalStarted)
			}
			collapseStarted := time.Now()
			cellValues = collapseCellValuesForVisibleLimit(
				fullCellValues,
				axis0FullTuples,
				axis1FullTuples,
				axis0Tuples,
				axis1Tuples,
				visibleLimit,
				measureAliases,
				translated,
			)
			if renderOpts.Timing != nil {
				renderOpts.Timing.OthersAggregate += time.Since(collapseStarted)
			}
		}
	} else {
		cellValues = evaluateCellsForLayout(
			backend,
			translated,
			cube,
			query,
			rowPlan.Dims,
			colPlan.Dims,
			source,
			axis0Tuples,
			axis1Tuples,
			dimAliases(rowPlan.Dims),
			dimAliases(colPlan.Dims),
			measureAliases,
			renderOpts,
		)
	}
	if renderOpts.Timing != nil {
		renderOpts.Timing.CellEval += time.Since(cellStarted)
		renderOpts.Timing.LayoutTotal += time.Since(layoutStarted)
	}

	_ = colLeafKeys

	return axisRenderLayout{
		Axis0Tuples:       axis0Tuples,
		Axis1Tuples:       axis1Tuples,
		SlicerMembers:     slicerMembers,
		Axis0Hierarchies:  uniqueOrdered(axis0Hierarchies),
		Axis1Hierarchies:  uniqueOrdered(axis1Hierarchies),
		SlicerHierarchies: uniqueOrdered(slicerHierarchies),
		CellValues:        cellValues,
	}
}
