package membername

import (
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var (
	midnightDatetimeRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} 00:00:00(?:\.0+)?$`)
	floatLikeRE        = regexp.MustCompile(`^[+-]?(?:\d+\.\d+(?:[eE][+-]?\d+)?|\d+(?:[eE][+-]?\d+))$`)
)

// Literal escapes and normalizes a member value for XMLA unique-name rendering.
func Literal(value string) string {
	return strings.ReplaceAll(LiteralFromText(value), "]", "]]")
}

func LiteralFromText(text string) string {
	if midnightDatetimeRE.MatchString(text) {
		base := strings.SplitN(text, ".", 2)[0]
		return strings.Replace(base, " ", "T", 1)
	}

	stripped := strings.TrimSpace(text)
	if !floatLikeRE.MatchString(stripped) {
		return text
	}

	if expIdx := strings.LastIndexAny(stripped, "eE"); expIdx >= 0 {
		expDigits := strings.TrimLeft(stripped[expIdx+1:], "+-0")
		if len(expDigits) > 6 {
			return text
		}
	}

	num, ok := new(big.Float).SetString(stripped)
	if !ok {
		return text
	}
	if num.Sign() == 0 {
		return "0"
	}

	sci := strings.ToUpper(num.Text('e', -1))
	parts := strings.SplitN(sci, "E", 2)
	if len(parts) != 2 {
		return text
	}

	mantissa := strings.TrimRight(strings.TrimRight(parts[0], "0"), ".")
	if !strings.Contains(mantissa, ".") {
		mantissa += "."
	}
	exp, err := strconv.Atoi(parts[1])
	if err != nil {
		return text
	}
	return mantissa + "E" + strconv.Itoa(exp)
}
