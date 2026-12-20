package main

import "testing"

func TestNormalizeXMLIgnoresWhitespaceAndAttributeOrder(t *testing.T) {
	a := []byte(`<root><row b="2" a="1">  x </row></root>`)
	b := []byte(`<root>
	<row a="1" b="2">x</row>
</root>`)
	na := normalizeXML(a)
	nb := normalizeXML(b)
	if na != nb {
		t.Fatalf("expected normalized xml to match\nA: %s\nB: %s", na, nb)
	}
}

func TestNormalizeXMLIgnoresSessionIDValue(t *testing.T) {
	a := []byte(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis"><soap:Header><xmla:Session SessionId="A-123"/></soap:Header></soap:Envelope>`)
	b := []byte(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xmla="urn:schemas-microsoft-com:xml-analysis"><soap:Header><xmla:Session SessionId="B-999"/></soap:Header></soap:Envelope>`)
	na := normalizeXML(a)
	nb := normalizeXML(b)
	if na != nb {
		t.Fatalf("expected session ids to normalize\nA: %s\nB: %s", na, nb)
	}
}

func TestParseReplayOptionsAcceptsFlagsAfterFixtureDir(t *testing.T) {
	opts, err := parseReplayOptions([]string{
		"./fixtures",
		"--ref-url", "http://127.0.0.1:18081/xmla",
		"--go-url", "http://127.0.0.1:18080/xmla",
		"--write-diffs", "./diffs",
	})
	if err != nil {
		t.Fatalf("parseReplayOptions error: %v", err)
	}
	if opts.FixtureDir != "./fixtures" {
		t.Fatalf("unexpected fixture dir: %s", opts.FixtureDir)
	}
	if opts.RefURL != "http://127.0.0.1:18081/xmla" {
		t.Fatalf("unexpected reference url: %s", opts.RefURL)
	}
	if opts.GoURL != "http://127.0.0.1:18080/xmla" {
		t.Fatalf("unexpected go url: %s", opts.GoURL)
	}
	if opts.WriteDiffs != "./diffs" {
		t.Fatalf("unexpected write-diffs: %s", opts.WriteDiffs)
	}
}

func TestNormalizeXMLCanonicalizesInvalidXMLFaultVariants(t *testing.T) {
	a := []byte(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body><soap:Fault><faultstring>invalid XMLA request: XML syntax error on line 2: unexpected EOF</faultstring></soap:Fault></soap:Body></soap:Envelope>`)
	b := []byte(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body><soap:Fault><faultstring>Specification mandates value for attribute xml, line 2, column 1 (&lt;string&gt;, line 2)</faultstring></soap:Fault></soap:Body></soap:Envelope>`)
	na := normalizeXML(a)
	nb := normalizeXML(b)
	if na != nb {
		t.Fatalf("expected parse-fault variants to normalize\nA: %s\nB: %s", na, nb)
	}
}

func TestParseReplayOptionsKeepsPythonURLAlias(t *testing.T) {
	opts, err := parseReplayOptions([]string{"./fixtures", "--python-url", "http://127.0.0.1:18081/xmla"})
	if err != nil {
		t.Fatalf("parseReplayOptions error: %v", err)
	}
	if opts.RefURL != "http://127.0.0.1:18081/xmla" {
		t.Fatalf("alias not applied: %q", opts.RefURL)
	}
}
