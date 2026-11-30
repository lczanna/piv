package server

import (
	"bytes"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"piv/internal/model"
	sqlbackend "piv/internal/sql"
	"piv/internal/xmla"
	"piv/internal/xmla/soap"
)

type streamingBackendStub struct {
	executeArrowCalls int
}

type nativeExecuteStreamPayloadStub struct{}

func (nativeExecuteStreamPayloadStub) WriteTextEnvelopeTo(w io.Writer) error {
	_, err := io.WriteString(w, "text")
	return err
}

func (nativeExecuteStreamPayloadStub) WriteBinaryEnvelopeTo(w io.Writer) error {
	_, err := w.Write([]byte{0xDF, 0xFF})
	return err
}

func (b *streamingBackendStub) Execute(_ string) ([]sqlbackend.Row, error) {
	return []sqlbackend.Row{{"Row_Count": int64(3)}}, nil
}

func (b *streamingBackendStub) ExecuteArrow(_ string) (*sqlbackend.ColumnarResult, error) {
	b.executeArrowCalls++
	return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{"Row_Count": []any{int64(3)}}), nil
}

func (b *streamingBackendStub) ExecuteArrowColumns(sql string, _ []string) (*sqlbackend.ColumnarResult, error) {
	return b.ExecuteArrow(sql)
}

func (b *streamingBackendStub) GetDistinctValues(_ string, _ string, _ *int) ([]string, error) {
	return nil, nil
}

func (b *streamingBackendStub) GetApproxCountDistinct(_ string, _ string) (int, error) {
	return 0, nil
}

func (b *streamingBackendStub) GetTopDistinctValues(_ string, _ string, _ int) ([]string, error) {
	return nil, nil
}

func (b *streamingBackendStub) SearchDistinctValues(_ string, _ string, _ string, _ int, _ string) ([]string, error) {
	return nil, nil
}

func streamingCatalog() *model.CatalogConfig {
	return &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{{
			Name: "Model",
			Source: model.SourceConfig{
				DuckDB: map[string]any{"table": "fact"},
			},
			Measures: []model.MeasureConfig{{
				Name:        "Row Count",
				Column:      "id",
				Aggregation: "count",
				Visible:     true,
			}},
		}},
	}
}

func TestParseTransportCaps(t *testing.T) {
	got := parseTransportCaps("1,1,0,1,1")
	if !got.NegotiationComplete || !got.RequestSX || got.RequestXpress || !got.ResponseSX || !got.ResponseXpress {
		t.Fatalf("unexpected parsed flags: %#v", got)
	}
	if empty := parseTransportCaps(""); empty.String() != "0,0,0,0,0" {
		t.Fatalf("expected empty caps to normalize to zeros, got %#v", empty)
	}
}

func TestNegotiateTransportCapsWithFeatures(t *testing.T) {
	client := parseTransportCaps("1,1,0,1,1")
	got := negotiateTransportCapsWithFeatures(client, serverTransportFeatures{})
	if got.String() != "1,0,0,0,0" {
		t.Fatalf("expected no advertised response features by default, got %q", got.String())
	}

	got = negotiateTransportCapsWithFeatures(client, serverTransportFeatures{
		EnableResponseSX:     true,
		EnableResponseXpress: true,
	})
	if got.String() != "1,0,0,1,1" {
		t.Fatalf("expected negotiated response sx+xpress, got %q", got.String())
	}
}

func TestServerTransportDefaultsEnableFastExcelPath(t *testing.T) {
	features := loadServerTransportFeatures()
	if !features.EnableResponseSX || !features.EnableResponseXpress {
		t.Fatalf("expected response SX+XPRESS to be enabled by default, got %#v", features)
	}
	if !binaryAllEnabled() {
		t.Fatalf("expected binary_all transport negotiation to be enabled by default")
	}

	summary := xmlaRequestLogSummary{action: "execute", format: "native", hasSession: true}
	client := parseTransportCaps("1,1,0,1,1")
	if got := selectResponseTransport(summary, client, features); got != responseTransportBinaryXpress {
		t.Fatalf("expected default native execute transport to be binary_xpress, got %q", got)
	}
}

func TestSelectResponseTransportCapsForTextHandshake(t *testing.T) {
	t.Setenv("PIV_XMLA_BINARY_ALL", "0")
	client := parseTransportCaps("0,1,0,1,1")
	features := serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}
	summary := xmlaRequestLogSummary{action: "discover", requestType: "DISCOVER_PROPERTIES"}

	got := selectResponseTransportCaps(summary, client, features, responseTransportTextXML)
	if got.String() != "0,0,0,0,0" {
		t.Fatalf("expected pre-session text response to suppress binary caps, got %q", got.String())
	}

	t.Setenv("PIV_XMLA_BINARY_ALL", "1")
	got = selectResponseTransportCaps(summary, client, features, responseTransportTextXML)
	if got.String() != "0,0,0,1,1" {
		t.Fatalf("expected BINARY_ALL pre-session text response to advertise sx+xpress, got %q", got.String())
	}
}

func TestResponseTransportCapsForHeadersUsesOverride(t *testing.T) {
	t.Setenv("PIV_XMLA_RESPONSE_CAPS_OVERRIDE", "0,1,1,1,0")
	negotiated := parseTransportCaps("0,1,0,1,0")
	if got := responseTransportCapsForHeaders(responseTransportBinaryXML, negotiated); got.String() != "0,1,1,1,0" {
		t.Fatalf("expected override transport caps, got %q", got.String())
	}
	if got := responseTransportCapsForHeaders(responseTransportTextXML, negotiated); got.String() != negotiated.String() {
		t.Fatalf("expected text/xml responses to ignore override, got %q", got.String())
	}
}

func TestLoadTransportOracleResponse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oracle-response.bin")
	if err := os.WriteFile(path, []byte("oracle"), 0o644); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	t.Setenv("PIV_XMLA_TRANSPORT_ORACLE_RESPONSE_PATH", path)
	got, ok := loadTransportOracleResponse(responseTransportBinaryXpress)
	if !ok || string(got) != "oracle" {
		t.Fatalf("expected transport oracle payload, got ok=%v payload=%q", ok, string(got))
	}
	if _, ok := loadTransportOracleResponse(responseTransportTextXML); ok {
		t.Fatalf("expected text/xml mode to ignore oracle payload")
	}
}

func TestEncodeResponseForTransportDowngradesSmallBinaryXpressToText(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("XPRESS compression is Windows-only in piv (Cabinet.dll); the pure-Go implementation lives in superpivot")
	}
	t.Setenv("PIV_XMLA_BINARY_ALL", "0")
	payload := []byte("<Envelope><Body><ExecuteResponse /></Body></Envelope>")
	mode, encoded, err := encodeResponseForTransport(responseTransportBinaryXpress, payload)
	if err != nil {
		t.Fatalf("encodeResponseForTransport returned error: %v", err)
	}
	if mode != responseTransportTextXML {
		t.Fatalf("expected small binary+xpress response to downgrade to text/xml, got %q", mode)
	}
	if !bytes.Equal(encoded, payload) {
		t.Fatalf("expected downgraded response to preserve text payload")
	}

	t.Setenv("PIV_XMLA_BINARY_ALL", "1")
	mode, encoded, err = encodeResponseForTransport(responseTransportBinaryXpress, payload)
	if err != nil {
		t.Fatalf("encodeResponseForTransport with binary_all returned error: %v", err)
	}
	if mode != responseTransportBinaryXpress {
		t.Fatalf("expected binary_all response to stay binary+xpress, got %q", mode)
	}
	if len(encoded) == 0 || bytes.Equal(encoded, payload) {
		t.Fatalf("expected binary_all response to encode compressed binary payload")
	}
}

func TestEncodeResponseForTransportCacheReusesSmallEncodedPayload(t *testing.T) {
	t.Setenv("PIV_XMLA_TRANSPORT_ENCODE_CACHE", "1")
	t.Setenv("PIV_XMLA_TRANSPORT_ENCODE_CACHE_MAX_SOURCE_BYTES", "1024")
	t.Setenv("PIV_XMLA_TRANSPORT_ENCODE_CACHE_MAX_ENCODED_BYTES", "1024")
	transportEncodeCache.mu.Lock()
	transportEncodeCache.entries = map[transportEncodeCacheKey]transportEncodeCacheEntry{}
	transportEncodeCache.mu.Unlock()

	calls := 0
	payload := []byte("<Envelope><Body><DiscoverResponse /></Body></Envelope>")
	encode := func(mode responseTransportMode, body []byte) (responseTransportMode, []byte, error) {
		calls++
		out := append([]byte("encoded:"), body...)
		return mode, out, nil
	}

	mode, first, err := encodeResponseForTransportCached(responseTransportBinaryXML, payload, encode)
	if err != nil {
		t.Fatalf("encodeResponseForTransportCached returned error: %v", err)
	}
	mode, second, err := encodeResponseForTransportCached(responseTransportBinaryXML, payload, encode)
	if err != nil {
		t.Fatalf("encodeResponseForTransportCached returned error on repeat: %v", err)
	}
	if mode != responseTransportBinaryXML {
		t.Fatalf("expected cached binary XML mode, got %q", mode)
	}
	if calls != 1 {
		t.Fatalf("expected cache to call encoder once, called %d times", calls)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("expected cached payload to match first response")
	}
}

func TestSelectResponseTransport(t *testing.T) {
	t.Setenv("PIV_XMLA_BINARY_ALL", "0")
	summary := xmlaRequestLogSummary{action: "execute", format: "native", hasSession: true}
	client := parseTransportCaps("1,1,0,1,1")
	if got := selectResponseTransport(summary, client, serverTransportFeatures{}); got != responseTransportTextXML {
		t.Fatalf("expected text xml fallback, got %q", got)
	}
	if got := selectResponseTransport(summary, client, serverTransportFeatures{EnableResponseSX: true}); got != responseTransportBinaryXML {
		t.Fatalf("expected binary xml mode, got %q", got)
	}
	if got := selectResponseTransport(summary, client, serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}); got != responseTransportBinaryXpress {
		t.Fatalf("expected binary xml + xpress mode, got %q", got)
	}
	if got := contentTypeForResponseTransport(responseTransportBinaryXpress); got != "application/sx+xpress" {
		t.Fatalf("unexpected binary+xpress content type: %q", got)
	}
	emptyNative := xmlaRequestLogSummary{action: "execute", format: "native", emptyStatement: true, hasSession: true}
	if got := selectResponseTransport(emptyNative, client, serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}); got != responseTransportTextXML {
		t.Fatalf("expected empty native execute to stay text/xml, got %q", got)
	}
	beginSessionNative := xmlaRequestLogSummary{action: "execute", format: "native", hasBeginSession: true, emptyStatement: true}
	if got := selectResponseTransport(beginSessionNative, client, serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}); got != responseTransportTextXML {
		t.Fatalf("expected begin-session empty native execute to stay text/xml, got %q", got)
	}
	preNegotiationNative := xmlaRequestLogSummary{action: "execute", format: "native", mdx: "SELECT 1 ON COLUMNS FROM [Model]"}
	clientPre := parseTransportCaps("0,1,0,1,1")
	if got := selectResponseTransport(preNegotiationNative, clientPre, serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}); got != responseTransportTextXML {
		t.Fatalf("expected pre-negotiation native execute to stay text/xml, got %q", got)
	}
	preSessionNative := xmlaRequestLogSummary{action: "execute", format: "native", mdx: "SELECT 1 ON COLUMNS FROM [Model]"}
	if got := selectResponseTransport(preSessionNative, client, serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}); got != responseTransportBinaryXpress {
		t.Fatalf("expected negotiated native execute to use binary transport even without session header, got %q", got)
	}
	negotiatedDiscover := xmlaRequestLogSummary{action: "discover", requestType: "MDSCHEMA_CUBES"}
	if got := selectResponseTransport(negotiatedDiscover, client, serverTransportFeatures{EnableResponseSX: true}); got != responseTransportTextXML {
		t.Fatalf("expected discover to stay on text/xml, got %q", got)
	}
	t.Setenv("PIV_XMLA_ENABLE_BINARY_DISCOVER", "1")
	if got := selectResponseTransport(negotiatedDiscover, client, serverTransportFeatures{EnableResponseSX: true}); got != responseTransportBinaryXML {
		t.Fatalf("expected discover to use binary xml when explicitly enabled, got %q", got)
	}
	if got := selectResponseTransport(negotiatedDiscover, client, serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}); got != responseTransportBinaryXpress {
		t.Fatalf("expected discover to use binary xpress when explicitly enabled, got %q", got)
	}
	preNegotiationDiscover := xmlaRequestLogSummary{action: "discover", requestType: "DISCOVER_PROPERTIES"}
	if got := selectResponseTransport(preNegotiationDiscover, clientPre, serverTransportFeatures{EnableResponseSX: true}); got != responseTransportTextXML {
		t.Fatalf("expected pre-negotiation discover to stay text/xml, got %q", got)
	}
	tabularExecute := xmlaRequestLogSummary{action: "execute", format: "tabular", mdx: "SELECT 1 ON COLUMNS FROM [Model]"}
	if got := selectResponseTransport(tabularExecute, client, serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}); got != responseTransportTextXML {
		t.Fatalf("expected non-native execute to stay text/xml, got %q", got)
	}
}

func TestSelectResponseTransportBinaryAllUsesXpressForEmptyNativeExecute(t *testing.T) {
	t.Setenv("PIV_XMLA_BINARY_ALL", "1")
	client := parseTransportCaps("1,1,0,1,1")
	features := serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}

	emptyNative := xmlaRequestLogSummary{
		action:         "execute",
		format:         "native",
		emptyStatement: true,
		hasSession:     true,
	}
	if got := selectResponseTransport(emptyNative, client, features); got != responseTransportBinaryXpress {
		t.Fatalf("expected BINARY_ALL empty native execute to use binary xpress, got %q", got)
	}

	plainClient := parseTransportCaps("1,1,0,1,0")
	plainFeatures := serverTransportFeatures{EnableResponseSX: true}
	if got := selectResponseTransport(emptyNative, plainClient, plainFeatures); got != responseTransportTextXML {
		t.Fatalf("expected BINARY_ALL empty native execute to avoid plain sx, got %q", got)
	}

	discover := xmlaRequestLogSummary{action: "discover", requestType: "DISCOVER_PROPERTIES", hasSession: true}
	if got := selectResponseTransport(discover, client, features); got != responseTransportBinaryXpress {
		t.Fatalf("expected BINARY_ALL session discover to use binary xpress, got %q", got)
	}
}

func TestSelectResponseTransportPolicyAllowsPlainSXBenchmarks(t *testing.T) {
	t.Setenv("PIV_XMLA_BINARY_ALL", "1")
	t.Setenv("PIV_XMLA_RESPONSE_TRANSPORT_POLICY", "sx")
	client := parseTransportCaps("1,1,0,1,1")
	features := serverTransportFeatures{EnableResponseSX: true, EnableResponseXpress: true}
	summary := xmlaRequestLogSummary{action: "execute", format: "native", hasSession: true}

	if got := selectResponseTransport(summary, client, features); got != responseTransportBinaryXML {
		t.Fatalf("expected policy=sx to select uncompressed binary xml, got %q", got)
	}

	emptyNative := xmlaRequestLogSummary{action: "execute", format: "native", emptyStatement: true, hasSession: true}
	if got := selectResponseTransport(emptyNative, client, features); got != responseTransportBinaryXpress {
		t.Fatalf("expected policy=sx to leave empty native probe on binary xpress, got %q", got)
	}
}

func TestNewReadsPrecacheDistinctEnv(t *testing.T) {
	t.Setenv("PIV_PRECACHE_DISTINCT_VALUES", "1")
	s := New("127.0.0.1:0", nil)
	if !s.precacheDistinct {
		t.Fatalf("expected precacheDistinct to be enabled")
	}

	t.Setenv("PIV_PRECACHE_DISTINCT_VALUES", "0")
	s = New("127.0.0.1:0", nil)
	if s.precacheDistinct {
		t.Fatalf("expected precacheDistinct to be disabled")
	}
}

func TestWriteTimedXMLAResponseStreamsLargeBodiesWithoutContentLength(t *testing.T) {
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	s.streamingEnabled = true
	s.streamingMinBytes = 4
	s.streamingChunkBytes = 2

	req := httptest.NewRequest(http.MethodPost, "/xmla", nil)
	w := httptest.NewRecorder()
	s.writeTimedXMLAResponse(
		w,
		req,
		xmlaRequestLogSummary{action: "discover"},
		0,
		http.StatusOK,
		responseTransportTextXML,
		transportCaps{},
		[]byte("abcdef"),
		0,
		0,
		time.Now(),
	)

	resp := w.Result()
	defer resp.Body.Close()
	if got := resp.Header.Get("Content-Length"); got != "" {
		t.Fatalf("expected streamed response to omit content-length, got %q", got)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "abcdef" {
		t.Fatalf("unexpected streamed body %q", string(body))
	}
}

func TestHandleXMLAStreamsNativeExecuteTextXML(t *testing.T) {
	backend := &streamingBackendStub{}
	s := New("127.0.0.1:0", xmla.NewDispatcher(streamingCatalog(), backend))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(executeNativeWithSessionSOAP)))
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if got := resp.Header.Get("Content-Length"); got != "" {
		t.Fatalf("expected streamed Native Execute to omit content length, got %q", got)
	}
	if !strings.Contains(string(body), `<Value xsi:type="xsd:double">3</Value>`) {
		t.Fatalf("expected streamed measure value, got %s", string(body))
	}
	if backend.executeArrowCalls != 1 {
		t.Fatalf("expected one arrow execute call, got %d", backend.executeArrowCalls)
	}
}

func TestHandleXMLARepeatedNativeExecuteServedFromResponseByteCache(t *testing.T) {
	backend := &streamingBackendStub{}
	s := New("127.0.0.1:0", xmla.NewDispatcher(streamingCatalog(), backend))

	send := func() (*http.Response, []byte) {
		req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(executeNativeWithSessionSOAP)))
		w := httptest.NewRecorder()
		s.handleXMLA(w, req)
		resp := w.Result()
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, body
	}

	firstResp, firstBody := send()
	if firstResp.StatusCode != http.StatusOK {
		t.Fatalf("first request status %d body=%s", firstResp.StatusCode, string(firstBody))
	}
	if backend.executeArrowCalls == 0 {
		t.Fatalf("expected first request to query the backend")
	}
	callsAfterFirst := backend.executeArrowCalls

	secondResp, secondBody := send()
	if secondResp.StatusCode != http.StatusOK {
		t.Fatalf("second request status %d", secondResp.StatusCode)
	}
	if backend.executeArrowCalls != callsAfterFirst {
		t.Fatalf("expected cached response to skip SQL, calls %d -> %d", callsAfterFirst, backend.executeArrowCalls)
	}
	if !bytes.Equal(firstBody, secondBody) {
		t.Fatalf("expected byte-identical cached response\nfirst:  %q\nsecond: %q", string(firstBody), string(secondBody))
	}
}

func TestHandleXMLANativeExecuteCacheServesOtherSessionsWithPatchedGUID(t *testing.T) {
	backend := &streamingBackendStub{}
	s := New("127.0.0.1:0", xmla.NewDispatcher(streamingCatalog(), backend))

	send := func(payload string) (*http.Response, []byte) {
		req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(payload)))
		w := httptest.NewRecorder()
		s.handleXMLA(w, req)
		resp := w.Result()
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, body
	}

	firstResp, firstBody := send(executeNativeWithSessionSOAP)
	if firstResp.StatusCode != http.StatusOK {
		t.Fatalf("first request status %d body=%s", firstResp.StatusCode, string(firstBody))
	}
	callsAfterFirst := backend.executeArrowCalls
	if callsAfterFirst == 0 {
		t.Fatalf("expected first request to query the backend")
	}

	// Excel opens a new session per refresh; the cached envelope must replay
	// with the new session GUID patched in (same length as TEST-SESSION).
	otherSession := strings.ReplaceAll(executeNativeWithSessionSOAP, "TEST-SESSION", "NEXT-SESSION")
	secondResp, secondBody := send(otherSession)
	if secondResp.StatusCode != http.StatusOK {
		t.Fatalf("second request status %d", secondResp.StatusCode)
	}
	if backend.executeArrowCalls != callsAfterFirst {
		t.Fatalf("expected cross-session cache hit to skip SQL, calls %d -> %d", callsAfterFirst, backend.executeArrowCalls)
	}
	if !strings.Contains(string(secondBody), "NEXT-SESSION") || strings.Contains(string(secondBody), "TEST-SESSION") {
		t.Fatalf("expected replayed response to carry the requesting session, got %s", string(secondBody))
	}
	if !bytes.Equal(firstBody, []byte(strings.ReplaceAll(string(secondBody), "NEXT-SESSION", "TEST-SESSION"))) {
		t.Fatalf("expected responses identical apart from the session GUID")
	}
}

func TestHandleXMLARepeatedNativeExecuteCacheDisabledByEnv(t *testing.T) {
	t.Setenv("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE", "0")
	backend := &streamingBackendStub{}
	s := New("127.0.0.1:0", xmla.NewDispatcher(streamingCatalog(), backend))

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(executeNativeWithSessionSOAP)))
		w := httptest.NewRecorder()
		s.handleXMLA(w, req)
		resp := w.Result()
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d status %d", i+1, resp.StatusCode)
		}
	}
	if backend.executeArrowCalls < 2 {
		t.Fatalf("expected disabled cache to query the backend per request, got %d calls", backend.executeArrowCalls)
	}
}

func TestHandleXMLAStreamsNativeExecuteBinaryXML(t *testing.T) {
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	backend := &streamingBackendStub{}
	s := New("127.0.0.1:0", xmla.NewDispatcher(streamingCatalog(), backend))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(executeNativeWithSessionSOAP)))
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,0")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=% X", resp.StatusCode, body[:min(16, len(body))])
	}
	if got := resp.Header.Get("Content-Type"); got != "application/sx" {
		t.Fatalf("expected application/sx response type, got %q", got)
	}
	if got := resp.Header.Get("Content-Length"); got != "" {
		t.Fatalf("expected streamed BINXML response to omit content length, got %q", got)
	}
	if len(body) <= 6 || body[0] != 0xDF || body[1] != 0xFF || body[5] != soapBinXMLDeclToken() {
		t.Fatalf("expected finalized streamed BINXML response, got % X", body[:min(16, len(body))])
	}
}

func TestHandleXMLAStreamsNativeExecuteBinaryXpress(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("XPRESS compression is Windows-only in piv (Cabinet.dll); the pure-Go implementation lives in superpivot")
	}
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_XPRESS", "1")
	t.Setenv("PIV_XMLA_BINARY_ALL", "1")
	t.Setenv("PIV_XMLA_XPRESS_COMPRESSOR", "spec-xpress")
	backend := &streamingBackendStub{}
	s := New("127.0.0.1:0", xmla.NewDispatcher(streamingCatalog(), backend))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(executeNativeWithSessionSOAP)))
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,1")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=% X", resp.StatusCode, body[:min(16, len(body))])
	}
	if got := resp.Header.Get("Content-Type"); got != "application/sx+xpress" {
		t.Fatalf("expected application/sx+xpress response type, got %q", got)
	}
	decompressed, err := decompressXpress(body)
	if err != nil {
		t.Fatalf("decompressXpress returned error: %v", err)
	}
	if len(decompressed) <= 6 || decompressed[0] != 0xDF || decompressed[1] != 0xFF || decompressed[5] != soapBinXMLDeclToken() {
		t.Fatalf("expected finalized streamed BINXML response inside XPRESS, got % X", decompressed[:min(16, len(decompressed))])
	}
}

func TestPrepareNativeExecuteStreamPayloadReturnsSetupErrorBeforeWriting(t *testing.T) {
	t.Setenv("PIV_XMLA_XPRESS_COMPRESSOR", "unknown")
	s := New("127.0.0.1:0", nil)
	var out bytes.Buffer

	writePayload, err := s.prepareNativeExecuteStreamPayload(&out, responseTransportBinaryXpress, nativeExecuteStreamPayloadStub{})
	if err == nil {
		t.Fatalf("expected XPRESS setup error")
	}
	if writePayload != nil {
		t.Fatalf("expected no payload writer after setup error")
	}
	if out.Len() != 0 {
		t.Fatalf("expected setup error before response write, got % X", out.Bytes())
	}
}

func TestResponseLimitReturnsSOAPFault(t *testing.T) {
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	s.maxResponseBytes = 3

	status, mode, _, body := s.enforceResponseLimit(
		http.StatusOK,
		responseTransportBinaryXpress,
		transportCaps{NegotiationComplete: true, ResponseSX: true, ResponseXpress: true},
		transportCaps{},
		[]byte("1234"),
	)
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 status, got %d", status)
	}
	if mode != responseTransportTextXML {
		t.Fatalf("expected oversized response to downgrade to text/xml, got %q", mode)
	}
	if !strings.Contains(string(body), "XMLA response body exceeds configured limit") {
		t.Fatalf("expected SOAP fault body, got %s", string(body))
	}
}

func TestHandleXMLARequestBodyLimitReturnsSOAPFault(t *testing.T) {
	t.Setenv("PIV_XMLA_MAX_REQUEST_BYTES", "4")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte("12345")))
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 status, got %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "XMLA request body exceeds configured limit") {
		t.Fatalf("expected request-limit SOAP fault body, got %s", string(body))
	}
}

func TestSummarizeXMLARequestForLogExecute(t *testing.T) {
	summary := summarizeXMLARequestForLog([]byte(executeSOAP))
	if summary.action != "execute" {
		t.Fatalf("expected execute action, got %#v", summary)
	}
	if summary.format != "tabular" {
		t.Fatalf("expected tabular format, got %#v", summary)
	}
	if summary.mdx != "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]" {
		t.Fatalf("unexpected mdx summary: %#v", summary)
	}
}

func TestSummarizeXMLARequestForLogDiscover(t *testing.T) {
	summary := summarizeXMLARequestForLog([]byte(discoverCatalogsSOAP))
	if summary.action != "discover" {
		t.Fatalf("expected discover action, got %#v", summary)
	}
	if summary.requestType != "DBSCHEMA_CATALOGS" {
		t.Fatalf("unexpected discover request type: %#v", summary)
	}
}

func TestHandleXMLAOptionsReturnsCORSHeaders(t *testing.T) {
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodOptions, "/xmla", nil)
	req.Header.Set("Origin", "http://127.0.0.1:19840")
	req.Host = "127.0.0.1:19840"
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "http://127.0.0.1:19840" {
		t.Fatalf("expected loopback CORS allow-origin, got %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Methods"); !strings.Contains(got, "OPTIONS") {
		t.Fatalf("expected OPTIONS in allow-methods, got %q", got)
	}
}

func TestHandleXMLARejectsCrossSiteBrowserOrigin(t *testing.T) {
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(discoverCatalogsSOAP)))
	req.Header.Set("Origin", "https://example.com")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected cross-site browser origin to be forbidden, got %d", resp.StatusCode)
	}
}

func TestHandleXMLARejectsCrossSiteFetchMetadata(t *testing.T) {
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(discoverCatalogsSOAP)))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected cross-site fetch metadata to be forbidden, got %d", resp.StatusCode)
	}
}

func TestLocalOnlyHandlerRejectsNonLoopbackRemoteClient(t *testing.T) {
	handled := false
	handler := localOnlyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handled = true
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:19840/health", nil)
	req.RemoteAddr = "192.168.1.20:50000"
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if handled {
		t.Fatalf("handler should not run for non-loopback remote clients")
	}
	if w.Result().StatusCode != http.StatusForbidden {
		t.Fatalf("expected non-loopback remote client to be forbidden, got %d", w.Result().StatusCode)
	}
}

func TestValidateLocalOnlyListenAddrRejectsNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:19840", ":19840", "192.168.1.10:19840"} {
		if err := validateLocalOnlyListenAddr(addr); err == nil {
			t.Fatalf("expected %q to be rejected", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:19840", "localhost:19840", "[::1]:19840"} {
		if err := validateLocalOnlyListenAddr(addr); err != nil {
			t.Fatalf("expected %q to be allowed: %v", addr, err)
		}
	}
}

func TestHandleXMLAPostMirrorsTransportCapsFlag0(t *testing.T) {
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "0")
	t.Setenv("PIV_XMLA_BINARY_ALL", "0")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(discoverCatalogsSOAP)))
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,1")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if got := resp.Header.Get("x-transport-caps-negotiation-flags"); got != "1,0,0,0,0" {
		t.Fatalf("expected text response caps to preserve NEGO and disable binary flags, got %q", got)
	}
	if got := resp.Header.Get("x-ms-xmlacaps-negotiation-flags"); got != "1,0,0,0,0" {
		t.Fatalf("expected mirrored x-ms text response caps, got %q", got)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/xml" {
		t.Fatalf("expected text/xml response type by default, got %q", got)
	}
	if !strings.Contains(string(body), "<DiscoverResponse ") {
		t.Fatalf("expected DiscoverResponse payload, got %s", string(body))
	}
}

func TestHandleXMLADecodesBinarySXRequest(t *testing.T) {
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	binaryPayload, err := soap.EncodeTextXMLToBinary([]byte(discoverCatalogsSOAP))
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader(binaryPayload))
	req.Header.Set("Content-Type", "application/sx")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if got := resp.Header.Get("Content-Type"); got != "text/xml" {
		t.Fatalf("expected text/xml response type by default, got %q", got)
	}
	if !strings.Contains(string(body), "<DiscoverResponse ") {
		t.Fatalf("expected DiscoverResponse payload, got %s", string(body))
	}
}

func TestHandleXMLAExecuteNativeUsesBinaryXMLWhenNegotiated(t *testing.T) {
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(executeNativeWithSessionSOAP)))
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,0")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=% X", resp.StatusCode, body[:min(16, len(body))])
	}
	if got := resp.Header.Get("Content-Type"); got != "application/sx" {
		t.Fatalf("expected application/sx response type, got %q", got)
	}
	if got := resp.Header.Get("x-transport-caps-negotiation-flags"); got != "1,0,0,1,0" {
		t.Fatalf("expected negotiated legacy binary-xml response flags, got %q", got)
	}
	if len(body) < 2 || body[0] != 0xDF || body[1] != 0xFF {
		t.Fatalf("expected MS-BINXML payload, got % X", body[:min(16, len(body))])
	}
	if len(body) <= 6 || body[5] != soapBinXMLDeclToken() {
		t.Fatalf("expected BINXML response to carry XMLDECL at byte 5, got % X", body[:min(16, len(body))])
	}
	// Atoti does NOT append trailing 0x00 sentinel; neither do we.
	if body[len(body)-1] == 0x00 {
		t.Fatalf("expected BINXML response to NOT end with 0x00 sentinel (matching Atoti)")
	}
}

func TestHandleXMLABeginSessionEmptyNativeExecuteStaysTextXML(t *testing.T) {
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(beginSessionEmptyExecuteNativeSOAP)))
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,0")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if got := resp.Header.Get("Content-Type"); got != "text/xml" {
		t.Fatalf("expected text/xml response type for empty native execute, got %q", got)
	}
	if got := resp.Header.Get("x-transport-caps-negotiation-flags"); got != "1,0,0,0,0" {
		t.Fatalf("expected begin-session empty native execute to fall back to text transport caps, got %q", got)
	}
	if strings.HasPrefix(string(body), string([]byte{0xDF, 0xFF})) {
		t.Fatalf("expected text SOAP payload, got BINXML prefix")
	}
	if !strings.Contains(string(body), "<return>") {
		t.Fatalf("expected SOAP body in text response, got %s", string(body))
	}
}

func TestHandleXMLASessionEmptyNativeExecuteStaysTextXML(t *testing.T) {
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(sessionEmptyExecuteNativeSOAP)))
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,0")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=% X", resp.StatusCode, body[:min(16, len(body))])
	}
	if got := resp.Header.Get("Content-Type"); got != "text/xml" {
		t.Fatalf("expected text/xml response type for session-bound empty native execute, got %q", got)
	}
	if got := resp.Header.Get("x-transport-caps-negotiation-flags"); got != "1,0,0,0,0" {
		t.Fatalf("expected session-bound empty native execute to fall back to text transport caps, got %q", got)
	}
	if strings.HasPrefix(string(body), string([]byte{0xDF, 0xFF})) {
		t.Fatalf("expected text SOAP payload, got BINXML prefix")
	}
	if !strings.Contains(string(body), "<return>") {
		t.Fatalf("expected SOAP body in text response, got %s", string(body))
	}
}

func TestHandleXMLADiscoverWithoutSessionDoesNotAdvertiseSX(t *testing.T) {
	t.Setenv("PIV_XMLA_BINARY_ALL", "0")
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(discoverCatalogsSOAP)))
	req.Header.Set("x-transport-caps-negotiation-flags", "0,1,0,1,1")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if got := resp.Header.Get("x-transport-caps-negotiation-flags"); got != "0,0,0,0,0" {
		t.Fatalf("expected pre-session discover to keep transport negotiation on text, got %q", got)
	}
}

func TestHandleXMLADiscoverAdvertisesCapsForBinaryAllSXAndXpress(t *testing.T) {
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_XPRESS", "1")
	t.Setenv("PIV_XMLA_BINARY_ALL", "1")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(discoverCatalogsSOAP)))
	req.Header.Set("x-transport-caps-negotiation-flags", "0,1,0,1,1")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if got := resp.Header.Get("Content-Type"); got != "text/xml" {
		t.Fatalf("expected pre-negotiation response body to stay text/xml, got %q", got)
	}
	if got := resp.Header.Get("x-transport-caps-negotiation-flags"); got != "0,0,0,1,1" {
		t.Fatalf("expected binary_all sx+xpress to advertise response caps, got %q", got)
	}
}

func TestHandleXMLASessionDiscoverStaysTextXMLEvenWhenSXEnabled(t *testing.T) {
	t.Setenv("PIV_XMLA_BINARY_ALL", "0")
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	binaryPayload, err := soap.EncodeTextXMLToBinary([]byte(sessionDiscoverPropertiesSOAP))
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader(binaryPayload))
	req.Header.Set("Content-Type", "application/sx")
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,0")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if got := resp.Header.Get("Content-Type"); got != "text/xml" {
		t.Fatalf("expected session-bound discover to stay text/xml, got %q", got)
	}
	if strings.HasPrefix(string(body), string([]byte{0xDF, 0xFF})) {
		t.Fatalf("expected text SOAP payload, got BINXML prefix")
	}
	if !strings.Contains(string(body), "<DiscoverResponse ") {
		t.Fatalf("expected DiscoverResponse payload, got %s", string(body))
	}
}

func TestHandleXMLASessionDiscoverCanUseBinaryXMLWhenEnabled(t *testing.T) {
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	t.Setenv("PIV_XMLA_ENABLE_BINARY_DISCOVER", "1")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	binaryPayload, err := soap.EncodeTextXMLToBinary([]byte(sessionDiscoverPropertiesSOAP))
	if err != nil {
		t.Fatalf("EncodeTextXMLToBinary returned error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader(binaryPayload))
	req.Header.Set("Content-Type", "application/sx")
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,0")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=% X", resp.StatusCode, body[:min(16, len(body))])
	}
	if got := resp.Header.Get("Content-Type"); got != "application/sx" {
		t.Fatalf("expected session-bound discover to use application/sx, got %q", got)
	}
	if got := resp.Header.Get("x-transport-caps-negotiation-flags"); got != "1,0,0,1,0" {
		t.Fatalf("expected negotiated discover legacy flags, got %q", got)
	}
	if len(body) < 2 || body[0] != 0xDF || body[1] != 0xFF {
		t.Fatalf("expected BINXML discover payload, got % X", body[:min(16, len(body))])
	}
	trimmed := body
	if len(trimmed) > 0 && trimmed[len(trimmed)-1] == 0x00 {
		trimmed = trimmed[:len(trimmed)-1]
	}
	decoded, err := soap.DecodeBinaryXMLToText(trimmed)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText returned error: %v", err)
	}
	// Atoti includes Session header in binary Discover responses; so do we now.
	if !strings.Contains(string(decoded), `SessionId="TEST-SESSION"`) {
		t.Fatalf("expected binary discover response to include session header, got %s", string(decoded))
	}
	if !strings.Contains(string(decoded), "<DiscoverResponse") {
		t.Fatalf("expected decoded binary discover response, got %s", string(decoded))
	}
}

func TestHandleXMLAExecuteNativeAcceptsXMsCapsHeaderAlias(t *testing.T) {
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(executeNativeWithSessionSOAP)))
	req.Header.Set("x-ms-xmlacaps-negotiation-flags", "1,1,0,1,0")
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=% X", resp.StatusCode, body[:min(16, len(body))])
	}
	if got := resp.Header.Get("Content-Type"); got != "application/sx" {
		t.Fatalf("expected application/sx response type, got %q", got)
	}
	if got := resp.Header.Get("x-transport-caps-negotiation-flags"); got != "1,0,0,1,0" {
		t.Fatalf("expected negotiated legacy binary-xml response flags, got %q", got)
	}
}

func TestHandleXMLABinaryExecuteUsesLegacyCapsHeaderWithoutXMsAliasOverHTTP(t *testing.T) {
	t.Setenv("PIV_XMLA_ENABLE_RESPONSE_SX", "1")
	oraclePath := filepath.Join(t.TempDir(), "oracle.bin")
	if err := os.WriteFile(oraclePath, bytes.Repeat([]byte("A"), 131072), 0o644); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	t.Setenv("PIV_XMLA_BINXML_ORACLE_RESPONSE_PATH", oraclePath)

	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	server := httptest.NewServer(http.HandlerFunc(s.handleXMLA))
	defer server.Close()
	raw := rawHTTPResponse(t, strings.TrimPrefix(server.URL, "http://"), ""+
		"POST /xmla HTTP/1.1\r\n"+
		"Host: test\r\n"+
		"Connection: close\r\n"+
		"Content-Type: text/xml\r\n"+
		"x-transport-caps-negotiation-flags: 1,1,0,1,0\r\n"+
		"Content-Length: "+strconv.Itoa(len(executeNativeWithSessionSOAP))+"\r\n"+
		"\r\n"+
		executeNativeWithSessionSOAP)
	head, body := splitRawHTTPResponse(t, raw)
	if !strings.Contains(head, "HTTP/1.1 200 OK\r\n") {
		t.Fatalf("expected 200 response, got %q", head)
	}
	if !strings.Contains(head, "\r\nContent-Type: application/sx\r\n") {
		t.Fatalf("expected application/sx content type, got %q", head)
	}
	if !strings.Contains(head, "\r\nX-Transport-Caps-Negotiation-Flags: 1,0,0,1,0\r\n") {
		t.Fatalf("expected exact legacy caps header on wire, got %q", head)
	}
	if strings.Contains(strings.ToLower(head), "\r\nx-ms-xmlacaps-negotiation-flags:") {
		t.Fatalf("expected binary response to omit x-ms alias header, got %q", head)
	}
	if strings.Contains(head, "\r\nContent-Length: 131072\r\n") {
		t.Fatalf("expected binary response to avoid fixed content length, got %q", head)
	}
	if !strings.Contains(strings.ToLower(head), "\r\ntransfer-encoding: chunked\r\n") {
		t.Fatalf("expected binary response to stream chunked, got %q", head)
	}
	if !strings.Contains(head, "\r\nConnection: close\r\n") {
		t.Fatalf("expected connection close on wire, got %q", head)
	}
	if len(body) == 0 {
		t.Fatalf("expected binary payload bytes")
	}
}

func TestHandleXMLATextResponseKeepsAliveByDefaultOverHTTP(t *testing.T) {
	t.Setenv("PIV_XMLA_BINARY_ALL", "0")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	server := httptest.NewServer(http.HandlerFunc(s.handleXMLA))
	defer server.Close()

	req, err := http.NewRequest(http.MethodPost, server.URL+"/xmla", strings.NewReader(discoverCatalogsSOAP))
	if err != nil {
		t.Fatalf("NewRequest returned error: %v", err)
	}
	req.Header.Set("Content-Type", "text/xml")
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,0")

	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("Do returned error: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if resp.Close {
		t.Fatalf("expected text response to keep connection alive by default")
	}
	if got := resp.Header.Get("Connection"); got != "" {
		t.Fatalf("expected text response to omit Connection header by default, got %q", got)
	}
	if resp.ContentLength <= 0 {
		t.Fatalf("expected fixed content length for text response, got %d", resp.ContentLength)
	}
}

func TestHandleXMLATextResponseCanForceConnectionCloseOverHTTP(t *testing.T) {
	t.Setenv("PIV_XMLA_BINARY_ALL", "0")
	t.Setenv("PIV_XMLA_FORCE_CONNECTION_CLOSE_ALL", "1")
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	server := httptest.NewServer(http.HandlerFunc(s.handleXMLA))
	defer server.Close()

	req, err := http.NewRequest(http.MethodPost, server.URL+"/xmla", strings.NewReader(discoverCatalogsSOAP))
	if err != nil {
		t.Fatalf("NewRequest returned error: %v", err)
	}
	req.Header.Set("Content-Type", "text/xml")
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,0,1,0")

	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("Do returned error: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !resp.Close {
		t.Fatalf("expected text response to mark connection close when forced")
	}
	if resp.ContentLength <= 0 {
		t.Fatalf("expected fixed content length for text response, got %d", resp.ContentLength)
	}
}

func TestLogXMLATransportHeadersIncludesNegotiationFields(t *testing.T) {
	t.Setenv("PIV_XMLA_LOG_TRANSPORT_HEADERS", "1")
	var buf bytes.Buffer
	origWriter := log.Writer()
	origFlags := log.Flags()
	origPrefix := log.Prefix()
	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	defer func() {
		log.SetOutput(origWriter)
		log.SetFlags(origFlags)
		log.SetPrefix(origPrefix)
	}()

	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(executeSOAP)))
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")
	req.Header.Set("Accept", "application/xml, text/xml")
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	req.Header.Set("User-Agent", "Excel-Test")
	req.Header.Set("x-transport-caps-negotiation-flags", "1,1,1,1,1")

	logXMLATransportHeaders(
		summarizeXMLARequestForLog([]byte(executeSOAP)),
		req,
		parseTransportCaps("1,0,0,0,0"),
		responseTransportTextXML,
	)

	out := buf.String()
	if !strings.Contains(out, "XMLA transport action=execute") {
		t.Fatalf("expected transport log line, got %q", out)
	}
	for _, expected := range []string{
		"format=tabular",
		"content_type=text/xml; charset=utf-8",
		"response_content_type=text/xml",
		"accept=application/xml, text/xml",
		"accept_encoding=gzip, deflate",
		"user_agent=Excel-Test",
		"request_caps=1,1,1,1,1",
		"response_caps=1,0,0,0,0",
	} {
		if !strings.Contains(out, expected) {
			t.Fatalf("expected %q in log output %q", expected, out)
		}
	}
}

func TestHandleXMLABeginSessionDiscoverInjectsSessionHeader(t *testing.T) {
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(beginSessionDiscoverSOAP)))
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	re := regexp.MustCompile(`SessionId="[A-F0-9\-]{8,}"`)
	if !re.Match(body) {
		t.Fatalf("expected session id header in response, got %s", string(body))
	}
}

func TestHandleXMLABeginGetSessionTokenDiscoverInjectsSessionHeader(t *testing.T) {
	s := New("127.0.0.1:0", xmla.NewDispatcher(nil, nil))
	req := httptest.NewRequest(http.MethodPost, "/xmla", bytes.NewReader([]byte(beginGetSessionTokenDiscoverSOAP)))
	w := httptest.NewRecorder()

	s.handleXMLA(w, req)

	resp := w.Result()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d body=%s", resp.StatusCode, string(body))
	}
	re := regexp.MustCompile(`SessionId="[A-F0-9\-]{8,}"`)
	if !re.Match(body) {
		t.Fatalf("expected session id header in response, got %s", string(body))
	}
}

const discoverCatalogsSOAP = `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DBSCHEMA_CATALOGS</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>`

const beginSessionDiscoverSOAP = `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:BeginSession/></soap:Header>
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DBSCHEMA_CATALOGS</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>`

const sessionDiscoverPropertiesSOAP = `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:Session SessionId="TEST-SESSION"/></soap:Header>
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DISCOVER_PROPERTIES</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList><xmla:PropertyName>Catalog</xmla:PropertyName></xmla:RestrictionList></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList><xmla:Catalog>auto</xmla:Catalog></xmla:PropertyList></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>`

const beginGetSessionTokenDiscoverSOAP = `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:BeginGetSessionToken/></soap:Header>
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DBSCHEMA_CATALOGS</xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>`

const executeSOAP = `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]</xmla:Statement>
      </xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Tabular</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`

const executeNativeSOAP = `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]</xmla:Statement>
      </xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`

const executeNativeWithSessionSOAP = `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:Session SessionId="TEST-SESSION"/></soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement>SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]</xmla:Statement>
      </xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`

const beginSessionEmptyExecuteNativeSOAP = `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:BeginSession/></soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement></xmla:Statement>
      </xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`

const sessionEmptyExecuteNativeSOAP = `<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Header><xmla:Session SessionId="TEST-SESSION"/></soap:Header>
  <soap:Body>
    <xmla:Execute>
      <xmla:Command>
        <xmla:Statement></xmla:Statement>
      </xmla:Command>
      <xmla:Properties><xmla:PropertyList><xmla:Format>Native</xmla:Format></xmla:PropertyList></xmla:Properties>
    </xmla:Execute>
  </soap:Body>
</soap:Envelope>`

func min(a int, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a int, b int) int {
	if a > b {
		return a
	}
	return b
}

func soapBinXMLDeclToken() byte {
	return 0xFE
}

func rawHTTPResponse(t *testing.T, addr string, request string) string {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial returned error: %v", err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("WriteString returned error: %v", err)
	}
	raw, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("ReadAll returned error: %v", err)
	}
	return string(raw)
}

func splitRawHTTPResponse(t *testing.T, raw string) (string, []byte) {
	t.Helper()
	marker := "\r\n\r\n"
	idx := strings.Index(raw, marker)
	if idx < 0 {
		t.Fatalf("expected HTTP header terminator in %q", raw)
	}
	return raw[:idx+len(marker)], []byte(raw[idx+len(marker):])
}
