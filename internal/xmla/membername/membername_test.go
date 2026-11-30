package membername

import "testing"

func TestLiteralEscapesBracket(t *testing.T) {
	if got := Literal("A]B"); got != "A]]B" {
		t.Fatalf("expected escaped bracket, got %q", got)
	}
}

func TestLiteralNormalizesExcelDateTimeAndFloatText(t *testing.T) {
	cases := map[string]string{
		"2020-01-02 00:00:00": "2020-01-02T00:00:00",
		"1.0":                 "1.E0",
		"0.00":                "0",
		"1.2300e+03":          "1.23E3",
	}
	for input, want := range cases {
		if got := Literal(input); got != want {
			t.Fatalf("Literal(%q) = %q, want %q", input, got, want)
		}
	}
}
