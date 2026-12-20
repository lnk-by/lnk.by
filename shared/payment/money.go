// Package payment is the boundary between lnk.by's billing rules and whoever takes the money. lnk.by
// owns the subscription, the price and every discount; a Provider only charges, refunds and reports
// what happened. See docs/BILLING.md ("Payment providers").
package payment

import (
	"fmt"
	"regexp"
	"strings"
)

// Money is an amount in minor units (cents, agorot) of one ISO-4217 currency. Never a float.
type Money struct {
	AmountMinor int64  `json:"amountMinor"`
	Currency    string `json:"currency"`
}

func (m Money) String() string { return fmt.Sprintf("%d %s (minor units)", m.AmountMinor, m.Currency) }

var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

// NormalizeCurrency upper-cases a currency code and checks it is three letters (ISO 4217 shape).
func NormalizeCurrency(c string) (string, bool) {
	c = strings.ToUpper(strings.TrimSpace(c))
	return c, currencyRe.MatchString(c)
}

// PercentOf returns pct % of amount in minor units, rounded half-up (away from zero for the
// non-negative amounts billing uses). pct may exceed 100. Pure integer arithmetic.
func PercentOf(amount int64, pct int) int64 {
	return MulDiv(amount, int64(pct), 100)
}

// MulDiv returns amount × num / den rounded half-up, for non-negative amount and num and positive
// den (negative values round half away from zero). Used for percentages and day-based proration.
func MulDiv(amount, num, den int64) int64 {
	if den <= 0 {
		return 0
	}
	p := amount * num
	if p < 0 {
		return -((-p*2 + den) / (2 * den))
	}
	return (p*2 + den) / (2 * den)
}
