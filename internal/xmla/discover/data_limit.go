package discover

import (
	"fmt"
	"strings"

	"piv/internal/datalimit"
)

func dataLimitDimensionMatches(dimFilter string, dimNameFilter string) bool {
	return matchesIdentifier(dimFilter, datalimit.DimensionUniqueName(), datalimit.DimensionName) &&
		matchesIdentifier(dimNameFilter, datalimit.DimensionName, datalimit.DimensionUniqueName())
}

func dataLimitHierarchyMatches(dimFilter string, hierFilter string) bool {
	return matchesIdentifier(dimFilter, datalimit.DimensionUniqueName(), datalimit.DimensionName, datalimit.HierarchyUniqueName()) &&
		matchesIdentifier(hierFilter, datalimit.HierarchyUniqueName(), datalimit.HierarchyName)
}

func dataLimitMemberRequestOnly(dimFilter string, hierFilter string, levelFilter string, memberFilter string, searchText string) bool {
	hasExplicitDimOrHierarchy := strings.TrimSpace(dimFilter) != "" || strings.TrimSpace(hierFilter) != ""
	if hasExplicitDimOrHierarchy && dataLimitHierarchyMatches(dimFilter, hierFilter) {
		return true
	}
	if strings.TrimSpace(levelFilter) != "" && matchesIdentifier(levelFilter, datalimit.AllLevelUniqueName(), datalimit.LevelUniqueName(), datalimit.LevelName) {
		return true
	}
	if strings.TrimSpace(memberFilter) != "" {
		if dataLimitAllMemberMatches(memberFilter, searchText) {
			return true
		}
		for _, choice := range datalimit.MemberChoices() {
			if dataLimitMemberMatches(memberFilter, searchText, datalimit.LimitMemberUniqueName(choice.Limit), choice.Name) {
				return true
			}
		}
		return false
	}
	return false
}

func broadDataLimitMemberRequest(dimFilter string, hierFilter string, levelFilter string, memberFilter string, searchText string) bool {
	return strings.TrimSpace(dimFilter) == "" &&
		strings.TrimSpace(hierFilter) == "" &&
		strings.TrimSpace(levelFilter) == "" &&
		strings.TrimSpace(memberFilter) == "" &&
		strings.TrimSpace(searchText) == ""
}

func (h *Handler) schemaDataLimitDimensionRow(cubeName string, ordinal int) map[string]string {
	return map[string]string{
		"CATALOG_NAME":              h.catalogName(),
		"CUBE_NAME":                 cubeName,
		"DIMENSION_NAME":            datalimit.DimensionName,
		"DIMENSION_UNIQUE_NAME":     datalimit.DimensionUniqueName(),
		"DIMENSION_CAPTION":         datalimit.DimensionName,
		"DIMENSION_ORDINAL":         fmt.Sprintf("%.1f", float64(ordinal)),
		"DIMENSION_TYPE":            "3",
		"DIMENSION_CARDINALITY":     "0.0",
		"DEFAULT_HIERARCHY":         datalimit.HierarchyUniqueName(),
		"DESCRIPTION":               "",
		"IS_VIRTUAL":                "false",
		"IS_READWRITE":              "false",
		"DIMENSION_UNIQUE_SETTINGS": "1",
		"DIMENSION_MASTER_NAME":     datalimit.DimensionName,
		"DIMENSION_IS_VISIBLE":      "true",
	}
}

func (h *Handler) schemaDataLimitHierarchyRow(cubeName string, ordinal int) map[string]string {
	return map[string]string{
		"CATALOG_NAME":              h.catalogName(),
		"CUBE_NAME":                 cubeName,
		"DIMENSION_UNIQUE_NAME":     datalimit.DimensionUniqueName(),
		"HIERARCHY_NAME":            datalimit.HierarchyName,
		"HIERARCHY_UNIQUE_NAME":     datalimit.HierarchyUniqueName(),
		"HIERARCHY_CAPTION":         datalimit.HierarchyName,
		"DIMENSION_TYPE":            "3",
		"HIERARCHY_CARDINALITY":     "0.0",
		"DEFAULT_MEMBER":            datalimit.AllMemberUniqueName(),
		"ALL_MEMBER":                datalimit.AllMemberUniqueName(),
		"DESCRIPTION":               "",
		"STRUCTURE":                 "2",
		"IS_VIRTUAL":                "false",
		"IS_READWRITE":              "false",
		"DIMENSION_UNIQUE_SETTINGS": "1",
		"DIMENSION_IS_VISIBLE":      "true",
		"HIERARCHY_ORDINAL":         fmt.Sprintf("%.1f", float64(ordinal)),
		"DIMENSION_IS_SHARED":       "true",
		"HIERARCHY_IS_VISIBLE":      "true",
		"HIERARCHY_ORIGIN":          "2",
		"HIERARCHY_DISPLAY_FOLDER":  "",
		"INSTANCE_SELECTION":        "2",
		"GROUPING_BEHAVIOR":         "1",
		"STRUCTURE_TYPE":            "Natural",
	}
}

func (h *Handler) schemaDataLimitLevelRows(cubeName string, levelFilter string) []map[string]string {
	rows := []map[string]string{}
	if matchesIdentifier(levelFilter, datalimit.AllLevelUniqueName(), "(All)") {
		rows = append(rows, map[string]string{
			"CATALOG_NAME":            h.catalogName(),
			"CUBE_NAME":               cubeName,
			"DIMENSION_UNIQUE_NAME":   datalimit.DimensionUniqueName(),
			"HIERARCHY_UNIQUE_NAME":   datalimit.HierarchyUniqueName(),
			"LEVEL_NAME":              "(All)",
			"LEVEL_UNIQUE_NAME":       datalimit.AllLevelUniqueName(),
			"LEVEL_CAPTION":           "(All)",
			"LEVEL_NUMBER":            "0",
			"LEVEL_TYPE":              "1",
			"LEVEL_CARDINALITY":       "1.0",
			"DESCRIPTION":             "",
			"CUSTOM_ROLLUP_SETTINGS":  "0",
			"LEVEL_UNIQUE_SETTINGS":   "0",
			"LEVEL_IS_VISIBLE":        "true",
			"LEVEL_ORDERING_PROPERTY": "(All)",
			"LEVEL_DBTYPE":            "3",
			"LEVEL_KEY_CARDINALITY":   "1",
			"LEVEL_ORIGIN":            "2",
		})
	}
	if matchesIdentifier(levelFilter, datalimit.LevelUniqueName(), datalimit.LevelName) {
		rows = append(rows, map[string]string{
			"CATALOG_NAME":                      h.catalogName(),
			"CUBE_NAME":                         cubeName,
			"DIMENSION_UNIQUE_NAME":             datalimit.DimensionUniqueName(),
			"HIERARCHY_UNIQUE_NAME":             datalimit.HierarchyUniqueName(),
			"LEVEL_NAME":                        datalimit.LevelName,
			"LEVEL_UNIQUE_NAME":                 datalimit.LevelUniqueName(),
			"LEVEL_CAPTION":                     datalimit.LevelName,
			"LEVEL_NUMBER":                      "1",
			"LEVEL_TYPE":                        "0",
			"LEVEL_CARDINALITY":                 fmt.Sprintf("%.1f", float64(len(datalimit.MemberChoices()))),
			"DESCRIPTION":                       "",
			"CUSTOM_ROLLUP_SETTINGS":            "0",
			"LEVEL_UNIQUE_SETTINGS":             "0",
			"LEVEL_IS_VISIBLE":                  "true",
			"LEVEL_ORDERING_PROPERTY":           datalimit.LevelName,
			"LEVEL_DBTYPE":                      "130",
			"LEVEL_NAME_SQL_COLUMN_NAME":        fmt.Sprintf("NAME( [$%s].[%s] )", datalimit.DimensionName, datalimit.LevelName),
			"LEVEL_KEY_SQL_COLUMN_NAME":         fmt.Sprintf("KEY( [$%s].[%s] )", datalimit.DimensionName, datalimit.LevelName),
			"LEVEL_UNIQUE_NAME_SQL_COLUMN_NAME": fmt.Sprintf("UNIQUENAME( [$%s].[%s] )", datalimit.DimensionName, datalimit.LevelName),
			"LEVEL_ATTRIBUTE_HIERARCHY_NAME":    datalimit.LevelName,
			"LEVEL_KEY_CARDINALITY":             "1",
			"LEVEL_ORIGIN":                      "2",
		})
	}
	return rows
}

func (h *Handler) schemaDataLimitAllMemberRow(cubeName string) map[string]string {
	return map[string]string{
		"CATALOG_NAME":          h.catalogName(),
		"CUBE_NAME":             cubeName,
		"DIMENSION_UNIQUE_NAME": datalimit.DimensionUniqueName(),
		"HIERARCHY_UNIQUE_NAME": datalimit.HierarchyUniqueName(),
		"LEVEL_UNIQUE_NAME":     datalimit.AllLevelUniqueName(),
		"LEVEL_NUMBER":          "0.0",
		"MEMBER_ORDINAL":        "0.0",
		"MEMBER_NAME":           "All",
		"MEMBER_UNIQUE_NAME":    datalimit.AllMemberUniqueName(),
		"MEMBER_TYPE":           "2",
		"MEMBER_CAPTION":        datalimit.AllMemberCaption(),
		"CHILDREN_CARDINALITY":  fmt.Sprintf("%d", len(datalimit.MemberChoices())),
		"PARENT_COUNT":          "0",
		"MEMBER_KEY":            "0",
		"IS_PLACEHOLDERMEMBER":  "false",
		"IS_DATAMEMBER":         "false",
	}
}

func (h *Handler) schemaDataLimitLeafMemberRow(cubeName string, idx int, member datalimit.MemberChoice) map[string]string {
	return map[string]string{
		"CATALOG_NAME":          h.catalogName(),
		"CUBE_NAME":             cubeName,
		"DIMENSION_UNIQUE_NAME": datalimit.DimensionUniqueName(),
		"HIERARCHY_UNIQUE_NAME": datalimit.HierarchyUniqueName(),
		"LEVEL_UNIQUE_NAME":     datalimit.LevelUniqueName(),
		"LEVEL_NUMBER":          "1.0",
		"MEMBER_ORDINAL":        fmt.Sprintf("%d", idx),
		"MEMBER_NAME":           member.Name,
		"MEMBER_UNIQUE_NAME":    datalimit.LimitMemberUniqueName(member.Limit),
		"MEMBER_TYPE":           "1",
		"MEMBER_CAPTION":        member.Name,
		"CHILDREN_CARDINALITY":  "0",
		"PARENT_LEVEL":          "0",
		"PARENT_UNIQUE_NAME":    datalimit.AllMemberUniqueName(),
		"PARENT_COUNT":          "1",
		"MEMBER_KEY":            member.Name,
		"IS_PLACEHOLDERMEMBER":  "false",
		"IS_DATAMEMBER":         "false",
	}
}

func (h *Handler) schemaDataLimitMemberRows(cubeName string, levelFilter string, memberFilter string, searchText string, wantSelf bool, wantChildren bool, wantSiblings bool, wantParent bool) []map[string]string {
	rows := []map[string]string{}
	_, selectedLimitOK := datalimit.MemberLimit(memberFilter)
	explicitMemberFilter := strings.TrimSpace(memberFilter) != ""
	leafRestriction := dataLimitLeafMemberRestriction(memberFilter) || selectedLimitOK
	allRestriction := dataLimitAllMemberMatches(memberFilter, "")
	strictSelfLookup := wantSelf && !wantChildren && !wantSiblings && !wantParent
	if strictSelfLookup && explicitMemberFilter {
		if allRestriction {
			if dataLimitAllSearchMatches(searchText) {
				return []map[string]string{h.schemaDataLimitAllMemberRow(cubeName)}
			}
			return rows
		}
		if leafRestriction {
			for _, ordered := range orderedDataLimitMemberChoices(memberFilter, true) {
				member := ordered.member
				if dataLimitMemberMatches(memberFilter, searchText, datalimit.LimitMemberUniqueName(member.Limit), member.Name) {
					return []map[string]string{h.schemaDataLimitLeafMemberRow(cubeName, ordered.ordinal, member)}
				}
			}
			return rows
		}
		return rows
	}
	includeAllMember := wantSelf &&
		(matchesIdentifier(levelFilter, datalimit.AllLevelUniqueName(), "(All)") &&
			dataLimitAllMemberMatches(memberFilter, searchText))
	includeParentOfLeaf := wantParent && leafRestriction &&
		dataLimitAllSearchMatches(searchText) &&
		matchesIdentifier(levelFilter, datalimit.AllLevelUniqueName(), datalimit.LevelUniqueName(), "(All)", datalimit.LevelName)
	if includeAllMember || includeParentOfLeaf {
		rows = append(rows, h.schemaDataLimitAllMemberRow(cubeName))
	}

	childrenOfAll := wantChildren &&
		allRestriction &&
		matchesIdentifier(levelFilter, datalimit.AllLevelUniqueName(), datalimit.LevelUniqueName(), "(All)", datalimit.LevelName)
	siblingsOfLeaf := wantSiblings &&
		leafRestriction &&
		matchesIdentifier(levelFilter, datalimit.LevelUniqueName(), datalimit.LevelName)
	allLeafMembers := childrenOfAll || siblingsOfLeaf || (wantSiblings && strings.TrimSpace(memberFilter) == "")
	includeLeafMembers := (wantSelf || wantChildren || wantSiblings) &&
		(matchesIdentifier(levelFilter, datalimit.LevelUniqueName(), datalimit.LevelName) || childrenOfAll)
	if !includeLeafMembers {
		return rows
	}
	for _, ordered := range orderedDataLimitMemberChoices(memberFilter, leafRestriction) {
		idx := ordered.ordinal
		member := ordered.member
		uname := datalimit.LimitMemberUniqueName(member.Limit)
		if allLeafMembers {
			if !dataLimitSearchMatches(searchText, member.Name) {
				continue
			}
		} else if !dataLimitMemberMatches(memberFilter, searchText, uname, member.Name) {
			continue
		}
		rows = append(rows, h.schemaDataLimitLeafMemberRow(cubeName, idx, member))
	}
	return rows
}

type orderedDataLimitMemberChoice struct {
	ordinal int
	member  datalimit.MemberChoice
}

func orderedDataLimitMemberChoices(memberFilter string, leafRestriction bool) []orderedDataLimitMemberChoice {
	choices := datalimit.MemberChoices()
	out := make([]orderedDataLimitMemberChoice, 0, len(choices))
	requestedLimit, requestedOK := datalimit.MemberLimit(memberFilter)
	if leafRestriction && requestedOK {
		for idx, member := range choices {
			if member.Limit == requestedLimit {
				out = append(out, orderedDataLimitMemberChoice{ordinal: idx, member: member})
				break
			}
		}
	}
	for idx, member := range choices {
		if leafRestriction && requestedOK && member.Limit == requestedLimit {
			continue
		}
		out = append(out, orderedDataLimitMemberChoice{ordinal: idx, member: member})
	}
	return out
}

// dataLimitAllMemberMatches accepts the hierarchy All member by unique name,
// by its display caption, or by the legacy "All" name so older workbooks and
// dropdown search both resolve it.
func dataLimitAllMemberMatches(memberFilter string, searchText string) bool {
	return dataLimitMemberMatches(memberFilter, searchText, datalimit.AllMemberUniqueName(), datalimit.AllMemberCaption()) ||
		dataLimitMemberMatches(memberFilter, searchText, datalimit.AllMemberUniqueName(), "All")
}

func dataLimitAllSearchMatches(searchText string) bool {
	return dataLimitSearchMatches(searchText, datalimit.AllMemberCaption()) ||
		dataLimitSearchMatches(searchText, "All")
}

func dataLimitMemberMatches(memberFilter string, searchText string, uniqueName string, caption string) bool {
	if strings.TrimSpace(memberFilter) != "" {
		if !matchesIdentifier(memberFilter, uniqueName, caption) {
			requestedLimit, requestedOK := datalimit.MemberLimit(memberFilter)
			candidateLimit, candidateOK := datalimit.MemberLimit(uniqueName)
			if !requestedOK || !candidateOK || requestedLimit != candidateLimit {
				return false
			}
		}
	}
	return dataLimitSearchMatches(searchText, caption)
}

func dataLimitLeafMemberRestriction(memberFilter string) bool {
	if strings.TrimSpace(memberFilter) == "" {
		return false
	}
	for _, member := range datalimit.MemberChoices() {
		if dataLimitMemberMatches(memberFilter, "", datalimit.LimitMemberUniqueName(member.Limit), member.Name) {
			return true
		}
	}
	return false
}

func dataLimitSearchMatches(searchText string, caption string) bool {
	searchText = strings.TrimSpace(searchText)
	if searchText == "" {
		return true
	}
	return strings.Contains(strings.ToLower(caption), strings.ToLower(searchText))
}

func (h *Handler) schemaDataLimitPropertyRows(cubeName string, levelFilter string, propNameFilter string) []map[string]string {
	rows := []map[string]string{}
	levelRows := []struct {
		levelU string
	}{
		{levelU: datalimit.AllLevelUniqueName()},
		{levelU: datalimit.LevelUniqueName()},
	}
	for _, levelRow := range levelRows {
		if !matchesIdentifier(levelFilter, levelRow.levelU, datalimit.LevelName, "(All)") {
			continue
		}
		for _, propName := range []string{"KEY0", "NAME", "MEMBER_VALUE"} {
			if !matchesIdentifier(propNameFilter, propName) {
				continue
			}
			rows = append(rows, map[string]string{
				"CATALOG_NAME":          h.catalogName(),
				"CUBE_NAME":             cubeName,
				"DIMENSION_UNIQUE_NAME": datalimit.DimensionUniqueName(),
				"HIERARCHY_UNIQUE_NAME": datalimit.HierarchyUniqueName(),
				"LEVEL_UNIQUE_NAME":     levelRow.levelU,
				"PROPERTY_TYPE":         "1",
				"PROPERTY_NAME":         propName,
				"PROPERTY_CAPTION":      propName,
				"DATA_TYPE":             "130",
				"PROPERTY_ORIGIN":       "2",
				"PROPERTY_IS_VISIBLE":   "true",
			})
		}
	}
	return rows
}
