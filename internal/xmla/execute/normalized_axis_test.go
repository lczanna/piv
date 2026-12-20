package execute

import (
	"bytes"
	"encoding/xml"
	"reflect"
	"testing"

	"piv/internal/xmla/soap"
)

func TestNormalizedAxisNegotiation(t *testing.T) {
	props := map[string]string{"DbpropMsmdOptimizeResponse": "9"}
	t.Setenv("PIV_XMLA_BINXML_NORMALIZE_AXIS", "")
	if NormalizeAxisRequested(props) {
		t.Fatal("normalization on by default")
	}
	t.Setenv("PIV_XMLA_BINXML_NORMALIZE_AXIS", "1")
	for flags, want := range map[string]bool{"1": true, "9": true, "0": false, "": false, "8": false, "-1": false, "3.5": false} {
		props["DbpropMsmdOptimizeResponse"] = flags
		if NormalizeAxisRequested(props) != want {
			t.Errorf("unexpected negotiation for %q", flags)
		}
	}
}

func TestNormalizedAxisReconstructsTuples(t *testing.T) {
	rows := make([]axisRenderTuple, 256)
	values := make([]any, len(rows))
	for i := range rows {
		a := []string{"店", "R&0", "R]1"}[i%3]
		b := []string{"a", "é", "<two>", ""}[i%4]
		rows[i] = axisRenderTuple{Members: []axisRenderMember{
			{Hierarchy: "[H].[A]", UName: "[H].[A].&[" + a + "]", Caption: a, LNum: 1, DisplayInfo: (i % 2) << 16},
			{Hierarchy: "[H].[B]", UName: "[H].[B].&[" + b + "]", Caption: b, LNum: 1, DisplayInfo: (i % 5) << 17},
		}}
		if i%3 != 0 {
			values[i] = i
		}
	}
	layout := axisRenderLayout{Axis1Hierarchies: []string{"[H].[A]", "[H].[B]"}, Axis1Tuples: rows, CellValues: values}
	type member struct {
		UName, Caption    string
		LNum, DisplayInfo int
	}
	type ref struct{ MemberOrdinal, MemberDispInfo int }
	type axis struct {
		Name string `xml:"name,attr"`
		Sets []struct {
			XMLName xml.Name
			Rows    []struct {
				Refs []ref `xml:"MemberRef"`
			} `xml:"NormTuples>NormTuple"`
			Lists []struct {
				Hierarchy string   `xml:"Hierarchy,attr"`
				Items     []member `xml:"Member"`
			} `xml:"MembersLookup>Members"`
		} `xml:"NormTupleSet"`
		Regular []struct {
			Members []member `xml:"Member"`
		} `xml:"Tuples>Tuple"`
	}
	type result struct {
		Axes []axis `xml:"Body>ExecuteResponse>return>root>Axes>Axis"`
		Data []struct {
			Ordinal string `xml:"CellOrdinal,attr"`
			Value   string
		} `xml:"Body>ExecuteResponse>return>root>CellData>Cell"`
	}
	encode := func(on bool) result {
		var buf bytes.Buffer
		err := writeCompiledMDDataSetEnvelopeTo(&buf, "session", nil, nil, nil, map[string]struct{}{"VALUE": {}}, layout, false, renderOptions{normalizeAxis: on}, nil)
		if err != nil {
			t.Fatal(err)
		}
		body, err := soap.DecodeBinaryXMLToText(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		var decoded result
		if err := xml.Unmarshal(body, &decoded); err != nil {
			t.Fatal(err)
		}
		if len(decoded.Axes) != 2 {
			t.Fatal("missing axes")
		}
		return decoded
	}
	regular, compact := encode(false), encode(true)
	if len(regular.Data) != 170 || !reflect.DeepEqual(regular.Data, compact.Data) {
		t.Fatal("sparse cells differ")
	}
	sets := compact.Axes[1].Sets
	if len(sets) != 1 || sets[0].XMLName.Space != normalizedNS || len(sets[0].Rows) != len(rows) || len(sets[0].Lists) != 2 || len(sets[0].Lists[0].Items) != 3 || len(sets[0].Lists[1].Items) != 4 {
		t.Fatal("unexpected member lookup")
	}
	for i, row := range sets[0].Rows {
		if len(row.Refs) != 2 {
			t.Fatalf("missing reference for tuple %d", i)
		}
		for j, r := range row.Refs {
			list := sets[0].Lists[j]
			m := list.Items[r.MemberOrdinal]
			m.DisplayInfo = r.MemberDispInfo
			if list.Hierarchy != layout.Axis1Hierarchies[j] || m != regular.Axes[1].Regular[i].Members[j] {
				t.Fatalf("row %d member %d changed: %+v", i, j, m)
			}
		}
	}
	rows[12].Members[0].Caption = "different"
	if planNormalizedAxis(rows) != nil {
		t.Fatal("conflicting caption should fall back")
	}
	rows[12].Members = nil
	if planNormalizedAxis(rows) != nil {
		t.Fatal("ragged layout should fall back")
	}
}
