package execute

import (
	"strconv"
	"strings"
	"sync"

	"piv/internal/datalimit"
)

var compactMemberNames = &memberSurrogateRegistry{
	forward: map[string]map[string]string{},
	reverse: map[string]map[string]string{},
	next:    map[string]uint64{},
}

type memberSurrogateRegistry struct {
	mu      sync.Mutex
	forward map[string]map[string]string
	reverse map[string]map[string]string
	next    map[string]uint64
}

type memberUniqueNameItem struct {
	dimIdx    int
	value     string
	hierarchy string
	original  string
}

type directMemberUNameCompactor struct {
	byDimValue []map[string]string
}

func compactMemberUniqueNamesEnabled() bool {
	return envBool("PIV_XMLA_COMPACT_MEMBER_UNAMES", false)
}

func compactMemberUniqueNamesAutoEnabled() bool {
	return envBool("PIV_XMLA_COMPACT_MEMBER_UNAMES_AUTO", false)
}

func rewriteCompactMemberUniqueNames(sessionID string, statement string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || strings.TrimSpace(statement) == "" {
		return statement
	}
	if !compactMemberUniqueNamesEnabled() && !compactMemberNames.hasSession(sessionID) {
		return statement
	}
	return compactMemberNames.rewrite(sessionID, statement)
}

func newDirectMemberUNameCompactor(sessionID string, dims []dimDef, entries []directAxisEntry) *directMemberUNameCompactor {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || len(dims) < 2 || len(entries) == 0 {
		return nil
	}
	if !compactMemberUniqueNamesEnabled() {
		if !compactMemberUniqueNamesAutoEnabled() {
			return nil
		}
		minRows := envInt("PIV_XMLA_COMPACT_MEMBER_UNAMES_AUTO_MIN_ROWS", 65536, 1)
		if len(entries) < minRows {
			return nil
		}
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

	items := make([]memberUniqueNameItem, 0)
	seen := map[string]struct{}{}
	for _, entry := range entries {
		for dimIdx := 0; dimIdx < compactDimCount && dimIdx < len(entry.key); dimIdx++ {
			value := entry.key[dimIdx]
			if counts[dimIdx][value] <= 1 {
				continue
			}
			member := makeDimensionRenderMember(dims[dimIdx], value, 0)
			if !canCompactMemberUniqueName(member) {
				continue
			}
			if _, ok := seen[member.UName]; ok {
				continue
			}
			seen[member.UName] = struct{}{}
			items = append(items, memberUniqueNameItem{
				dimIdx:    dimIdx,
				value:     value,
				hierarchy: member.Hierarchy,
				original:  member.UName,
			})
		}
	}
	if len(items) == 0 {
		return nil
	}

	byOriginal := compactMemberNames.compactMany(sessionID, items)
	byDimValue := make([]map[string]string, len(dims))
	for _, item := range items {
		compact := byOriginal[item.original]
		if compact == "" {
			continue
		}
		if byDimValue[item.dimIdx] == nil {
			byDimValue[item.dimIdx] = map[string]string{}
		}
		byDimValue[item.dimIdx][item.value] = compact
	}
	return &directMemberUNameCompactor{byDimValue: byDimValue}
}

func (c *directMemberUNameCompactor) compact(dimIdx int, value string, member axisRenderMember) axisRenderMember {
	if c == nil || dimIdx < 0 || dimIdx >= len(c.byDimValue) {
		return member
	}
	if compact := c.byDimValue[dimIdx][value]; compact != "" {
		member.UName = compact
	}
	return member
}

func compactLayoutMemberUniqueNames(layout axisRenderLayout, sessionID string) axisRenderLayout {
	if !compactMemberUniqueNamesEnabled() || strings.TrimSpace(sessionID) == "" {
		return layout
	}
	compactMemberNames.mu.Lock()
	defer compactMemberNames.mu.Unlock()

	sessionID = strings.TrimSpace(sessionID)
	byOriginal := compactMemberNames.forward[sessionID]
	if byOriginal == nil {
		byOriginal = map[string]string{}
		compactMemberNames.forward[sessionID] = byOriginal
	}
	byCompact := compactMemberNames.reverse[sessionID]
	if byCompact == nil {
		byCompact = map[string]string{}
		compactMemberNames.reverse[sessionID] = byCompact
	}
	compact := func(member axisRenderMember) axisRenderMember {
		if !canCompactMemberUniqueName(member) {
			return member
		}
		original := strings.TrimSpace(member.UName)
		if original == "" {
			return member
		}
		if existing := byOriginal[original]; existing != "" {
			member.UName = existing
			return member
		}
		compactMemberNames.next[sessionID]++
		token := "$" + strconv.FormatUint(compactMemberNames.next[sessionID], 36)
		value := strings.TrimSpace(member.Hierarchy) + ".&[" + token + "]"
		byOriginal[original] = value
		byCompact[value] = original
		member.UName = value
		return member
	}
	layout.Axis0Tuples = compactTupleSliceMemberUniqueNamesWith(layout.Axis0Tuples, compact)
	layout.Axis1Tuples = compactTupleSliceMemberUniqueNamesWith(layout.Axis1Tuples, compact)
	layout.SlicerMembers = compactMemberSliceUniqueNamesWith(layout.SlicerMembers, compact)
	return layout
}

func compactTupleSliceMemberUniqueNames(tuples []axisRenderTuple, sessionID string) []axisRenderTuple {
	if len(tuples) == 0 {
		return tuples
	}
	out := append([]axisRenderTuple(nil), tuples...)
	for idx := range out {
		out[idx].Members = compactMemberSliceUniqueNames(out[idx].Members, sessionID)
	}
	return out
}

func compactTupleSliceMemberUniqueNamesWith(tuples []axisRenderTuple, compact func(axisRenderMember) axisRenderMember) []axisRenderTuple {
	if len(tuples) == 0 {
		return tuples
	}
	out := append([]axisRenderTuple(nil), tuples...)
	for idx := range out {
		out[idx].Members = compactMemberSliceUniqueNamesWith(out[idx].Members, compact)
	}
	return out
}

func compactMemberSliceUniqueNames(members []axisRenderMember, sessionID string) []axisRenderMember {
	if len(members) == 0 {
		return members
	}
	out := append([]axisRenderMember(nil), members...)
	for idx := range out {
		if !canCompactMemberUniqueName(out[idx]) {
			continue
		}
		out[idx].UName = compactMemberNames.compact(sessionID, out[idx].Hierarchy, out[idx].UName)
	}
	return out
}

func compactMemberSliceUniqueNamesWith(members []axisRenderMember, compact func(axisRenderMember) axisRenderMember) []axisRenderMember {
	if len(members) == 0 {
		return members
	}
	out := append([]axisRenderMember(nil), members...)
	for idx := range out {
		out[idx] = compact(out[idx])
	}
	return out
}

func canCompactMemberUniqueName(member axisRenderMember) bool {
	if member.IsMeasure || strings.EqualFold(strings.TrimSpace(member.Hierarchy), "[Measures]") {
		return false
	}
	if datalimit.IsDataLimitRef("", member.Hierarchy, member.LName) {
		return false
	}
	if member.LNum <= 0 {
		return false
	}
	uName := strings.TrimSpace(member.UName)
	return uName != "" && strings.Contains(uName, ".&[")
}

func (r *memberSurrogateRegistry) compact(sessionID string, hierarchy string, original string) string {
	sessionID = strings.TrimSpace(sessionID)
	original = strings.TrimSpace(original)
	hierarchy = strings.TrimSpace(hierarchy)
	if sessionID == "" || original == "" || hierarchy == "" {
		return original
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	byOriginal := r.forward[sessionID]
	if byOriginal == nil {
		byOriginal = map[string]string{}
		r.forward[sessionID] = byOriginal
	}
	if compact := byOriginal[original]; compact != "" {
		return compact
	}
	r.next[sessionID]++
	token := "$" + strconv.FormatUint(r.next[sessionID], 36)
	compact := hierarchy + ".&[" + token + "]"
	byOriginal[original] = compact
	byCompact := r.reverse[sessionID]
	if byCompact == nil {
		byCompact = map[string]string{}
		r.reverse[sessionID] = byCompact
	}
	byCompact[compact] = original
	return compact
}

func (r *memberSurrogateRegistry) compactMany(sessionID string, items []memberUniqueNameItem) map[string]string {
	sessionID = strings.TrimSpace(sessionID)
	out := make(map[string]string, len(items))
	if sessionID == "" || len(items) == 0 {
		return out
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	byOriginal := r.forward[sessionID]
	if byOriginal == nil {
		byOriginal = map[string]string{}
		r.forward[sessionID] = byOriginal
	}
	byCompact := r.reverse[sessionID]
	if byCompact == nil {
		byCompact = map[string]string{}
		r.reverse[sessionID] = byCompact
	}
	for _, item := range items {
		original := strings.TrimSpace(item.original)
		hierarchy := strings.TrimSpace(item.hierarchy)
		if original == "" || hierarchy == "" {
			continue
		}
		if compact := byOriginal[original]; compact != "" {
			out[original] = compact
			continue
		}
		r.next[sessionID]++
		token := "$" + strconv.FormatUint(r.next[sessionID], 36)
		compact := hierarchy + ".&[" + token + "]"
		byOriginal[original] = compact
		byCompact[compact] = original
		out[original] = compact
	}
	return out
}

func (r *memberSurrogateRegistry) hasSession(sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reverse[strings.TrimSpace(sessionID)]) > 0
}

func (r *memberSurrogateRegistry) rewrite(sessionID string, statement string) string {
	r.mu.Lock()
	byCompact := r.reverse[strings.TrimSpace(sessionID)]
	if len(byCompact) == 0 {
		r.mu.Unlock()
		return statement
	}
	pairs := make([]string, 0, len(byCompact)*2)
	for compact, original := range byCompact {
		pairs = append(pairs, compact, original)
	}
	r.mu.Unlock()
	replacer := strings.NewReplacer(pairs...)
	return replacer.Replace(statement)
}
