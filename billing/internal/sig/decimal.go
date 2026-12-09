package sig

import (
	"errors"
	"strconv"
	"strings"
)

// Decimal formats minor units of a 2-decimal currency ("4900" → "49.00").
func Decimal(minor int64) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	return sign + strconv.FormatInt(minor/100, 10) + "." + leftPad(strconv.FormatInt(minor%100, 10))
}

func leftPad(s string) string {
	if len(s) < 2 {
		return "0" + s
	}
	return s
}

// ParseDecimal reads a JSON decimal amount of a 2-decimal currency into
// minor units without floating point ("49.9" → 4990). More than two
// decimals, exponents and signs are refused.
func ParseDecimal(s string) (int64, error) {
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(frac) > 2 || len(whole) > 15 {
		return 0, errors.New("bad amount")
	}
	for _, r := range whole + frac {
		if r < '0' || r > '9' {
			return 0, errors.New("bad amount")
		}
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, _ := strconv.ParseInt(whole, 10, 64)
	f, _ := strconv.ParseInt(frac, 10, 64)
	return w*100 + f, nil
}
