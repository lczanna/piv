package datalimit

import "testing"

func TestMemberLimitRecognizesTopNUniqueNames(t *testing.T) {
	for _, tc := range []struct {
		name   string
		member string
		want   int
	}{
		{name: "default top", member: LimitMemberUniqueName(DefaultVisibleRows), want: DefaultVisibleRows},
		{name: "top 2000", member: LimitMemberUniqueName(2000), want: 2000},
		{name: "full data amp", member: LimitMemberUniqueName(0), want: 0},
		{name: "full data caption", member: FullMemberName, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := MemberLimit(tc.member)
			if !ok {
				t.Fatalf("MemberLimit(%q) did not recognize member", tc.member)
			}
			if got != tc.want {
				t.Fatalf("MemberLimit(%q) = %d, want %d", tc.member, got, tc.want)
			}
		})
	}
}

func TestHierarchyAllMemberIsDefaultTopNNotFullData(t *testing.T) {
	if !IsHierarchyAllMember(AllMemberUniqueName()) {
		t.Fatalf("expected %q to be recognized as the Data Limit hierarchy All member", AllMemberUniqueName())
	}
	if got, ok := MemberLimit(AllMemberUniqueName()); ok {
		t.Fatalf("MemberLimit(%q) = %d, true; hierarchy All should not be the uncapped leaf", AllMemberUniqueName(), got)
	}
	if IsFullMember(AllMemberUniqueName()) {
		t.Fatalf("hierarchy All member must not disable the Data Limit cap")
	}
}

func TestMemberLimitRejectsOtherHierarchyAllMembers(t *testing.T) {
	for _, member := range []string{
		"[Arrest].[Arrest].[All]",
		"[Block].[Block].[All]",
		"[Product].[Category].&[Top 1000]",
	} {
		if got, ok := MemberLimit(member); ok {
			t.Fatalf("MemberLimit(%q) = %d, true; want rejected", member, got)
		}
	}
}

func TestAllMemberCaptionSpellsOutDefaultCap(t *testing.T) {
	if got := AllMemberCaptionFor(1000); got != "Default (Top 1000)" {
		t.Fatalf("AllMemberCaptionFor(1000) = %q", got)
	}
	if got := AllMemberCaptionFor(500); got != "Default (Top 500)" {
		t.Fatalf("AllMemberCaptionFor(500) = %q", got)
	}
	if got := AllMemberCaptionFor(0); got != AllMemberName {
		t.Fatalf("AllMemberCaptionFor(0) = %q, want plain All when uncapped", got)
	}
	if got := AllMemberCaption(); got != AllMemberCaptionFor(DefaultVisibleRows) {
		t.Fatalf("AllMemberCaption() = %q, want default-row caption", got)
	}
}

func TestIsHierarchyAllMemberAcceptsDisplayCaption(t *testing.T) {
	if !IsHierarchyAllMember(AllMemberCaption()) {
		t.Fatalf("expected caption %q to resolve to the hierarchy All member", AllMemberCaption())
	}
	if got, ok := MemberLimit(AllMemberCaption()); ok {
		t.Fatalf("MemberLimit(%q) = %d, true; the All caption is not a leaf selection", AllMemberCaption(), got)
	}
}
