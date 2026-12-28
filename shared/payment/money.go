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

// minorDigits lists the ISO-4217 currencies whose minor unit is not 1/100 (the default).
var minorDigits = map[string]int{
	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0, "PYG": 0, "RWF": 0,
	"UGX": 0, "UYI": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
}

// MinorDigits is how many decimal places a currency's minor unit has (2 unless listed otherwise).
func MinorDigits(currency string) int {
	if d, ok := minorDigits[strings.ToUpper(currency)]; ok {
		return d
	}
	return 2
}

// Decimal renders the amount in major units with the currency's decimals, e.g. 1050 USD → "10.50",
// -500 USD → "-5.00", 1200 JPY → "1200". No grouping, no symbol: for exports and admin screens.
func (m Money) Decimal() string {
	d := MinorDigits(m.Currency)
	sign, v := "", m.AmountMinor
	if v < 0 {
		sign, v = "-", -v
	}
	if d == 0 {
		return fmt.Sprintf("%s%d", sign, v)
	}
	div := int64(1)
	for range d {
		div *= 10
	}
	return fmt.Sprintf("%s%d.%0*d", sign, v/div, d, v%div)
}

// Format is Decimal followed by the currency code, e.g. "10.50 USD".
func (m Money) Format() string { return m.Decimal() + " " + m.Currency }
