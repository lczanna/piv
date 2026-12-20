// Package server owns the HTTP boundary for XMLA requests.
//
// It handles request decoding, transport-cap negotiation, response encoding,
// timing/logging, and socket writes. XMLA protocol semantics live below this
// package in internal/xmla.
package server
