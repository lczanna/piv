package execute

import (
	"sort"
	"strconv"
	"strings"

	"piv/internal/mdx"
)

const tupleNilSentinel = "\x00"

type dimDef struct {
	Dimension string
	Level     string
	Alias     string
}

func tupleHasAll(parts []string) bool {
	for _, part := range parts {
		if part == tupleNilSentinel {
			return true
		}
	}
	return false
}

func encodeTuple(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, part := range parts {
		b.WriteString(strconv.Itoa(len(part)))
		b.WriteByte(':')
		b.WriteString(part)
		b.WriteByte('|')
	}
	return b.String()
}

func memberSortCompare(left string, right string) int {
	if left == tupleNilSentinel {
		if right == tupleNilSentinel {
			return 0
		}
		return -1
	}
	if right == tupleNilSentinel {
		return 1
	}
	if left == "" {
		if right == "" {
			return 0
		}
		return -1
	}
	if right == "" {
		return 1
	}

	lf, lerr := strconv.ParseFloat(left, 64)
	rf, rerr := strconv.ParseFloat(right, 64)
	if lerr == nil && rerr == nil {
		switch {
		case lf < rf:
			return -1
		case lf > rf:
			return 1
		default:
			return 0
		}
	}
	if lerr == nil && rerr != nil {
		return -1
	}
	if lerr != nil && rerr == nil {
		return 1
	}
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	default:
		return 0
	}
}

func sortDimTuples(keys [][]string) {
	sort.SliceStable(keys, func(i int, j int) bool {
		li := keys[i]
		lj := keys[j]
		limit := len(li)
		if len(lj) < limit {
			limit = len(lj)
		}
		for idx := 0; idx < limit; idx++ {
			cmp := memberSortCompare(li[idx], lj[idx])
			if cmp == 0 {
				continue
			}
			return cmp < 0
		}
		return len(li) < len(lj)
	})
}

func orderedSortedUnique(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || value == tupleNilSentinel {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.SliceStable(out, func(i int, j int) bool {
		return memberSortCompare(out[i], out[j]) < 0
	})
	return out
}

func distinctKeys(rows []map[string]string, aliases []string, sortFallback bool) [][]string {
	if len(aliases) == 0 {
		return [][]string{{}}
	}
	out := [][]string{}
	seen := map[string]struct{}{}
	for _, row := range rows {
		key := make([]string, len(aliases))
		for i, alias := range aliases {
			value := row[alias]
			if value == "" {
				value = tupleNilSentinel
			}
			key[i] = value
		}
		encoded := encodeTuple(key)
		if _, ok := seen[encoded]; ok {
			continue
		}
		seen[encoded] = struct{}{}
		out = append(out, key)
	}
	if sortFallback {
		sortDimTuples(out)
	}
	return out
}

func noneSuffix(length int) []string {
	if length <= 0 {
		return []string{}
	}
	out := make([]string, length)
	for i := range out {
		out[i] = tupleNilSentinel
	}
	return out
}

func buildDrilldownRowTuples(
	rowKeys [][]string,
	dimDefs []dimDef,
	drilldowns []mdx.DrillDownMember,
	keepTargetDepthForExclusions bool,
) [][]string {
	dimCount := len(dimDefs)
	if dimCount == 0 {
		return [][]string{{}}
	}

	excludedByDim := map[int]map[string]struct{}{}
	excludedMaxDepthByDim := map[int]int{}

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
		if prev, ok := excludedMaxDepthByDim[parentIdx]; !ok || keepDepth > prev {
			excludedMaxDepthByDim[parentIdx] = keepDepth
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
			set := excludedByDim[parentIdx]
			if set == nil {
				set = map[string]struct{}{}
				excludedByDim[parentIdx] = set
			}
			set[excluded.Member] = struct{}{}
		}
	}

	allTuple := noneSuffix(dimCount)
	out := [][]string{allTuple}
	seen := map[string]struct{}{encodeTuple(allTuple): {}}
	suffixes := make([][]string, dimCount+1)
	for i := 0; i <= dimCount; i++ {
		suffixes[i] = noneSuffix(i)
	}

	for _, rowKey := range rowKeys {
		if len(rowKey) < dimCount {
			continue
		}
		for depth := 1; depth <= dimCount; depth++ {
			skip := false
			for dimIdx, excludedValues := range excludedByDim {
				maxKeepDepth := dimIdx + 1
				if v, ok := excludedMaxDepthByDim[dimIdx]; ok {
					maxKeepDepth = v
				}
				if depth <= maxKeepDepth {
					continue
				}
				if _, ok := excludedValues[rowKey[dimIdx]]; ok {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
			item := make([]string, 0, dimCount)
			item = append(item, rowKey[:depth]...)
			item = append(item, suffixes[dimCount-depth]...)
			key := encodeTuple(item)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, item)
		}
	}
	return out
}

func buildColumnDrillTuples(
	baseKeys [][]string,
	colDims []dimDef,
	colDrilldowns []mdx.DrillDownMember,
	colDrilldownlevels []mdx.DrillDownLevel,
) [][]string {
	if len(baseKeys) == 0 {
		return baseKeys
	}

	if len(colDims) > 2 && (len(colDrilldowns) > 0 || len(colDrilldownlevels) > 0) {
		return buildDrilldownRowTuples(baseKeys, colDims, colDrilldowns, false)
	}
	if len(colDims) != 2 || (len(colDrilldowns) == 0 && len(colDrilldownlevels) == 0) {
		return baseKeys
	}

	parentDim := colDims[0].Dimension
	parentLevel := colDims[0].Level
	targetDim := colDims[1].Dimension
	targetLevel := colDims[1].Level

	excludedParents := map[string]struct{}{}
	hasTargetedDrilldown := false
	for _, drilldown := range colDrilldowns {
		target := drilldown.TargetHierarchy
		if target == nil {
			continue
		}
		drilldownLevel := strings.TrimSpace(target.Level)
		if drilldownLevel == "" {
			drilldownLevel = strings.TrimSpace(target.Hierarchy)
		}
		if target.Dimension != targetDim || drilldownLevel != targetLevel {
			continue
		}
		hasTargetedDrilldown = true
		for _, excluded := range drilldown.ExcludeMembers {
			excludedLevel := strings.TrimSpace(excluded.Level)
			if excludedLevel == "" {
				excludedLevel = strings.TrimSpace(excluded.Hierarchy)
			}
			if excluded.Dimension == parentDim && excludedLevel == parentLevel && excluded.HasMemberKey {
				excludedParents[excluded.Member] = struct{}{}
			}
		}
	}

	includeAllParentChildren := len(colDrilldownlevels) > 0 && len(colDrilldowns) == 0

	parentSeen := map[string]struct{}{}
	parentValues := []string{}
	childSetsByParent := map[string]map[string]struct{}{}
	allChildSeen := map[string]struct{}{}
	allChildValues := []string{}

	for _, key := range baseKeys {
		if len(key) < 2 {
			continue
		}
		parentRaw := key[0]
		childRaw := key[1]
		if parentRaw == tupleNilSentinel || parentRaw == "" {
			continue
		}
		parent := parentRaw
		if _, ok := parentSeen[parent]; !ok {
			parentSeen[parent] = struct{}{}
			parentValues = append(parentValues, parent)
			childSetsByParent[parent] = map[string]struct{}{}
		}
		if childRaw == tupleNilSentinel || childRaw == "" {
			continue
		}
		child := childRaw
		childSet := childSetsByParent[parent]
		if _, ok := childSet[child]; !ok {
			childSet[child] = struct{}{}
		}
		if _, ok := allChildSeen[child]; !ok {
			allChildSeen[child] = struct{}{}
			allChildValues = append(allChildValues, child)
		}
	}

	sort.SliceStable(parentValues, func(i int, j int) bool {
		return memberSortCompare(parentValues[i], parentValues[j]) < 0
	})

	childrenByParent := map[string][]string{}
	for parent, childrenSet := range childSetsByParent {
		children := make([]string, 0, len(childrenSet))
		for child := range childrenSet {
			children = append(children, child)
		}
		sort.SliceStable(children, func(i int, j int) bool {
			return memberSortCompare(children[i], children[j]) < 0
		})
		childrenByParent[parent] = children
	}
	sort.SliceStable(allChildValues, func(i int, j int) bool {
		return memberSortCompare(allChildValues[i], allChildValues[j]) < 0
	})

	out := [][]string{}
	seen := map[string]struct{}{}
	appendTuple := func(parent, child string) {
		item := []string{parent, child}
		encoded := encodeTuple(item)
		if _, ok := seen[encoded]; ok {
			return
		}
		seen[encoded] = struct{}{}
		out = append(out, item)
	}

	appendTuple(tupleNilSentinel, tupleNilSentinel)
	if includeAllParentChildren {
		for _, child := range allChildValues {
			appendTuple(tupleNilSentinel, child)
		}
	}

	for _, parent := range parentValues {
		children := childrenByParent[parent]
		emitParentSubtotal := len(excludedParents) > 0 || len(children) != 1
		if emitParentSubtotal {
			appendTuple(parent, tupleNilSentinel)
		}
		if hasTargetedDrilldown {
			if _, excluded := excludedParents[parent]; excluded {
				continue
			}
		}
		for _, child := range children {
			appendTuple(parent, child)
		}
	}
	return out
}
