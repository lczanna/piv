package sql

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// Column exposes one typed, row-addressable result column.
type Column interface {
	Len() int
	Value(rowIdx int) any
}

// ColumnarResult is the shared typed payload used by Arrow-backed execute paths.
type ColumnarResult struct {
	Order    []string
	Columns  map[string]Column
	rowCount int
}

// QueryProfile captures backend execution timing split into SQL and fetch/materialize.
type QueryProfile struct {
	SQLElapsed   time.Duration
	FetchElapsed time.Duration
	Rows         int
	Columnar     bool
}

func (r *ColumnarResult) RowCount() int {
	if r == nil {
		return 0
	}
	return r.rowCount
}

func (r *ColumnarResult) ColumnNames() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.Order...)
}

func (r *ColumnarResult) Value(rowIdx int, name string) (any, bool) {
	if r == nil || rowIdx < 0 || rowIdx >= r.rowCount {
		return nil, false
	}
	col, ok := r.Columns[name]
	if !ok || col == nil || rowIdx >= col.Len() {
		return nil, false
	}
	return col.Value(rowIdx), true
}

func (r *ColumnarResult) Project(names []string) *ColumnarResult {
	if r == nil {
		return nil
	}
	if len(names) == 0 {
		return r
	}
	out := &ColumnarResult{
		Order:    append([]string(nil), names...),
		Columns:  make(map[string]Column, len(names)),
		rowCount: r.rowCount,
	}
	for _, name := range names {
		if col, ok := r.Columns[name]; ok && col != nil {
			out.Columns[name] = col
			continue
		}
		out.Columns[name] = &nullColumn{n: r.rowCount}
	}
	return out
}

func NewColumnarResultFromAnyColumns(columns map[string][]any) *ColumnarResult {
	if len(columns) == 0 {
		return &ColumnarResult{Order: []string{}, Columns: map[string]Column{}}
	}
	names := make([]string, 0, len(columns))
	rowCount := 0
	out := make(map[string]Column, len(columns))
	for name, values := range columns {
		names = append(names, name)
		if len(values) > rowCount {
			rowCount = len(values)
		}
		copied := append([]any(nil), values...)
		out[name] = &anyColumn{values: copied}
	}
	sort.Strings(names)
	for _, name := range names {
		col := out[name]
		if col.Len() >= rowCount {
			continue
		}
		padded := make([]any, rowCount)
		for i := 0; i < col.Len(); i++ {
			padded[i] = col.Value(i)
		}
		out[name] = &anyColumn{values: padded}
	}
	return &ColumnarResult{
		Order:    names,
		Columns:  out,
		rowCount: rowCount,
	}
}

type mutableColumn interface {
	Column
	AppendArrow(arr arrow.Array) error
	AppendNulls(count int)
}

type nullColumn struct {
	n int
}

func (c *nullColumn) Len() int              { return c.n }
func (c *nullColumn) Value(int) any         { return nil }
func (c *nullColumn) AppendNulls(count int) { c.n += count }
func (c *nullColumn) AppendArrow(arr arrow.Array) error {
	c.n += arr.Len()
	return nil
}

type anyColumn struct {
	values []any
}

func (c *anyColumn) Len() int              { return len(c.values) }
func (c *anyColumn) Value(i int) any       { return c.values[i] }
func (c *anyColumn) AppendNulls(count int) { c.values = append(c.values, make([]any, count)...) }
func (c *anyColumn) AppendArrow(arr arrow.Array) error {
	for i := 0; i < arr.Len(); i++ {
		if arr.IsNull(i) {
			c.values = append(c.values, nil)
			continue
		}
		value, err := arrowValueAt(arr, i)
		if err != nil {
			return err
		}
		c.values = append(c.values, value)
	}
	return nil
}

type stringColumn struct {
	values []string
	valid  []bool
}

func (c *stringColumn) Len() int { return len(c.values) }
func (c *stringColumn) Value(i int) any {
	if !c.valid[i] {
		return nil
	}
	return c.values[i]
}
func (c *stringColumn) AppendNulls(count int) {
	c.values = append(c.values, make([]string, count)...)
	c.valid = append(c.valid, make([]bool, count)...)
}
func (c *stringColumn) AppendArrow(arr arrow.Array) error {
	switch col := arr.(type) {
	case *array.String:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, "")
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, strings.Clone(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	case *array.LargeString:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, "")
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, strings.Clone(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	case *array.StringView:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, "")
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, strings.Clone(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	default:
		return fmt.Errorf("unsupported string arrow array %T", arr)
	}
	return nil
}

type int64Column struct {
	values []int64
	valid  []bool
}

func (c *int64Column) Len() int { return len(c.values) }
func (c *int64Column) Value(i int) any {
	if !c.valid[i] {
		return nil
	}
	return c.values[i]
}
func (c *int64Column) AppendNulls(count int) {
	c.values = append(c.values, make([]int64, count)...)
	c.valid = append(c.valid, make([]bool, count)...)
}
func (c *int64Column) AppendArrow(arr arrow.Array) error {
	switch col := arr.(type) {
	case *array.Int64:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, col.Value(i))
			c.valid = append(c.valid, true)
		}
	case *array.Int32:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, int64(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	case *array.Int16:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, int64(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	case *array.Int8:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, int64(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	default:
		return fmt.Errorf("unsupported int arrow array %T", arr)
	}
	return nil
}

type uint64Column struct {
	values []uint64
	valid  []bool
}

func (c *uint64Column) Len() int { return len(c.values) }
func (c *uint64Column) Value(i int) any {
	if !c.valid[i] {
		return nil
	}
	return c.values[i]
}
func (c *uint64Column) AppendNulls(count int) {
	c.values = append(c.values, make([]uint64, count)...)
	c.valid = append(c.valid, make([]bool, count)...)
}
func (c *uint64Column) AppendArrow(arr arrow.Array) error {
	switch col := arr.(type) {
	case *array.Uint64:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, col.Value(i))
			c.valid = append(c.valid, true)
		}
	case *array.Uint32:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, uint64(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	case *array.Uint16:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, uint64(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	case *array.Uint8:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, uint64(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	default:
		return fmt.Errorf("unsupported uint arrow array %T", arr)
	}
	return nil
}

type float64Column struct {
	values []float64
	valid  []bool
}

func (c *float64Column) Len() int { return len(c.values) }
func (c *float64Column) Value(i int) any {
	if !c.valid[i] {
		return nil
	}
	return c.values[i]
}
func (c *float64Column) AppendNulls(count int) {
	c.values = append(c.values, make([]float64, count)...)
	c.valid = append(c.valid, make([]bool, count)...)
}
func (c *float64Column) AppendArrow(arr arrow.Array) error {
	switch col := arr.(type) {
	case *array.Float64:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, col.Value(i))
			c.valid = append(c.valid, true)
		}
	case *array.Float32:
		for i := 0; i < col.Len(); i++ {
			if col.IsNull(i) {
				c.values = append(c.values, 0)
				c.valid = append(c.valid, false)
				continue
			}
			c.values = append(c.values, float64(col.Value(i)))
			c.valid = append(c.valid, true)
		}
	default:
		return fmt.Errorf("unsupported float arrow array %T", arr)
	}
	return nil
}

type boolColumn struct {
	values []bool
	valid  []bool
}

func (c *boolColumn) Len() int { return len(c.values) }
func (c *boolColumn) Value(i int) any {
	if !c.valid[i] {
		return nil
	}
	return c.values[i]
}
func (c *boolColumn) AppendNulls(count int) {
	c.values = append(c.values, make([]bool, count)...)
	c.valid = append(c.valid, make([]bool, count)...)
}
func (c *boolColumn) AppendArrow(arr arrow.Array) error {
	col, ok := arr.(*array.Boolean)
	if !ok {
		return fmt.Errorf("unsupported bool arrow array %T", arr)
	}
	for i := 0; i < col.Len(); i++ {
		if col.IsNull(i) {
			c.values = append(c.values, false)
			c.valid = append(c.valid, false)
			continue
		}
		c.values = append(c.values, col.Value(i))
		c.valid = append(c.valid, true)
	}
	return nil
}

type columnarBuilder struct {
	order         []string
	columns       map[string]mutableColumn
	requestedOnly map[string]struct{}
	rowCount      int
}

func newColumnarBuilder(schema *arrow.Schema, requested []string) *columnarBuilder {
	b := &columnarBuilder{columns: map[string]mutableColumn{}}
	if len(requested) == 0 {
		b.order = make([]string, 0, schema.NumFields())
		for _, field := range schema.Fields() {
			name := strings.TrimSpace(field.Name)
			if name == "" {
				continue
			}
			b.order = append(b.order, name)
		}
		return b
	}
	b.requestedOnly = make(map[string]struct{}, len(requested))
	b.order = make([]string, 0, len(requested))
	for _, name := range requested {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, ok := b.requestedOnly[name]; ok {
			continue
		}
		b.requestedOnly[name] = struct{}{}
		b.order = append(b.order, name)
	}
	return b
}

func (b *columnarBuilder) wants(name string) bool {
	if len(b.requestedOnly) == 0 {
		return true
	}
	_, ok := b.requestedOnly[name]
	return ok
}

func (b *columnarBuilder) appendRecord(rec arrow.Record) error {
	if b == nil || rec == nil {
		return nil
	}
	b.rowCount += int(rec.NumRows())
	for colIdx, field := range rec.Schema().Fields() {
		name := strings.TrimSpace(field.Name)
		if !b.wants(name) {
			continue
		}
		arr := rec.Column(colIdx)
		col := b.columns[name]
		if col == nil {
			col = newMutableColumn(arr, int(rec.NumRows()))
			b.columns[name] = col
		}
		if err := col.AppendArrow(arr); err != nil {
			return err
		}
	}
	return nil
}

func (b *columnarBuilder) result() *ColumnarResult {
	if b == nil {
		return &ColumnarResult{Order: []string{}, Columns: map[string]Column{}}
	}
	cols := make(map[string]Column, len(b.order))
	for _, name := range b.order {
		col := b.columns[name]
		if col == nil {
			col = &nullColumn{n: b.rowCount}
		} else if col.Len() < b.rowCount {
			col.AppendNulls(b.rowCount - col.Len())
		}
		cols[name] = col
	}
	return &ColumnarResult{Order: append([]string(nil), b.order...), Columns: cols, rowCount: b.rowCount}
}

func newMutableColumn(arr arrow.Array, reserve int) mutableColumn {
	switch arr.(type) {
	case *array.String, *array.LargeString, *array.StringView:
		return &stringColumn{values: make([]string, 0, reserve), valid: make([]bool, 0, reserve)}
	case *array.Int64, *array.Int32, *array.Int16, *array.Int8:
		return &int64Column{values: make([]int64, 0, reserve), valid: make([]bool, 0, reserve)}
	case *array.Uint64, *array.Uint32, *array.Uint16, *array.Uint8:
		return &uint64Column{values: make([]uint64, 0, reserve), valid: make([]bool, 0, reserve)}
	case *array.Float64, *array.Float32:
		return &float64Column{values: make([]float64, 0, reserve), valid: make([]bool, 0, reserve)}
	case *array.Boolean:
		return &boolColumn{values: make([]bool, 0, reserve), valid: make([]bool, 0, reserve)}
	case *array.Null:
		return &nullColumn{}
	default:
		return &anyColumn{values: make([]any, 0, reserve)}
	}
}

func arrowValueAt(arr arrow.Array, idx int) (any, error) {
	type marshaler interface{ GetOneForMarshal(int) interface{} }
	if typed, ok := arr.(marshaler); ok {
		value := typed.GetOneForMarshal(idx)
		switch v := value.(type) {
		case string:
			return strings.Clone(v), nil
		case []byte:
			return string(append([]byte(nil), v...)), nil
		default:
			return value, nil
		}
	}
	return nil, fmt.Errorf("unsupported arrow array %T", arr)
}
