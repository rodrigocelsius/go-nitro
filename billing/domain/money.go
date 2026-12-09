// Package domain holds billing's pure rules, ported from pgharbor's billing
// module: amounts, prices, periods, proration, invoices, coupons, credits,
// dunning and spend limits. No I/O.
//
// Money is int64 in minor units of the currency (cents). Unit prices of
// metered usage are in micros: millionths of the major unit, so fractions
// of a cent per unit are exact (R$ 0,001 per call = 1_000 micros).
// Quantities are int64 in milli-units (1.5 hours = 1_500). No float64 is
// used for money; every product checks for overflow.
package domain

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
)

// Currency is an ISO 4217 code in upper case ("BRL").
type Currency string

var currencyRE = regexp.MustCompile(`^[A-Z]{3}$`)

// ParseCurrency validates a code ("brl" → "BRL").
func ParseCurrency(s string) (Currency, error) {
	c := Currency(strings.ToUpper(strings.TrimSpace(s)))
	if !currencyRE.MatchString(string(c)) {
		return "", invalid("currency is an ISO 4217 code such as BRL")
	}
	return c, nil
}

// exponents of currencies whose minor unit is not 1/100.
var exponents = map[Currency]int{
	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0, "PYG": 0, "RWF": 0,
	"UGX": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
}

// Exponent is the number of decimal places of the currency's minor unit.
func (c Currency) Exponent() int {
	if e, ok := exponents[c]; ok {
		return e
	}
	return 2
}

// MaxAmount caps every amount the app or an operator enters (a charge, a
// credit, a spend limit, a coupon): 10^13 minor units. Sums of capped
// amounts stay far from int64's limit.
const MaxAmount int64 = 10_000_000_000_000

// ErrOverflow reports an amount that does not fit in int64.
var ErrOverflow = errors.New("billing: amount overflows int64")

// mulDivRound is round(a*b/d), halves away from zero, or ErrOverflow.
func mulDivRound(a, b, d int64) (int64, error) {
	if d <= 0 {
		return 0, errors.New("billing: division by zero")
	}
	p := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	neg := p.Sign() < 0
	p.Abs(p)
	q, r := new(big.Int).QuoRem(p, big.NewInt(d), new(big.Int))
	if new(big.Int).Mul(r, big.NewInt(2)).Cmp(big.NewInt(d)) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, ErrOverflow
	}
	return q.Int64(), nil
}

// add sums amounts or reports ErrOverflow.
func add(a, b int64) (int64, error) {
	s := a + b
	if (b > 0 && s < a) || (b < 0 && s > a) {
		return 0, ErrOverflow
	}
	return s, nil
}

// sub is a − b or ErrOverflow.
func sub(a, b int64) (int64, error) {
	d := a - b
	if (b < 0 && d < a) || (b > 0 && d > a) {
		return 0, ErrOverflow
	}
	return d, nil
}

// Amount is the price in minor units of qtyMilli thousandths of a unit at
// unitMicros millionths of the major unit each, rounded half away from
// zero: Amount(1_500, 2_000_000, "BRL") = 300 (1.5 × R$ 2,00 = R$ 3,00).
func Amount(qtyMilli, unitMicros int64, cur Currency) (int64, error) {
	// micros → minor units divides by 10^(6-exp); milli → units by 1000.
	d := int64(1000)
	for range 6 - cur.Exponent() {
		d *= 10
	}
	return mulDivRound(qtyMilli, unitMicros, d)
}

// MicrosOf converts an amount in minor units to micros of the major unit
// (49_00 BRL → 49_000_000).
func MicrosOf(minor int64, cur Currency) (int64, error) {
	m := int64(1)
	for range 6 - cur.Exponent() {
		m *= 10
	}
	return mulDivRound(minor, m, 1)
}

// Format renders an amount for people ("BRL 12.34"; locales are the
// app's job, see nitro.Money).
func Format(cur Currency, minor int64) string {
	sign := ""
	if minor < 0 {
		sign = "-"
	}
	u := new(big.Int).Abs(big.NewInt(minor))
	e := cur.Exponent()
	if e == 0 {
		return fmt.Sprintf("%s %s%s", cur, sign, u)
	}
	div := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(e)), nil)
	q, r := new(big.Int).QuoRem(u, div, new(big.Int))
	return fmt.Sprintf("%s %s%s.%0*d", cur, sign, q, e, r.Int64())
}

// FormatMilli renders a quantity in milli-units ("1.5", "3").
func FormatMilli(q int64) string {
	sign := ""
	if q < 0 {
		sign, q = "-", -q
	}
	if q%1000 == 0 {
		return fmt.Sprintf("%s%d", sign, q/1000)
	}
	return strings.TrimRight(fmt.Sprintf("%s%d.%03d", sign, q/1000, q%1000), "0")
}
