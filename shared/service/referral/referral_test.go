package referral

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

var emailFixtures = map[string]string{
	"John.Smith+promo@GoogleMail.com": "johnsmith@gmail.com",
	"j.o.h.n@gmail.com":               "john@gmail.com",
	"  Alice@Example.ORG ":            "alice@example.org",
	"j.smith+x@acme.com":              "j.smith@acme.com",
	"a+b+c@x.io":                      "a@x.io",
	"weird@name@host.com":             "weird@name@host.com",
	"no-at-sign":                      "no-at-sign",
	"+only@gmail.com":                 "@gmail.com",
	"dots.stay@outlook.com":           "dots.stay@outlook.com",
}

func TestNormalizeEmail(t *testing.T) {
	for in, want := range emailFixtures {
		assert.Equal(t, want, NormalizeEmail(in), in)
	}
}

// The SQL function (migration 0051, used by the customer trigger and the backfill) must agree with Go.
func TestNormalizeEmailMatchesSQL(t *testing.T) {
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	for in := range emailFixtures {
		var got string
		require.NoError(t, conn.QueryRow(ctx, "SELECT email_normalize($1)", in).Scan(&got))
		assert.Equal(t, NormalizeEmail(in), got, in)
	}
}

func TestDeltasFollowThePayment(t *testing.T) {
	c := DefaultConfig()
	// $10/month: 10 links, 0.5 pages, 0.1 campaigns per $1
	assert.Equal(t, map[string]int{"max_short_urls": 100, "max_landing_pages": 5, "max_campaigns": 1}, c.Deltas("USD", 1000))
	// a $100 invitee earns 10x what a $10 one does
	assert.Equal(t, map[string]int{"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10}, c.Deltas("USD", 10000))
	// rounding: floor per feature ($9 → 4.5 pages → 4, 0.9 campaigns → none)
	assert.Equal(t, map[string]int{"max_short_urls": 90, "max_landing_pages": 4}, c.Deltas("USD", 900))
	// the per-referral cap: at most $100/month counts
	assert.Equal(t, c.Deltas("USD", 10000), c.Deltas("USD", 50000))
	// annual ÷ 12: Pro yearly 288.84 → 24.07/month
	assert.Equal(t, int64(2407), MonthlyEquivalent(28884, true))
	assert.Equal(t, map[string]int{"max_short_urls": 240, "max_landing_pages": 12, "max_campaigns": 2}, c.Deltas("USD", MonthlyEquivalent(28884, true)))
	// a currency without rates earns nothing
	assert.Empty(t, c.Deltas("ILS", 100000))
	assert.False(t, c.Earns("ILS"))
	// zero-decimal currency: rates are per 100 major units
	c.Rates["JPY"] = map[string]int{"max_short_urls": 10}
	assert.Equal(t, map[string]int{"max_short_urls": 150}, c.Deltas("JPY", 1500))
}

func TestEvaluateDefaultConfig(t *testing.T) {
	ctx := context.Background()
	s := GetSettings(ctx)
	ev, err := Evaluate(ctx, DefaultConfig(), s)
	require.NoError(t, err)
	require.True(t, ev.OK)
	var usd *CurrencyValue
	for i := range ev.Currencies {
		if ev.Currencies[i].Currency == "USD" {
			usd = &ev.Currencies[i]
		}
	}
	require.NotNil(t, usd)
	// links 0.632¢ × 10/$ = 6.32%, pages 9.09¢ × 0.5/$ = 4.55%, campaigns 11.1¢ × 0.1/$ = 1.11% → 11.97%
	assert.InDelta(t, 11.97, usd.RatePercent, 0.005)
	// custom keys ($2) at 3 referrals of $9 = 7.41%
	assert.InDelta(t, 7.41, usd.MilestonePercent, 0.01)
	assert.LessOrEqual(t, usd.TotalPercent, 25.0)
	require.NotNil(t, usd.MaxValueMinor)
	assert.Equal(t, int64(1197), *usd.MaxValueMinor, "at most $11.97 of capacity per referral ($100 counted)")

	// a formula worth more than 25% of the payment is refused
	c := DefaultConfig()
	c.Rates["USD"]["max_short_urls"] = 5000
	ev, err = Evaluate(ctx, c, s)
	require.NoError(t, err)
	assert.False(t, ev.OK)

	// a currency with rates but no feature prices can't be valued
	c = DefaultConfig()
	c.Rates["EUR"] = map[string]int{"max_short_urls": 1000}
	ev, err = Evaluate(ctx, c, s)
	require.NoError(t, err)
	assert.False(t, ev.OK)
	_, err = CheckConfig(ctx, Config{Rates: map[string]map[string]int{"USD": {"stats_level": 1}}}, nil)
	assert.Error(t, err, "not a rewardable feature")
}
