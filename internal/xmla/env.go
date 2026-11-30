package xmla

import "piv/internal/envutil"

func envInt(name string, fallback int) int {
	return envutil.Int(name, fallback)
}

func envBool(name string, fallback bool) bool {
	return envutil.Bool(name, fallback)
}
