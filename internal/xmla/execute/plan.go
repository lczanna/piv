package execute

import "piv/internal/sql"

// LayoutPlan stores parsed layout metadata shared across renderers.
type LayoutPlan struct {
	ColumnDims      []string
	RowDims         []string
	ColumnLevels    []sql.DimensionLevel
	RowLevels       []sql.DimensionLevel
	MeasureAliases  []string
	MeasureCaptions []string

	// SuppressMeasureAxisFallback keeps metadata/member-list probes with an
	// intentionally empty dimensional axis from being rewritten as a measure
	// axis. Excel page-filter dropdowns depend on leaf .Children probes staying
	// empty when the selected member has CHILDREN_CARDINALITY=0.
	SuppressMeasureAxisFallback bool
}

// BuildLayoutPlan derives render metadata from translated query information.
func BuildLayoutPlan(translated *sql.TranslatedQuery) LayoutPlan {
	if translated == nil {
		return LayoutPlan{}
	}

	aliases := uniqueOrdered(translated.Measures)
	captions := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		caption := translated.MeasureDisplayNames[alias]
		if caption == "" {
			caption = alias
		}
		captions = append(captions, caption)
	}
	return LayoutPlan{
		ColumnDims:      append([]string{}, translated.ColumnDimensions...),
		RowDims:         append([]string{}, translated.RowDimensions...),
		ColumnLevels:    append([]sql.DimensionLevel{}, translated.ColumnDimensionLevels...),
		RowLevels:       append([]sql.DimensionLevel{}, translated.RowDimensionLevels...),
		MeasureAliases:  aliases,
		MeasureCaptions: captions,
	}
}
