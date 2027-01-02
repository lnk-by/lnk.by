package referral

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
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
	// $10/month: 10 links, 0.3 pages, 0.1 campaigns, 0.05 routers, 0.02 subscriptions, 5 MB per $1
	assert.Equal(t, map[string]int{"max_short_urls": 100, "max_landing_pages": 3, "max_campaigns": 1, "storage_mb": 50}, c.Deltas("USD", 1000))
	// a $100 invitee earns 10x what a $10 one does (and enough for routers and subscriptions)
	assert.Equal(t, map[string]int{"max_short_urls": 1000, "max_landing_pages": 30, "max_campaigns": 10, "max_routers": 5,
		"max_notification_subscriptions": 2, "storage_mb": 500}, c.Deltas("USD", 10000))
	// rounding: floor per feature ($9 → 2.7 pages → 2, 0.9 campaigns → none)
	assert.Equal(t, map[string]int{"max_short_urls": 90, "max_landing_pages": 2, "storage_mb": 45}, c.Deltas("USD", 900))
	// a router from $20, a notification subscription from $50
	assert.Equal(t, 1, c.Deltas("USD", 2000)["max_routers"])
	assert.Equal(t, 1, c.Deltas("USD", 5000)["max_notification_subscriptions"])
	// the per-referral cap: at most $100/month counts
	assert.Equal(t, c.Deltas("USD", 10000), c.Deltas("USD", 50000))
	// annual ÷ 12: Pro yearly 288.84 → 24.07/month
	assert.Equal(t, int64(2407), MonthlyEquivalent(28884, true))
	assert.Equal(t, map[string]int{"max_short_urls": 240, "max_landing_pages": 7, "max_campaigns": 2, "max_routers": 1, "storage_mb": 120},
		c.Deltas("USD", MonthlyEquivalent(28884, true)))
	// a currency without rates earns nothing
	assert.Empty(t, c.Deltas("ILS", 100000))
	assert.False(t, c.Earns("ILS"))
	// zero-decimal currency: rates are per 100 major units
	c.Rates["JPY"] = map[string]int{"max_short_urls": 10}
	assert.Equal(t, map[string]int{"max_short_urls": 150}, c.Deltas("JPY", 1500))
}

func TestStepsAndStepBonus(t *testing.T) {
	c := DefaultConfig()
	// +1 API token / brand protection / seat for every 10 active referrals
	assert.Equal(t, 0, c.StepUnits("max_api_tokens", 9))
	assert.Equal(t, 1, c.StepUnits("max_api_tokens", 10))
	assert.Equal(t, 2, c.StepUnits("max_seats", 25))
	assert.Equal(t, 0, c.StepUnits("max_short_urls", 100), "not a per-referral step")
	// every 10 active referrals: +25 % on the rate-based bonus
	assert.Equal(t, 0, c.StepBonus.BoostPercent(9))
	assert.Equal(t, 25, c.StepBonus.BoostPercent(10))
	assert.Equal(t, 50, c.StepBonus.BoostPercent(29))
	c.StepBonus.MaxSteps = 1
	assert.Equal(t, 25, c.StepBonus.BoostPercent(29), "max steps")
	assert.Equal(t, 0, StepBonus{Every: 0, Percent: 25}.BoostPercent(100), "off")
}

// The default formula must pass the editor's value check (referral.max_value_percent, 35 % by default).
func TestEvaluateDefaultConfig(t *testing.T) {
	ctx := context.Background()
	s := GetSettings(ctx)
	require.Equal(t, 37, s.MaxValuePercent)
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
	// links 0.632¢ × 10/$ = 6.32%, pages 9.09¢ × 0.3/$ = 2.73%, campaigns 11.1¢ × 0.1/$ = 1.11%,
	// routers 22.2¢ × 0.05/$ = 1.11%, subscriptions 50¢ × 0.02/$ = 1%, storage 0.216¢ × 5 MB/$ = 1.08% → 13.35%
	assert.InDelta(t, 13.35, usd.RatePercent, 0.005)
	// the step bonus at its worst: 10 slots → 1 step of 25 % → 13.35 × 0.25 = 3.34%
	assert.Equal(t, 1, usd.BoostSteps)
	assert.InDelta(t, 3.34, usd.BoostPercent, 0.005)
	// custom keys ($2) at 3 referrals of $9 = 7.41%; password links, branded QR, QR statistics ($2 each) at 10 = 2.22% each
	assert.InDelta(t, 14.07, usd.MilestonePercent, 0.01)
	// +1 API token ($1.50) / brand protection ($1) / seat ($1) per 10 referrals of $9 = 1.67 + 1.11 + 1.11, and
	// +50 assistant questions (0.5¢ each, the dearest feature-price step: 200 for $1) per 10 = 0.28
	// +1 monitored host (10¢: 0→10 hosts for $1) per referral of $9 = 1.11 (docs/LINK_HEALTH.md)
	assert.InDelta(t, 5.28, usd.StepPercent, 0.01)
	assert.InDelta(t, 36.04, usd.TotalPercent, 0.005)
	assert.LessOrEqual(t, usd.TotalPercent, 37.0)
	require.NotNil(t, usd.MaxValueMinor)
	assert.Equal(t, int64(1668), *usd.MaxValueMinor, "at most $16.68 of capacity per referral ($100 counted, step bonus included)")

	// at the old 25 % limit the new default is refused
	old25 := s
	old25.MaxValuePercent = 25
	ev, err = Evaluate(ctx, DefaultConfig(), old25)
	require.NoError(t, err)
	assert.False(t, ev.OK)

	// the old (0051) default is still valid too
	old := DefaultConfig()
	old.Rates = map[string]map[string]int{"USD": {"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10}}
	old.Milestones = map[string]int{"custom_keys": 3}
	old.PerReferrals, old.StepBonus = nil, StepBonus{}
	ev, err = Evaluate(ctx, old, s)
	require.NoError(t, err)
	assert.True(t, ev.OK)

	// a formula worth more than 35% of the payment is refused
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
	_, err = CheckConfig(ctx, Config{PerReferrals: map[string]int{"custom_keys": 1}}, nil)
	assert.Error(t, err, "a flag can't be a per-referral step")
	_, err = CheckConfig(ctx, Config{StepBonus: StepBonus{Every: -1}}, nil)
	assert.Error(t, err, "negative step")
}

// config0057 is the formula migration 0057 seeds.
func config0057() Config {
	return Config{MaxReferrals: 10, HoldDays: 30,
		Rates: map[string]map[string]int{"USD": {"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10,
			"max_routers": 5, "max_notification_subscriptions": 2, "storage_mb": 500}},
		MaxCounted: map[string]int64{"USD": 10000}, Milestones: map[string]int{"custom_keys": 3, "qr_stats": 10}, PerReferrals: map[string]int{}, PerReferralUnits: map[string]int{},
		Ceiling: map[string]int{"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 100,
			"max_routers": 50, "max_notification_subscriptions": 20, "storage_mb": 5000}}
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
		assert.Equal(t, config0057(), c)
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

// config0064 is the formula 0064 seeded (before 0069 added the monitored-host prize), as loadConfig reads it.
func config0064() Config {
	c := DefaultConfig()
	delete(c.PerReferrals, "max_monitored_hosts")
	delete(c.Ceiling, "max_monitored_hosts")
	return c
}

// config0059 is the formula 0059 seeded (before 0064 added the assistant questions), as loadConfig reads it.
func config0059() Config {
	c := config0064()
	delete(c.PerReferrals, "assistant_questions_monthly")
	delete(c.Ceiling, "assistant_questions_monthly")
	c.PerReferralUnits = map[string]int{}
	return c
}

// Migration 0059 replaces a formula no superadmin saved (the 0057 seed) with the new default, leaves a saved
// one alone, allows the new grant kinds, and is idempotent.
func TestMigration0059(t *testing.T) {
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	sql, err := os.ReadFile("../../db/migrations/0059_referral_formula_round2.sql")
	require.NoError(t, err)
	defer func() {
		_, _ = conn.Exec(ctx, "DELETE FROM referral_config")
		_, _ = conn.Exec(ctx, "INSERT INTO referral_config (id, config) VALUES ('default', $1)", mustJSON(t, DefaultConfig()))
		restoreGrantKinds(t, conn.Exec)
	}()

	// fresh install (create.sql) already holds the new default
	c, err := loadConfig(ctx, conn)
	require.NoError(t, err)
	assert.Equal(t, DefaultConfig(), c)

	// the untouched 0057 seed → replaced; twice
	_, err = conn.Exec(ctx, "UPDATE referral_config SET config = $1, updated_by = NULL WHERE id = 'default'", mustJSON(t, config0057()))
	require.NoError(t, err)
	for range 2 {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
		c, err = loadConfig(ctx, conn)
		require.NoError(t, err)
		assert.Equal(t, config0059(), c)
	}

	// saved by a superadmin (even with the 0057 numbers) → left alone, twice
	_, err = conn.Exec(ctx, "UPDATE referral_config SET config = $1, updated_by = gen_random_uuid() WHERE id = 'default'", mustJSON(t, config0057()))
	require.NoError(t, err)
	for range 2 {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
		c, err = loadConfig(ctx, conn)
		require.NoError(t, err)
		assert.Equal(t, config0057(), c)
	}

	// the new grant kinds pass the CHECK constraint
	var ok bool
	require.NoError(t, conn.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) LIKE '%referral_boost%' AND pg_get_constraintdef(oid) LIKE '%referral_step%'
		FROM pg_constraint WHERE conname = 'entitlement_grant_source_kind_check'`).Scan(&ok))
	assert.True(t, ok)
}

// grantKindsCheck is create.sql's last definition of the entitlement_grant source_kind CHECK.
var grantKindsCheck = regexp.MustCompile(`(?s)ALTER TABLE entitlement_grant DROP CONSTRAINT IF EXISTS entitlement_grant_source_kind_check;\s*ALTER TABLE entitlement_grant ADD CONSTRAINT entitlement_grant_source_kind_check\s*CHECK \([^;]*\);`)

// restoreGrantKinds puts back create.sql's source_kind CHECK after a test re-ran an older migration that
// redefines it with fewer kinds (0059 has no 'referral_contest'); otherwise every later test in the same
// database that grants a newer kind fails, depending on test order.
func restoreGrantKinds(t *testing.T, exec func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)) {
	t.Helper()
	b, err := os.ReadFile("../../db/create.sql")
	require.NoError(t, err)
	all := grantKindsCheck.FindAll(b, -1)
	require.NotEmpty(t, all, "create.sql defines entitlement_grant_source_kind_check")
	_, err = exec(context.Background(), string(all[len(all)-1]))
	require.NoError(t, err)
}

// Migration 0064 adds the assistant questions step to the untouched 0059 seed, leaves an edited formula
// alone, and is idempotent; the assistant step is valued with its units.
func TestMigration0064(t *testing.T) {
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	sql, err := os.ReadFile("../../db/migrations/0064_help_assistant.sql")
	require.NoError(t, err)
	defer func() {
		_, _ = conn.Exec(ctx, "DELETE FROM referral_config")
		_, _ = conn.Exec(ctx, "INSERT INTO referral_config (id, config) VALUES ('default', $1)", mustJSON(t, DefaultConfig()))
	}()

	// fresh install (create.sql) holds the new default; running 0064 on it twice changes nothing
	for range 2 {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
		c, err := loadConfig(ctx, conn)
		require.NoError(t, err)
		assert.Equal(t, DefaultConfig(), c)
	}

	// the untouched 0059 seed → the 0064 default, twice
	_, err = conn.Exec(ctx, "UPDATE referral_config SET config = $1, updated_by = NULL WHERE id = 'default'", mustJSON(t, config0059()))
	require.NoError(t, err)
	for range 2 {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
		c, err := loadConfig(ctx, conn)
		require.NoError(t, err)
		assert.Equal(t, config0064(), c)
	}

	// edited by a superadmin → left alone
	_, err = conn.Exec(ctx, "UPDATE referral_config SET config = $1, updated_by = gen_random_uuid() WHERE id = 'default'", mustJSON(t, config0059()))
	require.NoError(t, err)
	_, err = conn.Exec(ctx, string(sql))
	require.NoError(t, err)
	c, err := loadConfig(ctx, conn)
	require.NoError(t, err)
	assert.Equal(t, config0059(), c)

	// the step: +50 at 10 active referrals, +100 at 20; one unit by default elsewhere
	d := DefaultConfig()
	assert.Equal(t, 0, d.StepUnits("assistant_questions_monthly", 9))
	assert.Equal(t, 50, d.StepUnits("assistant_questions_monthly", 10))
	assert.Equal(t, 100, d.StepUnits("assistant_questions_monthly", 20))
	assert.Equal(t, 1, d.StepUnits("max_api_tokens", 10))
	_, err = CheckConfig(ctx, Config{PerReferralUnits: map[string]int{"custom_keys": 5}}, nil)
	assert.Error(t, err, "units only for numeric features")
}

// Migration 0069 adds the monitored-host prize (+1 host per paying friend, docs/LINK_HEALTH.md) to the untouched
// 0064 seed, leaves an edited formula alone, and is idempotent (the whole migration runs twice on create.sql).
func TestMigration0069(t *testing.T) {
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	sql, err := os.ReadFile("../../db/migrations/0069_link_health.sql")
	require.NoError(t, err)
	defer func() {
		_, _ = conn.Exec(ctx, "DELETE FROM referral_config")
		_, _ = conn.Exec(ctx, "INSERT INTO referral_config (id, config) VALUES ('default', $1)", mustJSON(t, DefaultConfig()))
	}()

	for range 2 {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
		c, err := loadConfig(ctx, conn)
		require.NoError(t, err)
		assert.Equal(t, DefaultConfig(), c)
	}

	_, err = conn.Exec(ctx, "UPDATE referral_config SET config = $1, updated_by = NULL WHERE id = 'default'", mustJSON(t, config0064()))
	require.NoError(t, err)
	for range 2 {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
		c, err := loadConfig(ctx, conn)
		require.NoError(t, err)
		assert.Equal(t, DefaultConfig(), c)
	}

	_, err = conn.Exec(ctx, "UPDATE referral_config SET config = $1, updated_by = gen_random_uuid() WHERE id = 'default'", mustJSON(t, config0064()))
	require.NoError(t, err)
	_, err = conn.Exec(ctx, string(sql))
	require.NoError(t, err)
	c, err := loadConfig(ctx, conn)
	require.NoError(t, err)
	assert.Equal(t, config0064(), c)

	assert.Equal(t, 3, DefaultConfig().StepUnits("max_monitored_hosts", 3), "one host per paying friend")
}
