// Package envutil is the single home for PIV_* environment flag parsing.
// Packages keep thin local aliases for call-site brevity, but the accepted
// spellings and fallback rules live here so they cannot drift apart.
package envutil

import (
	"os"
	"strconv"
	"strings"
)

// Bool reads a boolean flag. Accepted spellings are 1/true/yes/on and
// 0/false/no/off (case-insensitive); anything else, including an unset or
// empty variable, yields the fallback.
func Bool(name string, fallback bool) bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv(name)))
	if raw == "" {
		return fallback
	}
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

// Int reads an integer flag; unset or unparseable values yield the fallback.
func Int(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return parsed
}

// IntAtLeast reads an integer flag and clamps parsed values to min. The
// fallback is returned as-is for unset or unparseable values.
func IntAtLeast(name string, fallback int, min int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if parsed < min {
		return min
	}
	return parsed
}

// Int64AtLeast is IntAtLeast for int64 flags.
func Int64AtLeast(name string, fallback int64, min int64) int64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fallback
	}
	if parsed < min {
		return min
	}
	return parsed
}
