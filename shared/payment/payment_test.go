package payment

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPercentOfRoundsHalfUp(t *testing.T) {
	assert.Equal(t, int64(0), PercentOf(0, 17))
	assert.Equal(t, int64(17), PercentOf(100, 17))
	assert.Equal(t, int64(26), PercentOf(150, 17)) // 25.5 → 26
	assert.Equal(t, int64(25), PercentOf(149, 17)) // 25.33 → 25
	assert.Equal(t, int64(1), PercentOf(5, 10))    // 0.5 → 1
	assert.Equal(t, int64(0), PercentOf(4, 10))    // 0.4 → 0
	assert.Equal(t, int64(10800), PercentOf(10800, 100))
	assert.Equal(t, int64(-26), PercentOf(-150, 17)) // half away from zero
}

func TestMulDiv(t *testing.T) {
	assert.Equal(t, int64(1000), MulDiv(3000, 10, 30))
	assert.Equal(t, int64(1), MulDiv(1, 1, 2)) // 0.5 → 1
	assert.Equal(t, int64(0), MulDiv(1, 1, 3))
	assert.Equal(t, int64(0), MulDiv(5, 1, 0))
}

func TestNormalizeCurrency(t *testing.T) {
	c, ok := NormalizeCurrency(" ils ")
	assert.True(t, ok)
	assert.Equal(t, "ILS", c)
	_, ok = NormalizeCurrency("US")
	assert.False(t, ok)
	_, ok = NormalizeCurrency("U1D")
	assert.False(t, ok)
}

func TestFromEnv(t *testing.T) {
	t.Setenv("PAYMENT_PROVIDER", "")
	t.Setenv("BILLING_LIVE", "")
	p, err := FromEnv()
	require.NoError(t, err)
	assert.Equal(t, FakeName, p.Name())
	assert.True(t, p.Test())

	t.Setenv("BILLING_LIVE", "true")
	_, err = FromEnv()
	assert.ErrorContains(t, err, "BILLING_LIVE")

	t.Setenv("BILLING_LIVE", "")
	t.Setenv("PAYMENT_PROVIDER", "nosuch")
	_, err = FromEnv()
	assert.ErrorContains(t, err, "unknown PAYMENT_PROVIDER")
}

func TestMoneyDecimal(t *testing.T) {
	assert.Equal(t, "10.50", Money{AmountMinor: 1050, Currency: "USD"}.Decimal())
	assert.Equal(t, "0.05", Money{AmountMinor: 5, Currency: "EUR"}.Decimal())
	assert.Equal(t, "-5.00", Money{AmountMinor: -500, Currency: "ILS"}.Decimal())
	assert.Equal(t, "1200", Money{AmountMinor: 1200, Currency: "JPY"}.Decimal())
	assert.Equal(t, "1.234", Money{AmountMinor: 1234, Currency: "KWD"}.Decimal())
	assert.Equal(t, "9.00 USD", Money{AmountMinor: 900, Currency: "USD"}.Format())
	assert.Equal(t, 0, MinorDigits("jpy"))
	assert.Equal(t, 2, MinorDigits("XYZ"))
}
