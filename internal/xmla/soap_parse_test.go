package xmla

import "testing"

func TestParseSOAPRequestPreservesRequestTypeText(t *testing.T) {
	payload := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>  discover_properties  </xmla:RequestType>
      <xmla:Restrictions><xmla:RestrictionList/></xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>`)

	req, err := ParseSOAPRequest(payload)
	if err != nil {
		t.Fatalf("ParseSOAPRequest returned error: %v", err)
	}
	if req.RequestType != "  discover_properties  " {
		t.Fatalf("expected request type to preserve text, got %q", req.RequestType)
	}
}

func TestParseSOAPRequestRestrictionListJoinsNestedValues(t *testing.T) {
	payload := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"
               xmlns:xmla="urn:schemas-microsoft-com:xml-analysis">
  <soap:Body>
    <xmla:Discover>
      <xmla:RequestType>DISCOVER_PROPERTIES</xmla:RequestType>
      <xmla:Restrictions>
        <xmla:RestrictionList>
          <xmla:PropertyName>
            <xmla:Value>DbpropMsmdSubqueries</xmla:Value>
            <xmla:Value>DbpropMsmdOptimizeResponse</xmla:Value>
          </xmla:PropertyName>
        </xmla:RestrictionList>
      </xmla:Restrictions>
      <xmla:Properties><xmla:PropertyList/></xmla:Properties>
    </xmla:Discover>
  </soap:Body>
</soap:Envelope>`)

	req, err := ParseSOAPRequest(payload)
	if err != nil {
		t.Fatalf("ParseSOAPRequest returned error: %v", err)
	}
	if got := req.Restrictions["PropertyName"]; got != "DbpropMsmdSubqueries\nDbpropMsmdOptimizeResponse" {
		t.Fatalf("expected joined nested restriction values, got %q", got)
	}
}

func TestParseSOAPRequestMemoizesByPayloadDigest(t *testing.T) {
	payload := []byte(`<Envelope><Body><Execute><Command><Statement>SELECT 1 ON COLUMNS FROM [Memo]</Statement></Command><Properties><PropertyList><Format>Native</Format></PropertyList></Properties></Execute></Body></Envelope>`)
	first, err := ParseSOAPRequest(payload)
	if err != nil {
		t.Fatalf("first parse error: %v", err)
	}
	second, err := ParseSOAPRequest(append([]byte(nil), payload...))
	if err != nil {
		t.Fatalf("second parse error: %v", err)
	}
	if first != second {
		t.Fatalf("expected memoized parse to return the shared instance")
	}
	other, err := ParseSOAPRequest([]byte(`<Envelope><Body><Execute><Command><Statement>SELECT 2 ON COLUMNS FROM [Memo]</Statement></Command></Execute></Body></Envelope>`))
	if err != nil {
		t.Fatalf("other parse error: %v", err)
	}
	if other == first || other.Statement == first.Statement {
		t.Fatalf("different payloads must parse independently")
	}
}
