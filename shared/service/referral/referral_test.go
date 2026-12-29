package referral

import (
	"context"
	"encoding/json"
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
	// $10/month: 10 links, 0.5 pages, 0.1 campaigns, 0.05 routers, 0.02 subscriptions, 5 MB per $1
	assert.Equal(t, map[string]int{"max_short_urls": 100, "max_landing_pages": 5, "max_campaigns": 1, "storage_mb": 50}, c.Deltas("USD", 1000))
	// a $100 invitee earns 10x what a $10 one does (and enough for routers and subscriptions)
	assert.Equal(t, map[string]int{"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10, "max_routers": 5,
		"max_notification_subscriptions": 2, "storage_mb": 500}, c.Deltas("USD", 10000))
	// rounding: floor per feature ($9 → 4.5 pages → 4, 0.9 campaigns → none)
	assert.Equal(t, map[string]int{"max_short_urls": 90, "max_landing_pages": 4, "storage_mb": 45}, c.Deltas("USD", 900))
	// a router from $20, a notification subscription from $50
	assert.Equal(t, 1, c.Deltas("USD", 2000)["max_routers"])
	assert.Equal(t, 1, c.Deltas("USD", 5000)["max_notification_subscriptions"])
	// the per-referral cap: at most $100/month counts
	assert.Equal(t, c.Deltas("USD", 10000), c.Deltas("USD", 50000))
	// annual ÷ 12: Pro yearly 288.84 → 24.07/month
	assert.Equal(t, int64(2407), MonthlyEquivalent(28884, true))
	assert.Equal(t, map[string]int{"max_short_urls": 240, "max_landing_pages": 12, "max_campaigns": 2, "max_routers": 1, "storage_mb": 120},
		c.Deltas("USD", MonthlyEquivalent(28884, true)))
	// a currency without rates earns nothing
	assert.Empty(t, c.Deltas("ILS", 100000))
	assert.False(t, c.Earns("ILS"))
	// zero-decimal currency: rates are per 100 major units
	c.Rates["JPY"] = map[string]int{"max_short_urls": 10}
	assert.Equal(t, map[string]int{"max_short_urls": 150}, c.Deltas("JPY", 1500))
}

// The default formula must pass the editor's value check (referral.max_value_percent, 25 % by default).
func TestEvaluateDefaultConfig(t *testing.T) {
	ctx := context.Background()
	s := GetSettings(ctx)
	require.Equal(t, 25, s.MaxValuePercent)
	ev, err := Evaluate(ctx, DefaultConfig(), s)
	require.NoError(t, err)
	require.True(t, ev.OK, "%+v", ev.Currencies)
	var usd *CurrencyValue
	for i := range ev.Currencies {
		if ev.Currencies[i].Currency == "USD" {
			usd = &ev.Currencies[i]
		}
	}
	require.NotNil(t, usd)
	// links 0.632¢ × 10/$ = 6.32%, pages 9.09¢ × 0.5/$ = 4.55%, campaigns 11.1¢ × 0.1/$ = 1.11%,
	// routers 22.2¢ × 0.05/$ = 1.11%, subscriptions 50¢ × 0.02/$ = 1%, storage 0.216¢ × 5 MB/$ = 1.08% → 15.17%
	assert.InDelta(t, 15.17, usd.RatePercent, 0.005)
	// custom keys ($2) at 3 referrals of $9 = 7.41%, QR statistics ($2) at 10 = 2.22%
	assert.InDelta(t, 9.63, usd.MilestonePercent, 0.01)
	assert.InDelta(t, 24.80, usd.TotalPercent, 0.005)
	assert.LessOrEqual(t, usd.TotalPercent, 25.0)
	require.NotNil(t, usd.MaxValueMinor)
	assert.Equal(t, int64(1517), *usd.MaxValueMinor, "at most $15.17 of capacity per referral ($100 counted)")

	// the old (0051) default is still valid too
	old := DefaultConfig()
	old.Rates = map[string]map[string]int{"USD": {"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10}}
	old.Milestones = map[string]int{"custom_keys": 3}
	ev, err = Evaluate(ctx, old, s)
	require.NoError(t, err)
	assert.True(t, ev.OK)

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

// Migration 0057 replaces the untouched 0051 seed with the new default, leaves an edited formula alone, and
// is idempotent.
func TestMigration0057(t *testing.T) {
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	sql, err := os.ReadFile("../../db/migrations/0057_referral_default_more.sql")
	require.NoError(t, err)
	const old0051 = `{"maxReferrals": 10, "holdDays": 30, "rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10}},
		"maxCounted": {"USD": 10000}, "milestones": {"custom_keys": 3}, "ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 100}}`
	defer func() {
		_, _ = conn.Exec(ctx, "DELETE FROM referral_config")
		_, _ = conn.Exec(ctx, "INSERT INTO referral_config (id, config) VALUES ('default', $1)", mustJSON(t, DefaultConfig()))
	}()

	// fresh install (create.sql) already holds the new default
	c, err := loadConfig(ctx, conn)
	require.NoError(t, err)
	assert.Equal(t, DefaultConfig(), c)

	// the 0051 seed, never edited → replaced; a second run changes nothing
	_, err = conn.Exec(ctx, "UPDATE referral_config SET config = $1, updated_by = NULL WHERE id = 'default'", old0051)
	require.NoError(t, err)
	for range 2 {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
		c, err = loadConfig(ctx, conn)
		require.NoError(t, err)
		assert.Equal(t, DefaultConfig(), c)
	}

	// saved by a superadmin (even with the old numbers) → left alone, twice
	_, err = conn.Exec(ctx, "UPDATE referral_config SET config = $1, updated_by = gen_random_uuid() WHERE id = 'default'", old0051)
	require.NoError(t, err)
	for range 2 {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
		c, err = loadConfig(ctx, conn)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"custom_keys": 3}, c.Milestones)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}
