package execute

import (
	"fmt"
	"strings"

	"piv/internal/model"
	sqlbackend "piv/internal/sql"
)

// For a two-field drill where every parent is visible, the parent and
// child queries already know both exact counts. Keep the first hidden
// child as well, since it supplies the Others member's key.
func (r *stagedPrelimitRunner) drillWindow(cube *model.CubeConfig, t *sqlbackend.TranslatedQuery, req prelimitedAxisRequest, limit int) ([]*sqlbackend.ColumnarResult, int) {
	if len(req.aliases) != 2 || limit > 10000 || cubeSourceGeneration(cube) == "" ||
		strings.TrimSpace(t.HavingSQL) != "" || !dataLimitAllMeasuresCanSubtract(req.measureAliases, t) ||
		!envBool("PIV_DATA_LIMIT_DRILL_TOPN", true) {
		return nil, 0
	}
	for _, alias := range append(append([]string{}, req.aliases...), req.measureAliases...) {
		if strings.EqualFold(alias, dataLimitSQLRankColumn) || strings.EqualFold(alias, dataLimitSQLChildCountColumn) {
			return nil, 0
		}
	}
	if count, ok := lookupStagedDepthCount(stagedLevelCountCacheKey(cube, t, req.aliases[:1]), cube, t, req.aliases[:1]); ok && count.Count > limit {
		return nil, 0
	}
	if r.drill != nil && !r.speculative {
		if rows, leaves := r.joinDrill(cube, t, req, limit); rows != nil {
			return rows, leaves
		}
	}

	parents, err := executeStagedPerParentDepthRows(r, t, req.aliases, 1, limit, req.measureAliases, nil)
	if err != nil || parents == nil || parents.RowCount() == 0 || parents.RowCount() > limit ||
		intColumnValue(parents, 0, dataLimitSQLChildCountColumn) != parents.RowCount() {
		return nil, 0
	}
	// Bound the number of entries held by per-group heaps even when
	// the user has disabled the usual nested preview budget.
	perParent := stagedPerParentDepthVisibleLimit(2, limit, parents.RowCount())
	if (perParent+1)*parents.RowCount() > 20000 {
		return nil, 0
	}
	children, err := r.drillChildren(cube, t, req, perParent+1)
	if err != nil || children == nil {
		// A backend without ordered top-N aggregates can use the window path.
		return nil, 0
	}
	leafCount, seen := 0, 0
	for i := 0; i < children.RowCount(); i++ {
		if intColumnValue(children, i, dataLimitSQLRankColumn) == 1 {
			leafCount += intColumnValue(children, i, dataLimitSQLChildCountColumn)
			seen++
		}
	}
	if seen != parents.RowCount() || leafCount < children.RowCount() {
		return nil, 0
	}
	return []*sqlbackend.ColumnarResult{parents, children}, leafCount
}

// Aggregate the full set of pairs once. The sort key is the same as
// the window query's ORDER BY, including nulls and the secondary key.
// Packing the row keeps null child keys and all measures together.
// Only the short lists go through the final row_number window.
func drillTopSQL(t *sqlbackend.TranslatedQuery, req prelimitedAxisRequest, take int) string {
	return drillSQL(t, req, take, t.SourceSQL, false)
}

func drillSQL(t *sqlbackend.TranslatedQuery, req prelimitedAxisRequest, take int, source string, encoded bool) string {
	parent, child := req.aliases[0], req.aliases[1]
	group := []string{t.DimensionSQL[parent] + " AS p", t.DimensionSQL[child] + " AS k"}
	fields := []string{"k := k"}
	output := []string{"p AS " + qIdent(parent), "item.k AS " + qIdent(child)}
	if encoded {
		// Restore the original physical types before returning Arrow columns.
		output = []string{"p::VARCHAR AS " + qIdent(parent), "item.k::VARCHAR AS " + qIdent(child)}
	}
	for i, alias := range req.measureAliases {
		col := fmt.Sprintf("v%d", i)
		group = append(group, t.MeasureSQL[alias]+" AS "+col)
		fields = append(fields, col+" := "+col)
		output = append(output, "item."+col+" AS "+qIdent(alias))
	}
	where := ""
	if condition := strings.TrimSpace(t.WhereSQL); condition != "" {
		where = " WHERE " + condition
	}
	return fmt.Sprintf(`WITH __piv_pairs AS (
 SELECT %s FROM %s%s GROUP BY 1, 2
), __piv_top AS (
 SELECT p, COUNT(*) AS n,
   UNNEST(arg_min(struct_pack(%s),
     create_sort_key(v0, 'DESC NULLS LAST', k, 'ASC NULLS FIRST'), %d)) AS item
 FROM __piv_pairs GROUP BY p
)
SELECT %s,
 ROW_NUMBER() OVER (PARTITION BY p ORDER BY item.v0 DESC NULLS LAST, item.k NULLS FIRST) AS %s,
 n AS %s
FROM __piv_top ORDER BY 1 NULLS FIRST, %s`,
		strings.Join(group, ", "), source, where, strings.Join(fields, ", "), take,
		strings.Join(output, ", "), qIdent(dataLimitSQLRankColumn), qIdent(dataLimitSQLChildCountColumn), qIdent(dataLimitSQLRankColumn))
}
