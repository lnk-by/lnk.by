package paypal

import (
	"fmt"
	"strconv"

	"github.com/lnk.by/shared/payment"
)

// currencies PayPal accepts for payments, and the decimals PayPal uses for each.
// https://developer.paypal.com/reference/currency-codes/
// HUF and TWD have 2 decimals in ISO 4217 (payment.MinorDigits) but none at PayPal; JPY has none in both.
// BRL, CNY and MYR work only for in-country PayPal accounts (an outside account gets them converted).
var currencies = map[string]int{
	"AUD": 2, "BRL": 2, "CAD": 2, "CNY": 2, "CZK": 2, "DKK": 2, "EUR": 2, "HKD": 2, "HUF": 0, "ILS": 2,
	"JPY": 0, "MYR": 2, "MXN": 2, "TWD": 0, "NZD": 2, "NOK": 2, "PHP": 2, "PLN": 2, "GBP": 2, "SGD": 2,
	"SEK": 2, "CHF": 2, "THB": 2, "USD": 2,
}

// Supported reports whether PayPal takes payments in currency.
func Supported(currency string) bool {
	c, ok := payment.NormalizeCurrency(currency)
	if !ok {
		return false
	}
	_, ok = currencies[c]
	return ok
}

// amountOf renders a positive amount the way PayPal expects: a decimal string with PayPal's decimals
// for the currency. An amount PayPal can't represent (a fraction of a forint) is an error.
func amountOf(m payment.Money) (amount, error) {
	c, ok := payment.NormalizeCurrency(m.Currency)
	if !ok {
		return amount{}, fmt.Errorf("paypal: invalid currency %q", m.Currency)
	}
	ppDigits, ok := currencies[c]
	if !ok {
		return amount{}, fmt.Errorf("paypal: PayPal does not support the currency %s", c)
	}
	if m.AmountMinor <= 0 {
		return amount{}, fmt.Errorf("paypal: the amount must be positive, not %d", m.AmountMinor)
	}
	isoDigits := payment.MinorDigits(c)
	if ppDigits == isoDigits {
		return amount{CurrencyCode: c, Value: payment.Money{AmountMinor: m.AmountMinor, Currency: c}.Decimal()}, nil
	}
	// fewer decimals at PayPal than in ISO 4217 (HUF, TWD): only whole units can be paid
	div := int64(1)
	for range isoDigits - ppDigits {
		div *= 10
	}
	if m.AmountMinor%div != 0 {
		return amount{}, fmt.Errorf("paypal: %s amounts must be whole units at PayPal; %s is not", c, payment.Money{AmountMinor: m.AmountMinor, Currency: c}.Format())
	}
	return amount{CurrencyCode: c, Value: strconv.FormatInt(m.AmountMinor/div, 10)}, nil
}
