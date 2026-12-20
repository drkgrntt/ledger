// Package money handles amounts as integer cents. No floating point anywhere.
package money

import (
	"errors"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var (
	ErrFormat   = errors.New("money: not a valid number")
	ErrOverflow = errors.New("money: amount is too large")
)

// maxInput bounds what math/big is asked to parse from user input.
const maxInput = 40

var (
	amountRe  = regexp.MustCompile(`^(-\$?|\$-?)?((\d{1,3}(,\d{3})+|\d+)(\.\d{1,2})?|\.\d{1,2})$`)
	decimalRe = regexp.MustCompile(`^-?(\d+(\.\d+)?|\.\d+)$`)
)

// Parse reads "1,234.50", "$5" or "-.07" into cents. More than two decimals is
// an error rather than being rounded away.
func Parse(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if len(s) > maxInput || !amountRe.MatchString(s) {
		return 0, ErrFormat
	}
	neg := strings.Contains(s, "-")
	s = strings.NewReplacer("-", "", "$", "", ",", "").Replace(s)
	whole, frac, _ := strings.Cut(s, ".")
	digits := whole + (frac + "00")[:2]
	if neg {
		digits = "-" + digits
	}
	cents, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, ErrOverflow
	}
	return cents, nil
}

// Format writes cents as "1,234.50" or "-1.00".
func Format(cents int64) string {
	sign, u := "", uint64(cents)
	if cents < 0 {
		sign, u = "-", -u // unsigned negation is correct for MinInt64 too
	}
	whole := strconv.FormatUint(u/100, 10)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	frac := strconv.FormatUint(u%100+100, 10)[1:]
	return sign + whole + "." + frac
}

// Mul is quantity x unitCents, rounded half away from zero. quantity is a plain
// decimal such as "1.25", as stored in a numeric column.
func Mul(quantity string, unitCents int64) (int64, error) {
	q, err := decimal(quantity)
	if err != nil {
		return 0, err
	}
	return round(q.Mul(q, new(big.Rat).SetInt64(unitCents)))
}

// Percent is ratePercent of cents ("8.25" means 8.25%), rounded like Mul.
func Percent(cents int64, ratePercent string) (int64, error) {
	r, err := decimal(ratePercent)
	if err != nil {
		return 0, err
	}
	return round(r.Mul(r, big.NewRat(cents, 100)))
}

func decimal(s string) (*big.Rat, error) {
	s = strings.TrimSpace(s)
	// The regexp keeps out the fractions and exponents big.Rat would accept.
	if len(s) > maxInput || !decimalRe.MatchString(s) {
		return nil, ErrFormat
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, ErrFormat
	}
	return r, nil
}

func round(r *big.Rat) (int64, error) {
	q, m := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if m.Abs(m).Lsh(m, 1).Cmp(r.Denom()) >= 0 {
		q.Add(q, big.NewInt(int64(r.Sign())))
	}
	if !q.IsInt64() {
		return 0, ErrOverflow
	}
	return q.Int64(), nil
}
