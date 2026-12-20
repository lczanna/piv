package execute

import (
	"sort"

	"piv/internal/sql"
)

type renderResultSource interface {
	RowCount() int
	Columns() []string
	DistinctKeys(aliases []string, sortFallback bool) [][]string
	Value(rowIdx int, alias string) (any, bool)
	StringValue(rowIdx int, alias string) string
}

type rowRenderResultSource struct {
	rows       []sql.Row
	stringRows []map[string]string
	columns    []string
}

func newRowRenderResultSource(rows []sql.Row) *rowRenderResultSource {
	return &rowRenderResultSource{rows: rows}
}

func newRowRenderResultSourceWithStrings(rows []sql.Row, stringRows []map[string]string) *rowRenderResultSource {
	return &rowRenderResultSource{
		rows:       rows,
		stringRows: stringRows,
	}
}

func (s *rowRenderResultSource) RowCount() int {
	if s == nil {
		return 0
	}
	return len(s.rows)
}

func (s *rowRenderResultSource) Columns() []string {
	if s == nil {
		return nil
	}
	if s.columns != nil {
		return append([]string(nil), s.columns...)
	}
	seen := map[string]struct{}{}
	cols := make([]string, 0)
	for _, row := range s.rows {
		for key := range row {
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			cols = append(cols, key)
		}
	}
	sort.Strings(cols)
	s.columns = cols
	return append([]string(nil), cols...)
}

func (s *rowRenderResultSource) DistinctKeys(aliases []string, sortFallback bool) [][]string {
	if s == nil {
		return distinctKeys(nil, aliases, sortFallback)
	}
	s.ensureStringRows()
	return distinctKeys(s.stringRows, aliases, sortFallback)
}

func (s *rowRenderResultSource) Value(rowIdx int, alias string) (any, bool) {
	if s == nil || rowIdx < 0 || rowIdx >= len(s.rows) {
		return nil, false
	}
	value, ok := s.rows[rowIdx][alias]
	return value, ok
}

func (s *rowRenderResultSource) StringValue(rowIdx int, alias string) string {
	if s == nil || rowIdx < 0 || rowIdx >= len(s.rows) {
		return ""
	}
	s.ensureStringRows()
	if rowIdx >= len(s.stringRows) {
		return ""
	}
	return s.stringRows[rowIdx][alias]
}

func (s *rowRenderResultSource) ensureStringRows() {
	if s == nil || s.stringRows != nil {
		return
	}
	s.stringRows = stringifyRows(s.rows)
}

type columnRenderResultSource struct {
	result        *sql.ColumnarResult
	stringColumns map[string][]string
}

func newColumnRenderResultSource(result *sql.ColumnarResult) *columnRenderResultSource {
	return &columnRenderResultSource{
		result:        result,
		stringColumns: map[string][]string{},
	}
}

func (s *columnRenderResultSource) RowCount() int {
	if s == nil || s.result == nil {
		return 0
	}
	return s.result.RowCount()
}

func (s *columnRenderResultSource) Columns() []string {
	if s == nil || s.result == nil {
		return nil
	}
	return s.result.ColumnNames()
}

func (s *columnRenderResultSource) DistinctKeys(aliases []string, sortFallback bool) [][]string {
	if len(aliases) == 0 {
		return [][]string{{}}
	}
	if s == nil || s.result == nil {
		return [][]string{}
	}
	out := make([][]string, 0, s.result.RowCount())
	seen := map[string]struct{}{}
	for rowIdx := 0; rowIdx < s.result.RowCount(); rowIdx++ {
		key := make([]string, len(aliases))
		for i, alias := range aliases {
			value := s.StringValue(rowIdx, alias)
			if value == "" {
				value = tupleNilSentinel
			}
			key[i] = value
		}
		encoded := encodeTuple(key)
		if _, ok := seen[encoded]; ok {
			continue
		}
		seen[encoded] = struct{}{}
		out = append(out, key)
	}
	if sortFallback {
		sortDimTuples(out)
	}
	return out
}

func (s *columnRenderResultSource) Value(rowIdx int, alias string) (any, bool) {
	if s == nil || s.result == nil {
		return nil, false
	}
	return s.result.Value(rowIdx, alias)
}

func (s *columnRenderResultSource) StringValue(rowIdx int, alias string) string {
	if s == nil || s.result == nil || rowIdx < 0 || rowIdx >= s.result.RowCount() {
		return ""
	}
	if cached, ok := s.stringColumns[alias]; ok {
		if rowIdx < len(cached) {
			return cached[rowIdx]
		}
		return ""
	}
	cached := make([]string, s.result.RowCount())
	for i := 0; i < s.result.RowCount(); i++ {
		value, _ := s.result.Value(i, alias)
		cached[i] = stringifyValue(value)
	}
	s.stringColumns[alias] = cached
	return cached[rowIdx]
}

func newRenderResultSource(payload any) (renderResultSource, bool) {
	switch v := payload.(type) {
	case nil:
		return nil, false
	case []sql.Row:
		return newRowRenderResultSource(v), true
	case *sql.ColumnarResult:
		return newColumnRenderResultSource(v), true
	case map[string][]any:
		return newColumnRenderResultSource(sql.NewColumnarResultFromAnyColumns(v)), true
	default:
		return nil, false
	}
}
