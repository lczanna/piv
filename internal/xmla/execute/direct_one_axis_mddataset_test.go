package execute

import (
	"bytes"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

func TestBuildDirectAxisEntriesFromArrowPayloadDrilldownAggregatesPrefixes(t *testing.T) {
	payload := sql.NewColumnarResultFromAnyColumns(map[string][]any{
		"a": []any{"A", "A", "B"},
		"b": []any{"X", "Y", "X"},
		"m": []any{1, 2, 3},
	})
	plan := simpleAxisPlan{
		Dims: []dimDef{
			{Dimension: "D", Level: "A", Alias: "a"},
			{Dimension: "D", Level: "B", Alias: "b"},
		},
		HasDrill: true,
	}

	entries, ok := buildDirectAxisEntriesFromArrowPayload(payload, nil, plan, nil, "m", false)
	if !ok {
		t.Fatalf("expected direct entries")
	}

	gotKeys := make([][]string, 0, len(entries))
	gotValues := make([]any, 0, len(entries))
	gotDisplay := make([][]int, 0, len(entries))
	for _, entry := range entries {
		gotKeys = append(gotKeys, entry.key)
		gotValues = append(gotValues, entry.value)
		gotDisplay = append(gotDisplay, entry.displayInfo)
	}
	wantKeys := [][]string{
		{tupleNilSentinel, tupleNilSentinel},
		{"A", tupleNilSentinel},
		{"A", "X"},
		{"A", "Y"},
		{"B", tupleNilSentinel},
		{"B", "X"},
	}
	wantValues := []any{int64(6), int64(3), int64(1), int64(2), int64(3), int64(3)}
	wantDisplay := [][]int{{3, 0}, {2, 0}, {2, 0}, {2, 0}, {1, 0}, {1, 0}}
	if !reflect.DeepEqual(gotKeys, wantKeys) {
		t.Fatalf("keys mismatch\ngot  %#v\nwant %#v", gotKeys, wantKeys)
	}
	if !reflect.DeepEqual(gotValues, wantValues) {
		t.Fatalf("values mismatch\ngot  %#v\nwant %#v", gotValues, wantValues)
	}
	if !reflect.DeepEqual(gotDisplay, wantDisplay) {
		t.Fatalf("display info mismatch\ngot  %#v\nwant %#v", gotDisplay, wantDisplay)
	}
}

func TestDirectAxisEntryBuilderAggregatesAcrossBatches(t *testing.T) {
	plan := simpleAxisPlan{
		Dims: []dimDef{
			{Dimension: "D", Level: "A", Alias: "a"},
			{Dimension: "D", Level: "B", Alias: "b"},
		},
		HasDrill: true,
	}
	builder, ok := newDirectAxisEntryBuilder(nil, plan, nil, "m", false)
	if !ok {
		t.Fatalf("expected direct axis entry builder")
	}
	if !builder.AppendPayload(sql.NewColumnarResultFromAnyColumns(map[string][]any{
		"a": []any{"A", "A"},
		"b": []any{"X", "Y"},
		"m": []any{1, 2},
	})) {
		t.Fatalf("first batch was rejected")
	}
	if !builder.AppendPayload(sql.NewColumnarResultFromAnyColumns(map[string][]any{
		"a": []any{"B"},
		"b": []any{"X"},
		"m": []any{3},
	})) {
		t.Fatalf("second batch was rejected")
	}

	entries, ok := builder.Finish()
	if !ok {
		t.Fatalf("expected finished entries")
	}
	gotKeys := make([][]string, 0, len(entries))
	gotValues := make([]any, 0, len(entries))
	for _, entry := range entries {
		gotKeys = append(gotKeys, entry.key)
		gotValues = append(gotValues, entry.value)
	}
	wantKeys := [][]string{
		{tupleNilSentinel, tupleNilSentinel},
		{"A", tupleNilSentinel},
		{"A", "X"},
		{"A", "Y"},
		{"B", tupleNilSentinel},
		{"B", "X"},
	}
	wantValues := []any{int64(6), int64(3), int64(1), int64(2), int64(3), int64(3)}
	if !reflect.DeepEqual(gotKeys, wantKeys) {
		t.Fatalf("keys mismatch\ngot  %#v\nwant %#v", gotKeys, wantKeys)
	}
	if !reflect.DeepEqual(gotValues, wantValues) {
		t.Fatalf("values mismatch\ngot  %#v\nwant %#v", gotValues, wantValues)
	}
}

func BenchmarkDirectOneAxisBinaryEnvelope(b *testing.B) {
	for _, tc := range []struct {
		name     string
		compiled string
		parallel string
		rows     int
	}{
		{"generic_token_encoder", "0", "0", 4096},
		{"compiled_binxml", "1", "0", 4096},
		{"compiled_binxml_serial_32k", "1", "0", 32768},
		{"compiled_binxml_parallel_tiles", "1", "1", 32768},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.Setenv("PIV_XMLA_COMPILED_BINXML_DIRECT", tc.compiled)
			b.Setenv("PIV_XMLA_BINXML_OMIT_MDDATASET_SCHEMA", "1")
			b.Setenv("PIV_XMLA_BINXML_PARALLEL_TILES", tc.parallel)
			b.Setenv("PIV_XMLA_BINXML_TILE_MIN_ITEMS", "1")
			b.Setenv("PIV_XMLA_BINXML_TILE_ITEMS", "4096")
			b.Setenv("PIV_XMLA_BINXML_TILE_WORKERS", "4")
			ds := benchmarkDirectOneAxisDataSet(tc.rows)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := ds.WriteBinaryEnvelopeTo(io.Discard); err != nil {
					b.Fatalf("WriteBinaryEnvelopeTo error: %v", err)
				}
			}
		})
	}
}

func benchmarkDirectOneAxisDataSet(rows int) *directOneAxisMDDataSet {
	entries := make([]directAxisEntry, rows)
	for i := range entries {
		entries[i] = directAxisEntry{
			key:         []string{"Block " + strconv.Itoa(i%2048)},
			displayInfo: []int{0},
			value:       int64(i + 1),
		}
	}
	return &directOneAxisMDDataSet{
		sessionID:        "bench-session",
		cube:             &model.CubeConfig{Name: "Bench"},
		axis:             visibleAxisLimitAxis1,
		dims:             []dimDef{{Dimension: "Block", Level: "Block", Alias: "block"}},
		axis0Tuples:      []axisRenderTuple{{Members: []axisRenderMember{makeMeasureRenderMember("row_count", "Row Count")}, MeasureAlias: "row_count"}},
		axis0Hierarchies: []string{"[Measures]"},
		axis1Hierarchies: []string{"[Block].[Block]"},
		entries:          entries,
		cellProps: map[string]struct{}{
			"VALUE":           {},
			"FORMATTED_VALUE": {},
		},
	}
}

func TestBuildDirectAxisEntriesFromArrowPayloadFallsBackWhenUnsorted(t *testing.T) {
	payload := sql.NewColumnarResultFromAnyColumns(map[string][]any{
		"a": []any{"B", "A"},
		"m": []any{1, 2},
	})
	plan := simpleAxisPlan{
		Dims:     []dimDef{{Dimension: "D", Level: "A", Alias: "a"}},
		HasDrill: true,
	}

	if _, ok := buildDirectAxisEntriesFromArrowPayload(payload, nil, plan, nil, "m", false); ok {
		t.Fatalf("expected unsorted payload to fall back")
	}
}

func TestDirectOneAxisCompiledBinaryEnvelopeDecodes(t *testing.T) {
	t.Setenv("PIV_XMLA_COMPILED_BINXML_DIRECT", "1")
	t.Setenv("PIV_XMLA_BINXML_OMIT_MDDATASET_SCHEMA", "1")

	ds := &directOneAxisMDDataSet{
		sessionID:        "session-1",
		cube:             &model.CubeConfig{Name: "Chicago Crimes"},
		axis:             visibleAxisLimitAxis1,
		dims:             []dimDef{{Dimension: "Block", Level: "Block", Alias: "block"}},
		axis0Tuples:      []axisRenderTuple{{Members: []axisRenderMember{makeMeasureRenderMember("row_count", "Row Count")}, MeasureAlias: "row_count"}},
		axis0Hierarchies: []string{"[Measures]"},
		axis1Hierarchies: []string{"[Block].[Block]"},
		entries: []directAxisEntry{
			{key: []string{"0000X E 100 PL"}, displayInfo: []int{0}, value: int64(44)},
			{key: []string{"Others (2 rows not shown)"}, displayInfo: []int{0}, value: float64(12.5)},
		},
		cellProps: map[string]struct{}{
			"VALUE":           {},
			"FORMATTED_VALUE": {},
		},
	}

	var out bytes.Buffer
	if err := ds.WriteBinaryEnvelopeTo(&out); err != nil {
		t.Fatalf("WriteBinaryEnvelopeTo error: %v", err)
	}
	decoded, err := soap.DecodeBinaryXMLToText(out.Bytes())
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	text := string(decoded)
	for _, want := range []string{
		"ExecuteResponse",
		"Chicago Crimes",
		"0000X E 100 PL",
		"Others (2 rows not shown)",
		`CellOrdinal="0"`,
		`CellOrdinal="1"`,
		">44</Value>",
		">44</FmtValue>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("decoded BINXML missing %q:\n%s", want, text)
		}
	}
}

func TestDirectOneAxisCompiledBinaryEnvelopeDecodesWithHotQNameFlush(t *testing.T) {
	t.Setenv("PIV_XMLA_COMPILED_BINXML_DIRECT", "1")
	t.Setenv("PIV_XMLA_BINXML_OMIT_MDDATASET_SCHEMA", "1")
	t.Setenv("PIV_XMLA_BINXML_FLUSH_HOT_QNAMES", "1")

	ds := benchmarkDirectOneAxisDataSet(4)

	var out bytes.Buffer
	if err := ds.WriteBinaryEnvelopeTo(&out); err != nil {
		t.Fatalf("WriteBinaryEnvelopeTo error: %v", err)
	}
	decoded, err := soap.DecodeBinaryXMLToText(out.Bytes())
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	text := string(decoded)
	for _, want := range []string{
		"ExecuteResponse",
		"bench-session",
		`CellOrdinal="0"`,
		`CellOrdinal="3"`,
		"Block 0",
		"Block 3",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("decoded BINXML missing %q:\n%s", want, text)
		}
	}
}

func TestDirectOneAxisCompiledBinaryEnvelopeParallelTilesMatchesSequentialText(t *testing.T) {
	t.Setenv("PIV_XMLA_COMPILED_BINXML_DIRECT", "1")
	t.Setenv("PIV_XMLA_BINXML_OMIT_MDDATASET_SCHEMA", "1")
	t.Setenv("PIV_XMLA_BINXML_TILE_MIN_ITEMS", "1")
	t.Setenv("PIV_XMLA_BINXML_TILE_ITEMS", "3")
	t.Setenv("PIV_XMLA_BINXML_TILE_WORKERS", "3")

	ds := benchmarkDirectOneAxisDataSet(17)

	t.Setenv("PIV_XMLA_BINXML_PARALLEL_TILES", "0")
	wantText := decodeDirectOneAxisBinaryEnvelopeForTest(t, ds)

	t.Setenv("PIV_XMLA_BINXML_PARALLEL_TILES", "1")
	gotText := decodeDirectOneAxisBinaryEnvelopeForTest(t, ds)

	if gotText != wantText {
		t.Fatalf("parallel tiled BINXML text mismatch\ngot:\n%s\nwant:\n%s", gotText, wantText)
	}
}

func decodeDirectOneAxisBinaryEnvelopeForTest(t *testing.T, ds *directOneAxisMDDataSet) string {
	t.Helper()
	var out bytes.Buffer
	if err := ds.WriteBinaryEnvelopeTo(&out); err != nil {
		t.Fatalf("WriteBinaryEnvelopeTo error: %v", err)
	}
	decoded, err := soap.DecodeBinaryXMLToText(out.Bytes())
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	return string(decoded)
}
