package execute

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

func TestBuildMDDataSetBinaryEnvelopeMatchesTextResponseBody(t *testing.T) {
	t.Setenv("PIV_XMLA_BINXML_MEMBERS_AXIS", "0")
	t.Setenv("PIV_XMLA_BINXML_OMIT_DIMENSION_PROPS", "0")
	t.Setenv("PIV_XMLA_BINXML_OMIT_MEMBER_HIERARCHY_ATTR", "0")
	t.Setenv("PIV_XMLA_BINXML_OMIT_MEMBER_LNAME", "0")
	t.Setenv("PIV_XMLA_BINXML_OMIT_VALUE_XSI_TYPE", "0")

	plan := LayoutPlan{
		MeasureAliases:  []string{"m1"},
		MeasureCaptions: []string{"Revenue"},
	}
	rows := []sql.Row{
		{"m1": 12},
		{"m1": 13},
	}

	textBody, err := buildMDDataSetBodyWithSource(plan, nil, nil, nil, newRowRenderResultSource(rows), nil)
	if err != nil {
		t.Fatalf("buildMDDataSetBodyWithSource error: %v", err)
	}
	want := soap.BuildEnvelope(textBody, "")

	binaryEnvelope, err := buildMDDataSetBinaryEnvelopeWithSource(plan, nil, nil, nil, newRowRenderResultSource(rows), nil, "SID-123")
	if err != nil {
		t.Fatalf("buildMDDataSetBinaryEnvelopeWithSource error: %v", err)
	}
	got, err := soap.DecodeBinaryXMLToText(binaryEnvelope)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}

	wantTokens, err := canonicalXMLTokens(want, false)
	if err != nil {
		t.Fatalf("canonicalXMLTokens(text) error: %v", err)
	}
	gotTokens, err := canonicalXMLTokens(got, true)
	if err != nil {
		t.Fatalf("canonicalXMLTokens(binary) error: %v", err)
	}
	if diff := firstTokenDiff(wantTokens, gotTokens); diff != "" {
		t.Fatalf("decoded BINXML envelope mismatch:\n%s\n\nwant:\n%s\n\ngot:\n%s", diff, string(want), string(got))
	}
}

func TestBuildMDDataSetBinaryEnvelopeUsesMembersAxisForSingleHierarchy(t *testing.T) {
	t.Setenv("PIV_XMLA_BINXML_MEMBERS_AXIS", "1")

	layout := axisRenderLayout{
		Axis0Hierarchies: []string{"[Geography].[Country]"},
		Axis0Tuples: []axisRenderTuple{
			{Members: []axisRenderMember{{
				Hierarchy:   "[Geography].[Country]",
				UName:       "[Geography].[Country].&[A]",
				Caption:     "A",
				LName:       "[Geography].[Country].[Country]",
				LNum:        1,
				DisplayInfo: 0,
			}}},
			{Members: []axisRenderMember{{
				Hierarchy:   "[Geography].[Country]",
				UName:       "[Geography].[Country].&[B]",
				Caption:     "B",
				LName:       "[Geography].[Country].[Country]",
				LNum:        1,
				DisplayInfo: 0,
			}}},
		},
		CellValues: []any{1, 2},
	}
	binaryEnvelope, err := soap.EncodeXMLTokenStreamToBinary(func(emit func(xml.Token) error) error {
		return emitMDDataSetEnvelopeTokens(
			emit,
			"SID-123",
			nil,
			[]string{"HIERARCHY_UNIQUE_NAME"},
			map[string]struct{}{"Axis0": {}},
			map[string]struct{}{"VALUE": {}},
			layout,
			false,
			renderOptions{},
		)
	})
	if err != nil {
		t.Fatalf("EncodeXMLTokenStreamToBinary error: %v", err)
	}
	decoded, err := soap.DecodeBinaryXMLToText(binaryEnvelope)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	xml := string(decoded)
	if !strings.Contains(xml, `<Members xmlns="`+soap.MDDataSetNS+`" Hierarchy="[Geography].[Country]"><Member xmlns="`+soap.MDDataSetNS+`">`) {
		t.Fatalf("expected compact Members axis without per-member Hierarchy attrs, got: %s", xml)
	}
	if strings.Contains(xml, `<Tuple`) {
		t.Fatalf("expected compact Members axis to avoid one-member Tuple wrappers, got: %s", xml)
	}
	if strings.Contains(xml, `<Member xmlns="`+soap.MDDataSetNS+`" Hierarchy=`) {
		t.Fatalf("expected Members-axis members to omit redundant Hierarchy attrs, got: %s", xml)
	}
}

func TestBuildMDDataSetBinaryEnvelopeCanOmitExperimentalRedundancies(t *testing.T) {
	t.Setenv("PIV_XMLA_BINXML_OMIT_DIMENSION_PROPS", "PARENT_UNIQUE_NAME,HIERARCHY_UNIQUE_NAME")
	t.Setenv("PIV_XMLA_BINXML_OMIT_MEMBER_HIERARCHY_ATTR", "1")
	t.Setenv("PIV_XMLA_BINXML_OMIT_MEMBER_LNAME", "1")
	t.Setenv("PIV_XMLA_BINXML_OMIT_ZERO_DISPLAY_INFO", "1")
	t.Setenv("PIV_XMLA_BINXML_OMIT_VALUE_XSI_TYPE", "1")

	layout := axisRenderLayout{
		Axis0Hierarchies: []string{"[Geography].[Country]"},
		Axis0Tuples: []axisRenderTuple{
			{Members: []axisRenderMember{{
				Hierarchy:   "[Geography].[Country]",
				UName:       "[Geography].[Country].&[A]",
				Caption:     "A",
				LName:       "[Geography].[Country].[Country]",
				LNum:        1,
				DisplayInfo: 0,
			}}},
		},
		CellValues: []any{int64(7)},
	}
	binaryEnvelope, err := soap.EncodeXMLTokenStreamToBinary(func(emit func(xml.Token) error) error {
		return emitMDDataSetEnvelopeTokens(
			emit,
			"SID-123",
			nil,
			[]string{"PARENT_UNIQUE_NAME", "HIERARCHY_UNIQUE_NAME"},
			map[string]struct{}{"Axis0": {}},
			map[string]struct{}{"VALUE": {}},
			layout,
			false,
			renderOptions{},
		)
	})
	if err != nil {
		t.Fatalf("EncodeXMLTokenStreamToBinary error: %v", err)
	}
	decoded, err := soap.DecodeBinaryXMLToText(binaryEnvelope)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	xml := string(decoded)
	for _, omitted := range []string{
		`PARENT_UNIQUE_NAME`,
		`HIERARCHY_UNIQUE_NAME`,
		`Hierarchy="[Geography].[Country]"`,
		`>[Geography].[Country].[Country]</LName>`,
		`>0</DisplayInfo>`,
		`type="xsd:long"`,
	} {
		if strings.Contains(xml, omitted) {
			t.Fatalf("expected %q to be omitted from compact BINXML, got: %s", omitted, xml)
		}
	}
	if !strings.Contains(xml, `>7</Value>`) {
		t.Fatalf("expected cell value to remain, got: %s", xml)
	}
	if !strings.Contains(xml, `>[Geography].[Country].&amp;[A]</UName>`) || !strings.Contains(xml, `>A</Caption>`) {
		t.Fatalf("expected member identity and caption to remain, got: %s", xml)
	}
}

func TestBuildMDDataSetBinaryEnvelopeUsesCompactTupleDefaults(t *testing.T) {
	layout := axisRenderLayout{
		Axis0Hierarchies: []string{"[Geography].[Country]"},
		Axis0Tuples: []axisRenderTuple{
			{Members: []axisRenderMember{{
				Hierarchy:   "[Geography].[Country]",
				UName:       "[Geography].[Country].&[A]",
				Caption:     "A",
				LName:       "[Geography].[Country].[Country]",
				LNum:        1,
				DisplayInfo: 7,
			}}},
		},
		CellValues: []any{int64(7)},
	}
	binaryEnvelope, err := soap.EncodeXMLTokenStreamToBinary(func(emit func(xml.Token) error) error {
		return emitMDDataSetEnvelopeTokens(
			emit,
			"SID-123",
			nil,
			[]string{"PARENT_UNIQUE_NAME", "HIERARCHY_UNIQUE_NAME", "MEMBER_TYPE"},
			map[string]struct{}{"Axis0": {}},
			map[string]struct{}{"VALUE": {}},
			layout,
			false,
			renderOptions{},
		)
	})
	if err != nil {
		t.Fatalf("EncodeXMLTokenStreamToBinary error: %v", err)
	}
	decoded, err := soap.DecodeBinaryXMLToText(binaryEnvelope)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	xml := string(decoded)
	for _, omitted := range []string{
		`PARENT_UNIQUE_NAME`,
		`HIERARCHY_UNIQUE_NAME`,
		`Hierarchy="[Geography].[Country]"`,
		`>[Geography].[Country].[Country]</LName>`,
		`type="xsd:long"`,
	} {
		if strings.Contains(xml, omitted) {
			t.Fatalf("expected default compact BINXML to omit %q, got: %s", omitted, xml)
		}
	}
	if !strings.Contains(xml, `<MEMBER_TYPE`) {
		t.Fatalf("expected non-redundant requested dimension property to remain, got: %s", xml)
	}
	if !strings.Contains(xml, `>7</DisplayInfo>`) {
		t.Fatalf("expected non-zero DisplayInfo to remain, got: %s", xml)
	}
}

func TestBuildEmptyMDDataSetBinaryEnvelopeMatchesAtotiOracle(t *testing.T) {
	gotBin, err := buildEmptyMDDataSetBinaryEnvelope("a335f827-6aeb-4858-a2e4-6121424402ac")
	if err != nil {
		t.Fatalf("buildEmptyMDDataSetBinaryEnvelope error: %v", err)
	}
	got := soap.FinalizeBinaryXMLResponse(gotBin)
	want, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "binxml", "atoti_empty_execute_response.bin"))
	if err != nil {
		t.Fatalf("ReadFile oracle error: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("empty BINXML oracle mismatch: %s", firstByteDiff(got, want))
	}
}

func canonicalXMLTokens(payload []byte, skipSessionHeader bool) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(payload))
	var tokens []string
	skipDepth := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return tokens, nil
		}
		if err != nil {
			return nil, err
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			if skipSessionHeader && tok.Name.Space == soap.SOAPNS && tok.Name.Local == "Header" {
				skipDepth = 1
				continue
			}
			if skipDepth > 0 {
				skipDepth++
				continue
			}
			attrs := make([]string, 0, len(tok.Attr))
			for _, attr := range tok.Attr {
				if attr.Name.Space == "xmlns" || (attr.Name.Space == "" && attr.Name.Local == "xmlns") {
					continue
				}
				if attr.Name.Local == "encodingStyle" || strings.HasSuffix(attr.Name.Local, ":encodingStyle") {
					attrs = append(attrs, fmt.Sprintf("encodingStyle=%s", attr.Value))
					continue
				}
				attrs = append(attrs, fmt.Sprintf("%s|%s=%s", attr.Name.Space, attr.Name.Local, attr.Value))
			}
			sort.Strings(attrs)
			tokens = append(tokens, fmt.Sprintf("start %s|%s [%s]", tok.Name.Space, tok.Name.Local, strings.Join(attrs, ";")))
		case xml.EndElement:
			if skipDepth > 0 {
				skipDepth--
				continue
			}
			tokens = append(tokens, fmt.Sprintf("end %s|%s", tok.Name.Space, tok.Name.Local))
		case xml.CharData:
			if skipDepth > 0 {
				continue
			}
			text := string(tok)
			if strings.TrimSpace(text) == "" {
				continue
			}
			tokens = append(tokens, "text "+text)
		}
	}
}

func firstTokenDiff(want []string, got []string) string {
	limit := len(want)
	if len(got) < limit {
		limit = len(got)
	}
	for i := 0; i < limit; i++ {
		if want[i] != got[i] {
			return fmt.Sprintf("token %d:\nwant: %s\ngot:  %s", i, want[i], got[i])
		}
	}
	if len(want) != len(got) {
		return fmt.Sprintf("token count mismatch: want=%d got=%d", len(want), len(got))
	}
	return ""
}

func firstByteDiff(got []byte, want []byte) string {
	limit := len(got)
	if len(want) < limit {
		limit = len(want)
	}
	for i := 0; i < limit; i++ {
		if got[i] != want[i] {
			return fmt.Sprintf(
				"offset=%d got=%02X want=%02X got_window=%s want_window=%s",
				i,
				got[i],
				want[i],
				hexWindow(got, i, 24),
				hexWindow(want, i, 24),
			)
		}
	}
	if len(got) != len(want) {
		return fmt.Sprintf("length mismatch got=%d want=%d", len(got), len(want))
	}
	return ""
}

func hexWindow(buf []byte, center int, radius int) string {
	if len(buf) == 0 {
		return ""
	}
	start := center - radius
	if start < 0 {
		start = 0
	}
	end := center + radius
	if end > len(buf) {
		end = len(buf)
	}
	parts := make([]string, 0, end-start)
	for _, b := range buf[start:end] {
		parts = append(parts, fmt.Sprintf("%02X", b))
	}
	return strings.Join(parts, " ")
}
