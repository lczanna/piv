package datalimit

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	DimensionName = "Data Limit"
	HierarchyName = "Data Limit"
	LevelName     = "Data Limit"

	AllMemberName = "All"

	// Kept for older call sites/tests; these now mean the default top-N member
	// and the uncapped member.
	LimitedMemberName = "Top 1000"
	FullMemberName    = "Full data"

	EnvVisibleRows     = "PIV_DATA_LIMIT_VISIBLE_ROWS"
	DefaultVisibleRows = 1000
)

type MemberChoice struct {
	Name  string
	Limit int
	All   bool
}

var LimitChoices = []int{1000, 2000, 5000, 10000}

func DimensionUniqueName() string {
	return "[" + DimensionName + "]"
}

func HierarchyUniqueName() string {
	return "[" + DimensionName + "].[" + HierarchyName + "]"
}

func AllLevelUniqueName() string {
	return HierarchyUniqueName() + ".[(All)]"
}

func LevelUniqueName() string {
	return HierarchyUniqueName() + ".[" + LevelName + "]"
}

func AllMemberUniqueName() string {
	return HierarchyUniqueName() + ".[All]"
}

// AllMemberCaption is the display caption for the hierarchy All member. The
// All member acts as the safe default preview cap, so Excel filter cells and
// dropdowns spell that out instead of implying the full data is shown.
func AllMemberCaption() string {
	return AllMemberCaptionFor(VisibleRowsFromEnv())
}

func AllMemberCaptionFor(limit int) string {
	if limit <= 0 {
		return AllMemberName
	}
	return fmt.Sprintf("Default (Top %d)", limit)
}

func LimitedMemberUniqueName() string {
	return LimitMemberUniqueName(DefaultVisibleRows)
}

func FullMemberUniqueName() string {
	return LimitMemberUniqueName(0)
}

func LimitMemberName(limit int) string {
	if limit <= 0 {
		return FullMemberName
	}
	return fmt.Sprintf("Top %d", limit)
}

func LimitMemberUniqueName(limit int) string {
	return HierarchyUniqueName() + ".&[" + LimitMemberName(limit) + "]"
}

func MemberChoices() []MemberChoice {
	choices := make([]MemberChoice, 0, len(LimitChoices)+1)
	for _, limit := range LimitChoices {
		choices = append(choices, MemberChoice{Name: LimitMemberName(limit), Limit: limit})
	}
	choices = append(choices, MemberChoice{Name: FullMemberName, All: true})
	return choices
}

func VisibleRowsFromEnv() int {
	raw := strings.TrimSpace(os.Getenv(EnvVisibleRows))
	if raw == "" {
		return DefaultVisibleRows
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 0 {
		return DefaultVisibleRows
	}
	return parsed
}

func IsDataLimitRef(dimension string, hierarchy string, level string) bool {
	return sameName(dimension, DimensionName) ||
		sameName(dimension, DimensionUniqueName()) ||
		sameName(hierarchy, HierarchyName) ||
		sameName(hierarchy, HierarchyUniqueName()) ||
		sameName(level, LevelName) ||
		sameName(level, LevelUniqueName()) ||
		sameName(level, AllLevelUniqueName())
}

func IsFullMember(member string) bool {
	if sameName(member, FullMemberName) ||
		sameName(member, FullMemberUniqueName()) {
		return true
	}
	limit, ok := MemberLimit(member)
	return ok && limit <= 0
}

func IsHierarchyAllMember(member string) bool {
	normalized := normalize(member)
	if normalized == "" {
		return false
	}
	if strings.Contains(normalized, ".") && !strings.HasPrefix(normalized, normalize(HierarchyUniqueName())+".") {
		return false
	}
	return hasCandidate(normalizedMemberCandidates(member), AllMemberName, AllMemberUniqueName(), AllMemberCaption())
}

func IsLimitedMember(member string) bool {
	if sameName(member, LimitedMemberName) ||
		sameName(member, LimitedMemberUniqueName()) {
		return true
	}
	limit, ok := MemberLimit(member)
	return ok && limit == DefaultVisibleRows
}

func MemberLimit(member string) (int, bool) {
	normalized := normalize(member)
	if normalized == "" {
		return 0, false
	}
	if strings.Contains(normalized, ".") && !strings.HasPrefix(normalized, normalize(HierarchyUniqueName())+".") {
		return 0, false
	}
	candidates := normalizedMemberCandidates(member)
	if len(candidates) == 0 {
		return 0, false
	}
	if hasCandidate(candidates, FullMemberName, LimitMemberUniqueName(0), FullMemberUniqueName()) {
		return 0, true
	}
	for _, limit := range LimitChoices {
		if hasCandidate(candidates, LimitMemberName(limit), strconv.Itoa(limit), LimitMemberUniqueName(limit)) {
			return limit, true
		}
	}
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate, "top ") {
			raw := strings.TrimSpace(strings.TrimPrefix(candidate, "top "))
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				return parsed, true
			}
		}
	}
	return 0, false
}

func normalizedMemberCandidates(member string) []string {
	normalized := normalize(member)
	if normalized == "" {
		return nil
	}
	out := []string{normalized}
	if idx := strings.LastIndex(normalized, ".&"); idx >= 0 && idx+2 < len(normalized) {
		out = append(out, strings.TrimSpace(normalized[idx+2:]))
	}
	if idx := strings.LastIndex(normalized, "."); idx >= 0 && idx+1 < len(normalized) {
		out = append(out, strings.TrimSpace(normalized[idx+1:]))
	}
	if strings.HasPrefix(normalized, "&") {
		out = append(out, strings.TrimPrefix(normalized, "&"))
	}
	return out
}

func hasCandidate(candidates []string, values ...string) bool {
	for _, candidate := range candidates {
		for _, value := range values {
			if candidate == normalize(value) {
				return true
			}
		}
	}
	return false
}

func sameName(left string, right string) bool {
	return normalize(left) == normalize(right)
}

func normalize(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "].[", ".")
	value = strings.ReplaceAll(value, "[", "")
	value = strings.ReplaceAll(value, "]", "")
	return strings.ToLower(value)
}
