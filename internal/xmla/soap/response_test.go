package soap

import (
	"strings"
	"testing"
)

func TestBuildSOAPFaultEscapesMessage(t *testing.T) {
	payload := string(BuildSOAPFault(`bad <xml> & "quoted"`))
	if !strings.Contains(payload, `<SOAP-ENV:Fault>`) {
		t.Fatalf("expected SOAP fault envelope")
	}
	if !strings.Contains(payload, "bad &lt;xml&gt; &amp; &quot;quoted&quot;") {
		t.Fatalf("expected escaped fault text, got: %s", payload)
	}
}

func TestBuildEnvelopeAddsSessionHeader(t *testing.T) {
	payload := string(BuildEnvelope([]byte(`<ExecuteResponse xmlns="urn:schemas-microsoft-com:xml-analysis"/>`), "SID-123"))
	if !strings.Contains(payload, `<SOAP-ENV:Envelope`) {
		t.Fatalf("expected SOAP envelope, got %s", payload)
	}
	if !strings.Contains(payload, `SessionId="SID-123"`) {
		t.Fatalf("expected session header, got %s", payload)
	}
	if !strings.Contains(payload, `<Session xmlns="`+XMLANS+`"`) {
		t.Fatalf("expected Session with default xmlns, got %s", payload)
	}
	if !strings.Contains(payload, `<SOAP-ENV:Body><ExecuteResponse xmlns="urn:schemas-microsoft-com:xml-analysis"/></SOAP-ENV:Body>`) {
		t.Fatalf("expected body fragment wrapped in soap body, got %s", payload)
	}
}

func TestXMLEscapePlainTextFastPath(t *testing.T) {
	const plain = "Row Count 123"
	if got := XMLEscape(plain); got != plain {
		t.Fatalf("expected unchanged plain text, got %q", got)
	}
}

func TestAddSessionHeaderAddsHeaderBeforeBody(t *testing.T) {
	in := []byte(`<SOAP-ENV:Envelope xmlns:SOAP-ENV="` + SOAPNS + `"><SOAP-ENV:Body><DiscoverResponse xmlns="` + XMLANS + `"/></SOAP-ENV:Body></SOAP-ENV:Envelope>`)
	out := string(AddSessionHeader(in, "SID-123"))
	headerPos := strings.Index(out, "<SOAP-ENV:Header>")
	bodyPos := strings.Index(out, "<SOAP-ENV:Body>")
	if headerPos < 0 || bodyPos < 0 || headerPos > bodyPos {
		t.Fatalf("expected header inserted before body, got: %s", out)
	}
	if !strings.Contains(out, `SessionId="SID-123"`) {
		t.Fatalf("expected session id in header: %s", out)
	}
}

func TestAddSessionHeaderNoSessionReturnsOriginal(t *testing.T) {
	in := []byte(`<SOAP-ENV:Envelope xmlns:SOAP-ENV="` + SOAPNS + `"><SOAP-ENV:Body/></SOAP-ENV:Envelope>`)
	out := AddSessionHeader(in, "")
	if string(out) != string(in) {
		t.Fatalf("expected unchanged payload without session id")
	}
}

func TestAddSessionHeaderDoesNotDuplicateExistingHeader(t *testing.T) {
	in := []byte(`<SOAP-ENV:Envelope xmlns:SOAP-ENV="` + SOAPNS + `"><SOAP-ENV:Header><Session xmlns="` + XMLANS + `" SessionId="EXISTING"/></SOAP-ENV:Header><SOAP-ENV:Body><DiscoverResponse xmlns="` + XMLANS + `"/></SOAP-ENV:Body></SOAP-ENV:Envelope>`)
	out := string(AddSessionHeader(in, "NEW"))
	if strings.Count(out, "<SOAP-ENV:Header>") != 1 {
		t.Fatalf("expected single header block, got: %s", out)
	}
	if strings.Contains(out, `SessionId="NEW"`) {
		t.Fatalf("expected original header to remain unchanged, got: %s", out)
	}
}
