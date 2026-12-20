package infer

import (
	"fmt"
	"strings"

	"piv/internal/model"
	"piv/internal/sql"
)

// ModelBuilder infers cube metadata from source tables.
type ModelBuilder struct {
	Backend     sql.Backend
	BackendName string
	SourcePath  string
}

// NewModelBuilder creates a model builder for one backend.
func NewModelBuilder(backend sql.Backend, backendName string, sourcePath string) *ModelBuilder {
	if strings.TrimSpace(backendName) == "" {
		backendName = "duckdb"
	}
	if strings.TrimSpace(sourcePath) == "" {
		sourcePath = ":memory:"
	}
	return &ModelBuilder{
		Backend:     backend,
		BackendName: backendName,
		SourcePath:  sourcePath,
	}
}

// Build infers a model for a source table.
func (b *ModelBuilder) Build(table string, catalog string) (*model.CatalogConfig, error) {
	return b.BuildAuto(table, catalog)
}

// BuildFlat builds one-dimension flat model.
func (b *ModelBuilder) BuildFlat(table string, catalog string) (*model.CatalogConfig, error) {
	if b == nil || b.Backend == nil {
		return nil, fmt.Errorf("model builder backend is nil")
	}
	table = strings.TrimSpace(table)
	if table == "" {
		return nil, fmt.Errorf("table name is required")
	}
	if strings.TrimSpace(catalog) == "" {
		catalog = "auto"
	}

	rows, err := sql.TableColumns(b.Backend, table)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("no columns found for table: %s", table)
	}

	levels := make([]model.LevelConfig, 0, len(rows))
	measures := []model.MeasureConfig{
		{
			Name:         "Row Count",
			Column:       "*",
			Aggregation:  "count",
			FormatString: "#,##0",
			Visible:      true,
		},
	}
	for _, row := range rows {
		columnName := strings.TrimSpace(fmt.Sprintf("%v", row["column_name"]))
		if columnName == "" {
			continue
		}

		levels = append(levels, model.LevelConfig{
			Name:   columnName,
			Column: columnName,
		})
	}
	if len(levels) == 0 {
		return nil, fmt.Errorf("no usable columns found for table: %s", table)
	}

	cubeName := titleCase(strings.ReplaceAll(table, "_", " "))
	return &model.CatalogConfig{
		Catalog: catalog,
		Cubes: []model.CubeConfig{
			{
				Name: cubeName,
				Source: model.SourceConfig{
					DuckDB: map[string]any{
						"path":  b.SourcePath,
						"table": table,
					},
				},
				Measures: measures,
				Dimensions: []model.DimensionConfig{
					{
						Name:      cubeName,
						Type:      "regular",
						Hierarchy: levels,
					},
				},
			},
		},
	}, nil
}

// BuildAuto builds product defaults for a user-provided flat file.
func (b *ModelBuilder) BuildAuto(table string, catalog string) (*model.CatalogConfig, error) {
	if b == nil || b.Backend == nil {
		return nil, fmt.Errorf("model builder backend is nil")
	}
	table = strings.TrimSpace(table)
	if table == "" {
		return nil, fmt.Errorf("table name is required")
	}
	if strings.TrimSpace(catalog) == "" {
		catalog = "auto"
	}
	columns, err := b.tableColumns(table)
	if err != nil {
		return nil, err
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("no columns found for table: %s", table)
	}

	cubeName := titleCase(strings.ReplaceAll(table, "_", " "))
	measures := []model.MeasureConfig{rowCountMeasure()}
	generatedTime := generatedTimeColumns(columns)

	for _, col := range columns {
		if _, generated := generatedTime[strings.ToLower(col.Name)]; generated {
			continue
		}
		if isNumericType(col.DataType) {
			measures = append(measures, measuresForNumericColumn(col)...)
		}
	}

	levels := make([]model.LevelConfig, 0, len(columns))
	levelNames := map[string]struct{}{}
	for _, col := range columns {
		nameKey := strings.ToLower(col.Name)
		if _, generated := generatedTime[nameKey]; generated {
			continue
		}
		if HasCalendarDate(col.DataType) {
			levels = appendTimeLevels(levels, levelNames, col, generatedTime)
			continue
		}
		levels = appendSourceLevel(levels, levelNames, col.Name, col.Name)
	}
	if len(levels) == 0 {
		levels = appendSourceLevel(levels, levelNames, "All Rows", columns[0].Name)
	}
	// Keep the original caption for dragging the column onto either axis.
	// Reserve all source labels first, including any named "Sum of X".
	for i := range measures {
		if measures[i].Aggregation == "sum" {
			measures[i].FieldCaption = uniqueLevelName("Sum of "+measures[i].Name, levelNames)
		}
	}
	dimensions := []model.DimensionConfig{{
		Name:      cubeName,
		Type:      "regular",
		Hierarchy: levels,
	}}

	return &model.CatalogConfig{
		Catalog: catalog,
		Cubes: []model.CubeConfig{
			{
				Name: cubeName,
				Source: model.SourceConfig{
					DuckDB: map[string]any{
						"path":  b.SourcePath,
						"table": table,
					},
				},
				Measures:   measures,
				Dimensions: dimensions,
			},
		},
	}, nil
}

type columnInfo struct {
	Name     string
	DataType string
}

func (b *ModelBuilder) tableColumns(table string) ([]columnInfo, error) {
	rows, err := sql.TableColumns(b.Backend, table)
	if err != nil {
		return nil, err
	}
	columns := make([]columnInfo, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(fmt.Sprintf("%v", row["column_name"]))
		if name == "" {
			continue
		}
		columns = append(columns, columnInfo{
			Name:     name,
			DataType: strings.ToUpper(strings.TrimSpace(fmt.Sprintf("%v", row["data_type"]))),
		})
	}
	return columns, nil
}

func rowCountMeasure() model.MeasureConfig {
	return model.MeasureConfig{
		Name:         "Row Count",
		Column:       "*",
		Aggregation:  "count",
		FormatString: "#,##0",
		Visible:      true,
	}
}

func measureForColumn(col columnInfo) model.MeasureConfig {
	return model.MeasureConfig{
		Name:         col.Name,
		Column:       col.Name,
		Aggregation:  aggregationForColumnName(col.Name),
		FormatString: formatForColumnName(col.Name),
		Visible:      true,
	}
}

func aggregationForColumnName(name string) string {
	return "sum"
}

// Display folders for the secondary measures inferred per numeric column.
// Excel cannot change an OLAP measure's aggregation in Value Field Settings,
// so the alternatives have to exist as their own measures; folders keep the
// field list readable on wide files.
const (
	averageMeasureFolder       = "Average"
	minimumMeasureFolder       = "Minimum"
	maximumMeasureFolder       = "Maximum"
	distinctCountMeasureFolder = "Distinct Count"
)

// measuresForNumericColumn returns the inferred measures for one numeric
// column. Identifier-like columns (order_id, invoice_number, ...) are keys, so
// summing or averaging them is meaningless; they get a distinct count instead
// and stay available as row/column fields. Other numeric columns keep the
// column-named SUM measure (saved workbooks reference it) plus Average,
// Minimum, and Maximum variants.
func measuresForNumericColumn(col columnInfo) []model.MeasureConfig {
	if IsKeyLikeColumnName(col.Name) {
		return []model.MeasureConfig{{
			Name:          "Distinct " + col.Name,
			Column:        col.Name,
			Aggregation:   "distinctcount",
			FormatString:  "#,##0",
			Visible:       true,
			DisplayFolder: distinctCountMeasureFolder,
		}}
	}
	sum := measureForColumn(col)
	format := sum.FormatString
	return []model.MeasureConfig{
		sum,
		{Name: "Average of " + col.Name, Column: col.Name, Aggregation: "avg", FormatString: averageFormat(format), Visible: true, DisplayFolder: averageMeasureFolder},
		{Name: "Min of " + col.Name, Column: col.Name, Aggregation: "min", FormatString: format, Visible: true, DisplayFolder: minimumMeasureFolder},
		{Name: "Max of " + col.Name, Column: col.Name, Aggregation: "max", FormatString: format, Visible: true, DisplayFolder: maximumMeasureFolder},
	}
}

// averageFormat keeps percentage formats but gives integer-count formats
// decimals, since the average of whole numbers rarely is one.
func averageFormat(format string) string {
	if format == "#,##0" {
		return "#,##0.00"
	}
	return format
}

func formatForColumnName(name string) string {
	n := normalizedName(name)
	switch {
	case strings.Contains(n, "revenue"), strings.Contains(n, "cost"), strings.Contains(n, "amount"), strings.Contains(n, "price"):
		return "#,##0.00"
	case strings.Contains(n, "rate"), strings.Contains(n, "pct"), strings.Contains(n, "percent"):
		return "0.00%"
	case strings.Contains(n, "count"), strings.HasSuffix(n, "_qty"), strings.Contains(n, "quantity"):
		return "#,##0"
	default:
		return "#,##0.00"
	}
}

func isIdentifierColumnName(name string) bool {
	n := normalizedName(name)
	if n == "id" || n == "identifier" || n == "number" {
		return true
	}
	return strings.HasPrefix(n, "id_") ||
		strings.HasSuffix(n, "_id") ||
		strings.Contains(n, "_identifier") ||
		strings.HasSuffix(n, "_number") ||
		strings.HasSuffix(n, "_no")
}

// IsKeyLikeColumnName reports numeric columns that identify or label rows
// (order_id, invoice_number, year, zip) rather than measure them. Such columns
// are never summed.
func IsKeyLikeColumnName(name string) bool {
	return isIdentifierColumnName(name) || isCodeColumnName(name)
}

// isCodeColumnName reports numeric columns that label rows rather than
// measure them (years, postal codes); like identifiers they are counted, not
// summed.
func isCodeColumnName(name string) bool {
	switch normalizedName(name) {
	case "year", "fiscal_year", "zip", "zipcode", "zip_code", "postal_code", "postcode":
		return true
	}
	return false
}

func isNumericType(dataType string) bool {
	t := strings.ToUpper(strings.TrimSpace(dataType))
	if strings.Contains(t, "BOOL") || strings.Contains(t, "DATE") || strings.Contains(t, "TIME") {
		return false
	}
	for _, marker := range []string{"INT", "DECIMAL", "NUMERIC", "DOUBLE", "FLOAT", "REAL"} {
		if strings.Contains(t, marker) {
			return true
		}
	}
	return false
}

// HasCalendarDate excludes clock-only TIME values and nested types.
func HasCalendarDate(dataType string) bool {
	t := strings.ToUpper(strings.TrimSpace(dataType))
	switch t {
	case "DATE", "TIMESTAMP", "TIMESTAMP_S", "TIMESTAMP_MS", "TIMESTAMP_NS", "TIMESTAMPTZ", "TIMESTAMP WITH TIME ZONE", "TIMESTAMP WITHOUT TIME ZONE":
		return true
	}
	return false
}

func generatedTimeColumns(columns []columnInfo) map[string]string {
	names := map[string]struct{}{}
	for _, col := range columns {
		names[strings.ToLower(col.Name)] = struct{}{}
	}
	out := map[string]string{}
	for _, col := range columns {
		if !HasCalendarDate(col.DataType) {
			continue
		}
		for _, suffix := range []string{" Year", " Quarter", " Month"} {
			name := col.Name + suffix
			if _, ok := names[strings.ToLower(name)]; ok {
				out[strings.ToLower(name)] = col.Name
			}
		}
	}
	return out
}

func timeDimensionForColumn(col columnInfo, generated map[string]string) model.DimensionConfig {
	levels := []model.LevelConfig{}
	for _, item := range []struct {
		Name string
		Col  string
	}{
		{"Year", col.Name + " Year"},
		{"Quarter", col.Name + " Quarter"},
		{"Month", col.Name + " Month"},
	} {
		if generated[strings.ToLower(item.Col)] == col.Name {
			levels = append(levels, model.LevelConfig{Name: item.Name, Column: item.Col, Visible: true})
		}
	}
	levels = append(levels, model.LevelConfig{Name: col.Name, Column: col.Name, Visible: true})
	return model.DimensionConfig{
		Name:      col.Name,
		Type:      "time",
		Hierarchy: levels,
	}
}

func appendTimeLevels(levels []model.LevelConfig, usedNames map[string]struct{}, col columnInfo, generated map[string]string) []model.LevelConfig {
	for _, item := range []struct {
		Name string
		Col  string
	}{
		{"Year", col.Name + " Year"},
		{"Quarter", col.Name + " Quarter"},
		{"Month", col.Name + " Month"},
	} {
		if generated[strings.ToLower(item.Col)] == col.Name {
			levels = appendSourceLevel(levels, usedNames, item.Name, item.Col)
		}
	}
	return appendSourceLevel(levels, usedNames, col.Name, col.Name)
}

func appendSourceLevel(levels []model.LevelConfig, usedNames map[string]struct{}, name string, column string) []model.LevelConfig {
	return append(levels, model.LevelConfig{
		Name:    uniqueLevelName(name, usedNames),
		Column:  column,
		Visible: true,
	})
}

func uniqueLevelName(name string, used map[string]struct{}) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Field"
	}
	base := name
	for i := 2; ; i++ {
		key := strings.ToLower(name)
		if _, exists := used[key]; !exists {
			used[key] = struct{}{}
			return name
		}
		name = fmt.Sprintf("%s %d", base, i)
	}
}

func detectNamedHierarchies(columns []columnInfo, generated map[string]string) []model.DimensionConfig {
	lookup := map[string]columnInfo{}
	for _, col := range columns {
		if _, skip := generated[strings.ToLower(col.Name)]; skip || isNumericType(col.DataType) || HasCalendarDate(col.DataType) {
			continue
		}
		lookup[normalizedName(col.Name)] = col
	}
	specs := []struct {
		Dim    string
		Levels []hierarchyLevelSpec
	}{
		{"Geography", []hierarchyLevelSpec{
			{"Country", []string{"country", "country_name"}},
			{"Region", []string{"region", "state", "province"}},
			{"City", []string{"city", "city_name"}},
		}},
		{"Product", []hierarchyLevelSpec{
			{"Category", []string{"category", "product_category", "product_cat"}},
			{"Subcategory", []string{"subcategory", "sub_category", "product_subcategory", "product_sub_category"}},
			{"Product", []string{"product_name", "product", "item_name", "sku"}},
		}},
		{"Organization", []hierarchyLevelSpec{
			{"Division", []string{"division", "org_division", "business_unit"}},
			{"Department", []string{"department", "dept", "team_department"}},
			{"Team", []string{"team", "group", "workgroup"}},
		}},
	}
	out := []model.DimensionConfig{}
	for _, spec := range specs {
		levels := []model.LevelConfig{}
		for _, wanted := range spec.Levels {
			col, ok := lookupFirstAlias(lookup, wanted.Aliases)
			if !ok {
				continue
			}
			levels = append(levels, model.LevelConfig{Name: wanted.Name, Column: col.Name, Visible: true})
		}
		if len(levels) < 2 {
			continue
		}
		out = append(out, model.DimensionConfig{Name: spec.Dim, Type: "regular", Hierarchy: levels})
	}
	return out
}

type hierarchyLevelSpec struct {
	Name    string
	Aliases []string
}

func lookupFirstAlias(lookup map[string]columnInfo, aliases []string) (columnInfo, bool) {
	for _, alias := range aliases {
		if col, ok := lookup[normalizedName(alias)]; ok {
			return col, true
		}
	}
	return columnInfo{}, false
}

func normalizedName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	replacer := strings.NewReplacer(" ", "_", "-", "_", ".", "_")
	name = replacer.Replace(name)
	for strings.Contains(name, "__") {
		name = strings.ReplaceAll(name, "__", "_")
	}
	return strings.Trim(name, "_")
}

func titleCase(text string) string {
	text = strings.ReplaceAll(strings.TrimSpace(text), "_", " ")
	parts := strings.Fields(text)
	for i := range parts {
		if parts[i] == "" {
			continue
		}
		runes := []rune(parts[i])
		runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
		parts[i] = string(runes)
	}
	if len(parts) == 0 {
		return "Model"
	}
	return strings.Join(parts, " ")
}
