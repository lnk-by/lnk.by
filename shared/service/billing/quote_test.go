package billing

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ptr[T any](v T) *T { return &v }

func sum(q Quote) int64 {
	var s int64
	for _, l := range q.Lines {
		s += l.AmountMinor
	}
	return s
}

func TestCalculateMonthly(t *testing.T) {
	q := Calculate(PriceInput{Plan: 1, Currency: "USD", Period: Month, MonthlyMinor: 900, AnnualDiscountPercent: 17})
	assert.Equal(t, int64(900), q.ListMinor)
	assert.Equal(t, int64(900), q.AmountMinor)
	assert.Equal(t, []Line{{Kind: LineList, AmountMinor: 900}}, q.Lines)
	assert.Equal(t, "fixed", q.Pricing)
}

func TestCalculateAnnualSystemDiscount(t *testing.T) {
	// 12 × 9.00 = 108.00; 17 % = 18.36 → 108.00 − 18.36 = 89.64
	q := Calculate(PriceInput{Plan: 1, Currency: "USD", Period: Year, MonthlyMinor: 900, AnnualDiscountPercent: 17})
	assert.Equal(t, int64(8964), q.ListMinor)
	assert.Equal(t, int64(8964), q.AmountMinor)
	assert.Equal(t, []Line{{Kind: LineList, AmountMinor: 10800}, {Kind: LineAnnual, AmountMinor: -1836, Percent: 17}}, q.Lines)
	assert.Equal(t, q.AmountMinor, sum(q))
}

func TestCalculateAnnualRoundsTheDiscount(t *testing.T) {
	cases := []struct {
		monthly int64
		pct     int
		want    int64
	}{
		{12, 17, 120},     // 144 × 17 % = 24.48 → 24 off
		{125, 17, 1245},   // 1500 × 17 % = 255 off exactly
		{1, 5, 11},        // 12 × 5 % = 0.6 → 1 off (rounded up)
		{1, 4, 12},        // 12 × 4 % = 0.48 → 0 off
		{3900, 17, 38844}, // ₪39: 46800 × 17 % = 7956 off
	}
	for _, c := range cases {
		q := Calculate(PriceInput{Currency: "ILS", Period: Year, MonthlyMinor: c.monthly, AnnualDiscountPercent: c.pct})
		assert.Equal(t, c.want, q.AmountMinor, "monthly %d at %d%%", c.monthly, c.pct)
		assert.Equal(t, q.AmountMinor, sum(q))
	}
	// no discount line when the rounded discount is 0
	assert.Len(t, Calculate(PriceInput{Currency: "ILS", Period: Year, MonthlyMinor: 1, AnnualDiscountPercent: 4}).Lines, 1)
}

func TestCalculateAnnualOwnPrice(t *testing.T) {
	q := Calculate(PriceInput{Currency: "USD", Period: Year, MonthlyMinor: 2900, AnnualMinor: ptr(int64(29000)), AnnualDiscountPercent: 17})
	assert.Equal(t, int64(29000), q.AmountMinor)
	assert.Equal(t, []Line{{Kind: LineList, AmountMinor: 34800}, {Kind: LineAnnual, AmountMinor: -5800}}, q.Lines)
	// the plan's annual price is used for a monthly quote? no: monthly ignores it
	q = Calculate(PriceInput{Currency: "USD", Period: Month, MonthlyMinor: 2900, AnnualMinor: ptr(int64(29000))})
	assert.Equal(t, int64(2900), q.AmountMinor)
}

func TestCalculateFree(t *testing.T) {
	for _, p := range []Period{Month, Year} {
		q := Calculate(PriceInput{Currency: "USD", Period: p, AnnualDiscountPercent: 17})
		assert.Equal(t, int64(0), q.AmountMinor)
		assert.Len(t, q.Lines, 1)
	}
}

func TestCalculateZeroAnnualDiscount(t *testing.T) {
	q := Calculate(PriceInput{Currency: "USD", Period: Year, MonthlyMinor: 900})
	assert.Equal(t, int64(10800), q.AmountMinor)
	assert.Len(t, q.Lines, 1)
}

func TestCalculateAdjustments(t *testing.T) {
	base := PriceInput{Currency: "USD", Period: Month, MonthlyMinor: 2900}

	in := base
	in.Adjustment = &Adjustment{Kind: "percent", Percent: 10}
	q := Calculate(in)
	assert.Equal(t, int64(2610), q.AmountMinor) // 2.90 off

	in.Adjustment = &Adjustment{Kind: "amount", AmountMinor: 500}
	assert.Equal(t, int64(2400), Calculate(in).AmountMinor)

	in.Adjustment = &Adjustment{Kind: "amount", AmountMinor: 99999} // never below 0
	assert.Equal(t, int64(0), Calculate(in).AmountMinor)

	// fixed replaces the price and ignores the promo
	in.Adjustment = &Adjustment{Kind: "fixed", AmountMinor: 1000}
	in.Promo = &Promo{Code: "X", Percent: 50}
	q = Calculate(in)
	assert.Equal(t, int64(1000), q.AmountMinor)
	assert.Equal(t, q.AmountMinor, sum(q))
	for _, l := range q.Lines {
		assert.NotEqual(t, LinePromo, l.Kind)
	}
}

func TestCalculatePromoAndCap(t *testing.T) {
	in := PriceInput{Currency: "USD", Period: Month, MonthlyMinor: 10000, Promo: &Promo{Code: "HALF", Percent: 50}}
	assert.Equal(t, int64(5000), Calculate(in).AmountMinor)

	// a 100 % promo on its own is not capped, even with a cap set
	in = PriceInput{Currency: "USD", Period: Month, MonthlyMinor: 10000, Promo: &Promo{Percent: 100}, MaxCombinedDiscount: ptr(60)}
	assert.Equal(t, int64(0), Calculate(in).AmountMinor)

	// adjustment 40 % then promo 50 % = 70 % off; capped at 60 % → 40.00
	in = PriceInput{Currency: "USD", Period: Month, MonthlyMinor: 10000,
		Adjustment: &Adjustment{Kind: "percent", Percent: 40}, Promo: &Promo{Percent: 50}, MaxCombinedDiscount: ptr(60)}
	q := Calculate(in)
	assert.Equal(t, int64(4000), q.AmountMinor)
	assert.Equal(t, Line{Kind: LineCap, AmountMinor: 1000, Percent: 60}, q.Lines[len(q.Lines)-1])
	assert.Equal(t, q.AmountMinor, sum(q))

	// under the cap: nothing given back
	in.MaxCombinedDiscount = ptr(80)
	q = Calculate(in)
	assert.Equal(t, int64(3000), q.AmountMinor)
	assert.NotEqual(t, LineCap, q.Lines[len(q.Lines)-1].Kind)

	// no cap configured: both apply in full
	in.MaxCombinedDiscount = nil
	assert.Equal(t, int64(3000), Calculate(in).AmountMinor)
}

func TestCalculateAnnualThenPromo(t *testing.T) {
	// the promo applies to the annual list price (after the annual discount)
	in := PriceInput{Currency: "USD", Period: Year, MonthlyMinor: 1000, AnnualDiscountPercent: 17, Promo: &Promo{Percent: 10}}
	q := Calculate(in)
	assert.Equal(t, int64(9960), q.ListMinor)   // 12000 − 2040
	assert.Equal(t, int64(8964), q.AmountMinor) // 9960 − 996
	assert.Equal(t, q.AmountMinor, sum(q))
}

func TestPeriod(t *testing.T) {
	assert.True(t, Month.Valid())
	assert.True(t, Year.Valid())
	assert.False(t, Period("week").Valid())
}

// Renewal dates follow the UTC calendar, whatever the Location of the time given (the server's zone, as
// pgx and time.Now return local times).
func TestPeriodAddToUsesTheUTCCalendar(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	cases := []struct {
		name   string
		in     time.Time
		period Period
		want   time.Time
	}{
		// 00:30 local on 1 March is 28 Feb 23:30 UTC: the period ends 28 March UTC (not 1 April local)
		{"local midnight", time.Date(2026, 3, 1, 0, 30, 0, 0, berlin), Month, time.Date(2026, 3, 28, 23, 30, 0, 0, time.UTC)},
		// across the DST change (29 March): still 23:30 UTC, no hour shift
		{"across DST", time.Date(2026, 3, 28, 23, 30, 0, 0, time.UTC).In(berlin), Month, time.Date(2026, 4, 28, 23, 30, 0, 0, time.UTC)},
		// 31 Jan: one month later is "31 Feb", which Go normalizes to 3 March
		{"month end", time.Date(2026, 1, 31, 12, 0, 0, 0, berlin), Month, time.Date(2026, 3, 3, 11, 0, 0, 0, time.UTC)},
		// 00:30 local on 1 Feb is 31 Jan 23:30 UTC, so it is a 31 Jan renewal in the UTC calendar
		{"month end by UTC", time.Date(2026, 2, 1, 0, 30, 0, 0, berlin), Month, time.Date(2026, 3, 3, 23, 30, 0, 0, time.UTC)},
		{"year", time.Date(2026, 1, 1, 0, 30, 0, 0, berlin), Year, time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC)},
	}
	for _, c := range cases {
		got := c.period.AddTo(c.in)
		assert.Equal(t, c.want, got, c.name)
		assert.Equal(t, got, c.period.AddTo(c.in.UTC()), "%s: the input's Location doesn't matter", c.name)
		assert.Equal(t, time.UTC, got.Location(), c.name)
	}
}
