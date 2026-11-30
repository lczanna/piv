// MDX axis expression analysis: drilldown collection, cross-join
// linearization, and hierarchy name resolution for layout planning.
package execute

import (
	"strings"

	"piv/internal/mdx"
	"piv/internal/sql"
)

func zipDimDefs(levels []sql.DimensionLevel, aliases []string) []dimDef {
	out := make([]dimDef, 0, len(levels))
	for i, level := range levels {
		alias := ""
		if i < len(aliases) {
			alias = strings.TrimSpace(aliases[i])
		}
		if alias == "" {
			alias = strings.ReplaceAll(level.Dimension+"_"+level.Level, " ", "_")
		}
		out = append(out, dimDef{
			Dimension: strings.TrimSpace(level.Dimension),
			Level:     strings.TrimSpace(level.Level),
			Alias:     alias,
		})
	}
	return out
}

func dimAliases(dims []dimDef) []string {
	out := make([]string, 0, len(dims))
	for _, dim := range dims {
		out = append(out, dim.Alias)
	}
	return out
}

func axisExpressionValue(axis *mdx.AxisExpression) any {
	if axis == nil {
		return nil
	}
	return axis.Expression
}

func queryRawColumns(query *mdx.MdxQuery) string {
	if query == nil {
		return ""
	}
	return query.RawColumnsExpr
}

func hasMeasureSlicer(query *mdx.MdxQuery) bool {
	if query == nil {
		return false
	}
	for _, ref := range query.Slicer {
		if strings.EqualFold(strings.TrimSpace(ref.Dimension), "Measures") {
			return true
		}
	}
	return false
}

func measureAliasesAndNames(plan LayoutPlan) ([]string, []string) {
	aliases := append([]string{}, plan.MeasureAliases...)
	names := make([]string, 0, len(aliases))
	for i, alias := range aliases {
		name := ""
		if i < len(plan.MeasureCaptions) {
			name = strings.TrimSpace(plan.MeasureCaptions[i])
		}
		if name == "" {
			name = alias
		}
		names = append(names, name)
	}
	return aliases, names
}

func mapMeasureNames(aliases []string, names []string) map[string]string {
	out := map[string]string{}
	for i, alias := range aliases {
		name := alias
		if i < len(names) && strings.TrimSpace(names[i]) != "" {
			name = names[i]
		}
		out[alias] = name
	}
	return out
}

func collectDrilldowns(expr any) []mdx.DrillDownMember {
	out := []mdx.DrillDownMember{}
	var walk func(any)
	walk = func(node any) {
		switch v := node.(type) {
		case mdx.DrillDownMember:
			out = append(out, v)
			walk(v.BaseSet)
			walk(v.ExpandSet)
		case *mdx.DrillDownMember:
			if v == nil {
				return
			}
			out = append(out, *v)
			walk(v.BaseSet)
			walk(v.ExpandSet)
		case mdx.DrillDownLevel:
			walk(v.BaseSet)
		case *mdx.DrillDownLevel:
			if v != nil {
				walk(v.BaseSet)
			}
		case mdx.Hierarchize:
			walk(v.InnerSet)
		case *mdx.Hierarchize:
			if v != nil {
				walk(v.InnerSet)
			}
		case mdx.SetExpression:
			for _, item := range v.Items {
				walk(item)
			}
		case *mdx.SetExpression:
			if v == nil {
				return
			}
			for _, item := range v.Items {
				walk(item)
			}
		case mdx.CrossJoin:
			for _, set := range v.Sets {
				walk(set)
			}
		case *mdx.CrossJoin:
			if v == nil {
				return
			}
			for _, set := range v.Sets {
				walk(set)
			}
		}
	}
	walk(expr)
	return out
}

func collectDrilldownLevels(expr any) []mdx.DrillDownLevel {
	out := []mdx.DrillDownLevel{}
	var walk func(any)
	walk = func(node any) {
		switch v := node.(type) {
		case mdx.DrillDownLevel:
			out = append(out, v)
			walk(v.BaseSet)
		case *mdx.DrillDownLevel:
			if v == nil {
				return
			}
			out = append(out, *v)
			walk(v.BaseSet)
		case mdx.DrillDownMember:
			walk(v.BaseSet)
			walk(v.ExpandSet)
		case *mdx.DrillDownMember:
			if v == nil {
				return
			}
			walk(v.BaseSet)
			walk(v.ExpandSet)
		case mdx.Hierarchize:
			walk(v.InnerSet)
		case *mdx.Hierarchize:
			if v != nil {
				walk(v.InnerSet)
			}
		case mdx.SetExpression:
			for _, item := range v.Items {
				walk(item)
			}
		case *mdx.SetExpression:
			if v == nil {
				return
			}
			for _, item := range v.Items {
				walk(item)
			}
		case mdx.CrossJoin:
			for _, set := range v.Sets {
				walk(set)
			}
		case *mdx.CrossJoin:
			if v == nil {
				return
			}
			for _, set := range v.Sets {
				walk(set)
			}
		}
	}
	walk(expr)
	return out
}

func axisHierarchyNames(plan simpleAxisPlan, axis *mdx.AxisExpression) []string {
	if len(plan.Dims) == 0 {
		if plan.HasMeasures {
			return []string{"[Measures]"}
		}
		return nil
	}
	if !plan.HasMeasures {
		out := make([]string, 0, len(plan.Dims))
		for _, dim := range plan.Dims {
			out = append(out, hierarchyUniqueName(dim.Dimension, dim.Level))
		}
		return out
	}
	sets := linearizeCrossJoinSets(axisExpressionValue(axis))
	if len(sets) == 0 {
		sets = []any{axisExpressionValue(axis)}
	}
	out := []string{}
	dimIdx := 0
	for _, setExpr := range sets {
		if axisSetHasMeasures(setExpr) {
			out = append(out, "[Measures]")
			continue
		}
		dimCount := countNonMeasureHints(setExpr)
		if dimCount < 1 {
			dimCount = 1
		}
		for i := 0; i < dimCount && dimIdx < len(plan.Dims); i++ {
			dim := plan.Dims[dimIdx]
			out = append(out, hierarchyUniqueName(dim.Dimension, dim.Level))
			dimIdx++
		}
	}
	for dimIdx < len(plan.Dims) {
		dim := plan.Dims[dimIdx]
		out = append(out, hierarchyUniqueName(dim.Dimension, dim.Level))
		dimIdx++
	}
	if !containsString(out, "[Measures]") {
		out = append(out, "[Measures]")
	}
	return out
}

func containsString(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func linearizeCrossJoinSets(expr any) []any {
	switch v := expr.(type) {
	case mdx.CrossJoin:
		out := []any{}
		for _, setExpr := range v.Sets {
			out = append(out, linearizeCrossJoinSets(setExpr)...)
		}
		return out
	case *mdx.CrossJoin:
		if v == nil {
			return nil
		}
		out := []any{}
		for _, setExpr := range v.Sets {
			out = append(out, linearizeCrossJoinSets(setExpr)...)
		}
		return out
	default:
		return []any{expr}
	}
}

func countNonMeasureHints(expr any) int {
	seen := map[string]struct{}{}
	refKey := func(ref mdx.MemberRef) string {
		dim := strings.TrimSpace(ref.Dimension)
		if dim == "" {
			dim = strings.TrimSpace(ref.Hierarchy)
		}
		level := strings.TrimSpace(ref.Level)
		if level == "" || isAllLevelName(level) {
			level = strings.TrimSpace(ref.Hierarchy)
		}
		if level == "" {
			level = "(unknown)"
		}
		return dim + "\x1f" + level
	}
	var walk func(any)
	walk = func(node any) {
		switch v := node.(type) {
		case mdx.MemberRef:
			if strings.EqualFold(v.Dimension, "Measures") {
				return
			}
			key := refKey(v)
			if strings.HasPrefix(key, "\x1f") {
				return
			}
			seen[key] = struct{}{}
		case *mdx.MemberRef:
			if v != nil {
				walk(*v)
			}
		case mdx.MembersFunction:
			walk(v.MemberRef)
		case *mdx.MembersFunction:
			if v != nil {
				walk(v.MemberRef)
			}
		case mdx.ChildrenFunction:
			walk(v.MemberRef)
		case *mdx.ChildrenFunction:
			if v != nil {
				walk(v.MemberRef)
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
		case *mdx.DrillDownMember:
			if v != nil {
				walk(v.BaseSet)
			}
		case mdx.DrillDownLevel:
			walk(v.BaseSet)
		case *mdx.DrillDownLevel:
			if v != nil {
				walk(v.BaseSet)
			}
		case mdx.CrossJoin:
			for _, setExpr := range v.Sets {
				walk(setExpr)
			}
		case *mdx.CrossJoin:
			if v != nil {
				for _, setExpr := range v.Sets {
					walk(setExpr)
				}
			}
		}
	}
	walk(expr)
	return len(seen)
}

func isAllLevelName(level string) bool {
	level = strings.TrimSpace(level)
	return strings.EqualFold(level, "All") || strings.EqualFold(level, "(All)")
}

func axisSetHasMeasures(expr any) bool {
	switch v := expr.(type) {
	case mdx.MeasureRef, *mdx.MeasureRef:
		return true
	case mdx.MemberRef:
		return strings.EqualFold(strings.TrimSpace(v.Dimension), "Measures")
	case *mdx.MemberRef:
		return v != nil && strings.EqualFold(strings.TrimSpace(v.Dimension), "Measures")
	case mdx.MembersFunction:
		return strings.EqualFold(strings.TrimSpace(v.MemberRef.Dimension), "Measures")
	case *mdx.MembersFunction:
		return v != nil && strings.EqualFold(strings.TrimSpace(v.MemberRef.Dimension), "Measures")
	case mdx.ChildrenFunction:
		return strings.EqualFold(strings.TrimSpace(v.MemberRef.Dimension), "Measures")
	case *mdx.ChildrenFunction:
		return v != nil && strings.EqualFold(strings.TrimSpace(v.MemberRef.Dimension), "Measures")
	case mdx.SetExpression:
		for _, item := range v.Items {
			if axisSetHasMeasures(item) {
				return true
			}
		}
	case *mdx.SetExpression:
		if v != nil {
			for _, item := range v.Items {
				if axisSetHasMeasures(item) {
					return true
				}
			}
		}
	case mdx.CrossJoin:
		for _, setExpr := range v.Sets {
			if axisSetHasMeasures(setExpr) {
				return true
			}
		}
	case *mdx.CrossJoin:
		if v != nil {
			for _, setExpr := range v.Sets {
				if axisSetHasMeasures(setExpr) {
					return true
				}
			}
		}
	case mdx.Hierarchize:
		return axisSetHasMeasures(v.InnerSet)
	case *mdx.Hierarchize:
		if v != nil {
			return axisSetHasMeasures(v.InnerSet)
		}
	case mdx.DrillDownMember:
		return axisSetHasMeasures(v.BaseSet) || axisSetHasMeasures(v.ExpandSet)
	case *mdx.DrillDownMember:
		if v != nil {
			return axisSetHasMeasures(v.BaseSet) || axisSetHasMeasures(v.ExpandSet)
		}
	case mdx.DrillDownLevel:
		return axisSetHasMeasures(v.BaseSet)
	case *mdx.DrillDownLevel:
		if v != nil {
			return axisSetHasMeasures(v.BaseSet)
		}
	}
	return false
}
