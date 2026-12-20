// Package execute renders XMLA Execute responses.
//
// It parses MDX requests into plans, runs SQL-backed result sources, and emits
// Native MDDataSet or Tabular rowset payloads. Transport encoding belongs in
// internal/server and internal/xmla/soap.
package execute
