package mdx

import (
	"strings"
	"testing"
)

func TestCollapseMdxWhitespacePreservesBracketedSpaces(t *testing.T) {
	text := "SELECT\n  {[Measures].[Row Count]}\nON COLUMNS WHERE ([D].[L].&[        ])"
	got := CollapseMdxWhitespace(text)
	if !strings.Contains(got, "[D].[L].&[        ]") {
		t.Fatalf("expected bracketed spaces to be preserved, got: %s", got)
	}
	replaced := strings.ReplaceAll(got, "[        ]", "")
	if strings.Contains(replaced, "  ") {
		t.Fatalf("expected collapsed spaces outside brackets, got: %s", got)
	}
}

func TestParserSimpleSelect(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales]"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if q.Cube != "Sales" {
		t.Fatalf("expected cube Sales, got %q", q.Cube)
	}
	if q.Columns == nil {
		t.Fatal("expected columns axis")
	}
	if q.Rows != nil {
		t.Fatal("expected rows axis to be nil")
	}
}

func TestParserRowsOnlyAxis(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT NON EMPTY {[Geography].[Geography].[Country].MEMBERS} ON ROWS FROM [Sample Sales]"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if q.Cube != "Sample Sales" {
		t.Fatalf("unexpected cube: %q", q.Cube)
	}
	if q.Columns != nil {
		t.Fatal("expected columns axis to be nil")
	}
	if q.Rows == nil || !q.Rows.NonEmpty {
		t.Fatal("expected non-empty rows axis")
	}
}

func TestParserMultipleMeasures(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue], [Measures].[Cost]} ON COLUMNS FROM [Sales]"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	setExpr, ok := q.Columns.Expression.(SetExpression)
	if !ok {
		t.Fatalf("expected SetExpression, got %T", q.Columns.Expression)
	}
	if len(setExpr.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(setExpr.Items))
	}
	m0, ok := setExpr.Items[0].(MeasureRef)
	if !ok || m0.Name != "Revenue" {
		t.Fatalf("unexpected first measure item: %#v (%T)", setExpr.Items[0], setExpr.Items[0])
	}
	m1, ok := setExpr.Items[1].(MeasureRef)
	if !ok || m1.Name != "Cost" {
		t.Fatalf("unexpected second measure item: %#v (%T)", setExpr.Items[1], setExpr.Items[1])
	}
}

func TestParserCapturesDimensionAndCellProperties(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} DIMENSION PROPERTIES PARENT_UNIQUE_NAME ON COLUMNS, " +
		"{[Geography].[Geography].[Country].MEMBERS} DIMENSION PROPERTIES HIERARCHY_UNIQUE_NAME ON ROWS " +
		"FROM [Sales] CELL PROPERTIES VALUE, FORMATTED_VALUE"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	if len(q.DimensionProperties) != 2 {
		t.Fatalf("expected 2 dimension properties, got %d", len(q.DimensionProperties))
	}
	if q.DimensionProperties[0] != "PARENT_UNIQUE_NAME" || q.DimensionProperties[1] != "HIERARCHY_UNIQUE_NAME" {
		t.Fatalf("unexpected dimension properties: %#v", q.DimensionProperties)
	}
	if _, ok := q.DimensionPropertyAxes["Axis0"]; !ok {
		t.Fatal("expected Axis0 dimension property flag")
	}
	if _, ok := q.DimensionPropertyAxes["Axis1"]; !ok {
		t.Fatal("expected Axis1 dimension property flag")
	}
	if len(q.CellProperties) != 2 || q.CellProperties[0] != "VALUE" || q.CellProperties[1] != "FORMATTED_VALUE" {
		t.Fatalf("unexpected cell properties: %#v", q.CellProperties)
	}
}

func TestParserCrossJoinAndNonEmpty(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS, NON EMPTY CROSSJOIN({[Geography].[Geography].[Country].MEMBERS}, {[Product].[Product].[Product Category].MEMBERS}) ON ROWS FROM [Sales]"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if q.Rows == nil || !q.Rows.NonEmpty {
		t.Fatal("expected non-empty rows axis")
	}
	cj, ok := q.Rows.Expression.(CrossJoin)
	if !ok {
		t.Fatalf("expected CrossJoin, got %T", q.Rows.Expression)
	}
	if len(cj.Sets) != 2 {
		t.Fatalf("expected 2 crossjoin sets, got %d", len(cj.Sets))
	}
}

func TestParserWhereSlicerMemberKey(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales] WHERE ([financials].[Discount Band].&[High])"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(q.Slicer) != 1 {
		t.Fatalf("expected one slicer member, got %d", len(q.Slicer))
	}
	ref := q.Slicer[0]
	if ref.Dimension != "financials" || ref.Hierarchy != "Discount Band" || ref.Member != "High" {
		t.Fatalf("unexpected slicer ref: %#v", ref)
	}
	if !ref.HasMemberKey {
		t.Fatal("expected HasMemberKey=true")
	}
}

func TestParserSubselectSlicerMergedWithWhere(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS FROM (SELECT ({[Product].[Category].&[Electronics]}) ON COLUMNS FROM [Sales]) WHERE ([Geography].[Country].&[US])"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(q.Slicer) != 2 {
		t.Fatalf("expected 2 slicer refs, got %d", len(q.Slicer))
	}
	pairs := map[string]struct{}{}
	for _, s := range q.Slicer {
		pairs[s.Dimension+"|"+s.Hierarchy+"|"+s.Member] = struct{}{}
	}
	if _, ok := pairs["Product|Category|Electronics"]; !ok {
		t.Fatalf("missing Product slicer in %#v", pairs)
	}
	if _, ok := pairs["Geography|Country|US"]; !ok {
		t.Fatalf("missing Geography slicer in %#v", pairs)
	}
}

func TestParserDrilldownMemberExclusionAndTargetHierarchy(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS, NON EMPTY Hierarchize(DrilldownMember(CrossJoin({[financials].[Country].[All],[financials].[Country].[Country].AllMembers}, {([financials].[Month Name].[All])}), {-{[financials].[Country].&[Canada]}}, [financials].[Month Name])) ON ROWS FROM [Sales]"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	h, ok := q.Rows.Expression.(Hierarchize)
	if !ok {
		t.Fatalf("expected Hierarchize, got %T", q.Rows.Expression)
	}
	ddm, ok := h.InnerSet.(DrillDownMember)
	if !ok {
		t.Fatalf("expected DrillDownMember, got %T", h.InnerSet)
	}
	if ddm.TargetHierarchy == nil || ddm.TargetHierarchy.Dimension != "financials" || ddm.TargetHierarchy.Hierarchy != "Month Name" {
		t.Fatalf("unexpected target hierarchy: %#v", ddm.TargetHierarchy)
	}
	if len(ddm.ExcludeMembers) != 1 || ddm.ExcludeMembers[0].Member != "Canada" {
		t.Fatalf("unexpected exclusion members: %#v", ddm.ExcludeMembers)
	}
}

func TestParserChildrenFunction(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {AddCalculatedMembers({[Product].[Category].[All].Children})} ON COLUMNS FROM [Sales]"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	rootSet, ok := q.Columns.Expression.(SetExpression)
	if !ok || len(rootSet.Items) != 1 {
		t.Fatalf("unexpected columns root expression: %#v", q.Columns.Expression)
	}
	nestedSet, ok := rootSet.Items[0].(SetExpression)
	if !ok || len(nestedSet.Items) != 1 {
		t.Fatalf("unexpected nested set expression: %#v", rootSet.Items[0])
	}
	childFn, ok := nestedSet.Items[0].(ChildrenFunction)
	if !ok {
		t.Fatalf("expected ChildrenFunction, got %T", nestedSet.Items[0])
	}
	if childFn.MemberRef.Dimension != "Product" || childFn.MemberRef.Hierarchy != "Category" || childFn.MemberRef.Level != "All" {
		t.Fatalf("unexpected children function member ref: %#v", childFn.MemberRef)
	}
}

func TestParserMembersFunction(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS, {[Product].[Product].[Product Category].MEMBERS} ON ROWS FROM [Sales]"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	rowSet, ok := q.Rows.Expression.(SetExpression)
	if !ok || len(rowSet.Items) != 1 {
		t.Fatalf("unexpected row expression: %#v", q.Rows.Expression)
	}
	membersFn, ok := rowSet.Items[0].(MembersFunction)
	if !ok {
		t.Fatalf("expected MembersFunction, got %T", rowSet.Items[0])
	}
	if membersFn.MemberRef.Dimension != "Product" || membersFn.MemberRef.Level != "Product Category" {
		t.Fatalf("unexpected MembersFunction ref: %#v", membersFn.MemberRef)
	}
}

func TestParserWithMeasurePrefixIsIgnoredForAxisParsing(t *testing.T) {
	p := &Parser{}
	mdxText := "WITH MEASURE 'Sales'[CIMSum of Revenue] = SUM('Sales'[Revenue]) " +
		"SELECT NON EMPTY CrossJoin({[Measures].[CIMSum of Revenue]}, {[Geography].[Geography].[Country].Members}) ON COLUMNS, " +
		"NON EMPTY {[Product].[Product].[Product Category].Members} ON ROWS " +
		"FROM [Sales] CELL PROPERTIES VALUE"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if q.Cube != "Sales" {
		t.Fatalf("expected Sales cube, got %q", q.Cube)
	}
	if q.Columns == nil || !q.Columns.NonEmpty {
		t.Fatalf("expected non-empty columns axis")
	}
	if _, ok := q.Columns.Expression.(CrossJoin); !ok {
		t.Fatalf("expected CrossJoin columns expression, got %T", q.Columns.Expression)
	}
	if q.Rows == nil || !q.Rows.NonEmpty {
		t.Fatalf("expected non-empty rows axis")
	}
	withMeasure, ok := q.WithMeasures["CIMSum of Revenue"]
	if !ok {
		t.Fatalf("expected with-measure entry, got %#v", q.WithMeasures)
	}
	if withMeasure.Agg != "sum" || withMeasure.Column != "Revenue" {
		t.Fatalf("unexpected with-measure definition: %#v", withMeasure)
	}
}

func TestParserWhereSlicerHierarchyMemberWithoutExplicitLevel(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales] WHERE ([financials].[Discount Band].&[High])"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(q.Slicer) != 1 {
		t.Fatalf("expected one slicer ref, got %d", len(q.Slicer))
	}
	ref := q.Slicer[0]
	if ref.Dimension != "financials" || ref.Hierarchy != "Discount Band" || ref.Level != "" || ref.Member != "High" || !ref.HasMemberKey {
		t.Fatalf("unexpected slicer ref: %#v", ref)
	}
}

func TestParserWhereSlicerEmptyMemberKeyMarksPresence(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales] WHERE ([financials].[Discount Band].&[])"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(q.Slicer) != 1 {
		t.Fatalf("expected one slicer ref, got %d", len(q.Slicer))
	}
	ref := q.Slicer[0]
	if ref.Dimension != "financials" || ref.Hierarchy != "Discount Band" || ref.Member != "" || !ref.HasMemberKey {
		t.Fatalf("unexpected slicer ref: %#v", ref)
	}
}

func TestParserWhereSlicerPreservesMemberKeyWhitespace(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS FROM [Sales] WHERE ([financials].[Discount Band].&[        ])"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(q.Slicer) != 1 {
		t.Fatalf("expected one slicer ref, got %d", len(q.Slicer))
	}
	ref := q.Slicer[0]
	if ref.Member != "        " || len(ref.Member) != 8 || !ref.HasMemberKey {
		t.Fatalf("unexpected whitespace member key: %#v", ref)
	}
}

func TestParserSubselectMembersAreParsedAsSlicerFilters(t *testing.T) {
	p := &Parser{}
	mdxText := "SELECT {[Measures].[Revenue]} ON COLUMNS, {[Geography].[Geography].[Country].Members} ON ROWS " +
		"FROM (SELECT ({[Product].[Category].&[Electronics],[Product].[Category].&[Home]}, " +
		"{[Geography].[Country].&[US],[Geography].[Country].&[JP]}) ON COLUMNS FROM [Sales])"
	q, err := p.Parse(mdxText)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	got := map[string]struct{}{}
	for _, ref := range q.Slicer {
		got[ref.Dimension+"|"+ref.Hierarchy+"|"+ref.Member] = struct{}{}
	}
	want := []string{
		"Product|Category|Electronics",
		"Product|Category|Home",
		"Geography|Country|US",
		"Geography|Country|JP",
	}
	if len(got) != len(want) {
		t.Fatalf("unexpected slicer count: got %d want %d (%#v)", len(got), len(want), got)
	}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			t.Fatalf("missing slicer %q in %#v", key, got)
		}
	}
}
