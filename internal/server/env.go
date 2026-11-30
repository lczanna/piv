package server

import "piv/internal/envutil"

// Local aliases over the shared flag parser; negative numeric flags clamp to
// zero, which callers rely on for "disabled" semantics.

func envBool(name string, fallback bool) bool {
	return envutil.Bool(name, fallback)
}

func envInt(name string, fallback int) int {
	return envutil.IntAtLeast(name, fallback, 0)
}

func envInt64(name string, fallback int64) int64 {
	return envutil.Int64AtLeast(name, fallback, 0)
}
