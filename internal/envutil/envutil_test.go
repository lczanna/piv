package envutil

import "testing"

func TestBoolSpellings(t *testing.T) {
	for raw, want := range map[string]bool{
		"1": true, "true": true, "YES": true, "On": true,
		"0": false, "false": false, "No": false, "OFF": false,
	} {
		t.Setenv("PIV_ENVUTIL_TEST", raw)
		if got := Bool("PIV_ENVUTIL_TEST", !want); got != want {
			t.Fatalf("Bool(%q) = %v, want %v", raw, got, want)
		}
	}
	t.Setenv("PIV_ENVUTIL_TEST", "maybe")
	if !Bool("PIV_ENVUTIL_TEST", true) || Bool("PIV_ENVUTIL_TEST", false) {
		t.Fatalf("unrecognized values must yield the fallback")
	}
	if !Bool("PIV_ENVUTIL_UNSET", true) || Bool("PIV_ENVUTIL_UNSET", false) {
		t.Fatalf("unset values must yield the fallback")
	}
}

func TestIntVariants(t *testing.T) {
	t.Setenv("PIV_ENVUTIL_TEST", "-7")
	if got := Int("PIV_ENVUTIL_TEST", 3); got != -7 {
		t.Fatalf("Int must not clamp, got %d", got)
	}
	if got := IntAtLeast("PIV_ENVUTIL_TEST", 3, 0); got != 0 {
		t.Fatalf("IntAtLeast must clamp to min, got %d", got)
	}
	if got := Int64AtLeast("PIV_ENVUTIL_TEST", 3, -10); got != -7 {
		t.Fatalf("Int64AtLeast above min must parse, got %d", got)
	}
	t.Setenv("PIV_ENVUTIL_TEST", "nan")
	if got := IntAtLeast("PIV_ENVUTIL_TEST", -5, 0); got != -5 {
		t.Fatalf("unparseable values yield the fallback unclamped, got %d", got)
	}
}
