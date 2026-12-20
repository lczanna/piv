package execute

import (
	"strings"
	"testing"
)

func TestCompactMemberUniqueNamesRewriteRoundTrip(t *testing.T) {
	t.Setenv("PIV_XMLA_COMPACT_MEMBER_UNAMES", "1")
	sessionID := "compact-test-session"
	original := "[City].[City].&[A very long member key]"
	layout := axisRenderLayout{
		Axis0Tuples: []axisRenderTuple{{
			Members: []axisRenderMember{{
				Hierarchy:   "[City].[City]",
				UName:       original,
				Caption:     "A very long member key",
				LName:       "[City].[City].[City]",
				LNum:        1,
				DisplayInfo: 0,
			}},
			DimValues: []string{"A very long member key"},
		}},
	}

	compacted := compactLayoutMemberUniqueNames(layout, sessionID)
	got := compacted.Axis0Tuples[0].Members[0].UName
	if got == original || !strings.HasPrefix(got, "[City].[City].&[$") {
		t.Fatalf("expected compact surrogate UName, got %q", got)
	}
	statement := "SELECT " + got + " ON COLUMNS FROM [Cube]"
	rewritten := rewriteCompactMemberUniqueNames(sessionID, statement)
	if !strings.Contains(rewritten, original) {
		t.Fatalf("expected rewritten statement to contain original UName, got %q", rewritten)
	}
}

func TestDirectMemberUNameCompactorOnlyCompactsRepeatedMembers(t *testing.T) {
	t.Setenv("PIV_XMLA_COMPACT_MEMBER_UNAMES", "0")
	t.Setenv("PIV_XMLA_COMPACT_MEMBER_UNAMES_AUTO", "1")
	t.Setenv("PIV_XMLA_COMPACT_MEMBER_UNAMES_AUTO_MIN_ROWS", "1")
	t.Setenv("PIV_XMLA_DIRECT_AXIS_MEMBER_CACHE_MIN_ROWS", "1")
	sessionID := "direct-compact-test-session"
	dims := []dimDef{
		{Dimension: "Crime", Level: "Block"},
		{Dimension: "Crime", Level: "Case Number"},
	}
	entries := []directAxisEntry{
		{key: []string{"0000X E 100 PL", "A1"}},
		{key: []string{"0000X E 100 PL", "A2"}},
		{key: []string{"0000X E 101 ST", "B1"}},
	}
	compactor := newDirectMemberUNameCompactor(sessionID, dims, entries)
	if compactor == nil {
		t.Fatalf("expected direct compactor")
	}

	repeated := makeDimensionRenderMember(dims[0], "0000X E 100 PL", 0)
	compactRepeated := compactor.compact(0, "0000X E 100 PL", repeated)
	if compactRepeated.UName == repeated.UName || !strings.Contains(compactRepeated.UName, ".&[$") {
		t.Fatalf("expected repeated parent member to be compacted, got %q", compactRepeated.UName)
	}

	uniqueLeaf := makeDimensionRenderMember(dims[1], "A1", 0)
	compactLeaf := compactor.compact(1, "A1", uniqueLeaf)
	if compactLeaf.UName != uniqueLeaf.UName {
		t.Fatalf("expected one-off leaf member to stay uncompact, got %q", compactLeaf.UName)
	}

	statement := "SELECT {" + compactRepeated.UName + "} ON ROWS FROM [Model]"
	rewritten := rewriteCompactMemberUniqueNames(sessionID, statement)
	if !strings.Contains(rewritten, repeated.UName) {
		t.Fatalf("expected compact parent UName to rewrite to original, got %q", rewritten)
	}

	cache := newDirectAxisMemberCache(dims, entries, compactor)
	if len(cache) != len(dims) {
		t.Fatalf("expected cache for %d dims, got %d", len(dims), len(cache))
	}
	cachedParent, ok := cache[0]["0000X E 100 PL"]
	if !ok || cachedParent.UName != compactRepeated.UName {
		t.Fatalf("expected repeated compact parent in member cache, got ok=%v member=%#v", ok, cachedParent)
	}
	if _, ok := cache[1]["A1"]; ok {
		t.Fatalf("did not expect one-off leaf member in repeated-member cache")
	}
}
