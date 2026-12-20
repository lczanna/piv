package execute

import (
	"fmt"
	"strings"

	"piv/internal/datalimit"
	"piv/internal/mdx"
	"piv/internal/sql"
)

// Show Details always reads the underlying facts, never the collapsed
// preview or a learned summary. Only visible, model-backed fields are sent.
func (h *Handler) drillthrough(req Request, statement string) ([]byte, error) {
	d, err := mdx.ParseDrillthrough(statement)
	if err != nil {
		return nil, err
	}
	if h.Config == nil || h.Backend == nil {
		return nil, fmt.Errorf("Show Details needs a loaded file")
	}
	cube := h.Config.FindCube(d.Cube)
	if cube == nil {
		return nil, fmt.Errorf("Unknown cube: %s", d.Cube)
	}
	table, err := cube.GetTable("duckdb")
	if err != nil {
		return nil, err
	}
	var columns []string
	numeric := make(map[string]bool)
	for _, dim := range cube.Dimensions {
		for _, level := range dim.Hierarchy {
			if level.Visible && level.Column != "" {
				columns = append(columns, level.Column)
			}
		}
	}
	for _, measure := range cube.Measures {
		if measure.Visible && measure.Column != "" && measure.Column != "*" {
			columns = append(columns, measure.Column)
			if strings.EqualFold(measure.Aggregation, "sum") {
				numeric[measure.Column] = true
			}
		}
	}
	columns = uniqueOrdered(columns)
	if len(columns) == 0 {
		return nil, fmt.Errorf("no visible source columns for Show Details")
	}
	var predicates []string
	for _, ref := range d.Members {
		if ref.IsMeasures() {
			if m := cube.FindMeasure(ref.Hierarchy); m == nil || !m.Visible {
				return nil, fmt.Errorf("unknown measure for Show Details")
			}
			continue
		}
		if ref.Dimension == datalimit.DimensionName && ref.Hierarchy == datalimit.HierarchyName {
			if ref.HasMemberKey {
				if _, ok := datalimit.MemberLimit(ref.Member); !ok {
					return nil, fmt.Errorf("unknown Data Limit option for Show Details")
				}
			}
			continue
		}
		dim, level := cube.FindLevel(ref.Dimension, ref.Hierarchy)
		if dim == nil || dim.Name != ref.Dimension || level == nil || !level.Visible || (ref.Level != "" && ref.Level != level.Name) {
			return nil, fmt.Errorf("unknown field in Show Details: %s", ref.Hierarchy)
		}
		if !ref.HasMemberKey {
			continue
		}
		if strings.HasPrefix(ref.Member, "Others (") {
			return nil, fmt.Errorf("select a specific item to see its details. Others combines multiple items")
		}
		predicates = append(predicates, sql.DetailPredicate(level.Column, ref.Member))
	}
	limit := min(10000, envInt("PIV_DETAIL_ROWS", 1000, 1))
	if d.MaxRows > 0 {
		limit = min(limit, d.MaxRows)
	}
	// Let DuckDB format raw decimals and clock-only TIME values. A Go
	// time.Time would put a synthetic calendar date on the latter. Keep
	// identifier fields as text so Excel cannot round long IDs.
	detailColumns := buildTabularColumns(columns)
	projected := make([]string, len(columns))
	for i, col := range columns {
		detailColumns[i].Numeric = numeric[col]
		name := qIdent(col)
		projected[i] = "CAST(" + name + " AS VARCHAR) AS " + name
	}
	query := "SELECT " + strings.Join(projected, ", ") + " FROM " + qIdent(table)
	if len(predicates) > 0 {
		query += " WHERE " + strings.Join(predicates, " AND ")
	}
	query += fmt.Sprintf(" LIMIT %d", limit)
	if err := requestContext(req).Err(); err != nil {
		return nil, err
	}
	rows, err := h.Backend.Execute(query)
	if err != nil {
		return nil, err
	}
	return renderTabularRowsetWithColumnsBody(detailColumns, len(rows), func(b *strings.Builder, cols []tabularColumn) {
		for _, row := range rows {
			b.WriteString("<row>")
			for _, col := range cols {
				appendTabularRowValue(b, col, row[col.Logical])
			}
			b.WriteString("</row>")
		}
	})
}
