// Axis tuple construction: building row/column tuples from leaf keys or
// sources, the early visible-limit builder, drilldown prefix rules, member
// rendering, and display-info shaping.
package execute

import (
	"strings"

	"piv/internal/datalimit"
	"piv/internal/mdx"
)

func buildAxisTuples(
	plan simpleAxisPlan,
	axis *mdx.AxisExpression,
	rows []map[string]string,
	measureAliases []string,
	measureNameByAlias map[string]string,
	isAxis0 bool,
) ([]axisRenderTuple, [][]string) {
	aliases := dimAliases(plan.Dims)
	sortFallback := true
	if !isAxis0 && plan.HasMeasures {
		sortFallback = false
	}
	leafKeys := distinctKeys(rows, aliases, sortFallback)
	return buildAxisTuplesFromLeafKeys(plan, axis, leafKeys, measureAliases, measureNameByAlias, isAxis0)
}

func buildAxisTuplesWithSource(
	plan simpleAxisPlan,
	axis *mdx.AxisExpression,
	source renderResultSource,
	measureAliases []string,
	measureNameByAlias map[string]string,
	isAxis0 bool,
) ([]axisRenderTuple, [][]string) {
	aliases := dimAliases(plan.Dims)
	sortFallback := true
	if !isAxis0 && plan.HasMeasures {
		sortFallback = false
	}
	leafKeys := source.DistinctKeys(aliases, sortFallback)
	return buildAxisTuplesFromLeafKeys(plan, axis, leafKeys, measureAliases, measureNameByAlias, isAxis0)
}

func buildAxisTuplesWithEarlyVisibleLimit(
	plan simpleAxisPlan,
	axis *mdx.AxisExpression,
	source renderResultSource,
	measureAliases []string,
	measureNameByAlias map[string]string,
	isAxis0 bool,
	otherAxisHasDims bool,
	limit int,
) ([]axisRenderTuple, [][]string, visibleAxisLimit, bool) {
	axisKind := visibleAxisLimitAxis1
	if isAxis0 {
		axisKind = visibleAxisLimitAxis0
	}
	if prelimited, ok := source.(prelimitedAxisSource); ok {
		if tuples, appliedLimit, handled := prelimited.prelimitedAxis(axisKind, dimAliases(plan.Dims)); handled {
			return tuples, nil, appliedLimit, true
		}
	}
	// The level-prefix summary below assumes source rows are grouped exactly
	// by this axis's aliases. When the other axis also has dimensions, the
	// payload carries their combinations too, so this axis's values repeat and
	// the summary would invent overflow with duplicated members. Cross-axis
	// layouts are capped later by applyVisibleAxisLimit on distinct tuples.
	if otherAxisHasDims {
		return nil, nil, visibleAxisLimit{}, false
	}
	if limit <= 0 || source == nil || source.RowCount() == 0 {
		return nil, nil, visibleAxisLimit{}, false
	}
	if plan.HasMeasures || len(plan.Dims) == 0 {
		return nil, nil, visibleAxisLimit{}, false
	}
	aliases := dimAliases(plan.Dims)
	if len(aliases) != len(plan.Dims) {
		return nil, nil, visibleAxisLimit{}, false
	}
	if len(plan.Drilldowns) == 0 && len(plan.DrillLevels) == 0 && !(len(plan.Dims) == 1 && plan.IncludeAll) {
		return nil, nil, visibleAxisLimit{}, false
	}
	if !isAxis0 {
		if groups := rowDimGroupsForAxis(axis, plan.Dims); len(groups) > 1 {
			return nil, nil, visibleAxisLimit{}, false
		}
	}
	rules := drilldownPrefixRulesForDims(plan.Dims, plan.Drilldowns, keepTargetDepthForAxis(axis))

	levelCounts, levelKeys := summarizeLevelPrefixTuplesFromSource(source, aliases, rules, limit)
	fullCount := 0
	for _, count := range levelCounts {
		fullCount += count
	}
	if fullCount <= limit {
		return nil, nil, visibleAxisLimit{}, false
	}

	visibleSlots := limit - 1
	if visibleSlots < 0 {
		visibleSlots = 0
	}
	selectedKeys := make([][]string, 0, min(limit, fullCount))
	used := 0
	for depth, count := range levelCounts {
		remaining := visibleSlots - used
		if remaining < 0 {
			remaining = 0
		}
		if count <= remaining {
			for _, key := range levelKeys[depth] {
				selectedKeys = append(selectedKeys, key)
			}
			used += count
			continue
		}

		visibleKeys := map[string]struct{}{}
		for idx := 0; idx < remaining && idx < len(levelKeys[depth]); idx++ {
			key := levelKeys[depth][idx]
			selectedKeys = append(selectedKeys, key)
			if depth > 0 {
				visibleKeys[encodeTuple(key[:depth])] = struct{}{}
			}
		}
		used += min(remaining, count)

		firstHiddenKey := noneSuffix(len(plan.Dims))
		if len(levelKeys[depth]) > remaining {
			firstHiddenKey = levelKeys[depth][remaining]
		}
		firstHidden := makeEarlyLimitDimensionTuple(plan.Dims, firstHiddenKey, source.RowCount())
		hiddenCount := fullCount - used
		caption := dataLimitOthersCaption(hiddenCount)
		orderedKeys := orderSelectedDrillTuplesFromSource(source, aliases, rules, selectedKeys)
		tuples := makeEarlyLimitDimensionTuples(plan.Dims, orderedKeys, source.RowCount())
		tuples = append(tuples, makeDataLimitOthersTuple([]axisRenderTuple{firstHidden}, 0, caption))
		applyVisibleDrilldownDisplayInfo(tuples)
		return tuples, nil, visibleAxisLimit{
			axis:                axisKind,
			visibleCount:        used,
			hiddenCount:         hiddenCount,
			visibleContextKeys:  visibleKeys,
			visibleContextDepth: depth,
		}, true
	}

	return nil, nil, visibleAxisLimit{}, false
}

func makeEarlyLimitDimensionTuples(dims []dimDef, keys [][]string, allDisplayInfo int) []axisRenderTuple {
	tuples := make([]axisRenderTuple, 0, len(keys))
	for _, key := range keys {
		tuples = append(tuples, makeEarlyLimitDimensionTuple(dims, key, allDisplayInfo))
	}
	return tuples
}

func makeEarlyLimitDimensionTuple(dims []dimDef, key []string, allDisplayInfo int) axisRenderTuple {
	tuple := makeDimensionRenderTuple(dims, key, nil)
	if len(key) > 0 && key[0] == tupleNilSentinel {
		applyAllMemberDisplayInfo(&tuple, allDisplayInfo)
	}
	return tuple
}

func orderSelectedDrillTuplesFromSource(source renderResultSource, aliases []string, rules drilldownPrefixRules, selectedKeys [][]string) [][]string {
	dimCount := len(aliases)
	if len(selectedKeys) == 0 || source == nil || dimCount == 0 {
		return append([][]string(nil), selectedKeys...)
	}
	selected := map[string][]string{}
	for _, key := range selectedKeys {
		selected[encodeTuple(key)] = key
	}
	emitted := map[string]struct{}{}
	out := make([][]string, 0, len(selectedKeys))
	emit := func(key []string) {
		encoded := encodeTuple(key)
		selectedKey, ok := selected[encoded]
		if !ok {
			return
		}
		if _, ok := emitted[encoded]; ok {
			return
		}
		emitted[encoded] = struct{}{}
		out = append(out, append([]string(nil), selectedKey...))
	}
	emit(noneSuffix(dimCount))
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		leaf := sourceContextParts(source, rowIdx, aliases)
		for depth := 1; depth <= dimCount; depth++ {
			if len(leaf) < depth || rules.skip(leaf, depth) {
				continue
			}
			key := make([]string, 0, dimCount)
			key = append(key, leaf[:depth]...)
			key = append(key, noneSuffix(dimCount-depth)...)
			emit(key)
		}
		if len(out) == len(selectedKeys) {
			return out
		}
	}
	for _, key := range selectedKeys {
		emit(key)
	}
	return out
}

func applyVisibleDrilldownDisplayInfo(tuples []axisRenderTuple) {
	if len(tuples) == 0 {
		return
	}
	childCounts := map[string]int{}
	for _, tuple := range tuples {
		depth := concreteTupleDepth(tuple.DimValues)
		for prefixDepth := 0; prefixDepth < depth; prefixDepth++ {
			childCounts[encodeTuple(tuple.DimValues[:prefixDepth])]++
		}
	}
	for tupleIdx := range tuples {
		values := tuples[tupleIdx].DimValues
		if len(values) == 0 {
			continue
		}
		if values[0] == "" || values[0] == tupleNilSentinel {
			if count := childCounts[encodeTuple(nil)]; count > 0 {
				setDimensionDisplayInfoAtDepth(&tuples[tupleIdx], 0, count)
			}
			continue
		}
		for prefixDepth := 1; prefixDepth < len(values); prefixDepth++ {
			if values[prefixDepth-1] == "" || values[prefixDepth-1] == tupleNilSentinel {
				break
			}
			count := childCounts[encodeTuple(values[:prefixDepth])]
			if count <= 0 {
				continue
			}
			setDimensionDisplayInfoAtDepth(&tuples[tupleIdx], prefixDepth-1, count)
		}
	}
}

func concreteTupleDepth(values []string) int {
	for idx, value := range values {
		if value == "" || value == tupleNilSentinel {
			return idx
		}
	}
	return len(values)
}

func setDimensionDisplayInfoAtDepth(tuple *axisRenderTuple, depth int, displayInfo int) {
	if tuple == nil || displayInfo <= 0 {
		return
	}
	dimIdx := 0
	for memberIdx := range tuple.Members {
		member := &tuple.Members[memberIdx]
		if member.Hierarchy == "[Measures]" || member.IsMeasure {
			continue
		}
		if dimIdx == depth {
			member.DisplayInfo = displayInfo
			return
		}
		dimIdx++
	}
}

func summarizeLevelPrefixTuplesFromSource(source renderResultSource, aliases []string, rules drilldownPrefixRules, maxKeysPerLevel int) ([]int, [][][]string) {
	dimCount := len(aliases)
	counts := make([]int, dimCount+1)
	keysByDepth := make([][][]string, dimCount+1)
	counts[0] = 1
	if maxKeysPerLevel > 0 {
		keysByDepth[0] = [][]string{noneSuffix(dimCount)}
	}
	prevByDepth := make([]string, dimCount+1)
	for rowIdx := 0; rowIdx < source.RowCount(); rowIdx++ {
		leaf := sourceContextParts(source, rowIdx, aliases)
		for depth := 1; depth <= dimCount; depth++ {
			if len(leaf) < depth || rules.skip(leaf, depth) {
				continue
			}
			encodedPrefix := encodeTuple(leaf[:depth])
			if encodedPrefix == prevByDepth[depth] {
				continue
			}
			prevByDepth[depth] = encodedPrefix
			counts[depth]++
			if len(keysByDepth[depth]) >= maxKeysPerLevel {
				continue
			}
			key := make([]string, 0, dimCount)
			key = append(key, leaf[:depth]...)
			key = append(key, noneSuffix(dimCount-depth)...)
			keysByDepth[depth] = append(keysByDepth[depth], key)
		}
	}
	return counts, keysByDepth
}

type drilldownPrefixRules struct {
	excludedByDim         map[int]map[string]struct{}
	excludedMaxDepthByDim map[int]int
}

func drilldownPrefixRulesForDims(dimDefs []dimDef, drilldowns []mdx.DrillDownMember, keepTargetDepthForExclusions bool) drilldownPrefixRules {
	rules := drilldownPrefixRules{
		excludedByDim:         map[int]map[string]struct{}{},
		excludedMaxDepthByDim: map[int]int{},
	}
	for _, drilldown := range drilldowns {
		target := drilldown.TargetHierarchy
		excludes := drilldown.ExcludeMembers
		if target == nil || len(excludes) == 0 {
			continue
		}
		targetLevel := strings.TrimSpace(target.Level)
		if targetLevel == "" {
			targetLevel = strings.TrimSpace(target.Hierarchy)
		}
		targetIdx := -1
		for idx, def := range dimDefs {
			if def.Dimension == target.Dimension && def.Level == targetLevel {
				targetIdx = idx
				break
			}
		}
		if targetIdx <= 0 {
			continue
		}

		parentIdx := targetIdx - 1
		keepDepth := parentIdx + 1
		if keepTargetDepthForExclusions {
			keepDepth = targetIdx + 1
		}
		if prev, ok := rules.excludedMaxDepthByDim[parentIdx]; !ok || keepDepth > prev {
			rules.excludedMaxDepthByDim[parentIdx] = keepDepth
		}

		parentDim := dimDefs[parentIdx].Dimension
		parentLevel := dimDefs[parentIdx].Level
		for _, excluded := range excludes {
			excludedLevel := strings.TrimSpace(excluded.Level)
			if excludedLevel == "" {
				excludedLevel = strings.TrimSpace(excluded.Hierarchy)
			}
			if excluded.Dimension != parentDim || excludedLevel != parentLevel || !excluded.HasMemberKey {
				continue
			}
			set := rules.excludedByDim[parentIdx]
			if set == nil {
				set = map[string]struct{}{}
				rules.excludedByDim[parentIdx] = set
			}
			set[excluded.Member] = struct{}{}
		}
	}
	return rules
}

func (rules drilldownPrefixRules) skip(leaf []string, depth int) bool {
	for dimIdx, excludedValues := range rules.excludedByDim {
		maxKeepDepth := dimIdx + 1
		if v, ok := rules.excludedMaxDepthByDim[dimIdx]; ok {
			maxKeepDepth = v
		}
		if depth <= maxKeepDepth {
			continue
		}
		if dimIdx >= len(leaf) {
			continue
		}
		if _, ok := excludedValues[leaf[dimIdx]]; ok {
			return true
		}
	}
	return false
}

func buildAxisTuplesFromLeafKeys(
	plan simpleAxisPlan,
	axis *mdx.AxisExpression,
	leafKeys [][]string,
	measureAliases []string,
	measureNameByAlias map[string]string,
	isAxis0 bool,
) ([]axisRenderTuple, [][]string) {
	if len(plan.Dims) == 0 {
		if !plan.HasMeasures || len(measureAliases) == 0 {
			return nil, nil
		}
		out := make([]axisRenderTuple, 0, len(measureAliases))
		for _, alias := range measureAliases {
			member := makeMeasureRenderMember(alias, measureNameByAlias[alias])
			out = append(out, axisRenderTuple{
				Members:      []axisRenderMember{member},
				DimValues:    []string{},
				MeasureAlias: alias,
			})
		}
		return out, nil
	}

	axisHasMeasures := plan.HasMeasures
	if !axisHasMeasures {
		keys := leafKeys
		if plan.HasAllOnly {
			keys = [][]string{noneSuffix(len(plan.Dims))}
		} else if isAxis0 && plan.Ascendants && len(plan.Dims) == 1 {
			ascendantKeys := leafKeys
			if len(plan.AscendantMembers) > 0 {
				ascendantKeys = make([][]string, 0, len(plan.AscendantMembers))
				for _, member := range plan.AscendantMembers {
					ascendantKeys = append(ascendantKeys, []string{member})
				}
			}
			keys = prependAllTuple(ascendantKeys, len(plan.Dims))
		} else if len(plan.Dims) == 1 && len(plan.DrillLevels) > 0 && plan.IncludeAll {
			keys = append([][]string{noneSuffix(1)}, leafKeys...)
		} else if isAxis0 && (len(plan.Drilldowns) > 0 || (len(plan.DrillLevels) > 0 && len(plan.Dims) > 1)) {
			keys = buildColumnDrillTuples(leafKeys, plan.Dims, plan.Drilldowns, plan.DrillLevels)
		} else if !isAxis0 && plan.HasDrill {
			keys = buildDrilldownRowTuples(leafKeys, plan.Dims, plan.Drilldowns, keepTargetDepthForAxis(axis))
		}
		out := make([]axisRenderTuple, 0, len(keys))
		for _, key := range keys {
			tuple := makeDimensionRenderTuple(plan.Dims, key, nil)
			if isAxis0 {
				applyAllMemberDisplayInfo(&tuple, len(leafKeys))
			}
			out = append(out, tuple)
		}
		return out, leafKeys
	}

	sets := linearizeCrossJoinSets(axisExpressionValue(axis))
	if len(sets) == 0 {
		sets = []any{axisExpressionValue(axis)}
	}
	componentKinds := []axisComponentType{}
	dimProgress := 0
	for _, setExpr := range sets {
		if axisSetHasMeasures(setExpr) {
			componentKinds = append(componentKinds, axisComponentMeasure)
			continue
		}
		hints := countNonMeasureHints(setExpr)
		if hints < 1 {
			hints = 1
		}
		for i := 0; i < hints && dimProgress < len(plan.Dims); i++ {
			componentKinds = append(componentKinds, axisComponentDimension)
			dimProgress++
		}
	}
	for dimProgress < len(plan.Dims) {
		componentKinds = append(componentKinds, axisComponentDimension)
		dimProgress++
	}
	if !containsMeasureComponent(componentKinds) {
		componentKinds = append(componentKinds, axisComponentMeasure)
	}

	dimTuples := leafKeys
	if isAxis0 {
		if len(plan.Dims) == 1 && (len(plan.DrillLevels) > 0 || len(plan.Drilldowns) > 0) {
			dimTuples = append([][]string{noneSuffix(1)}, leafKeys...)
		} else if len(plan.Drilldowns) > 0 || (len(plan.DrillLevels) > 0 && len(plan.Dims) > 1) {
			dimTuples = buildColumnDrillTuples(leafKeys, plan.Dims, plan.Drilldowns, plan.DrillLevels)
		}
	} else if plan.HasDrill {
		if groups := rowDimGroupsForAxis(axis, plan.Dims); len(groups) > 1 {
			dimTuples = buildGroupedDrilldownRows(leafKeys, groups)
		} else {
			dimTuples = buildDrilldownRowTuples(leafKeys, plan.Dims, plan.Drilldowns, keepTargetDepthForAxis(axis))
		}
	}

	valueTuples := composeMeasureCrossJoinValues(componentKinds, dimTuples, measureAliases, isAxis0, plan)
	out := make([]axisRenderTuple, 0, len(valueTuples))
	for _, values := range valueTuples {
		out = append(out, makeCrossJoinRenderTuple(plan.Dims, componentKinds, values, nil, measureNameByAlias, isAxis0))
	}
	return out, leafKeys
}

func keepTargetDepthForAxis(axis *mdx.AxisExpression) bool {
	if axis == nil {
		return false
	}
	sets := linearizeCrossJoinSets(axisExpressionValue(axis))
	if len(sets) == 0 {
		return false
	}
	nonMeasureGroups := 0
	for _, setExpr := range sets {
		if axisSetHasMeasures(setExpr) {
			continue
		}
		if countNonMeasureHints(setExpr) > 0 {
			nonMeasureGroups++
		}
	}
	return nonMeasureGroups > 1
}

type rowDimGroup struct {
	Dims       []dimDef
	Drilldowns []mdx.DrillDownMember
	HasDrill   bool
}

func rowDimGroupsForAxis(axis *mdx.AxisExpression, rowDims []dimDef) []rowDimGroup {
	if axis == nil || len(rowDims) == 0 {
		return nil
	}
	sets := linearizeCrossJoinSets(axisExpressionValue(axis))
	if len(sets) == 0 {
		return nil
	}
	groups := []rowDimGroup{}
	offset := 0
	for _, setExpr := range sets {
		if axisSetHasMeasures(setExpr) {
			continue
		}
		width := countNonMeasureHints(setExpr)
		if width <= 0 {
			continue
		}
		if offset+width > len(rowDims) {
			width = len(rowDims) - offset
		}
		if width <= 0 {
			break
		}
		groupDims := append([]dimDef{}, rowDims[offset:offset+width]...)
		drilldowns := collectDrilldowns(setExpr)
		hasDrill := len(drilldowns) > 0 || len(collectDrilldownLevels(setExpr)) > 0
		groups = append(groups, rowDimGroup{
			Dims:       groupDims,
			Drilldowns: drilldowns,
			HasDrill:   hasDrill,
		})
		offset += width
	}
	return groups
}

func buildGroupedDrilldownRows(leafKeys [][]string, groups []rowDimGroup) [][]string {
	if len(groups) == 0 {
		return leafKeys
	}
	keepTarget := len(groups) > 1
	out := [][]string{}
	seen := map[string]struct{}{}
	for _, leaf := range leafKeys {
		offset := 0
		variantsByGroup := [][][]string{}
		for _, group := range groups {
			width := len(group.Dims)
			if offset+width > len(leaf) {
				width = len(leaf) - offset
			}
			groupLeaf := append([]string{}, leaf[offset:offset+width]...)
			offset += width
			variants := [][]string{groupLeaf}
			if group.HasDrill {
				variants = buildDrilldownRowTuples([][]string{groupLeaf}, group.Dims, group.Drilldowns, keepTarget)
			}
			variantsByGroup = append(variantsByGroup, variants)
		}

		combos := [][]string{{}}
		for _, variants := range variantsByGroup {
			next := [][]string{}
			for _, prefix := range combos {
				for _, variant := range variants {
					item := make([]string, 0, len(prefix)+len(variant))
					item = append(item, prefix...)
					item = append(item, variant...)
					next = append(next, item)
				}
			}
			combos = next
		}
		for _, combo := range combos {
			key := encodeTuple(combo)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, combo)
		}
	}
	return out
}

func containsMeasureComponent(kinds []axisComponentType) bool {
	for _, kind := range kinds {
		if kind == axisComponentMeasure {
			return true
		}
	}
	return false
}

func composeMeasureCrossJoinValues(
	componentKinds []axisComponentType,
	dimTuples [][]string,
	measureAliases []string,
	isAxis0 bool,
	plan simpleAxisPlan,
) [][]string {
	if len(componentKinds) == 0 {
		return nil
	}

	dimCompIndices := []int{}
	measureCompIdx := -1
	for idx, kind := range componentKinds {
		if kind == axisComponentMeasure {
			if measureCompIdx < 0 {
				measureCompIdx = idx
			}
			continue
		}
		dimCompIndices = append(dimCompIndices, idx)
	}
	if measureCompIdx < 0 {
		measureCompIdx = len(componentKinds)
	}

	compose := func(dimVals []string, measureAlias string) []string {
		values := make([]string, 0, len(componentKinds))
		dimIdx := 0
		for _, kind := range componentKinds {
			if kind == axisComponentMeasure {
				values = append(values, measureAlias)
				continue
			}
			val := tupleNilSentinel
			if dimIdx < len(dimVals) {
				val = dimVals[dimIdx]
			}
			values = append(values, val)
			dimIdx++
		}
		return values
	}

	out := [][]string{}
	if isAxis0 && len(dimCompIndices) == 2 {
		parentPos, childPos := dimCompIndices[0], dimCompIndices[1]
		if measureCompIdx < parentPos {
			for _, measureAlias := range measureAliases {
				for _, dimVals := range dimTuples {
					out = append(out, compose(dimVals, measureAlias))
				}
			}
			return out
		}
		if measureCompIdx > childPos {
			for _, dimVals := range dimTuples {
				for _, measureAlias := range measureAliases {
					out = append(out, compose(dimVals, measureAlias))
				}
			}
			return out
		}
		grouped := map[string][][]string{}
		parentOrder := []string{}
		for _, dimVals := range dimTuples {
			if len(dimVals) < 2 {
				continue
			}
			parent := dimVals[0]
			if _, ok := grouped[parent]; !ok {
				parentOrder = append(parentOrder, parent)
			}
			grouped[parent] = append(grouped[parent], dimVals)
		}
		for _, parent := range parentOrder {
			for _, measureAlias := range measureAliases {
				for _, dimVals := range grouped[parent] {
					out = append(out, compose(dimVals, measureAlias))
				}
			}
		}
		return out
	}

	if isAxis0 && len(dimCompIndices) > 1 && (len(plan.Drilldowns) > 0 || len(plan.DrillLevels) > 0) {
		minDim := dimCompIndices[0]
		for _, idx := range dimCompIndices[1:] {
			if idx < minDim {
				minDim = idx
			}
		}
		if measureCompIdx < minDim {
			for _, measureAlias := range measureAliases {
				for _, dimVals := range dimTuples {
					out = append(out, compose(dimVals, measureAlias))
				}
			}
			return out
		}
		for _, dimVals := range dimTuples {
			for _, measureAlias := range measureAliases {
				out = append(out, compose(dimVals, measureAlias))
			}
		}
		return out
	}

	for _, dimVals := range dimTuples {
		for _, measureAlias := range measureAliases {
			out = append(out, compose(dimVals, measureAlias))
		}
	}
	return out
}

func makeMeasureRenderMember(alias string, name string) axisRenderMember {
	if strings.TrimSpace(name) == "" {
		name = alias
	}
	return axisRenderMember{
		Hierarchy:    "[Measures]",
		UName:        "[Measures].[" + name + "]",
		Caption:      name,
		LName:        "[Measures].[MeasuresLevel]",
		LNum:         0,
		DisplayInfo:  0,
		IsMeasure:    true,
		MeasureAlias: alias,
	}
}

func makeDimensionRenderTuple(dims []dimDef, values []string, displayInfo []int) axisRenderTuple {
	tuple := axisRenderTuple{
		Members:   make([]axisRenderMember, 0, len(dims)),
		DimValues: make([]string, 0, len(dims)),
	}
	for idx, dim := range dims {
		value := tupleNilSentinel
		if idx < len(values) {
			value = values[idx]
		}
		info := 0
		if idx < len(displayInfo) {
			info = displayInfo[idx]
		}
		member := makeDimensionRenderMember(dim, value, info)
		tuple.Members = append(tuple.Members, member)
		tuple.DimValues = append(tuple.DimValues, value)
	}
	return tuple
}

func makeCrossJoinRenderTuple(
	dims []dimDef,
	componentKinds []axisComponentType,
	values []string,
	displayInfo []int,
	measureNameByAlias map[string]string,
	isAxis0 bool,
) axisRenderTuple {
	tuple := axisRenderTuple{Members: []axisRenderMember{}, DimValues: []string{}}
	dimIdx := 0
	for idx, kind := range componentKinds {
		if kind == axisComponentMeasure {
			alias := ""
			if idx < len(values) {
				alias = values[idx]
			}
			member := makeMeasureRenderMember(alias, measureNameByAlias[alias])
			tuple.Members = append(tuple.Members, member)
			tuple.MeasureAlias = alias
			continue
		}
		if dimIdx >= len(dims) {
			continue
		}
		value := tupleNilSentinel
		if idx < len(values) {
			value = values[idx]
		}
		info := 0
		member := makeDimensionRenderMember(dims[dimIdx], value, info)
		tuple.Members = append(tuple.Members, member)
		tuple.DimValues = append(tuple.DimValues, value)
		dimIdx++
	}
	return tuple
}

type displayPrefixNode struct {
	Count    int
	Children map[string]*displayPrefixNode
}

func buildRowDisplayPrefixTree(leafKeys [][]string) map[string]*displayPrefixNode {
	root := map[string]*displayPrefixNode{}
	for _, key := range leafKeys {
		node := root
		for _, value := range key {
			entry, ok := node[value]
			if !ok {
				entry = &displayPrefixNode{Children: map[string]*displayPrefixNode{}}
				node[value] = entry
			}
			entry.Count++
			node = entry.Children
		}
	}
	return root
}

func applyRowAxisDisplayInfo(tuples []axisRenderTuple, rowDims []dimDef, leafKeys [][]string) {
	if len(tuples) == 0 || len(rowDims) == 0 {
		return
	}
	if len(rowDims) == 1 {
		allDisplayInfo := len(leafKeys)
		for tupleIdx := range tuples {
			displayInfo := 0
			if len(tuples[tupleIdx].DimValues) > 0 && tuples[tupleIdx].DimValues[0] == tupleNilSentinel {
				displayInfo = allDisplayInfo
			}
			for memberIdx := range tuples[tupleIdx].Members {
				member := &tuples[tupleIdx].Members[memberIdx]
				if member.Hierarchy == "[Measures]" {
					continue
				}
				member.DisplayInfo = displayInfo
				break
			}
		}
		return
	}

	prefixTree := buildRowDisplayPrefixTree(leafKeys)
	lastDimIdx := len(rowDims) - 1
	for tupleIdx := range tuples {
		node := prefixTree
		dimIdx := 0
		for memberIdx := range tuples[tupleIdx].Members {
			member := &tuples[tupleIdx].Members[memberIdx]
			if member.Hierarchy == "[Measures]" {
				continue
			}
			value := tupleNilSentinel
			if dimIdx < len(tuples[tupleIdx].DimValues) {
				value = tuples[tupleIdx].DimValues[dimIdx]
			}
			if value == tupleNilSentinel {
				if dimIdx == 0 && len(tuples[tupleIdx].DimValues) > 0 && tuples[tupleIdx].DimValues[0] == tupleNilSentinel {
					member.DisplayInfo = len(leafKeys)
				} else {
					member.DisplayInfo = 0
				}
				node = nil
				dimIdx++
				continue
			}
			if dimIdx < lastDimIdx && node != nil {
				if entry, ok := node[value]; ok {
					member.DisplayInfo = entry.Count
					node = entry.Children
				} else {
					member.DisplayInfo = 0
					node = nil
				}
				dimIdx++
				continue
			}
			member.DisplayInfo = 0
			if node != nil {
				if entry, ok := node[value]; ok {
					node = entry.Children
				} else {
					node = nil
				}
			}
			dimIdx++
		}
	}
}

func applyAllMemberDisplayInfo(tuple *axisRenderTuple, displayInfo int) {
	if tuple == nil {
		return
	}
	for idx := range tuple.Members {
		member := &tuple.Members[idx]
		if member.Hierarchy == "[Measures]" {
			continue
		}
		if member.LNum == 0 {
			member.DisplayInfo = displayInfo
		}
	}
}

func makeDimensionRenderMember(dim dimDef, value string, displayInfo int) axisRenderMember {
	hierarchy := hierarchyUniqueName(dim.Dimension, dim.Level)
	if value == tupleNilSentinel || value == "" {
		caption := "All"
		if datalimit.IsDataLimitRef(dim.Dimension, "", "") {
			caption = datalimit.AllMemberCaption()
		}
		return axisRenderMember{
			Hierarchy:   hierarchy,
			UName:       hierarchy + ".[All]",
			Caption:     caption,
			LName:       hierarchy + ".[(All)]",
			LNum:        0,
			DisplayInfo: displayInfo,
		}
	}
	return axisRenderMember{
		Hierarchy:   hierarchy,
		UName:       hierarchy + ".&[" + MemberLiteral(value) + "]",
		Caption:     value,
		LName:       hierarchy + ".[" + dim.Level + "]",
		LNum:        1,
		DisplayInfo: 0,
	}
}

func dimDisplayInfoCounts(keys [][]string, dimCount int) []int {
	out := make([]int, dimCount)
	seen := make([]map[string]struct{}, dimCount)
	for i := 0; i < dimCount; i++ {
		seen[i] = map[string]struct{}{}
	}
	for _, key := range keys {
		for idx := 0; idx < dimCount && idx < len(key); idx++ {
			value := key[idx]
			if value == tupleNilSentinel || value == "" {
				continue
			}
			if _, ok := seen[idx][value]; ok {
				continue
			}
			seen[idx][value] = struct{}{}
			out[idx]++
		}
	}
	return out
}

func defaultSlicerMeasure(query *mdx.MdxQuery, aliases []string, aliasToName map[string]string) axisRenderMember {
	if query != nil {
		for _, ref := range query.Slicer {
			if !strings.EqualFold(ref.Dimension, "Measures") {
				continue
			}
			alias := strings.TrimSpace(ref.Hierarchy)
			if alias == "" {
				alias = strings.TrimSpace(ref.Level)
			}
			if alias == "" {
				alias = strings.TrimSpace(ref.Member)
			}
			if alias == "" {
				continue
			}
			return makeMeasureRenderMember(alias, aliasToName[alias])
		}
	}
	if len(aliases) > 0 {
		alias := aliases[0]
		return makeMeasureRenderMember(alias, aliasToName[alias])
	}
	return makeMeasureRenderMember("__PivotExists", "__PivotExists")
}
