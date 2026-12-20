// Package sql translates MDX execution plans into backend SQL and reads results.
//
// DuckDB-specific loading and execution live here behind backend interfaces so
// XMLA handlers do not depend on database details.
package sql
