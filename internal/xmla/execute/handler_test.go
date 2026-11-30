package execute

import (
	"bytes"
	"strings"
	"testing"

	"piv/internal/datalimit"
	"piv/internal/mdx"
	"piv/internal/model"
	sqlbackend "piv/internal/sql"
	"piv/internal/xmla/soap"
)

func TestHandleUnknownCubeErrorMessage(t *testing.T) {
	h := NewHandler(&model.CatalogConfig{Catalog: "auto"}, nil)
	_, err := h.Handle(Request{
		Statement: "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Missing Cube]",
		Format:    "Native",
	})
	if err == nil {
		t.Fatalf("expected unknown cube error")
	}
	if !strings.Contains(err.Error(), "Unknown cube: Missing Cube") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestNewHandlerLoadsRenderOptionsFromEnv(t *testing.T) {
	t.Setenv("PIV_NATIVE_BYTES_RESPONSE", "0")
	t.Setenv("PIV_RAW_AXIS_XML", "off")
	t.Setenv("PIV_ORDER_ALIGNED_LOOKUP", "false")
	t.Setenv("PIV_AXIS1_FRAGMENT_CACHE_SIZE", "4")
	t.Setenv("PIV_AXIS1_FRAGMENT_CACHE_MAX_BYTES", "512")

	h := NewHandler(&model.CatalogConfig{Catalog: "auto"}, nil)
	if h.renderOptions.NativeBytesResponse {
		t.Fatalf("expected native-bytes response disabled from env")
	}
	if h.renderOptions.RawAxisXML {
		t.Fatalf("expected raw-axis xml disabled from env")
	}
	if h.renderOptions.OrderAlignedLookup {
		t.Fatalf("expected order-aligned lookup disabled from env")
	}
	if h.renderOptions.Axis1FragmentCacheSize != 4 {
		t.Fatalf("unexpected cache size: %d", h.renderOptions.Axis1FragmentCacheSize)
	}
	if h.renderOptions.Axis1FragmentCacheMaxBytes != 512 {
		t.Fatalf("unexpected cache max-bytes: %d", h.renderOptions.Axis1FragmentCacheMaxBytes)
	}
	if h.renderOptions.Axis1FragmentCache == nil {
		t.Fatalf("expected handler cache allocation")
	}
}

func TestHandleNativeUsesArrowPayloadWhenAvailable(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected row execute fallback")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{"Row_Count": {int64(3)}}), nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	h.renderOptions.OrderAlignedLookup = false
	resp, err := h.Handle(Request{
		Statement: "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]",
		Format:    "Native",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if backend.executeArrowCalls != 1 {
		t.Fatalf("expected one ExecuteArrow call, got %d", backend.executeArrowCalls)
	}
	if backend.executeCalls != 0 {
		t.Fatalf("expected no Execute fallback calls, got %d", backend.executeCalls)
	}
	xml := string(resp)
	if !strings.Contains(xml, `<Value xsi:type="xsd:double">3</Value>`) {
		t.Fatalf("expected arrow-backed measure value in xml: %s", xml)
	}
}

func TestHandleNativeUsesProjectedArrowColumns(t *testing.T) {
	var gotColumns []string
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected row execute fallback")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected unprojected arrow execute fallback")
			return nil, nil
		},
		executeArrowColumnsFn: func(_ string, columns []string) (*sqlbackend.ColumnarResult, error) {
			gotColumns = append([]string(nil), columns...)
			return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
				"D_K":       {"A"},
				"Row_Count": {int64(3)},
			}), nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	_, err := h.Handle(Request{
		Statement: "SELECT {[Measures].[Row Count]} ON COLUMNS, {[D].[K].[K].MEMBERS} ON ROWS FROM [Model] CELL PROPERTIES VALUE",
		Format:    "Native",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if backend.executeArrowColumnsCalls != 1 {
		t.Fatalf("expected one projected Arrow call, got %d", backend.executeArrowColumnsCalls)
	}
	if backend.executeArrowCalls != 0 {
		t.Fatalf("expected no unprojected Arrow fallback, got %d", backend.executeArrowCalls)
	}
	want := []string{"D_K", "Row_Count"}
	if strings.Join(gotColumns, ",") != strings.Join(want, ",") {
		t.Fatalf("unexpected projected columns: got %#v want %#v", gotColumns, want)
	}
}

func TestHandleNativeDataLimitMembersExecuteIsSynthetic(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for Data Limit members")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for Data Limit members")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	resp, err := h.Handle(Request{
		Statement: "SELECT {[Data Limit].[Data Limit].[Data Limit].MEMBERS} ON ROWS FROM [Model] CELL PROPERTIES VALUE",
		Format:    "Native",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	xml := string(resp)
	for _, want := range []string{
		datalimit.LimitMemberName(1000),
		datalimit.LimitMemberName(2000),
		datalimit.LimitMemberName(5000),
		datalimit.LimitMemberName(10000),
		datalimit.FullMemberName,
	} {
		if !strings.Contains(xml, "<Caption>"+want+"</Caption>") {
			t.Fatalf("expected %q in synthetic Data Limit member response:\n%s", want, xml)
		}
	}
	axisStart := strings.Index(xml, `<Axis name="Axis1">`)
	if axisStart < 0 {
		t.Fatalf("expected Axis1 Data Limit members:\n%s", xml)
	}
	axisEnd := strings.Index(xml[axisStart:], `</Axis>`)
	if axisEnd < 0 {
		t.Fatalf("expected Axis1 Data Limit members:\n%s", xml)
	}
	axisXML := xml[axisStart : axisStart+axisEnd]
	if strings.Contains(axisXML, "__PivotExists") {
		t.Fatalf("did not expect internal presence measure as a Data Limit member:\n%s", axisXML)
	}
}

func TestHandleNativeDataLimitAllMembersDropdownExecuteIsSynthetic(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for Data Limit dropdown members")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for Data Limit dropdown members")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	resp, err := h.Handle(Request{
		Statement: "SELECT {AddCalculatedMembers({[Data Limit].[Data Limit].[(All)].Members})} DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS FROM [Model] CELL PROPERTIES CELL_ORDINAL",
		Format:    "Native",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	xml := string(resp)
	if !strings.Contains(xml, `<Axis name="Axis0">`) {
		t.Fatalf("expected Axis0 Data Limit dropdown members:\n%s", xml)
	}
	axisXML := axisXMLByName(t, xml, "Axis0")
	if !strings.Contains(axisXML, "<Caption>"+datalimit.AllMemberCaption()+"</Caption>") {
		t.Fatalf("expected All member at the Data Limit All level:\n%s", axisXML)
	}
	assertDataLimitChoicesNotInXML(t, axisXML)
	if got := strings.Count(axisXML, "<Member Hierarchy="); got != 1 {
		t.Fatalf("expected exactly one Data Limit All-level member, got %d:\n%s", got, axisXML)
	}
	if strings.Contains(xml, "__PivotExists") {
		t.Fatalf("did not expect internal presence measure in Data Limit dropdown member response:\n%s", xml)
	}
}

func TestHandleNativeDataLimitSelectedLeafChildrenDropdownExecuteIsEmptySynthetic(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for Data Limit selected-leaf children")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for Data Limit selected-leaf children")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	resp, err := h.Handle(Request{
		Statement: "SELECT {AddCalculatedMembers({[Data Limit].[Data Limit].&[Top 2000].Children})} DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS FROM [Model] CELL PROPERTIES CELL_ORDINAL",
		Format:    "Native",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	xml := string(resp)
	if !strings.Contains(xml, `<Axis name="Axis0">`) {
		t.Fatalf("expected Axis0 in Data Limit selected-leaf children response:\n%s", xml)
	}
	assertDataLimitChoicesNotInXML(t, xml)
	if strings.Contains(xml, "__PivotExists") {
		t.Fatalf("did not expect internal presence measure in empty Data Limit selected-leaf children response:\n%s", xml)
	}
}

func TestHandleNativeDataLimitCChildrenDropdownExecuteIsSynthetic(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for Data Limit cChildren dropdown probe")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for Data Limit cChildren dropdown probe")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	prepared, _, prepErr := h.prepareExecutePlan("WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([Data Limit].[Data Limit].currentmember.children).count' Set FilteredMembers As '{[Data Limit].[Data Limit].&[Top 2000]}' Select {[Measures].cChildren} on ROWS, Hierarchize(Generate(FilteredMembers, Ascendants([Data Limit].[Data Limit].currentmember))) DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS FROM [Model]")
	if prepErr != nil {
		t.Fatalf("prepareExecutePlan error: %v", prepErr)
	}
	if _, _, ok := tryPrepareDataLimitMembersExecute(prepared); !ok {
		t.Fatalf("expected prepared cChildren request to be synthetic before Handle")
	}
	resp, err := h.Handle(Request{
		Statement: "WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([Data Limit].[Data Limit].currentmember.children).count' Set FilteredMembers As '{[Data Limit].[Data Limit].&[Top 2000]}' Select {[Measures].cChildren} on ROWS, Hierarchize(Generate(FilteredMembers, Ascendants([Data Limit].[Data Limit].currentmember))) DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS FROM [Model]",
		Format:    "Native",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	xml := string(resp)
	for _, want := range []string{
		"<Caption>All</Caption>",
		"<Caption>Top 2000</Caption>",
		"<Caption>cChildren</Caption>",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("expected %q in Data Limit cChildren response:\n%s", want, xml)
		}
	}
	if !strings.Contains(xml, ">5</Value>") {
		t.Fatalf("expected Data Limit All cChildren count to include all five choices:\n%s", xml)
	}
	if !strings.Contains(xml, ">0</Value>") {
		t.Fatalf("expected selected Data Limit leaf cChildren count to be zero:\n%s", xml)
	}
	assertDataLimitChoicesNotInXMLExcept(t, xml, "Top 2000")
	if got := strings.Count(xml, "<Cell CellOrdinal="); got != 2 {
		t.Fatalf("expected two cChildren cells for All and selected leaf, got %d:\n%s", got, xml)
	}
}

func TestDataLimitChildrenCountProbeRecognition(t *testing.T) {
	statement := "WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([Data Limit].[Data Limit].currentmember.children).count' Set FilteredMembers As '{[Data Limit].[Data Limit].[All]}' Select {[Measures].cChildren} on ROWS, Hierarchize(Generate(FilteredMembers, Ascendants([Data Limit].[Data Limit].currentmember))) DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS FROM [Model]"
	if got := dataLimitChildrenCountMeasure(statement); got != "cChildren" {
		t.Fatalf("unexpected cChildren alias: %q", got)
	}
	query, err := (&mdx.Parser{}).Parse(statement)
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	axis, alias, ok := dataLimitChildrenCountAxis(query)
	if !ok {
		t.Fatalf("expected cChildren axis recognition")
	}
	if axis != visibleAxisLimitAxis0 || alias != "cChildren" {
		t.Fatalf("unexpected cChildren axis/alias: %v %q", axis, alias)
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, nil)
	prepared, _, err := h.prepareExecutePlan(statement)
	if err != nil {
		t.Fatalf("prepareExecutePlan error: %v", err)
	}
	if _, _, ok := tryPrepareDataLimitMembersExecute(prepared); !ok {
		t.Fatalf("expected prepared Data Limit cChildren probe to be synthetic; raw=%q rows=%q cols=%q", prepared.Query.RawStatement, prepared.Query.RawRowsExpr, prepared.Query.RawColumnsExpr)
	}
}

func TestHandleNativeDataLimitAllCChildrenDropdownExecuteIsSynthetic(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for Data Limit All cChildren dropdown probe")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for Data Limit All cChildren dropdown probe")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	resp, err := h.Handle(Request{
		Statement: "WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([Data Limit].[Data Limit].currentmember.children).count' Set FilteredMembers As '{[Data Limit].[Data Limit].[All]}' Select {[Measures].cChildren} on ROWS, Hierarchize(Generate(FilteredMembers, Ascendants([Data Limit].[Data Limit].currentmember))) DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS FROM [Model]",
		Format:    "Native",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	xml := string(resp)
	for _, want := range []string{"<Caption>All</Caption>", "<Caption>cChildren</Caption>", ">5</Value>"} {
		if !strings.Contains(xml, want) {
			t.Fatalf("expected %q in Data Limit All cChildren response:\n%s", want, xml)
		}
	}
	assertDataLimitChoicesNotInXML(t, xml)
	if got := strings.Count(xml, "<Cell CellOrdinal="); got != 1 {
		t.Fatalf("expected one cChildren cell for All, got %d:\n%s", got, xml)
	}
}

func TestPrepareNativeDataLimitMembersStreamIsSynthetic(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for streamed Data Limit members")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for streamed Data Limit members")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	stream, err := h.PrepareNativeExecuteStream(Request{
		Statement: "SELECT {[Data Limit].[Data Limit].[Data Limit].MEMBERS} ON ROWS FROM [Model] CELL PROPERTIES VALUE",
		Format:    "Native",
	}, "", false)
	if err != nil {
		t.Fatalf("PrepareNativeExecuteStream error: %v", err)
	}
	var buf bytes.Buffer
	if err := stream.WriteTextBodyTo(&buf); err != nil {
		t.Fatalf("WriteTextBodyTo error: %v", err)
	}
	xml := buf.String()
	for _, want := range []string{
		datalimit.LimitMemberName(1000),
		datalimit.LimitMemberName(2000),
		datalimit.LimitMemberName(5000),
		datalimit.LimitMemberName(10000),
		datalimit.FullMemberName,
	} {
		if !strings.Contains(xml, "<Caption>"+want+"</Caption>") {
			t.Fatalf("expected %q in streamed synthetic Data Limit member response:\n%s", want, xml)
		}
	}
	axisStart := strings.Index(xml, `<Axis name="Axis1">`)
	if axisStart < 0 {
		t.Fatalf("expected Axis1 Data Limit members:\n%s", xml)
	}
	axisEnd := strings.Index(xml[axisStart:], `</Axis>`)
	if axisEnd < 0 {
		t.Fatalf("expected Axis1 Data Limit members:\n%s", xml)
	}
	axisXML := xml[axisStart : axisStart+axisEnd]
	if strings.Contains(axisXML, "__PivotExists") {
		t.Fatalf("did not expect internal presence measure as a streamed Data Limit member:\n%s", axisXML)
	}
}

func TestPrepareNativeDataLimitSelectedLeafChildrenDropdownStreamIsEmptySynthetic(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for streamed Data Limit selected-leaf children")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for streamed Data Limit selected-leaf children")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	stream, err := h.PrepareNativeExecuteStream(Request{
		Statement: "SELECT {AddCalculatedMembers({[Data Limit].[Data Limit].&[Top 2000].Children})} DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS FROM [Model] CELL PROPERTIES CELL_ORDINAL",
		Format:    "Native",
	}, "", false)
	if err != nil {
		t.Fatalf("PrepareNativeExecuteStream error: %v", err)
	}
	var buf bytes.Buffer
	if err := stream.WriteTextBodyTo(&buf); err != nil {
		t.Fatalf("WriteTextBodyTo error: %v", err)
	}
	xml := buf.String()
	if !strings.Contains(xml, `<Axis name="Axis0">`) {
		t.Fatalf("expected Axis0 in streamed Data Limit selected-leaf children response:\n%s", xml)
	}
	assertDataLimitChoicesNotInXML(t, xml)
}

func TestPrepareNativeDataLimitCChildrenDropdownStreamIsSynthetic(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for streamed Data Limit cChildren probe")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for streamed Data Limit cChildren probe")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	stream, err := h.PrepareNativeExecuteStream(Request{
		Statement: "WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([Data Limit].[Data Limit].currentmember.children).count' Set FilteredMembers As '{[Data Limit].[Data Limit].&[Top 2000]}' Select {[Measures].cChildren} on ROWS, Hierarchize(Generate(FilteredMembers, Ascendants([Data Limit].[Data Limit].currentmember))) DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS FROM [Model]",
		Format:    "Native",
	}, "", false)
	if err != nil {
		t.Fatalf("PrepareNativeExecuteStream error: %v", err)
	}
	var buf bytes.Buffer
	if err := stream.WriteTextBodyTo(&buf); err != nil {
		t.Fatalf("WriteTextBodyTo error: %v", err)
	}
	xml := buf.String()
	for _, want := range []string{"<Caption>All</Caption>", "<Caption>Top 2000</Caption>", "<Caption>cChildren</Caption>"} {
		if !strings.Contains(xml, want) {
			t.Fatalf("expected %q in streamed Data Limit cChildren response:\n%s", want, xml)
		}
	}
	if !strings.Contains(xml, ">5</Value>") || !strings.Contains(xml, ">0</Value>") {
		t.Fatalf("expected streamed Data Limit cChildren counts for All and selected leaf:\n%s", xml)
	}
	assertDataLimitChoicesNotInXMLExcept(t, xml, "Top 2000")
	if got := strings.Count(xml, "<Cell CellOrdinal="); got != 2 {
		t.Fatalf("expected two streamed cChildren cells for All and selected leaf, got %d:\n%s", got, xml)
	}
}

func TestPrepareNativeDataLimitAllCChildrenDropdownStreamIsSynthetic(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for streamed Data Limit All cChildren probe")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for streamed Data Limit All cChildren probe")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	stream, err := h.PrepareNativeExecuteStream(Request{
		Statement: "WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([Data Limit].[Data Limit].currentmember.children).count' Set FilteredMembers As '{[Data Limit].[Data Limit].[All]}' Select {[Measures].cChildren} on ROWS, Hierarchize(Generate(FilteredMembers, Ascendants([Data Limit].[Data Limit].currentmember))) DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS FROM [Model]",
		Format:    "Native",
	}, "", false)
	if err != nil {
		t.Fatalf("PrepareNativeExecuteStream error: %v", err)
	}
	var buf bytes.Buffer
	if err := stream.WriteTextBodyTo(&buf); err != nil {
		t.Fatalf("WriteTextBodyTo error: %v", err)
	}
	xml := buf.String()
	for _, want := range []string{"<Caption>All</Caption>", "<Caption>cChildren</Caption>", ">5</Value>"} {
		if !strings.Contains(xml, want) {
			t.Fatalf("expected %q in streamed Data Limit All cChildren response:\n%s", want, xml)
		}
	}
	assertDataLimitChoicesNotInXML(t, xml)
	if got := strings.Count(xml, "<Cell CellOrdinal="); got != 1 {
		t.Fatalf("expected one streamed cChildren cell for All, got %d:\n%s", got, xml)
	}
}

func TestPrepareNativeDataLimitAllMembersDropdownStreamReturnsAllLevelOnly(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected SQL row execution for streamed Data Limit All-level members")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			t.Fatalf("unexpected SQL Arrow execution for streamed Data Limit All-level members")
			return nil, nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	stream, err := h.PrepareNativeExecuteStream(Request{
		Statement: "SELECT {AddCalculatedMembers({[Data Limit].[Data Limit].[(All)].Members})} DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS FROM [Model] CELL PROPERTIES CELL_ORDINAL",
		Format:    "Native",
	}, "", false)
	if err != nil {
		t.Fatalf("PrepareNativeExecuteStream error: %v", err)
	}
	var buf bytes.Buffer
	if err := stream.WriteTextBodyTo(&buf); err != nil {
		t.Fatalf("WriteTextBodyTo error: %v", err)
	}
	xml := buf.String()
	axisXML := axisXMLByName(t, xml, "Axis0")
	if !strings.Contains(axisXML, "<Caption>"+datalimit.AllMemberCaption()+"</Caption>") {
		t.Fatalf("expected streamed All member at the Data Limit All level:\n%s", axisXML)
	}
	assertDataLimitChoicesNotInXML(t, axisXML)
	if got := strings.Count(axisXML, "<Member Hierarchy="); got != 1 {
		t.Fatalf("expected one streamed Data Limit All-level member, got %d:\n%s", got, axisXML)
	}
}

func assertDataLimitChoicesInXML(t *testing.T, xml string) {
	t.Helper()
	for _, want := range []string{
		datalimit.LimitMemberName(1000),
		datalimit.LimitMemberName(2000),
		datalimit.LimitMemberName(5000),
		datalimit.LimitMemberName(10000),
		datalimit.FullMemberName,
	} {
		if !strings.Contains(xml, "<Caption>"+want+"</Caption>") {
			t.Fatalf("expected %q in synthetic Data Limit member response:\n%s", want, xml)
		}
	}
}

func assertDataLimitChoicesNotInXML(t *testing.T, xml string) {
	t.Helper()
	assertDataLimitChoicesNotInXMLExcept(t, xml)
}

func assertDataLimitChoicesNotInXMLExcept(t *testing.T, xml string, allowed ...string) {
	t.Helper()
	allowedSet := map[string]struct{}{}
	for _, value := range allowed {
		allowedSet[value] = struct{}{}
	}
	for _, choice := range datalimit.MemberChoices() {
		if _, ok := allowedSet[choice.Name]; ok {
			continue
		}
		if strings.Contains(xml, "<Caption>"+choice.Name+"</Caption>") {
			t.Fatalf("did not expect Data Limit choice %q in empty selected-leaf children response:\n%s", choice.Name, xml)
		}
	}
}

func axisXMLByName(t *testing.T, xml string, axisName string) string {
	t.Helper()
	startNeedle := `<Axis name="` + axisName + `">`
	axisStart := strings.Index(xml, startNeedle)
	if axisStart < 0 {
		t.Fatalf("expected %s in XML:\n%s", axisName, xml)
	}
	axisEnd := strings.Index(xml[axisStart:], `</Axis>`)
	if axisEnd < 0 {
		t.Fatalf("expected closing Axis for %s in XML:\n%s", axisName, xml)
	}
	return xml[axisStart : axisStart+axisEnd+len(`</Axis>`)]
}

func TestHandleCachesPreparedExecutePlan(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected row execute fallback")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{"Row_Count": {int64(3)}}), nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	req := Request{
		Statement: "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]",
		Format:    "Native",
	}
	if _, err := h.Handle(req); err != nil {
		t.Fatalf("first Handle error: %v", err)
	}
	cacheKey := executePlanCacheKey(req.Statement)
	if _, ok := h.planCache.Get(cacheKey); !ok {
		t.Fatalf("expected prepared plan cache entry for %q", cacheKey)
	}
	if _, err := h.Handle(req); err != nil {
		t.Fatalf("second Handle error: %v", err)
	}
	if backend.executeArrowCalls != 2 {
		t.Fatalf("expected SQL execution on both calls while plan is reused, got %d", backend.executeArrowCalls)
	}
}

func TestExecutePlanCacheEvictsMutatedPlan(t *testing.T) {
	cache := newExecutePlanCache(2)
	plan := &preparedExecutePlan{
		Query: &mdx.MdxQuery{
			Cube:           "Model",
			RawStatement:   "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]",
			CellProperties: []string{"VALUE"},
		},
		Cube: &model.CubeConfig{Name: "Model"},
		Translated: &sqlbackend.TranslatedQuery{
			SQL:      `SELECT COUNT(*) AS "Row_Count" FROM fact`,
			Columns:  []string{"Row_Count"},
			Measures: []string{"Row_Count"},
		},
		Layout: LayoutPlan{MeasureAliases: []string{"Row_Count"}, MeasureCaptions: []string{"Row Count"}},
	}
	cache.Put("k", plan)
	if _, ok := cache.Get("k"); !ok {
		t.Fatal("expected cached plan before mutation")
	}

	plan.Translated.SQL = `SELECT 1 AS "Row_Count"`
	if _, ok := cache.Get("k"); ok {
		t.Fatal("expected mutated cached plan to be evicted")
	}
}

func TestHandleBinaryEnvelopeDebugEmptyExecuteSkipsQueryWork(t *testing.T) {
	t.Setenv("PIV_XMLA_BINXML_DEBUG_EMPTY_EXECUTE", "1")

	h := NewHandler(nil, nil)
	resp, err := h.HandleBinaryEnvelope(Request{
		Statement: "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]",
		Format:    "Native",
	}, "SID-123")
	if err != nil {
		t.Fatalf("HandleBinaryEnvelope error: %v", err)
	}

	decoded, err := soap.DecodeBinaryXMLToText(resp)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	text := string(decoded)
	if !strings.Contains(text, `SessionId="SID-123"`) {
		t.Fatalf("expected BINXML debug-empty response to include session header: %s", text)
	}
	if !strings.Contains(text, `encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"`) {
		t.Fatalf("expected BINXML debug-empty response to include SOAP encodingStyle: %s", text)
	}
	if !strings.Contains(text, `<root xmlns="urn:schemas-microsoft-com:xml-analysis:empty"></root>`) {
		t.Fatalf("expected debug-empty response to use the empty execute root namespace: %s", text)
	}
	if strings.Contains(text, "<CellData") || strings.Contains(text, "<Axes") || strings.Contains(text, "<xsd:schema") {
		t.Fatalf("expected debug-empty response to omit MDDataSet payload scaffolding: %s", text)
	}
}

func TestHandleBinaryEnvelopeDebugEmptyExecuteCanOmitSchema(t *testing.T) {
	t.Setenv("PIV_XMLA_BINXML_DEBUG_EMPTY_EXECUTE", "1")
	t.Setenv("PIV_XMLA_BINXML_OMIT_MDDATASET_SCHEMA", "1")

	h := NewHandler(nil, nil)
	resp, err := h.HandleBinaryEnvelope(Request{
		Statement: "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]",
		Format:    "Native",
	}, "SID-123")
	if err != nil {
		t.Fatalf("HandleBinaryEnvelope error: %v", err)
	}

	decoded, err := soap.DecodeBinaryXMLToText(resp)
	if err != nil {
		t.Fatalf("DecodeBinaryXMLToText error: %v", err)
	}
	text := string(decoded)
	if strings.Contains(text, "<xsd:schema") {
		t.Fatalf("expected schema-free debug-empty response: %s", text)
	}
	if !strings.Contains(text, `<root xmlns="urn:schemas-microsoft-com:xml-analysis:empty"></root>`) {
		t.Fatalf("expected schema-free debug-empty response to use the empty execute root namespace: %s", text)
	}
	if strings.Contains(text, "<CellData") || strings.Contains(text, "<Axes") {
		t.Fatalf("expected schema-free debug-empty response to omit MDDataSet scaffolding: %s", text)
	}
}

func TestHandleNativeFallsBackToRowExecuteWhenArrowUnsupported(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			return []sqlbackend.Row{{"Row_Count": int64(4)}}, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			return nil, sqlbackend.ErrNotImplemented
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	h.renderOptions.OrderAlignedLookup = false
	resp, err := h.Handle(Request{
		Statement: "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]",
		Format:    "Native",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if backend.executeArrowCalls != 1 {
		t.Fatalf("expected one ExecuteArrow attempt, got %d", backend.executeArrowCalls)
	}
	if backend.executeCalls != 1 {
		t.Fatalf("expected one Execute fallback call, got %d", backend.executeCalls)
	}
	xml := string(resp)
	if !strings.Contains(xml, `<Value xsi:type="xsd:double">4</Value>`) {
		t.Fatalf("expected row fallback measure value in xml: %s", xml)
	}
}

func TestHandleNativeAlignedRowsAvoidsContextEvaluatorRoundTrip(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected row execute fallback")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{
				"D_K":       {"A", "B"},
				"Row_Count": {int64(2), int64(1)},
			}), nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	resp, err := h.Handle(Request{
		Statement: "SELECT {[Measures].[Row Count]} ON COLUMNS, {[D].[K].[K].MEMBERS} ON ROWS FROM [Model]",
		Format:    "Native",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if backend.executeArrowCalls != 1 {
		t.Fatalf("expected one ExecuteArrow call with aligned row fast path, got %d", backend.executeArrowCalls)
	}
	if backend.executeCalls != 0 {
		t.Fatalf("expected no Execute fallback calls, got %d", backend.executeCalls)
	}
	xml := string(resp)
	if !strings.Contains(xml, `<Caption>A</Caption>`) || !strings.Contains(xml, `<Caption>B</Caption>`) {
		t.Fatalf("expected row axis members in xml: %s", xml)
	}
}

func TestHandleTabularUsesArrowPayloadWhenAvailable(t *testing.T) {
	backend := &aggBackendStub{
		executeFn: func(string) ([]sqlbackend.Row, error) {
			t.Fatalf("unexpected row execute fallback")
			return nil, nil
		},
		executeArrowFn: func(string) (*sqlbackend.ColumnarResult, error) {
			return sqlbackend.NewColumnarResultFromAnyColumns(map[string][]any{"Row_Count": {int64(3)}}), nil
		},
	}
	h := NewHandler(&model.CatalogConfig{Catalog: "auto", Cubes: []model.CubeConfig{*sampleAggregationCube()}}, backend)
	resp, err := h.Handle(Request{
		Statement: "SELECT {[Measures].[Row Count]} ON COLUMNS FROM [Model]",
		Format:    "Tabular",
	})
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if backend.executeArrowCalls != 1 {
		t.Fatalf("expected one ExecuteArrow call, got %d", backend.executeArrowCalls)
	}
	if backend.executeCalls != 0 {
		t.Fatalf("expected no Execute fallback calls, got %d", backend.executeCalls)
	}
	xml := string(resp)
	if !strings.Contains(xml, `sql:field="[Measures].[Row Count]"`) || !strings.Contains(xml, `>3</`) {
		t.Fatalf("expected arrow-backed tabular rowset: %s", xml)
	}
}

func TestPredictivePrewarmStatementsNormalizesAllChildrenVariant(t *testing.T) {
	h := NewHandler(&model.CatalogConfig{Catalog: "auto"}, nil)
	statement := "SELECT {AddCalculatedMembers({[countries].[Country].[(All)].Members})} DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS FROM [Model] CELL PROPERTIES CELL_ORDINAL"
	candidates := h.PredictivePrewarmStatements(statement, 3)
	if len(candidates) == 0 {
		t.Fatalf("expected at least one candidate")
	}
	found := false
	for _, candidate := range candidates {
		if strings.Contains(candidate, "[countries].[Country].[All].Children") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected normalized [All].Children candidate, got: %#v", candidates)
	}
}

func TestPredictivePrewarmStatementsDerivesCChildrenProbe(t *testing.T) {
	h := NewHandler(&model.CatalogConfig{Catalog: "auto"}, nil)
	statement := "SELECT {AddCalculatedMembers({[Product].[Product Category].[(All)].Members})} DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS FROM [Sample Sales] CELL PROPERTIES CELL_ORDINAL"
	candidates := h.PredictivePrewarmStatements(statement, 3)
	joined := strings.Join(candidates, "\n")
	if !strings.Contains(joined, "WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers([Product].[Product Category].currentmember.children).count'") {
		t.Fatalf("expected cChildren probe candidate, got: %s", joined)
	}
	if !strings.Contains(joined, "FROM [Sample Sales]") {
		t.Fatalf("expected cChildren probe candidate to retain cube name, got: %s", joined)
	}
}
