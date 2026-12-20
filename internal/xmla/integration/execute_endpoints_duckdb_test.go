//go:build duckdb && xmlaintegration
// +build duckdb,xmlaintegration

package integration

import (
	"strconv"
	"strings"
	"testing"

	"piv/internal/model"
	"piv/internal/xmla"
	"piv/internal/xmla/soap"
)

func TestExecuteEndpoints_SimpleQueryRevenueByCountry(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d,
		"SELECT {[Measures].[Revenue]} ON COLUMNS, "+
			"{[Geography].[Geography].[Country].MEMBERS} ON ROWS "+
			"FROM [Sample Sales]",
		"",
	)

	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	if got := len(axis0.descendants(soap.MDDataSetNS, "Tuple")); got != 1 {
		t.Fatalf("expected 1 Axis0 tuple, got %d", got)
	}

	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	if got := len(axis1.descendants(soap.MDDataSetNS, "Tuple")); got != 2 {
		t.Fatalf("expected 2 Axis1 tuples, got %d", got)
	}

	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) != 2 {
		t.Fatalf("expected 2 cells, got %d", len(cells))
	}
	for _, cell := range cells {
		raw := cell.childText(soap.MDDataSetNS, "Value")
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			t.Fatalf("invalid cell value %q: %v", raw, err)
		}
		if value <= 0 {
			t.Fatalf("expected positive cell value, got %f", value)
		}
	}
}

func TestExecuteEndpoints_CrossJoinCountryByCategory(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d,
		"SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS, "+
			"NON EMPTY CROSSJOIN({[Geography].[Geography].[Country].MEMBERS}, "+
			"{[Product].[Product].[Product Category].MEMBERS}) ON ROWS "+
			"FROM [Sample Sales]",
		"",
	)

	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	if got := len(axis0.descendants(soap.MDDataSetNS, "Tuple")); got != 2 {
		t.Fatalf("expected 2 Axis0 tuples, got %d", got)
	}

	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	tuples := axis1.descendants(soap.MDDataSetNS, "Tuple")
	if len(tuples) < 4 {
		t.Fatalf("expected at least 4 Axis1 tuples, got %d", len(tuples))
	}
	for _, tuple := range tuples {
		if got := len(tuple.children(soap.MDDataSetNS, "Member")); got != 2 {
			t.Fatalf("expected 2 members per tuple, got %d", got)
		}
	}
}

func TestExecuteEndpoints_RowsOnlyCountryPopulatesAxis1(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d,
		"SELECT NON EMPTY {[Geography].[Country].Members} ON ROWS FROM [Sample Sales]",
		"",
	)
	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	a0 := axis0.descendants(soap.MDDataSetNS, "Tuple")
	if len(a0) != 1 {
		t.Fatalf("expected 1 Axis0 tuple, got %d", len(a0))
	}
	a0Member := a0[0].child(soap.MDDataSetNS, "Member")
	if a0Member == nil {
		t.Fatal("missing Axis0 member")
	}
	if got := a0Member.childText(soap.MDDataSetNS, "UName"); got != "[Measures].[__PivotExists]" {
		t.Fatalf("unexpected Axis0 member UName: %q", got)
	}

	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	if got := len(axis1.descendants(soap.MDDataSetNS, "Tuple")); got != 2 {
		t.Fatalf("expected 2 rows, got %d", got)
	}
}

func TestExecuteEndpoints_NativeCChildrenProbeAxisAndValues(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"WITH MEMBER [Measures].cChildren As " +
		"'AddCalculatedMembers([Product].[Product Category].currentmember.children).count' " +
		"Set FilteredMembers As '{[Product].[Product Category].[All]}' " +
		"Select {[Measures].cChildren} on ROWS, " +
		"Hierarchize(Generate(FilteredMembers, Ascendants([Product].[Product Category].currentmember))) " +
		"DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS " +
		"FROM [Sample Sales]"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	axis0Tuples := resp.descendants(soap.MDDataSetNS, "Axis")
	var axis0 *xmlNode
	for _, a := range axis0Tuples {
		if a.attr("name") == "Axis0" {
			axis0 = a
			break
		}
	}
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	a0 := axis0.descendants(soap.MDDataSetNS, "Tuple")
	if len(a0) != 1 {
		t.Fatalf("expected 1 Axis0 tuple, got %d", len(a0))
	}
	member := a0[0].child(soap.MDDataSetNS, "Member")
	if member == nil {
		t.Fatal("missing Axis0 member")
	}
	if got := member.childText(soap.MDDataSetNS, "UName"); got != "[Product].[Product Category].[All]" {
		t.Fatalf("unexpected Axis0 member UName: %q", got)
	}
	if got := member.childText(soap.MDDataSetNS, "MEMBER_TYPE"); got != "2" {
		t.Fatalf("unexpected Axis0 MEMBER_TYPE: %q", got)
	}

	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	a1 := axis1.descendants(soap.MDDataSetNS, "Tuple")
	if len(a1) != 1 {
		t.Fatalf("expected 1 Axis1 tuple, got %d", len(a1))
	}
	rowMember := a1[0].child(soap.MDDataSetNS, "Member")
	if rowMember == nil {
		t.Fatal("missing Axis1 member")
	}
	if got := rowMember.childText(soap.MDDataSetNS, "UName"); got != "[Measures].[cChildren]" {
		t.Fatalf("unexpected Axis1 member UName: %q", got)
	}

	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) != 1 {
		t.Fatalf("expected 1 cell, got %d", len(cells))
	}
	expectedRows, err := d.Execute.Backend.Execute(
		"SELECT COUNT(DISTINCT product_category) AS cnt FROM sample_sales WHERE product_category IS NOT NULL",
	)
	if err != nil || len(expectedRows) == 0 {
		t.Fatalf("expected count query failed: err=%v rows=%d", err, len(expectedRows))
	}
	want := toFloat64(expectedRows[0]["cnt"])
	got := toFloat64(cells[0].childText(soap.MDDataSetNS, "Value"))
	if got != want {
		t.Fatalf("unexpected cChildren value: got=%v want=%v", got, want)
	}
}

func TestExecuteEndpoints_DimensionMembersEmitMemberTypeWhenRequested(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	mdx := "" +
		"SELECT {AddCalculatedMembers({[Product].[Product Category].[(All)].Members})} " +
		"DIMENSION PROPERTIES MEMBER_TYPE ON COLUMNS " +
		"FROM [Sample Sales] CELL PROPERTIES CELL_ORDINAL"
	resp := mustDispatchExecute(t, d, mdx, "Native")

	axis0 := axis(resp, "Axis0")
	if axis0 == nil {
		t.Fatal("missing Axis0")
	}
	members := axis0.descendants(soap.MDDataSetNS, "Member")
	if len(members) == 0 {
		t.Fatal("expected members")
	}
	if got := members[0].childText(soap.MDDataSetNS, "UName"); got != "[Product].[Product Category].[All]" {
		t.Fatalf("unexpected member UName: %q", got)
	}
	if got := members[0].childText(soap.MDDataSetNS, "MEMBER_TYPE"); got != "2" {
		t.Fatalf("unexpected MEMBER_TYPE: %q", got)
	}

	expectedRows, err := d.Execute.Backend.Execute(
		"SELECT COUNT(DISTINCT product_category) AS cnt FROM sample_sales WHERE product_category IS NOT NULL",
	)
	if err != nil || len(expectedRows) == 0 {
		t.Fatalf("expected count query failed: err=%v rows=%d", err, len(expectedRows))
	}
	displayInfo, err := strconv.Atoi(members[0].childText(soap.MDDataSetNS, "DisplayInfo"))
	if err != nil {
		t.Fatalf("invalid DisplayInfo: %v", err)
	}
	if displayInfo != int(toFloat64(expectedRows[0]["cnt"])) {
		t.Fatalf("unexpected DisplayInfo=%d expected=%v", displayInfo, expectedRows[0]["cnt"])
	}
}

func TestExecuteEndpoints_SlicerAxisAlwaysPresent(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d,
		"SELECT {[Measures].[Revenue]} ON COLUMNS, "+
			"{[Geography].[Geography].[Country].MEMBERS} ON ROWS "+
			"FROM [Sample Sales]",
		"",
	)
	if slicer := axis(resp, "SlicerAxis"); slicer == nil {
		t.Fatal("missing SlicerAxis")
	}
}

func TestExecuteEndpoints_MemberUNameFormat(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d,
		"SELECT {[Measures].[Revenue]} ON COLUMNS, "+
			"{[Geography].[Geography].[Country].MEMBERS} ON ROWS "+
			"FROM [Sample Sales]",
		"",
	)
	axis1 := axis(resp, "Axis1")
	if axis1 == nil {
		t.Fatal("missing Axis1")
	}
	for _, member := range axis1.descendants(soap.MDDataSetNS, "Member") {
		if uname := member.childText(soap.MDDataSetNS, "UName"); !strings.Contains(uname, "[Geography].[Country].&[") {
			t.Fatalf("unexpected member UName: %q", uname)
		}
	}
}

func TestExecuteEndpoints_CellOrdinalsSequential(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d,
		"SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS, "+
			"{[Geography].[Geography].[Country].MEMBERS} ON ROWS "+
			"FROM [Sample Sales]",
		"",
	)
	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) == 0 {
		t.Fatal("expected cells")
	}
	for i, cell := range cells {
		ord, err := strconv.Atoi(cell.attr("CellOrdinal"))
		if err != nil {
			t.Fatalf("invalid CellOrdinal: %v", err)
		}
		if ord != i {
			t.Fatalf("expected CellOrdinal %d, got %d", i, ord)
		}
	}
}

func TestExecuteEndpoints_EmptyMDXReturnsSOAPEnvelope(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, "", "")
	if resp.XMLName.Space != soap.SOAPNS || resp.XMLName.Local != "Envelope" {
		t.Fatalf("unexpected root element: {%s}%s", resp.XMLName.Space, resp.XMLName.Local)
	}
}

func TestExecuteEndpoints_BadCubeReturnsFault(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatch(t, d, buildExecuteSOAP("SELECT {[Measures].[Revenue]} ON COLUMNS FROM [NonExistent]", ""))
	fault := resp.firstDescendant(soap.SOAPNS, "Fault")
	if fault == nil {
		t.Fatalf("expected SOAP fault, got root=%s", resp.XMLName.Local)
	}
	if msg := fault.childText("", "faultstring"); !strings.Contains(msg, "Unknown cube") {
		t.Fatalf("unexpected faultstring: %q", msg)
	}
}

func TestExecuteEndpoints_ColumnsOnlyQuery(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sample Sales]", "")
	if axis(resp, "Axis0") == nil {
		t.Fatal("missing Axis0")
	}
	if axis(resp, "Axis1") != nil {
		t.Fatal("did not expect Axis1")
	}
	cells := resp.descendants(soap.MDDataSetNS, "Cell")
	if len(cells) != 1 {
		t.Fatalf("expected 1 cell, got %d", len(cells))
	}
}

func TestExecuteEndpoints_ResponseIsValidSOAP(t *testing.T) {
	d := mustNewSampleSalesDispatcher(t)
	resp := mustDispatchExecute(t, d, "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sample Sales]", "")
	if resp.XMLName.Space != soap.SOAPNS || resp.XMLName.Local != "Envelope" {
		t.Fatalf("unexpected root: {%s}%s", resp.XMLName.Space, resp.XMLName.Local)
	}
	if body := resp.child(soap.SOAPNS, "Body"); body == nil {
		t.Fatal("missing SOAP Body")
	}
}

func TestExecuteEndpoints_DistinctCountRollupExactNotAdditive(t *testing.T) {
	backend := mustNewBackend(t)
	mustExecSQL(t, backend, "CREATE TABLE distinct_fact(country VARCHAR, city VARCHAR, customer_id VARCHAR)")
	mustExecSQL(t, backend, "INSERT INTO distinct_fact VALUES ('US','NY','A'),('US','NY','B'),('US','SF','B'),('US','SF','C')")

	cfg := &model.CatalogConfig{
		Catalog: "auto",
		Cubes: []model.CubeConfig{
			{
				Name: "Model",
				Source: model.SourceConfig{
					DuckDB: map[string]any{"path": ":memory:", "table": "distinct_fact"},
				},
				Measures: []model.MeasureConfig{
					{Name: "Distinct Customers", Column: "customer_id", Aggregation: "distinctcount"},
				},
				Dimensions: []model.DimensionConfig{
					{
						Name: "geo",
						Hierarchy: []model.LevelConfig{
							{Name: "Country", Column: "country"},
							{Name: "City", Column: "city"},
						},
					},
				},
			},
		},
	}
	d := xmla.NewDispatcher(cfg, backend)

	respTotal := mustDispatchExecute(t, d,
		"SELECT {[Measures].[Distinct Customers]} ON COLUMNS, {[geo].[Country].[All]} ON ROWS FROM [Model]",
		"",
	)
	totalCells := respTotal.descendants(soap.MDDataSetNS, "Cell")
	if len(totalCells) != 1 {
		t.Fatalf("expected 1 total cell, got %d", len(totalCells))
	}
	total := toFloat64(totalCells[0].childText(soap.MDDataSetNS, "Value"))

	respCity := mustDispatchExecute(t, d,
		"SELECT {[Measures].[Distinct Customers]} ON COLUMNS, {[geo].[City].[City].Members} ON ROWS FROM [Model]",
		"",
	)
	cityCells := respCity.descendants(soap.MDDataSetNS, "Cell")
	values := make([]float64, 0, len(cityCells))
	for _, cell := range cityCells {
		values = append(values, toFloat64(cell.childText(soap.MDDataSetNS, "Value")))
	}
	if len(values) != 2 || values[0] != 2.0 || values[1] != 2.0 {
		t.Fatalf("unexpected city values: %#v", values)
	}
	if total != 3.0 {
		t.Fatalf("expected total=3.0, got %v", total)
	}
	if total == values[0]+values[1] {
		t.Fatalf("expected non-additive rollup, got total=%v citySum=%v", total, values[0]+values[1])
	}
}

func toFloat64(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f
	default:
		return 0
	}
}
