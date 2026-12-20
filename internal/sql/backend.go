package sql

import (
	"errors"
	"strings"
)

// Row is a generic SQL row map.
type Row map[string]any

// Backend defines the SQL backend contract used by discover/execute handlers.
type Backend interface {
	Execute(sql string) ([]Row, error)
	ExecuteArrow(sql string) (*ColumnarResult, error)
	ExecuteArrowColumns(sql string, columns []string) (*ColumnarResult, error)

	GetDistinctValues(table string, column string, limit *int) ([]string, error)
	GetApproxCountDistinct(table string, column string) (int, error)
	GetTopDistinctValues(table string, column string, limit int) ([]string, error)
	SearchDistinctValues(table string, column string, term string, limit int, mode string) ([]string, error)
}

// TableDescriber resolves an ordered schema without enumerating the catalog.
type TableDescriber interface {
	DescribeTable(table string) ([]Row, error)
}

func TableColumns(backend Backend, table string) ([]Row, error) {
	if d, ok := backend.(TableDescriber); ok {
		return d.DescribeTable(table)
	}
	return backend.Execute("SELECT column_name, data_type FROM information_schema.columns WHERE table_name = '" + strings.ReplaceAll(table, "'", "''") + "' ORDER BY ordinal_position")
}

// ProfilingBackend exposes optional timing details for the last backend execution.
type ProfilingBackend interface {
	LastQueryProfile() QueryProfile
}

// ArrowBatchBackend optionally streams Arrow-backed query results as small
// ColumnarResult batches. Callers use this when they can build their own output
// state incrementally and do not need the full SQL result materialized first.
type ArrowBatchBackend interface {
	ExecuteArrowColumnsBatches(sql string, columns []string, consume func(*ColumnarResult) error) error
}

// ErrNotImplemented marks scaffold methods that still need phase implementation.
var ErrNotImplemented = errors.New("not implemented")

// SchemaLookupStatus is the answer of a ColumnTypeResolver.
type SchemaLookupStatus int

const (
	// SchemaUnavailable: the resolver has no complete schema for the table
	// (other backend, model-defined table, no metadata). Callers must fall
	// back to the catalog query.
	SchemaUnavailable SchemaLookupStatus = iota
	// SchemaColumnFound: the column exists; the physical SQL type is returned.
	SchemaColumnFound
	// SchemaColumnMissing: the schema is complete for the table and has no
	// column with exactly this name. A catalog query would return no row, so
	// callers use the same default they use for a catalog miss.
	SchemaColumnMissing
)

// ColumnTypeResolver is an optional Backend capability: answer
// `information_schema.columns` type lookups from an already published,
// complete schema snapshot instead of one catalog query per field. Matching
// is exact (case-sensitive) on table and column names, like the catalog
// query it replaces, so results are byte-identical.
type ColumnTypeResolver interface {
	ResolveColumnType(table string, column string) (string, SchemaLookupStatus)
}
