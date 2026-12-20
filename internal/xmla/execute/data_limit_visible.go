// Data Limit visible-window application on rendered axes: capping tuples,
// Others row captions, the Data Limit slicer member, and default slicer
// composition.
package execute

import (
	"strconv"
	"strings"

	"piv/internal/datalimit"
	"piv/internal/mdx"
	"piv/internal/model"
)

func applyVisibleAxisLimit(axis0Tuples []axisRenderTuple, axis1Tuples []axisRenderTuple, query *mdx.MdxQuery, renderOpts renderOptions) ([]axisRenderTuple, []axisRenderTuple, visibleAxisLimit) {
	limit, active := dataLimitActiveLimit(query, renderOpts)
	if !active {
		return axis0Tuples, axis1Tuples, visibleAxisLimit{}
	}
	if len(axis1Tuples) > limit {
		capped, appliedLimit := capVisibleAxisTuples(axis1Tuples, limit)
		appliedLimit.axis = visibleAxisLimitAxis1
		return axis0Tuples, capped, appliedLimit
	}
	if len(axis1Tuples) == 0 && len(axis0Tuples) > limit && axisTuplesHaveNonMeasureMembers(axis0Tuples) {
		capped, appliedLimit := capVisibleAxisTuples(axis0Tuples, limit)
		appliedLimit.axis = visibleAxisLimitAxis0
		return capped, axis1Tuples, appliedLimit
	}
	return axis0Tuples, axis1Tuples, visibleAxisLimit{}
}

func capVisibleAxisTuples(tuples []axisRenderTuple, limit int) ([]axisRenderTuple, visibleAxisLimit) {
	if limit <= 0 || len(tuples) <= limit {
		return tuples, visibleAxisLimit{}
	}
	visibleCount := limit - 1
	if visibleCount < 0 {
		visibleCount = 0
	}
	hiddenCount := len(tuples) - visibleCount
	caption := dataLimitOthersCaption(hiddenCount)
	capped := make([]axisRenderTuple, 0, visibleCount+1)
	capped = append(capped, tuples[:visibleCount]...)
	capped = append(capped, makeDataLimitOthersTuple(tuples, visibleCount, caption))
	return capped, visibleAxisLimit{
		visibleCount: visibleCount,
		hiddenCount:  hiddenCount,
	}
}

func dataLimitOthersCaption(hiddenCount int) string {
	return othersCaption(hiddenCount, "")
}

func othersCaption(count int, qualifier string) string {
	unit := "items"
	if count == 1 {
		unit = "item"
	}
	n := strconv.Itoa(count)
	for i := len(n) - 3; i > 0; i -= 3 {
		n = n[:i] + "," + n[i:]
	}
	return "Others (" + qualifier + n + " more " + unit + ")"
}

// dataLimitOthersCaptionApprox is used when the hidden count derives from an
// approximate cardinality estimate rather than a real scan, so the label does
// not present an estimate as an exact number.
func dataLimitOthersCaptionApprox(hiddenCount int) string {
	return othersCaption(hiddenCount, "about ")
}

func makeDataLimitOthersTuple(tuples []axisRenderTuple, hiddenStart int, caption string) axisRenderTuple {
	if len(tuples) == 0 {
		return axisRenderTuple{}
	}
	baseIdx := hiddenStart
	if baseIdx < 0 {
		baseIdx = 0
	}
	if baseIdx >= len(tuples) {
		baseIdx = len(tuples) - 1
	}
	base := tuples[baseIdx]
	out := axisRenderTuple{
		Members:      append([]axisRenderMember{}, base.Members...),
		DimValues:    append([]string{}, base.DimValues...),
		MeasureAlias: base.MeasureAlias,
	}
	memberIdx, dimIdx := dataLimitBaseMemberIndex(out)
	if memberIdx < 0 {
		return out
	}
	member := out.Members[memberIdx]
	hierarchy := strings.TrimSpace(member.Hierarchy)
	if hierarchy == "" {
		hierarchy = datalimit.HierarchyUniqueName()
	}
	member.Caption = caption
	member.UName = hierarchy + ".&[" + MemberLiteral(caption) + "]"
	member.DisplayInfo = 0
	out.Members[memberIdx] = member
	if dimIdx >= 0 {
		for len(out.DimValues) <= dimIdx {
			out.DimValues = append(out.DimValues, "")
		}
		out.DimValues[dimIdx] = caption
	}
	return out
}

func dataLimitBaseMemberIndex(tuple axisRenderTuple) (int, int) {
	memberIdx := -1
	dimIdx := -1
	currentDimIdx := -1
	lastMemberIdx := -1
	lastDimIdx := -1
	for idx, member := range tuple.Members {
		if member.IsMeasure || strings.EqualFold(member.Hierarchy, "[Measures]") {
			continue
		}
		currentDimIdx++
		lastMemberIdx = idx
		lastDimIdx = currentDimIdx
		if currentDimIdx < len(tuple.DimValues) {
			value := tuple.DimValues[currentDimIdx]
			if value != "" && value != tupleNilSentinel {
				memberIdx = idx
				dimIdx = currentDimIdx
			}
		}
	}
	if memberIdx < 0 {
		return lastMemberIdx, lastDimIdx
	}
	return memberIdx, dimIdx
}

func dataLimitFullSelected(query *mdx.MdxQuery) bool {
	if query == nil {
		return false
	}
	for _, ref := range query.Slicer {
		if datalimit.IsDataLimitRef(ref.Dimension, ref.Hierarchy, ref.Level) &&
			!datalimit.IsHierarchyAllMember(ref.Member) &&
			datalimit.IsFullMember(ref.Member) {
			return true
		}
	}
	return false
}

// dataLimitActiveLimitForAxis is dataLimitActiveLimit for one axis: in a
// cross-axis layout the column axis uses the optional smaller default window
// when Data Limit is on its default page. Excel sends every single-axis
// pivot ON COLUMNS whether it displays the field as rows or columns, so
// Axis0 only means "columns" when a row axis is also present; single-axis
// queries always use the row limit. Explicit selections keep their own limit.
func dataLimitActiveLimitForAxis(query *mdx.MdxQuery, renderOpts renderOptions, axis visibleAxisLimitKind, crossAxis bool) (int, bool) {
	limit, active := dataLimitActiveLimit(query, renderOpts)
	if !active || !crossAxis || axis != visibleAxisLimitAxis0 || renderOpts.VisibleColumnLimit <= 0 || renderOpts.VisibleColumnLimit >= limit {
		return limit, active
	}
	if dataLimitExplicitSelection(query) {
		return limit, active
	}
	return renderOpts.VisibleColumnLimit, true
}

// dataLimitExplicitSelection reports whether the query picks a Data Limit
// leaf (Top N or Full data) rather than the default hierarchy All page.
func dataLimitExplicitSelection(query *mdx.MdxQuery) bool {
	if query == nil {
		return false
	}
	for _, ref := range query.Slicer {
		if !datalimit.IsDataLimitRef(ref.Dimension, ref.Hierarchy, ref.Level) {
			continue
		}
		if datalimit.IsHierarchyAllMember(ref.Member) {
			return false
		}
		if _, ok := datalimit.MemberLimit(ref.Member); ok {
			return true
		}
	}
	return false
}

func dataLimitActiveLimit(query *mdx.MdxQuery, renderOpts renderOptions) (int, bool) {
	if renderOpts.VisibleRowLimit <= 0 {
		return 0, false
	}
	limit := renderOpts.VisibleRowLimit
	if query != nil {
		for _, ref := range query.Slicer {
			if !datalimit.IsDataLimitRef(ref.Dimension, ref.Hierarchy, ref.Level) {
				continue
			}
			if datalimit.IsHierarchyAllMember(ref.Member) {
				return limit, true
			}
			selected, ok := datalimit.MemberLimit(ref.Member)
			if !ok {
				continue
			}
			if selected <= 0 {
				return 0, false
			}
			return selected, true
		}
	}
	return limit, true
}

func dataLimitSlicerMember(query *mdx.MdxQuery, renderOpts renderOptions) axisRenderMember {
	if renderOpts.VisibleRowLimit <= 0 {
		return axisRenderMember{}
	}
	hier := datalimit.HierarchyUniqueName()
	limit := renderOpts.VisibleRowLimit
	selectedAll := true
	if query != nil {
		for _, ref := range query.Slicer {
			if !datalimit.IsDataLimitRef(ref.Dimension, ref.Hierarchy, ref.Level) {
				continue
			}
			if datalimit.IsHierarchyAllMember(ref.Member) {
				selectedAll = true
				break
			}
			if selected, ok := datalimit.MemberLimit(ref.Member); ok {
				limit = selected
				selectedAll = false
				break
			}
		}
	}
	if selectedAll {
		return axisRenderMember{
			Hierarchy:   hier,
			UName:       datalimit.AllMemberUniqueName(),
			Caption:     datalimit.AllMemberCaption(),
			LName:       datalimit.AllLevelUniqueName(),
			LNum:        0,
			DisplayInfo: 0,
		}
	}
	if limit <= 0 {
		return axisRenderMember{
			Hierarchy:   hier,
			UName:       datalimit.FullMemberUniqueName(),
			Caption:     datalimit.FullMemberName,
			LName:       datalimit.LevelUniqueName(),
			LNum:        1,
			DisplayInfo: 0,
		}
	}
	caption := datalimit.LimitMemberName(limit)
	return axisRenderMember{
		Hierarchy:   hier,
		UName:       datalimit.LimitMemberUniqueName(limit),
		Caption:     caption,
		LName:       datalimit.LevelUniqueName(),
		LNum:        1,
		DisplayInfo: 0,
	}
}

func buildDefaultSlicerMembers(
	cube *model.CubeConfig,
	axis0Hierarchies []string,
	axis1Hierarchies []string,
	measuresOnAxis bool,
	rowMeasuresOnAxis bool,
	hasExplicitSlicer bool,
	measureExplicitlySliced bool,
	defaultMeasure axisRenderMember,
	dataLimitMember axisRenderMember,
) ([]axisRenderMember, []string) {
	used := map[string]struct{}{}
	for _, h := range axis0Hierarchies {
		used[h] = struct{}{}
	}
	for _, h := range axis1Hierarchies {
		used[h] = struct{}{}
	}

	members := []axisRenderMember{}
	hierarchies := []string{}
	includeDefaultMeasure := measureExplicitlySliced || !measuresOnAxis
	if includeDefaultMeasure && !isInternalPresenceMeasure(defaultMeasure) {
		members = append(members, defaultMeasure)
		hierarchies = append(hierarchies, "[Measures]")
	}
	if strings.TrimSpace(dataLimitMember.Hierarchy) != "" {
		if _, ok := used[dataLimitMember.Hierarchy]; ok {
			dataLimitMember = axisRenderMember{}
		}
	}
	if strings.TrimSpace(dataLimitMember.Hierarchy) != "" {
		members = append(members, dataLimitMember)
		hierarchies = append(hierarchies, dataLimitMember.Hierarchy)
	}
	if cube == nil {
		return members, hierarchies
	}
	for _, dim := range cube.Dimensions {
		if len(dim.Hierarchy) == 0 {
			hier := hierarchyUniqueName(dim.Name, "")
			if _, ok := used[hier]; ok {
				continue
			}
			members = append(members, axisRenderMember{
				Hierarchy:   hier,
				UName:       hier + ".[All]",
				Caption:     "All",
				LName:       hier + ".[(All)]",
				LNum:        0,
				DisplayInfo: 0,
			})
			hierarchies = append(hierarchies, hier)
			continue
		}
		for _, level := range dim.Hierarchy {
			hier := hierarchyUniqueName(dim.Name, level.Name)
			if _, ok := used[hier]; ok {
				continue
			}
			members = append(members, axisRenderMember{
				Hierarchy:   hier,
				UName:       hier + ".[All]",
				Caption:     "All",
				LName:       hier + ".[(All)]",
				LNum:        0,
				DisplayInfo: 0,
			})
			hierarchies = append(hierarchies, hier)
		}
	}
	return members, hierarchies
}

func isInternalPresenceMeasure(member axisRenderMember) bool {
	for _, value := range []string{member.UName, member.Caption, member.Hierarchy} {
		if strings.Contains(strings.ToLower(strings.TrimSpace(value)), "__pivotexists") {
			return true
		}
	}
	return false
}
