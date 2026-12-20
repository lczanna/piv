package discover

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"piv/internal/datalimit"
	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

// Request is a normalized Discover request.
type Request struct {
	RequestType  string
	Restrictions map[string]string
	Properties   map[string]string
}

// Handler serves XMLA Discover requests.
type Handler struct {
	Config  *model.CatalogConfig
	Backend sql.Backend

	cacheMu       sync.RWMutex
	responseCache map[string][]byte

	memberCacheMu      sync.RWMutex
	distinctValueCache map[string][]string
	cardinalityCache   map[string]int

	stableSchemaTimestamp string
}

// NewHandler creates a Discover handler.
func NewHandler(config *model.CatalogConfig, backend sql.Backend) *Handler {
	stableSchemaTimestamp := strings.TrimSpace(os.Getenv("PIV_LAST_SCHEMA_UPDATE"))
	if stableSchemaTimestamp == "" {
		stableSchemaTimestamp = "2025-01-01T00:00:00"
	}
	return &Handler{
		Config:        config,
		Backend:       backend,
		responseCache: map[string][]byte{},

		distinctValueCache: map[string][]string{},
		cardinalityCache:   map[string]int{},

		stableSchemaTimestamp: stableSchemaTimestamp,
	}
}

// Handle serves one Discover request.
func (h *Handler) Handle(req Request) ([]byte, error) {
	body, err := h.HandleBody(req)
	if err != nil {
		return nil, err
	}
	return soap.BuildEnvelope(body, ""), nil
}

// HandleBody serves one Discover request and returns the XMLA response body fragment.
func (h *Handler) HandleBody(req Request) ([]byte, error) {
	requestType := req.RequestType

	cacheKey := h.cacheKey(requestType, req.Restrictions)
	if h.isCacheable(requestType) {
		if cached, ok := h.cacheGet(cacheKey); ok {
			return cached, nil
		}
	}

	if requestType == "DISCOVER_CSDL_METADATA" {
		out := h.discoverCSDLBody(req)
		if h.isCacheable(requestType) {
			h.cacheSet(cacheKey, out)
		}
		return out, nil
	}
	if requestType == "DISCOVER_SCHEMA_ROWSETS" {
		out := h.buildDiscoverSchemaRowsetsResponseBody(req)
		if h.isCacheable(requestType) {
			h.cacheSet(cacheKey, out)
		}
		return out, nil
	}

	var rows []map[string]string
	switch requestType {
	case "DISCOVER_DATASOURCES":
		rows = h.discoverDataSources()
	case "DISCOVER_PROPERTIES":
		rows = h.discoverProperties(req)
	case "DBSCHEMA_CATALOGS":
		rows = h.dbSchemaCatalogs()
	case "MDSCHEMA_CUBES":
		rows = h.schemaCubes(req)
	case "MDSCHEMA_DIMENSIONS":
		rows = h.schemaDimensions(req)
	case "MDSCHEMA_HIERARCHIES":
		rows = h.schemaHierarchies(req)
	case "MDSCHEMA_LEVELS":
		rows = h.schemaLevels(req)
	case "MDSCHEMA_MEASURES":
		rows = h.schemaMeasures(req)
	case "MDSCHEMA_MEMBERS":
		rows = h.schemaMembers(req)
	case "MDSCHEMA_PROPERTIES":
		rows = h.schemaProperties(req)
	case "MDSCHEMA_MEASUREGROUPS":
		rows = h.schemaMeasureGroups(req)
	case "MDSCHEMA_MEASUREGROUP_DIMENSIONS":
		rows = h.schemaMeasureGroupDimensions(req)
	default:
		// Unknown discover rowsets return empty rowset payload for compatibility.
		rows = []map[string]string{}
	}

	out := buildDiscoverRowsetResponseBody(requestType, rows)
	if h.isCacheable(requestType) {
		h.cacheSet(cacheKey, out)
	}
	return out, nil
}

// PreloadDistinctValues warms low-cardinality level member caches for faster member discovery.
func (h *Handler) PreloadDistinctValues() int {
	if h.Backend == nil || h.Config == nil {
		return 0
	}
	lowMax := memberLowCardinalityMax()
	highMax := memberHighCardinalityMax()
	if highMax < lowMax {
		highMax = lowMax
	}
	topLimit := memberMidCardinalityTopLimit()
	if lowMax <= 0 {
		return 0
	}

	warmed := 0
	for _, cube := range h.cubes() {
		table, err := cube.GetTable("duckdb")
		if err != nil {
			continue
		}
		for _, dim := range cube.Dimensions {
			for _, level := range dim.Hierarchy {
				if !isLevelVisible(dim, level) {
					continue
				}
				approxDistinct, err := h.approxDistinct(table, level.Column)
				if err != nil || approxDistinct <= 0 || approxDistinct > lowMax {
					if err == nil && approxDistinct > lowMax && approxDistinct <= highMax && topLimit > 0 {
						cacheKey := distinctValueCacheKey(table, level.Column, "top", topLimit)
						if _, ok := h.getCachedDistinctValues(cacheKey); ok {
							continue
						}
						values, topErr := h.Backend.GetTopDistinctValues(table, level.Column, topLimit)
						if topErr != nil {
							continue
						}
						h.setCachedDistinctValues(cacheKey, values)
						warmed++
					}
					continue
				}

				cacheKey := distinctValueCacheKey(table, level.Column, "full", 0)
				if _, ok := h.getCachedDistinctValues(cacheKey); ok {
					continue
				}
				values, err := h.Backend.GetDistinctValues(table, level.Column, nil)
				if err != nil {
					continue
				}
				h.setCachedDistinctValues(cacheKey, values)
				warmed++
			}
		}
	}
	return warmed
}

func (h *Handler) discoverDataSources() []map[string]string {
	return []map[string]string{
		{
			"DataSourceName":        "piv-server",
			"DataSourceDescription": "piv XMLA proxy",
			"URL":                   "",
			"DataSourceInfo":        h.catalogName(),
			"ProviderName":          "piv",
			"ProviderType":          "MDP",
			"AuthenticationMode":    "Unauthenticated",
		},
	}
}

func (h *Handler) dbSchemaCatalogs() []map[string]string {
	return []map[string]string{{"CATALOG_NAME": h.catalogName()}}
}

func (h *Handler) schemaCubes(req Request) []map[string]string {
	rows := []map[string]string{}
	catalogFilter := strings.TrimSpace(req.Restrictions["CATALOG_NAME"])
	cubeFilter := strings.TrimSpace(req.Restrictions["CUBE_NAME"])
	for _, cube := range h.cubes() {
		if catalogFilter != "" && catalogFilter != h.catalogName() {
			continue
		}
		if !matchesIdentifier(cubeFilter, cube.Name, "["+cube.Name+"]") {
			continue
		}
		rows = append(rows, map[string]string{
			"CATALOG_NAME":             h.catalogName(),
			"CUBE_NAME":                cube.Name,
			"CUBE_TYPE":                "CUBE",
			"CUBE_CAPTION":             cube.Name,
			"LAST_SCHEMA_UPDATE":       h.stableSchemaTimestamp,
			"LAST_DATA_UPDATE":         h.stableSchemaTimestamp,
			"DESCRIPTION":              "",
			"IS_DRILLTHROUGH_ENABLED":  "true",
			"IS_LINKABLE":              "false",
			"IS_WRITE_ENABLED":         "false",
			"IS_SQL_ENABLED":           "false",
			"CUBE_SOURCE":              "1",
			"PREFERRED_QUERY_PATTERNS": "3",
		})
	}
	return rows
}

func (h *Handler) schemaDimensions(req Request) []map[string]string {
	rows := []map[string]string{}
	dimFilter := req.Restrictions["DIMENSION_UNIQUE_NAME"]
	dimNameFilter := req.Restrictions["DIMENSION_NAME"]
	for _, cube := range h.filteredCubes(req.Restrictions["CUBE_NAME"]) {
		measures := visibleMeasures(cube)
		if matchesIdentifier(dimFilter, "[Measures]", "Measures") &&
			matchesIdentifier(dimNameFilter, "Measures") &&
			len(measures) > 0 {
			rows = append(rows, map[string]string{
				"CATALOG_NAME":              h.catalogName(),
				"CUBE_NAME":                 cube.Name,
				"DIMENSION_NAME":            "Measures",
				"DIMENSION_UNIQUE_NAME":     "[Measures]",
				"DIMENSION_CAPTION":         "Measures",
				"DIMENSION_ORDINAL":         "1.0",
				"DIMENSION_TYPE":            "2",
				"DIMENSION_CARDINALITY":     fmt.Sprintf("%.1f", float64(len(measures))),
				"DEFAULT_HIERARCHY":         "[Measures]",
				"IS_VIRTUAL":                "false",
				"IS_READWRITE":              "false",
				"DIMENSION_UNIQUE_SETTINGS": "1",
				"DIMENSION_MASTER_NAME":     "Measures",
				"DIMENSION_IS_VISIBLE":      "true",
			})
		}
		ordinal := 2
		for _, dim := range cube.Dimensions {
			dimU := "[" + dim.Name + "]"
			if !matchesIdentifier(dimFilter, dimU, dim.Name) {
				continue
			}
			if !matchesIdentifier(dimNameFilter, dim.Name, dimU) {
				continue
			}
			dimType := "3"
			if strings.EqualFold(dim.Type, "time") {
				dimType = "1"
			}
			defaultHier := dimU
			for _, level := range dim.Hierarchy {
				if !isLevelVisible(dim, level) {
					continue
				}
				defaultHier = fmt.Sprintf("[%s].[%s]", dim.Name, level.Name)
				break
			}
			rows = append(rows, map[string]string{
				"CATALOG_NAME":              h.catalogName(),
				"CUBE_NAME":                 cube.Name,
				"DIMENSION_NAME":            dim.Name,
				"DIMENSION_UNIQUE_NAME":     dimU,
				"DIMENSION_CAPTION":         dim.Name,
				"DIMENSION_ORDINAL":         fmt.Sprintf("%.1f", float64(ordinal)),
				"DIMENSION_TYPE":            dimType,
				"DIMENSION_CARDINALITY":     "0.0",
				"DEFAULT_HIERARCHY":         defaultHier,
				"DESCRIPTION":               "",
				"IS_VIRTUAL":                "false",
				"IS_READWRITE":              "false",
				"DIMENSION_UNIQUE_SETTINGS": "1",
				"DIMENSION_MASTER_NAME":     dim.Name,
				"DIMENSION_IS_VISIBLE":      "true",
			})
			ordinal++
		}
		if dataLimitDimensionMatches(dimFilter, dimNameFilter) {
			rows = append(rows, h.schemaDataLimitDimensionRow(cube.Name, ordinal))
		}
	}
	return rows
}

func (h *Handler) schemaHierarchies(req Request) []map[string]string {
	rows := []map[string]string{}
	dimFilter := req.Restrictions["DIMENSION_UNIQUE_NAME"]
	hierFilter := req.Restrictions["HIERARCHY_UNIQUE_NAME"]
	for _, cube := range h.filteredCubes(req.Restrictions["CUBE_NAME"]) {
		measures := visibleMeasures(cube)
		if matchesIdentifier(dimFilter, "[Measures]", "Measures") &&
			matchesIdentifier(hierFilter, "[Measures]", "Measures") &&
			len(measures) > 0 {
			rows = append(rows, map[string]string{
				"CATALOG_NAME":              h.catalogName(),
				"CUBE_NAME":                 cube.Name,
				"DIMENSION_UNIQUE_NAME":     "[Measures]",
				"HIERARCHY_NAME":            "Measures",
				"HIERARCHY_UNIQUE_NAME":     "[Measures]",
				"HIERARCHY_CAPTION":         "Measures",
				"DIMENSION_TYPE":            "2",
				"HIERARCHY_CARDINALITY":     fmt.Sprintf("%.1f", float64(len(measures))),
				"DEFAULT_MEMBER":            "[Measures].[" + measures[0].Name + "]",
				"DESCRIPTION":               "",
				"STRUCTURE":                 "0",
				"IS_VIRTUAL":                "false",
				"IS_READWRITE":              "false",
				"DIMENSION_UNIQUE_SETTINGS": "1",
				"DIMENSION_IS_VISIBLE":      "true",
				"HIERARCHY_ORDINAL":         "0.0",
				"DIMENSION_IS_SHARED":       "true",
				"HIERARCHY_IS_VISIBLE":      "true",
				"HIERARCHY_ORIGIN":          "1",
				"HIERARCHY_DISPLAY_FOLDER":  "",
				"INSTANCE_SELECTION":        "0",
				"GROUPING_BEHAVIOR":         "1",
				"STRUCTURE_TYPE":            "Natural",
			})
		}
		ordinal := 1
		for _, dim := range cube.Dimensions {
			for _, level := range dim.Hierarchy {
				if !isLevelVisible(dim, level) {
					continue
				}
				hierU := fmt.Sprintf("[%s].[%s]", dim.Name, level.Name)
				if !matchesIdentifier(dimFilter, "["+dim.Name+"]", dim.Name, hierU) {
					continue
				}
				if !matchesIdentifier(hierFilter, hierU, level.Name) {
					continue
				}
				rows = append(rows, map[string]string{
					"CATALOG_NAME":              h.catalogName(),
					"CUBE_NAME":                 cube.Name,
					"DIMENSION_UNIQUE_NAME":     fmt.Sprintf("[%s]", dim.Name),
					"HIERARCHY_NAME":            level.Name,
					"HIERARCHY_UNIQUE_NAME":     hierU,
					"HIERARCHY_CAPTION":         level.Name,
					"DIMENSION_TYPE":            dimensionType(dim),
					"HIERARCHY_CARDINALITY":     "0.0",
					"DEFAULT_MEMBER":            hierU + ".[All]",
					"ALL_MEMBER":                hierU + ".[All]",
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
				})
				ordinal++
			}
		}
		if dataLimitHierarchyMatches(dimFilter, hierFilter) {
			rows = append(rows, h.schemaDataLimitHierarchyRow(cube.Name, ordinal))
		}
	}
	return rows
}

func (h *Handler) schemaLevels(req Request) []map[string]string {
	rows := []map[string]string{}
	dimFilter := req.Restrictions["DIMENSION_UNIQUE_NAME"]
	hierFilter := req.Restrictions["HIERARCHY_UNIQUE_NAME"]
	levelFilter := req.Restrictions["LEVEL_UNIQUE_NAME"]
	for _, cube := range h.filteredCubes(req.Restrictions["CUBE_NAME"]) {
		measures := visibleMeasures(cube)
		if matchesIdentifier(dimFilter, "[Measures]", "Measures") &&
			matchesIdentifier(hierFilter, "[Measures]", "Measures") &&
			len(measures) > 0 {
			levelU := "[Measures].[MeasuresLevel]"
			if matchesIdentifier(levelFilter, levelU, "MeasuresLevel") {
				rows = append(rows, map[string]string{
					"CATALOG_NAME":            h.catalogName(),
					"CUBE_NAME":               cube.Name,
					"DIMENSION_UNIQUE_NAME":   "[Measures]",
					"HIERARCHY_UNIQUE_NAME":   "[Measures]",
					"LEVEL_NAME":              "MeasuresLevel",
					"LEVEL_UNIQUE_NAME":       levelU,
					"LEVEL_CAPTION":           "MeasuresLevel",
					"LEVEL_NUMBER":            "0",
					"LEVEL_TYPE":              "2",
					"LEVEL_CARDINALITY":       fmt.Sprintf("%.1f", float64(len(measures))),
					"DESCRIPTION":             "",
					"CUSTOM_ROLLUP_SETTINGS":  "0",
					"LEVEL_UNIQUE_SETTINGS":   "0",
					"LEVEL_IS_VISIBLE":        "true",
					"LEVEL_ORDERING_PROPERTY": "MeasuresLevel",
					"LEVEL_DBTYPE":            "3",
					"LEVEL_KEY_CARDINALITY":   "1",
					"LEVEL_ORIGIN":            "1",
				})
			}
		}
		for _, dim := range cube.Dimensions {
			for _, level := range dim.Hierarchy {
				if !isLevelVisible(dim, level) {
					continue
				}
				hierU := fmt.Sprintf("[%s].[%s]", dim.Name, level.Name)
				if !matchesIdentifier(dimFilter, "["+dim.Name+"]", dim.Name, hierU) {
					continue
				}
				if !matchesIdentifier(hierFilter, hierU, level.Name) {
					continue
				}
				allU := hierU + ".[(All)]"
				dataU := fmt.Sprintf("%s.[%s]", hierU, level.Name)
				if matchesIdentifier(levelFilter, allU, "(All)") {
					rows = append(rows, map[string]string{
						"CATALOG_NAME":            h.catalogName(),
						"CUBE_NAME":               cube.Name,
						"DIMENSION_UNIQUE_NAME":   fmt.Sprintf("[%s]", dim.Name),
						"HIERARCHY_UNIQUE_NAME":   hierU,
						"LEVEL_NAME":              "(All)",
						"LEVEL_UNIQUE_NAME":       allU,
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
				if matchesIdentifier(levelFilter, dataU, level.Name) {
					rows = append(rows, map[string]string{
						"CATALOG_NAME":                      h.catalogName(),
						"CUBE_NAME":                         cube.Name,
						"DIMENSION_UNIQUE_NAME":             fmt.Sprintf("[%s]", dim.Name),
						"HIERARCHY_UNIQUE_NAME":             hierU,
						"LEVEL_NAME":                        level.Name,
						"LEVEL_UNIQUE_NAME":                 dataU,
						"LEVEL_CAPTION":                     level.Name,
						"LEVEL_NUMBER":                      "1",
						"LEVEL_TYPE":                        "0",
						"LEVEL_CARDINALITY":                 "0.0",
						"DESCRIPTION":                       "",
						"CUSTOM_ROLLUP_SETTINGS":            "0",
						"LEVEL_UNIQUE_SETTINGS":             "0",
						"LEVEL_IS_VISIBLE":                  "true",
						"LEVEL_ORDERING_PROPERTY":           level.Name,
						"LEVEL_DBTYPE":                      h.levelDBType(cube, level.Column),
						"LEVEL_NAME_SQL_COLUMN_NAME":        fmt.Sprintf("NAME( [$%s].[%s] )", dim.Name, level.Name),
						"LEVEL_KEY_SQL_COLUMN_NAME":         fmt.Sprintf("KEY( [$%s].[%s] )", dim.Name, level.Name),
						"LEVEL_UNIQUE_NAME_SQL_COLUMN_NAME": fmt.Sprintf("UNIQUENAME( [$%s].[%s] )", dim.Name, level.Name),
						"LEVEL_ATTRIBUTE_HIERARCHY_NAME":    level.Name,
						"LEVEL_KEY_CARDINALITY":             "1",
						"LEVEL_ORIGIN":                      "2",
					})
				}
			}
		}
		if dataLimitHierarchyMatches(dimFilter, hierFilter) {
			rows = append(rows, h.schemaDataLimitLevelRows(cube.Name, levelFilter)...)
		}
	}
	return rows
}

func (h *Handler) schemaMeasures(req Request) []map[string]string {
	rows := []map[string]string{}
	measureFilter := req.Restrictions["MEASURE_UNIQUE_NAME"]
	mgFilter := req.Restrictions["MEASUREGROUP_NAME"]
	for _, cube := range h.filteredCubes(req.Restrictions["CUBE_NAME"]) {
		groupName := measureGroupName(cube)
		if !matchesIdentifier(mgFilter, groupName) {
			continue
		}
		explicitMeasureVisibility := false
		for _, candidate := range cube.Measures {
			if candidate.Visible {
				explicitMeasureVisibility = true
				break
			}
		}
		for _, measure := range cube.Measures {
			uname := fmt.Sprintf("[Measures].[%s]", measure.Name)
			if !matchesIdentifier(measureFilter, uname, measure.Name) {
				continue
			}
			isDefault := strings.EqualFold(strings.TrimSpace(measure.Name), "__default measure")
			visible := isMeasureVisibleInCube(measure, explicitMeasureVisibility)
			if !visible && strings.TrimSpace(measureFilter) == "" {
				continue
			}
			aggregator := measureAggregator(measure.Aggregation)
			dataType := h.levelDBType(cube, measure.Column)
			if isDefault {
				aggregator = "127"
				dataType = "12"
			}
			row := map[string]string{
				"CATALOG_NAME":                 h.catalogName(),
				"CUBE_NAME":                    cube.Name,
				"MEASURE_NAME":                 measure.Name,
				"MEASURE_UNIQUE_NAME":          uname,
				"MEASURE_CAPTION":              measure.DisplayCaption(),
				"MEASURE_AGGREGATOR":           aggregator,
				"DATA_TYPE":                    dataType,
				"NUMERIC_PRECISION":            "16",
				"NUMERIC_SCALE":                "-1",
				"DESCRIPTION":                  "",
				"MEASURE_IS_VISIBLE":           boolString(visible),
				"MEASURE_NAME_SQL_COLUMN_NAME": measure.Column,
				"MEASURE_UNQUALIFIED_CAPTION":  measure.DisplayCaption(),
				"MEASUREGROUP_NAME":            groupName,
			}
			if strings.TrimSpace(measure.FormatString) != "" {
				row["DEFAULT_FORMAT_STRING"] = measure.FormatString
			}
			if folder := strings.TrimSpace(measure.DisplayFolder); folder != "" {
				row["MEASURE_DISPLAY_FOLDER"] = folder
			}
			rows = append(rows, row)
		}
	}
	return rows
}

func (h *Handler) schemaMembers(req Request) []map[string]string {
	rows := []map[string]string{}
	dimFilter := req.Restrictions["DIMENSION_UNIQUE_NAME"]
	hierFilter := req.Restrictions["HIERARCHY_UNIQUE_NAME"]
	levelFilter := req.Restrictions["LEVEL_UNIQUE_NAME"]
	memberFilter := strings.TrimSpace(req.Restrictions["MEMBER_UNIQUE_NAME"])
	// A qualified All member can be the only restriction on a wide file.
	singleAll := !strings.Contains(memberFilter, "\n") && strings.HasSuffix(strings.ToLower(memberFilter), "].[all]")
	searchText := strings.TrimSpace(req.Restrictions["MEMBER_NAME"])
	if searchText == "" {
		searchText = strings.TrimSpace(req.Restrictions["MEMBER_CAPTION"])
	}
	treeOp := req.Restrictions["TREE_OP"]
	if strings.TrimSpace(treeOp) == "" {
		treeOp = req.Restrictions["TREE_OPERATION"]
	}
	wantSelf, wantChildren, wantSiblings, wantParent := parseTreeOpFlags(treeOp)

	for _, cube := range h.filteredCubes(req.Restrictions["CUBE_NAME"]) {
		table, err := cube.GetTable("duckdb")
		if err != nil {
			continue
		}

		if dataLimitMemberRequestOnly(dimFilter, hierFilter, levelFilter, memberFilter, searchText) {
			rows = append(rows, h.schemaDataLimitMemberRows(cube.Name, levelFilter, memberFilter, searchText, wantSelf, wantChildren, wantSiblings, wantParent)...)
			continue
		}
		if broadDataLimitMemberRequest(dimFilter, hierFilter, levelFilter, memberFilter, searchText) {
			rows = append(rows, h.schemaDataLimitMemberRows(cube.Name, levelFilter, memberFilter, searchText, wantSelf, wantChildren, wantSiblings, wantParent)...)
			continue
		}

		measureRestrictionPresent := strings.TrimSpace(dimFilter) != "" || strings.TrimSpace(hierFilter) != ""
		if measureRestrictionPresent &&
			matchesIdentifier(dimFilter, "[Measures]", "Measures") &&
			matchesIdentifier(hierFilter, "[Measures]", "Measures") {
			explicitMeasureVisibility := false
			for _, candidate := range cube.Measures {
				if candidate.Visible {
					explicitMeasureVisibility = true
					break
				}
			}
			levelU := "[Measures].[MeasuresLevel]"
			if matchesIdentifier(levelFilter, levelU, "MeasuresLevel") {
				ordinal := 0
				for _, measure := range cube.Measures {
					visible := isMeasureVisibleInCube(measure, explicitMeasureVisibility)
					if !visible && strings.TrimSpace(memberFilter) == "" {
						continue
					}
					memberU := fmt.Sprintf("[Measures].[%s]", measure.Name)
					if strings.TrimSpace(memberFilter) != "" && !matchesIdentifier(memberFilter, memberU, measure.Name) {
						continue
					}
					rows = append(rows, map[string]string{
						"CATALOG_NAME":          h.catalogName(),
						"CUBE_NAME":             cube.Name,
						"DIMENSION_UNIQUE_NAME": "[Measures]",
						"HIERARCHY_UNIQUE_NAME": "[Measures]",
						"LEVEL_UNIQUE_NAME":     levelU,
						"LEVEL_NUMBER":          "0.0",
						"MEMBER_ORDINAL":        fmt.Sprintf("%d", ordinal),
						"MEMBER_NAME":           measure.Name,
						"MEMBER_UNIQUE_NAME":    memberU,
						"MEMBER_TYPE":           "2",
						"MEMBER_CAPTION":        measure.DisplayCaption(),
						"CHILDREN_CARDINALITY":  "0",
						"PARENT_COUNT":          "0",
						"MEMBER_KEY":            measure.Name,
						"IS_PLACEHOLDERMEMBER":  "false",
						"IS_DATAMEMBER":         "false",
					})
					ordinal++
				}
			}
		}

		for _, dim := range cube.Dimensions {
			for _, level := range dim.Hierarchy {
				if !isLevelVisible(dim, level) {
					continue
				}
				hierU := fmt.Sprintf("[%s].[%s]", dim.Name, level.Name)
				if !matchesIdentifier(dimFilter, "["+dim.Name+"]", dim.Name, hierU) {
					continue
				}
				if !matchesIdentifier(hierFilter, hierU, level.Name) {
					continue
				}
				dimU := fmt.Sprintf("[%s]", dim.Name)
				allLevelU := hierU + ".[(All)]"
				dataLevelU := fmt.Sprintf("%s.[%s]", hierU, level.Name)
				allMemberU := hierU + ".[All]"
				// An explicit children request uses All as its starting point,
				// not as an equality predicate on each returned leaf. Excel
				// may qualify the request with either the parent or child level.
				fromAll := strings.EqualFold(memberFilter, allMemberU)
				if singleAll && !fromAll {
					continue
				}
				allLevel := matchesIdentifier(levelFilter, allLevelU, "(All)")
				leafLevel := matchesIdentifier(levelFilter, dataLevelU, level.Name)
				childrenOfAll := fromAll && strings.TrimSpace(treeOp) != "" && wantChildren && (allLevel || leafLevel)
				includeAll := wantSelf && allLevel && memberMatches(memberFilter, searchText, allMemberU, "All")
				includeLeaves := childrenOfAll || (!fromAll && leafLevel && (wantSelf || wantSiblings || (wantChildren && memberFilter == "")))
				if !includeAll && !includeLeaves {
					continue
				}
				valueMemberFilter := memberFilter
				if wantSiblings || childrenOfAll {
					valueMemberFilter = ""
				}
				var values []string
				if includeLeaves {
					values = h.levelValues(table, level.Column, valueMemberFilter, searchText)
				}
				if includeAll {
					childrenCardinality, err := h.approxDistinct(table, level.Column)
					if err != nil || childrenCardinality <= 0 {
						if !includeLeaves {
							values = h.levelValues(table, level.Column, "", "")
						}
						childrenCardinality = len(values)
					}
					rows = append(rows, map[string]string{
						"CATALOG_NAME":          h.catalogName(),
						"CUBE_NAME":             cube.Name,
						"DIMENSION_UNIQUE_NAME": dimU,
						"HIERARCHY_UNIQUE_NAME": hierU,
						"LEVEL_UNIQUE_NAME":     allLevelU,
						"LEVEL_NUMBER":          "0.0",
						"MEMBER_ORDINAL":        "0.0",
						"MEMBER_NAME":           "All",
						"MEMBER_UNIQUE_NAME":    allMemberU,
						"MEMBER_TYPE":           "2",
						"MEMBER_CAPTION":        "All",
						"CHILDREN_CARDINALITY":  fmt.Sprintf("%d", childrenCardinality),
						"PARENT_COUNT":          "0",
						"MEMBER_KEY":            "0",
						"IS_PLACEHOLDERMEMBER":  "false",
						"IS_DATAMEMBER":         "false",
					})
				}
				if !includeLeaves {
					continue
				}
				for idx, value := range values {
					memberU := fmt.Sprintf("%s.&[%s]", hierU, memberLiteral(value))
					if valueMemberFilter != "" && !matchesIdentifier(valueMemberFilter, memberU, value) {
						continue
					}
					rows = append(rows, map[string]string{
						"CATALOG_NAME":          h.catalogName(),
						"CUBE_NAME":             cube.Name,
						"DIMENSION_UNIQUE_NAME": dimU,
						"HIERARCHY_UNIQUE_NAME": hierU,
						"LEVEL_UNIQUE_NAME":     dataLevelU,
						"LEVEL_NUMBER":          "1.0",
						"MEMBER_ORDINAL":        fmt.Sprintf("%d", idx),
						"MEMBER_NAME":           value,
						"MEMBER_UNIQUE_NAME":    memberU,
						"MEMBER_TYPE":           "1",
						"MEMBER_CAPTION":        value,
						"CHILDREN_CARDINALITY":  "0",
						"PARENT_LEVEL":          "0",
						"PARENT_UNIQUE_NAME":    allMemberU,
						"PARENT_COUNT":          "1",
						"MEMBER_KEY":            value,
						"IS_PLACEHOLDERMEMBER":  "false",
						"IS_DATAMEMBER":         "false",
					})
				}
			}
		}
		if dataLimitHierarchyMatches(dimFilter, hierFilter) {
			rows = append(rows, h.schemaDataLimitMemberRows(cube.Name, levelFilter, memberFilter, searchText, wantSelf, wantChildren, wantSiblings, wantParent)...)
		}
	}
	return rows
}

func (h *Handler) schemaProperties(req Request) []map[string]string {
	rows := []map[string]string{}
	if !matchesBitmask(req.Restrictions["PROPERTY_TYPE"], 1) {
		return rows
	}
	if !matchesBitmask(req.Restrictions["PROPERTY_VISIBILITY"], 1) {
		return rows
	}
	dimFilter := req.Restrictions["DIMENSION_UNIQUE_NAME"]
	hierFilter := req.Restrictions["HIERARCHY_UNIQUE_NAME"]
	levelFilter := req.Restrictions["LEVEL_UNIQUE_NAME"]
	propNameFilter := req.Restrictions["PROPERTY_NAME"]
	propertyNames := []string{"KEY0", "NAME", "MEMBER_VALUE"}
	for _, cube := range h.filteredCubes(req.Restrictions["CUBE_NAME"]) {
		for _, dim := range cube.Dimensions {
			dimU := fmt.Sprintf("[%s]", dim.Name)
			if !matchesIdentifier(dimFilter, dimU, dim.Name) {
				continue
			}
			for _, level := range dim.Hierarchy {
				if !isLevelVisible(dim, level) {
					continue
				}
				hierU := fmt.Sprintf("[%s].[%s]", dim.Name, level.Name)
				if !matchesIdentifier(hierFilter, hierU, level.Name) {
					continue
				}
				levelRows := []struct {
					levelU string
					dbType string
				}{
					{levelU: hierU + ".[(All)]", dbType: "130"},
					{levelU: fmt.Sprintf("%s.[%s]", hierU, level.Name), dbType: h.levelDBType(cube, level.Column)},
				}
				for _, levelRow := range levelRows {
					if !matchesIdentifier(levelFilter, levelRow.levelU, level.Name, "(All)") {
						continue
					}
					for _, propName := range propertyNames {
						if !matchesIdentifier(propNameFilter, propName) {
							continue
						}
						dataType := "130"
						if propName == "MEMBER_VALUE" {
							dataType = levelRow.dbType
						}
						rows = append(rows, map[string]string{
							"CATALOG_NAME":          h.catalogName(),
							"CUBE_NAME":             cube.Name,
							"DIMENSION_UNIQUE_NAME": dimU,
							"HIERARCHY_UNIQUE_NAME": hierU,
							"LEVEL_UNIQUE_NAME":     levelRow.levelU,
							"PROPERTY_TYPE":         "1",
							"PROPERTY_NAME":         propName,
							"PROPERTY_CAPTION":      propName,
							"DATA_TYPE":             dataType,
							"PROPERTY_ORIGIN":       "2",
							"PROPERTY_IS_VISIBLE":   "true",
						})
					}
				}
			}
		}
		if dataLimitHierarchyMatches(dimFilter, hierFilter) {
			rows = append(rows, h.schemaDataLimitPropertyRows(cube.Name, levelFilter, propNameFilter)...)
		}
	}
	return rows
}

func (h *Handler) schemaMeasureGroups(req Request) []map[string]string {
	rows := []map[string]string{}
	mgFilter := req.Restrictions["MEASUREGROUP_NAME"]
	for _, cube := range h.filteredCubes(req.Restrictions["CUBE_NAME"]) {
		if len(visibleMeasures(cube)) == 0 {
			continue
		}
		groupName := measureGroupName(cube)
		if !matchesIdentifier(mgFilter, groupName) {
			continue
		}
		rows = append(rows, map[string]string{
			"CATALOG_NAME":         h.catalogName(),
			"CUBE_NAME":            cube.Name,
			"MEASUREGROUP_NAME":    groupName,
			"MEASUREGROUP_CAPTION": groupName,
			"IS_WRITE_ENABLED":     "false",
			"DESCRIPTION":          "",
		})
	}
	return rows
}

func (h *Handler) schemaMeasureGroupDimensions(req Request) []map[string]string {
	rows := []map[string]string{}
	mgFilter := req.Restrictions["MEASUREGROUP_NAME"]
	for _, cube := range h.filteredCubes(req.Restrictions["CUBE_NAME"]) {
		if len(visibleMeasures(cube)) == 0 {
			continue
		}
		groupName := measureGroupName(cube)
		if !matchesIdentifier(mgFilter, groupName) {
			continue
		}
		rows = append(rows, map[string]string{
			"CATALOG_NAME":                h.catalogName(),
			"CUBE_NAME":                   cube.Name,
			"MEASUREGROUP_NAME":           groupName,
			"MEASUREGROUP_CARDINALITY":    "ONE",
			"DIMENSION_UNIQUE_NAME":       "[Measures]",
			"DIMENSION_CARDINALITY":       "MANY",
			"DIMENSION_IS_VISIBLE":        "true",
			"DIMENSION_GRANULARITY":       "[Measures]",
			"DIMENSION_IS_FACT_DIMENSION": "true",
		})
		for _, dim := range cube.Dimensions {
			firstHier := "[" + dim.Name + "]"
			for _, level := range dim.Hierarchy {
				if !isLevelVisible(dim, level) {
					continue
				}
				firstHier = fmt.Sprintf("[%s].[%s]", dim.Name, level.Name)
				break
			}
			rows = append(rows, map[string]string{
				"CATALOG_NAME":                h.catalogName(),
				"CUBE_NAME":                   cube.Name,
				"MEASUREGROUP_NAME":           groupName,
				"MEASUREGROUP_CARDINALITY":    "ONE",
				"DIMENSION_UNIQUE_NAME":       "[" + dim.Name + "]",
				"DIMENSION_CARDINALITY":       "MANY",
				"DIMENSION_IS_VISIBLE":        "true",
				"DIMENSION_GRANULARITY":       firstHier,
				"DIMENSION_IS_FACT_DIMENSION": "false",
			})
		}
		rows = append(rows, map[string]string{
			"CATALOG_NAME":                h.catalogName(),
			"CUBE_NAME":                   cube.Name,
			"MEASUREGROUP_NAME":           groupName,
			"MEASUREGROUP_CARDINALITY":    "ONE",
			"DIMENSION_UNIQUE_NAME":       datalimit.DimensionUniqueName(),
			"DIMENSION_CARDINALITY":       "ONE",
			"DIMENSION_IS_VISIBLE":        "true",
			"DIMENSION_GRANULARITY":       datalimit.HierarchyUniqueName(),
			"DIMENSION_IS_FACT_DIMENSION": "false",
		})
	}
	return rows
}

func measureAggregator(agg string) string {
	switch strings.ToLower(strings.TrimSpace(agg)) {
	case "sum":
		return "1"
	case "count":
		return "2"
	case "min":
		return "3"
	case "max":
		return "4"
	case "avg", "average":
		return "5"
	case "distinctcount":
		return "11"
	default:
		return "0"
	}
}

func dimensionType(dim model.DimensionConfig) string {
	if strings.EqualFold(strings.TrimSpace(dim.Type), "time") {
		return "1"
	}
	return "3"
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func (h *Handler) filteredCubes(cubeName string) []model.CubeConfig {
	if strings.TrimSpace(cubeName) == "" {
		source := h.cubes()
		out := make([]model.CubeConfig, len(source))
		copy(out, source)
		return out
	}
	out := []model.CubeConfig{}
	for _, cube := range h.cubes() {
		if matchesIdentifier(cubeName, cube.Name, "["+cube.Name+"]") {
			out = append(out, cube)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (h *Handler) catalogName() string {
	if h.Config == nil || strings.TrimSpace(h.Config.Catalog) == "" {
		return "auto"
	}
	return h.Config.Catalog
}

func (h *Handler) cubes() []model.CubeConfig {
	if h.Config == nil {
		return nil
	}
	return h.Config.Cubes
}

func (h *Handler) isCacheable(requestType string) bool {
	switch requestType {
	case "DISCOVER_DATASOURCES",
		"DISCOVER_PROPERTIES",
		"DISCOVER_SCHEMA_ROWSETS",
		"DBSCHEMA_CATALOGS",
		"MDSCHEMA_CUBES",
		"MDSCHEMA_DIMENSIONS",
		"MDSCHEMA_HIERARCHIES",
		"MDSCHEMA_LEVELS",
		"MDSCHEMA_MEASURES",
		"MDSCHEMA_PROPERTIES",
		"MDSCHEMA_MEASUREGROUPS",
		"MDSCHEMA_MEASUREGROUP_DIMENSIONS",
		"DISCOVER_CSDL_METADATA":
		return true
	default:
		return false
	}
}

func (h *Handler) cacheKey(requestType string, restrictions map[string]string) string {
	keys := make([]string, 0, len(restrictions))
	for key := range restrictions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(requestType)
	for _, key := range keys {
		b.WriteString("|")
		b.WriteString(key)
		b.WriteString("=")
		b.WriteString(strings.TrimSpace(restrictions[key]))
	}
	return b.String()
}

func (h *Handler) cacheGet(key string) ([]byte, bool) {
	h.cacheMu.RLock()
	defer h.cacheMu.RUnlock()
	value, ok := h.responseCache[key]
	if !ok {
		return nil, false
	}
	out := make([]byte, len(value))
	copy(out, value)
	return out, true
}

func (h *Handler) cacheSet(key string, payload []byte) {
	h.cacheMu.Lock()
	defer h.cacheMu.Unlock()
	value := make([]byte, len(payload))
	copy(value, payload)
	h.responseCache[key] = value
}

func (h *Handler) approxDistinct(table string, column string) (int, error) {
	cacheKey := cardinalityCacheKey(table, column)
	if value, ok := h.getCachedApproxDistinct(cacheKey); ok {
		return value, nil
	}
	if h.Backend == nil {
		return 0, fmt.Errorf("backend unavailable")
	}
	value, err := h.Backend.GetApproxCountDistinct(table, column)
	if err != nil {
		return 0, err
	}
	h.setCachedApproxDistinct(cacheKey, value)
	return value, nil
}

func (h *Handler) getCachedApproxDistinct(key string) (int, bool) {
	h.memberCacheMu.RLock()
	defer h.memberCacheMu.RUnlock()
	value, ok := h.cardinalityCache[key]
	return value, ok
}

func (h *Handler) setCachedApproxDistinct(key string, value int) {
	h.memberCacheMu.Lock()
	defer h.memberCacheMu.Unlock()
	h.cardinalityCache[key] = value
}

func (h *Handler) getCachedDistinctValues(key string) ([]string, bool) {
	h.memberCacheMu.RLock()
	defer h.memberCacheMu.RUnlock()
	value, ok := h.distinctValueCache[key]
	if !ok {
		return nil, false
	}
	out := make([]string, len(value))
	copy(out, value)
	return out, true
}

func (h *Handler) setCachedDistinctValues(key string, values []string) {
	out := make([]string, len(values))
	copy(out, values)
	h.memberCacheMu.Lock()
	defer h.memberCacheMu.Unlock()
	h.distinctValueCache[key] = out
}
