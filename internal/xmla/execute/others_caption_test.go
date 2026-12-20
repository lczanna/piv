package execute

import "testing"

func TestOthersUsesNeutralItemCount(t *testing.T) {
	for n, want := range map[int]string{1: "Others (1 more item)", 199000: "Others (199,000 more items)", 3344556: "Others (3,344,556 more items)"} {
		if got := dataLimitOthersCaption(n); got != want {
			t.Errorf("%q want %q", got, want)
		}
	}
	if got := dataLimitOthersCaptionApprox(1001); got != "Others (about 1,001 more items)" {
		t.Fatal(got)
	}
}
