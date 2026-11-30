package xmla

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"piv/internal/model"
)

func executeCachePayload(sessionID string, statement string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:Session SessionId="` + sessionID + `"/></soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command><xmla:Statement>` + statement + `</xmla:Statement></xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`)
}

func beginSessionExecuteCachePayload(statement string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:BeginSession/></soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command><xmla:Statement>` + statement + `</xmla:Statement></xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`)
}

const cacheSessionA = "AAAAAAAA-1111-2222-3333-444444444444"
const cacheSessionB = "BBBBBBBB-5555-6666-7777-888888888888"

func sessionEnvelope(sessionID string) []byte {
	return []byte(`<Envelope><Header><Session SessionId="` + sessionID + `"/></Header><Body>cells</Body></Envelope>`)
}

func TestExecuteResponseByteCacheRoundTripSameSession(t *testing.T) {
	d := NewDispatcher(&model.CatalogConfig{Catalog: "auto"}, nil)
	payload := executeCachePayload(cacheSessionA, "SELECT [Measures].[Row Count] ON COLUMNS FROM [Cube]")
	envelope := sessionEnvelope(cacheSessionA)

	if _, ok := d.LookupExecuteResponseBytes(payload, "binary_xpress"); ok {
		t.Fatalf("expected miss before store")
	}
	d.StoreExecuteResponseBytes(payload, "binary_xpress", envelope)
	got, ok := d.LookupExecuteResponseBytes(payload, "binary_xpress")
	if !ok || !bytes.Equal(got, envelope) {
		t.Fatalf("expected cached envelope, got ok=%v bytes=%q", ok, got)
	}

	// Whitespace-normalized statements share an entry.
	spaced := executeCachePayload(cacheSessionA, "SELECT   [Measures].[Row Count]  ON COLUMNS  FROM [Cube]")
	if _, ok := d.LookupExecuteResponseBytes(spaced, "binary_xpress"); !ok {
		t.Fatalf("expected whitespace-insensitive statement key")
	}

	// Different transport or statement must miss.
	if _, ok := d.LookupExecuteResponseBytes(payload, "text_xml"); ok {
		t.Fatalf("transport must be part of the key")
	}
	if _, ok := d.LookupExecuteResponseBytes(executeCachePayload(cacheSessionA, "SELECT [Measures].[Other] ON COLUMNS FROM [Cube]"), "binary_xpress"); ok {
		t.Fatalf("statement must be part of the key")
	}
}

func TestExecuteResponseByteCacheCrossSessionPatchesGUID(t *testing.T) {
	d := NewDispatcher(&model.CatalogConfig{Catalog: "auto"}, nil)
	statement := "SELECT [Measures].[Row Count] ON COLUMNS FROM [Cube]"
	d.StoreExecuteResponseBytes(executeCachePayload(cacheSessionA, statement), "binary_xpress", sessionEnvelope(cacheSessionA))

	got, ok := d.LookupExecuteResponseBytes(executeCachePayload(cacheSessionB, statement), "binary_xpress")
	if !ok {
		t.Fatalf("expected cross-session hit with patched GUID")
	}
	if !bytes.Contains(got, []byte(cacheSessionB)) || bytes.Contains(got, []byte(cacheSessionA)) {
		t.Fatalf("expected envelope patched to requesting session, got %q", got)
	}
	if !bytes.Equal(got, sessionEnvelope(cacheSessionB)) {
		t.Fatalf("patched envelope must differ only in the GUID, got %q", got)
	}

	// A session ID of a different length cannot be patched in place.
	odd := executeCachePayload("SHORT-SESSION", statement)
	if _, ok := d.LookupExecuteResponseBytes(odd, "binary_xpress"); ok {
		t.Fatalf("expected miss for mismatched session GUID length")
	}
}

func TestExecuteResponseByteCachePatchesUTF16Encoding(t *testing.T) {
	envelope := append([]byte("binxml:"), utf16LEBytes("Session="+cacheSessionA)...)
	patched, ok := patchSessionGUID(envelope, cacheSessionA, cacheSessionB)
	if !ok {
		t.Fatalf("expected UTF-16 patch to succeed")
	}
	if !bytes.Contains(patched, utf16LEBytes(cacheSessionB)) || bytes.Contains(patched, utf16LEBytes(cacheSessionA)) {
		t.Fatalf("expected UTF-16 GUID swap, got % X", patched)
	}
	if len(patched) != len(envelope) {
		t.Fatalf("patch must not change envelope length")
	}
}

func TestExecuteResponseByteCacheRejectsUncacheableRequests(t *testing.T) {
	d := NewDispatcher(&model.CatalogConfig{Catalog: "auto"}, nil)
	envelope := sessionEnvelope(cacheSessionA)

	begin := beginSessionExecuteCachePayload("SELECT [Measures].[Row Count] ON COLUMNS FROM [Cube]")
	d.StoreExecuteResponseBytes(begin, "binary_xpress", envelope)
	if _, ok := d.LookupExecuteResponseBytes(begin, "binary_xpress"); ok {
		t.Fatalf("BeginSession execute responses embed new session IDs and must not be cached")
	}

	empty := executeCachePayload(cacheSessionA, "")
	d.StoreExecuteResponseBytes(empty, "binary_xpress", envelope)
	if _, ok := d.LookupExecuteResponseBytes(empty, "binary_xpress"); ok {
		t.Fatalf("empty statements must not be cached")
	}

	// Envelopes that do not embed the session GUID cannot be patched for
	// other sessions, so they are not stored at all.
	payload := executeCachePayload(cacheSessionA, "SELECT [Measures].[Row Count] ON COLUMNS FROM [Cube]")
	d.StoreExecuteResponseBytes(payload, "binary_xpress", []byte("no session marker here"))
	if _, ok := d.LookupExecuteResponseBytes(payload, "binary_xpress"); ok {
		t.Fatalf("envelopes without the session GUID must not be cached")
	}
}

func TestExecuteResponseByteCacheHonorsTTLAndEntryLimit(t *testing.T) {
	t.Setenv("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_TTL_SECONDS", "1")
	t.Setenv("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_MAX_ENTRY_BYTES", "64")
	d := NewDispatcher(&model.CatalogConfig{Catalog: "auto"}, nil)
	payload := executeCachePayload(cacheSessionA, "SELECT [Measures].[Row Count] ON COLUMNS FROM [Cube]")

	oversized := append(sessionEnvelope(cacheSessionA), bytes.Repeat([]byte("x"), 64)...)
	d.StoreExecuteResponseBytes(payload, "binary_xpress", oversized)
	if _, ok := d.LookupExecuteResponseBytes(payload, "binary_xpress"); ok {
		t.Fatalf("oversized entries must not be cached")
	}

	small := []byte(`<S SessionId="` + cacheSessionA + `"/>`)
	d.StoreExecuteResponseBytes(payload, "binary_xpress", small)
	if _, ok := d.LookupExecuteResponseBytes(payload, "binary_xpress"); !ok {
		t.Fatalf("expected entry within limits to be cached")
	}
	d.executeResponseBytes.mu.Lock()
	for _, elem := range d.executeResponseBytes.entries {
		elem.Value.(*executeResponseByteCacheEntry).storedAt = time.Now().Add(-2 * time.Second)
	}
	d.executeResponseBytes.mu.Unlock()
	if _, ok := d.LookupExecuteResponseBytes(payload, "binary_xpress"); ok {
		t.Fatalf("expired entries must miss")
	}
}

func TestExecuteResponseByteCacheEvictsByByteBudget(t *testing.T) {
	t.Setenv("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_MAX_BYTES", "120")
	d := NewDispatcher(&model.CatalogConfig{Catalog: "auto"}, nil)
	first := executeCachePayload(cacheSessionA, "SELECT [Measures].[A] ON COLUMNS FROM [Cube]")
	second := executeCachePayload(cacheSessionA, "SELECT [Measures].[B] ON COLUMNS FROM [Cube]")
	envelope := []byte(`<S SessionId="` + cacheSessionA + `"/>` + strings.Repeat("y", 20))

	d.StoreExecuteResponseBytes(first, "binary_xpress", envelope)
	d.StoreExecuteResponseBytes(second, "binary_xpress", envelope)
	if _, ok := d.LookupExecuteResponseBytes(first, "binary_xpress"); ok {
		t.Fatalf("expected oldest entry evicted by byte budget")
	}
	if _, ok := d.LookupExecuteResponseBytes(second, "binary_xpress"); !ok {
		t.Fatalf("expected newest entry retained")
	}
}
