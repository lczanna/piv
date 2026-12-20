package xmla

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"piv/internal/xmla/soap"
)

func TestExecuteCacheLRUEviction(t *testing.T) {
	t.Setenv("PIV_EXECUTE_CACHE_SIZE", "2")
	t.Setenv("PIV_EXECUTE_CACHE_PIN_BASE", "0")
	d := NewDispatcher(nil, nil)

	d.setCachedExecute("k1", "SELECT A", []byte("one"))
	d.setCachedExecute("k2", "SELECT B", []byte("two"))
	if _, ok := d.getCachedExecute("k1"); !ok {
		t.Fatalf("expected k1 to be cached")
	}

	d.setCachedExecute("k3", "SELECT C", []byte("three"))
	if _, ok := d.getCachedExecute("k2"); ok {
		t.Fatalf("expected k2 to be evicted as LRU")
	}
	if got, ok := d.getCachedExecute("k3"); !ok || string(got) != "three" {
		t.Fatalf("expected k3 in cache, got ok=%v value=%q", ok, string(got))
	}
}

func TestDiscoverCacheLRUEvictionAndCopy(t *testing.T) {
	t.Setenv("PIV_DISCOVER_CACHE_SIZE", "2")
	d := NewDispatcher(nil, nil)
	req := &ParsedRequest{
		IsDiscover:  true,
		RequestType: "MDSCHEMA_CUBES",
		Restrictions: map[string]string{
			"CUBE_NAME": "Sales",
		},
		Properties: map[string]string{
			"Catalog": "piv",
		},
	}
	key := d.discoverCacheKey(req)
	d.setCachedDiscover(key, []byte("one"))
	got, ok := d.getCachedDiscover(key)
	if !ok || string(got) != "one" {
		t.Fatalf("expected cached discover body, got ok=%v value=%q", ok, string(got))
	}
	got[0] = 'X'
	again, ok := d.getCachedDiscover(key)
	if !ok || string(again) != "one" {
		t.Fatalf("expected cached discover body to be copied, got ok=%v value=%q", ok, string(again))
	}

	d.setCachedDiscover("k2", []byte("two"))
	if _, ok := d.getCachedDiscover(key); !ok {
		t.Fatalf("expected cached discover body before eviction")
	}
	d.setCachedDiscover("k3", []byte("three"))
	if _, ok := d.getCachedDiscover("k2"); ok {
		t.Fatalf("expected least-recent discover entry to be evicted")
	}
	if _, ok := d.getCachedDiscover(key); !ok {
		t.Fatalf("expected recently used discover entry to remain cached")
	}
}

func TestDiscoverCacheKeyKeepsRequestTypeAsSent(t *testing.T) {
	d := NewDispatcher(nil, nil)
	upper := d.discoverCacheKey(&ParsedRequest{IsDiscover: true, RequestType: "DISCOVER_PROPERTIES"})
	lower := d.discoverCacheKey(&ParsedRequest{IsDiscover: true, RequestType: "discover_properties"})
	padded := d.discoverCacheKey(&ParsedRequest{IsDiscover: true, RequestType: " DISCOVER_PROPERTIES "})
	if upper == lower || upper == padded {
		t.Fatalf("request types the handler treats differently must not share a cache key: %q %q %q", upper, lower, padded)
	}
}

func TestRenameDiscoverToExecute(t *testing.T) {
	cases := map[string]string{
		`<DiscoverResponse xmlns="urn:x"><return/></DiscoverResponse>`:                `<ExecuteResponse xmlns="urn:x"><return/></ExecuteResponse>`,
		`<xmla:DiscoverResponse xmlns:xmla="urn:x"><return/></xmla:DiscoverResponse>`: `<xmla:ExecuteResponse xmlns:xmla="urn:x"><return/></xmla:ExecuteResponse>`,
		`<Fault>nope</Fault>`: `<Fault>nope</Fault>`,
	}
	for in, want := range cases {
		if got := string(renameDiscoverToExecute([]byte(in))); got != want {
			t.Fatalf("renameDiscoverToExecute(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExecuteCacheKeyUsesCollapsedWhitespace(t *testing.T) {
	d := NewDispatcher(nil, nil)
	req := &ParsedRequest{
		Statement: "SELECT   [Measures].[Row Count]\nFROM [Cube]",
		Format:    "Native",
	}
	key := d.executeCacheKey(req, "")
	want := "global|native|SELECT [Measures].[Row Count] FROM [Cube]"
	if key != want {
		t.Fatalf("unexpected key: %s", key)
	}
}

func TestNormalizeMDXCacheKeyKeepsIdentifiersAndLiteralsStable(t *testing.T) {
	a := NormalizeMDXCacheKey(`select  { [Measures].[Row Count] }  on columns from [Cube] where ( 'Us' )`)
	b := NormalizeMDXCacheKey(`SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Cube] WHERE ('Us')`)
	if a != b {
		t.Fatalf("expected equivalent cache keys:\n%s\n%s", a, b)
	}
	if !strings.Contains(a, "[Measures].[Row Count]") {
		t.Fatalf("expected bracketed identifier case to be preserved: %s", a)
	}
	if !strings.Contains(a, "'Us'") {
		t.Fatalf("expected string literal case to be preserved: %s", a)
	}
}

func TestExecuteCacheGlobalFallback(t *testing.T) {
	t.Setenv("PIV_EXECUTE_CACHE_SIZE", "2")
	t.Setenv("PIV_EXECUTE_CACHE_PIN_BASE", "0")
	d := NewDispatcher(nil, nil)
	statement := "SELECT [Measures].[Row Count] FROM [Cube]"
	globalKey := d.executeCacheKeyFromParts("", "Native", statement)
	sessionKey := d.executeCacheKeyFromParts("S1", "Native", statement)
	d.setCachedExecute(globalKey, statement, []byte("payload"))

	got, ok := d.getCachedExecute(sessionKey)
	if !ok || string(got) != "payload" {
		t.Fatalf("expected global fallback cache hit")
	}
}

func TestExecuteCacheConcurrentAccess(t *testing.T) {
	t.Setenv("PIV_EXECUTE_CACHE_SIZE", "64")
	t.Setenv("PIV_EXECUTE_CACHE_PIN_BASE", "0")
	d := NewDispatcher(nil, nil)

	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := "k-" + strconv.Itoa(i%32)
			stmt := "SELECT " + strconv.Itoa(i%8)
			payload := []byte(strconv.Itoa(i))
			d.setCachedExecute(key, stmt, payload)
			_, _ = d.getCachedExecute(key)
		}(i)
	}
	wg.Wait()
}

func TestResolveSessionConcurrentBeginSession(t *testing.T) {
	d := NewDispatcher(nil, nil)
	const n = 64
	var wg sync.WaitGroup
	seen := sync.Map{}

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sid := d.resolveSession(&ParsedRequest{HasBeginSession: true})
			if sid == "" {
				t.Errorf("expected non-empty session id")
				return
			}
			seen.Store(sid, struct{}{})
		}()
	}
	wg.Wait()

	count := 0
	seen.Range(func(_, _ any) bool {
		count++
		return true
	})
	if count != n {
		t.Fatalf("expected %d unique sessions, got %d", n, count)
	}
}

func TestResolveSessionUsesFixedSessionIDFromEnv(t *testing.T) {
	t.Setenv("PIV_XMLA_FIXED_SESSION_ID", "fixed-session")
	d := NewDispatcher(nil, nil)
	if got := d.resolveSession(&ParsedRequest{HasBeginSession: true}); got != "FIXED-SESSION" {
		t.Fatalf("expected fixed begin-session id, got %q", got)
	}
	if got := d.resolveSession(&ParsedRequest{SessionID: "anything"}); got != "FIXED-SESSION" {
		t.Fatalf("expected fixed session id for follow-up request, got %q", got)
	}
}

func TestPrewarmDefaultsMatchPython(t *testing.T) {
	t.Setenv("PIV_EXECUTE_PREWARM_MAX_CANDIDATES", "")
	t.Setenv("PIV_EXECUTE_PREWARM_MEMBERS_PER_AXIS", "")
	t.Setenv("PIV_EXECUTE_PREWARM_THREADS", "")
	d := NewDispatcher(nil, nil)

	if d.prewarmMaxCandidates != 6 {
		t.Fatalf("expected prewarm max-candidates default 6, got %d", d.prewarmMaxCandidates)
	}
	if d.prewarmMembersPerAxis != 3 {
		t.Fatalf("expected prewarm members-per-axis default 3, got %d", d.prewarmMembersPerAxis)
	}
	if d.prewarmThreads != 2 {
		t.Fatalf("expected prewarm threads default 2, got %d", d.prewarmThreads)
	}
	if cap(d.prewarmSem) != 2 {
		t.Fatalf("expected prewarm semaphore capacity 2, got %d", cap(d.prewarmSem))
	}
}

func TestPrewarmThreadsEnvRespectsConfiguredAndMinimumValues(t *testing.T) {
	t.Setenv("PIV_EXECUTE_PREWARM_THREADS", "5")
	if d := NewDispatcher(nil, nil); d.prewarmThreads != 5 || cap(d.prewarmSem) != 5 {
		t.Fatalf("expected prewarm threads/capacity 5, got threads=%d cap=%d", d.prewarmThreads, cap(d.prewarmSem))
	}

	t.Setenv("PIV_EXECUTE_PREWARM_THREADS", "0")
	if d := NewDispatcher(nil, nil); d.prewarmThreads != 1 || cap(d.prewarmSem) != 1 {
		t.Fatalf("expected prewarm threads/capacity clamped to 1, got threads=%d cap=%d", d.prewarmThreads, cap(d.prewarmSem))
	}
}

func TestPrewarmCandidateAndMemberEnvClampToPythonSemantics(t *testing.T) {
	t.Setenv("PIV_EXECUTE_PREWARM_MAX_CANDIDATES", "0")
	t.Setenv("PIV_EXECUTE_PREWARM_MEMBERS_PER_AXIS", "0")
	d := NewDispatcher(nil, nil)
	if d.prewarmMaxCandidates != 0 {
		t.Fatalf("expected prewarm max candidates to allow 0 (disabled), got %d", d.prewarmMaxCandidates)
	}
	if d.prewarmMembersPerAxis != 1 {
		t.Fatalf("expected prewarm members-per-axis clamped to 1, got %d", d.prewarmMembersPerAxis)
	}

	t.Setenv("PIV_EXECUTE_PREWARM_MAX_CANDIDATES", "-5")
	t.Setenv("PIV_EXECUTE_PREWARM_MEMBERS_PER_AXIS", "-3")
	d = NewDispatcher(nil, nil)
	if d.prewarmMaxCandidates != 0 {
		t.Fatalf("expected negative prewarm max candidates to clamp to 0, got %d", d.prewarmMaxCandidates)
	}
	if d.prewarmMembersPerAxis != 1 {
		t.Fatalf("expected negative prewarm members-per-axis to clamp to 1, got %d", d.prewarmMembersPerAxis)
	}
}

func TestShouldCacheExecutePayloadHonorsStreamingThresholdWhenStreamCacheDisabled(t *testing.T) {
	t.Setenv("PIV_XMLA_STREAMING_ENABLED", "1")
	t.Setenv("PIV_XMLA_STREAMING_MIN_BYTES", "10")
	t.Setenv("PIV_EXECUTE_STREAM_CACHE", "0")
	d := NewDispatcher(nil, nil)

	if !d.shouldCacheExecutePayload(9) {
		t.Fatalf("expected payload below threshold to be cached")
	}
	if d.shouldCacheExecutePayload(10) {
		t.Fatalf("expected payload at threshold to skip cache when stream cache disabled")
	}
}

func TestShouldCacheExecutePayloadAlwaysCachesWhenStreamCacheEnabled(t *testing.T) {
	t.Setenv("PIV_XMLA_STREAMING_ENABLED", "1")
	t.Setenv("PIV_XMLA_STREAMING_MIN_BYTES", "10")
	t.Setenv("PIV_EXECUTE_STREAM_CACHE", "1")
	d := NewDispatcher(nil, nil)

	if !d.shouldCacheExecutePayload(10_000_000) {
		t.Fatalf("expected payload to cache when stream cache enabled")
	}
}

func TestShouldCachePrewarmPayloadHonorsPayloadLimit(t *testing.T) {
	t.Setenv("PIV_EXECUTE_PREWARM_MAX_PAYLOAD_BYTES", "10")
	d := NewDispatcher(nil, nil)

	if !d.shouldCachePrewarmPayload(10) {
		t.Fatalf("expected payload at limit to be cached")
	}
	if d.shouldCachePrewarmPayload(11) {
		t.Fatalf("expected payload above prewarm limit to skip cache")
	}
}

func TestHandleEnvelopeReturnsBodyFragmentAndSession(t *testing.T) {
	d := NewDispatcher(nil, nil)
	payload := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:BeginSession/></soap:Header>
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DBSCHEMA_CATALOGS</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>`)

	resp, err := d.HandleEnvelope(payload)
	if err != nil {
		t.Fatalf("HandleEnvelope returned error: %v", err)
	}
	if strings.TrimSpace(resp.SessionID) == "" {
		t.Fatalf("expected session id in response envelope")
	}
	body := string(resp.Body)
	if !strings.Contains(body, "<DiscoverResponse ") {
		t.Fatalf("expected discover response body fragment, got %s", body)
	}
	if strings.Contains(body, "<SOAP-ENV:Envelope") {
		t.Fatalf("expected transport-neutral body fragment, got %s", body)
	}
	final := string(resp.Bytes())
	if !strings.Contains(final, "<SOAP-ENV:Envelope") || !strings.Contains(final, "SessionId=") {
		t.Fatalf("expected final SOAP envelope with session header, got %s", final)
	}
}

func TestHandleBinaryXMLForceTranscodeDebugEmptyExecute(t *testing.T) {
	t.Setenv("PIV_XMLA_BINXML_FORCE_TRANSCODE", "1")
	t.Setenv("PIV_XMLA_BINXML_DEBUG_EMPTY_EXECUTE", "1")
	t.Setenv("PIV_XMLA_BINXML_OMIT_MDDATASET_SCHEMA", "1")

	d := NewDispatcher(nil, nil)
	payload := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:Session SessionId="SID-123"/></soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command><xmla:Statement>SELECT [Measures].[Row Count] ON COLUMNS FROM [Cube]</xmla:Statement></xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`)

	out, err := d.HandleBinaryXML(payload)
	if err != nil {
		t.Fatalf("HandleBinaryXML returned error: %v", err)
	}
	decoded, err := soap.DecodeBinaryXMLToText(soap.PrependBinaryXMLDeclUTF16(out))
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
	}
	text := string(decoded)
	if !strings.Contains(text, "ExecuteResponse") {
		t.Fatalf("expected ExecuteResponse in decoded BINXML, got %q", text)
	}
	if !strings.Contains(text, `SessionId="SID-123"`) {
		t.Fatalf("expected binary transcode path to preserve session header, got %q", text)
	}
	if strings.Contains(text, "<xsd:schema") {
		t.Fatalf("expected schema omission in debug-empty transcode response, got %q", text)
	}
}

func TestHandleBinaryXMLOracleInjectionForNativeExecute(t *testing.T) {
	dir := t.TempDir()
	oraclePath := filepath.Join(dir, "oracle-response.bin")
	oracleBytes := []byte{0xDF, 0xFF, 0x01, 0xB0, 0x04, 0xFE, 0x00}
	if err := os.WriteFile(oraclePath, oracleBytes, 0o644); err != nil {
		t.Fatalf("WriteFile oracle: %v", err)
	}
	t.Setenv("PIV_XMLA_BINXML_ORACLE_RESPONSE_PATH", oraclePath)

	d := NewDispatcher(nil, nil)
	payload := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:Session SessionId="SID-123"/></soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command><xmla:Statement>SELECT [Measures].[Row Count] ON COLUMNS FROM [Cube]</xmla:Statement></xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`)

	out, err := d.HandleBinaryXML(payload)
	if err != nil {
		t.Fatalf("HandleBinaryXML returned error: %v", err)
	}
	if !bytes.Equal(out, oracleBytes) {
		t.Fatalf("expected oracle bytes from HandleBinaryXML:\n got=% X\nwant=% X", out, oracleBytes)
	}
}
