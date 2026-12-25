package flow

import (
	"math/big"
	"strings"
)

const maxDigits = 60

// ParseNumber reads a plain decimal number: digits, one point, a sign. No exponents and no thousands signs,
// because 1,234 is one thing in one country and another thing in the next.
func ParseNumber(s string) (*big.Rat, error) {
	t := strings.TrimSpace(s)
	b := strings.TrimLeft(t, "+-")
	digits, points := 0, 0
	for _, c := range b {
		switch {
		case c >= '0' && c <= '9':
			digits++
		case c == '.':
			points++
		default:
			digits = -1 << 30
		}
	}
	if len(t)-len(b) > 1 || digits < 1 || points > 1 || digits > maxDigits {
		if strings.TrimSpace(s) == "" {
			return nil, bad("There is no number.")
		}
		return nil, bad("“%s” is not a number. Write it like 1234.50, without spaces, commas or signs for a currency.", clip(s, 40))
	}
	r, ok := new(big.Rat).SetString(t)
	if !ok {
		return nil, bad("“%s” is not a number.", clip(s, 40))
	}
	return r, nil
}

// Decimal writes a number exactly when it has an end, and with ten places when it has none, such as 1/3.
func Decimal(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	places, d := 0, new(big.Int).Set(r.Denom())
	two, five, m, one := big.NewInt(2), big.NewInt(5), new(big.Int), big.NewInt(1)
	a, b := 0, 0
	for q := new(big.Int); ; a++ {
		if q.QuoRem(d, two, m); m.Sign() != 0 {
			break
		}
		d.Set(q)
	}
	for q := new(big.Int); ; b++ {
		if q.QuoRem(d, five, m); m.Sign() != 0 {
			break
		}
		d.Set(q)
	}
	places = max(a, b)
	if d.Cmp(one) != 0 || places > maxDigits/2 {
		places = 10
		r = round(r, places)
	}
	s := r.FloatString(places)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}

// round keeps n places. Halves go away from zero, as on an invoice.
func round(r *big.Rat, n int) *big.Rat {
	p := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
	x := new(big.Rat).Mul(r, new(big.Rat).SetInt(p))
	q := new(big.Int).Mul(new(big.Int).Abs(x.Num()), big.NewInt(2))
	q.Add(q, x.Denom())
	q.Quo(q, new(big.Int).Mul(x.Denom(), big.NewInt(2)))
	if x.Sign() < 0 {
		q.Neg(q)
	}
	return new(big.Rat).SetFrac(q, p)
}
