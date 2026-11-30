package execute

import "testing"

func TestBorrowReleaseStringBuilderResets(t *testing.T) {
	b := borrowStringBuilder()
	b.WriteString("hello")
	releaseStringBuilder(b)

	again := borrowStringBuilder()
	defer releaseStringBuilder(again)
	if again.Len() != 0 {
		t.Fatalf("expected reset builder, len=%d", again.Len())
	}
}
