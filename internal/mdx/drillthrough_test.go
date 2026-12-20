package mdx

import "testing"

func TestKeepQuotedWhitespaceAndEscapes(t *testing.T) {
	input := " select   [A]]  B] , 'a''  b', \"a\"\"  b\"  from [Sales]"
	if got := NormalizeCacheKey(input); got != "SELECT [A]]  B],'a''  b',\"a\"\"  b\" FROM [Sales]" {
		t.Fatal(got)
	}
	d, err := ParseDrillthrough("drillthrough MAXROWS 5 select ([D].[Field].&[A]]  B], [Measures].[Net  Sales]) on columns from [Sales];")
	if err != nil || d.Cube != "Sales" || d.MaxRows != 5 || len(d.Members) != 2 || d.Members[0].Member != "A]  B" || d.Members[1].Hierarchy != "Net  Sales" {
		t.Fatalf("unexpected parsed detail request %#v %v", d, err)
	}
}
