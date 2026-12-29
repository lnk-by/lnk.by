package referral

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
)

var (
	t0   = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	orgA = uuid.Must(uuid.FromString("00000000-0000-0000-0000-00000000000a"))
	orgB = uuid.Must(uuid.FromString("00000000-0000-0000-0000-00000000000b"))
	orgC = uuid.Must(uuid.FromString("00000000-0000-0000-0000-00000000000c"))
	orgD = uuid.Must(uuid.FromString("00000000-0000-0000-0000-00000000000d"))
)

func ranks(list []Standing) map[uuid.UUID]int {
	out := map[uuid.UUID]int{}
	for _, s := range list {
		out[s.OrgID] = s.Rank
	}
	return out
}

func TestRankTiesAndMinimum(t *testing.T) {
	// 1. more friends wins
	// 2. tie → more paid in the contest currency (only when nobody in the tie group paid in another one)
	// 3. still tied → the earlier last confirmation
	// 4. same second → shared place
	list := []Standing{
		{OrgID: orgA, Qualified: 5, AmountMinor: 4500, LastAt: t0},
		{OrgID: orgB, Qualified: 7, AmountMinor: 6300, LastAt: t0},
		{OrgID: orgC, Qualified: 5, AmountMinor: 9000, LastAt: t0.Add(time.Hour)},
		{OrgID: orgD, Qualified: 2, AmountMinor: 1800, LastAt: t0},
	}
	Rank(list)
	assert.Equal(t, map[uuid.UUID]int{orgB: 1, orgC: 2, orgA: 3, orgD: 4}, ranks(list), "amount breaks the 5-friends tie")

	// equal amounts → the earlier last confirmation
	list[0].AmountMinor, list[2].AmountMinor = 9000, 9000
	Rank(list)
	assert.Equal(t, map[uuid.UUID]int{orgB: 1, orgA: 2, orgC: 3, orgD: 4}, ranks(list))

	// a mixed-currency entry in the tie group: amounts are not compared, rule 3 decides
	list = []Standing{
		{OrgID: orgA, Qualified: 3, AmountMinor: 100, LastAt: t0},
		{OrgID: orgC, Qualified: 3, AmountMinor: 99999, Mixed: true, LastAt: t0.Add(time.Minute)},
	}
	Rank(list)
	assert.Equal(t, map[uuid.UUID]int{orgA: 1, orgC: 2}, ranks(list))

	// fully tied (same count, amount and second) → shared place, the next place is skipped (1, 1, 3)
	list = []Standing{
		{OrgID: orgA, Qualified: 4, AmountMinor: 3600, LastAt: t0},
		{OrgID: orgB, Qualified: 4, AmountMinor: 3600, LastAt: t0.Add(300 * time.Millisecond)},
		{OrgID: orgC, Qualified: 3, AmountMinor: 2700, LastAt: t0},
	}
	Rank(list)
	assert.Equal(t, map[uuid.UUID]int{orgA: 1, orgB: 1, orgC: 3}, ranks(list))

	// places and the minimum: top 3 with 2× / 1.5× / 1.25×, at least 3 friends
	pr := PeriodRules{Winners: 3, Multipliers: []float64{2, 1.5, 1.25}, MinQualified: 3}
	assert.Equal(t, 2.0, pr.Multiplier(1, 4))
	assert.Equal(t, 2.0, pr.Multiplier(1, 4), "tied #1s both get the #1 prize")
	assert.Equal(t, 1.25, pr.Multiplier(3, 3))
	assert.Equal(t, 0.0, pr.Multiplier(4, 10), "past the places")
	assert.Equal(t, 0.0, pr.Multiplier(1, 2), "below the minimum nobody wins")
	assert.Equal(t, 1.5, PeriodRules{Winners: 3, Multipliers: []float64{2, 1.5}, MinQualified: 1}.Multiplier(3, 1), "a place past the list gets the last multiplier")
	assert.Equal(t, 0.0, PeriodRules{Winners: 0, Multipliers: []float64{2}, MinQualified: 1}.Multiplier(1, 10), "period off")

	// per country: ranked among themselves
	all := []Standing{
		{OrgID: orgA, Country: "IL", Qualified: 3, LastAt: t0},
		{OrgID: orgB, Country: "US", Qualified: 9, LastAt: t0},
		{OrgID: orgC, Country: "IL", Qualified: 5, LastAt: t0},
		{OrgID: orgD, Country: "", Qualified: 7, LastAt: t0},
	}
	Rank(all)
	assert.Equal(t, []string{"IL", "US"}, countriesOf(all), "no country → overall only")
	il := inCountry(all, "IL")
	assert.Equal(t, map[uuid.UUID]int{orgC: 1, orgA: 2}, ranks(il))
	assert.Equal(t, 4, ranks(all)[orgA], "the overall ranking is untouched")
}

func TestGapAndStack(t *testing.T) {
	list := []Standing{
		{OrgID: orgB, Qualified: 7, LastAt: t0},
		{OrgID: orgC, Qualified: 7, LastAt: t0},
		{OrgID: orgA, Qualified: 5, LastAt: t0},
	}
	Rank(list)
	mine, g := GapOf(list, orgA, 3)
	require.NotNil(t, mine)
	assert.Equal(t, 3, mine.Rank)
	assert.Equal(t, Gap{ToNext: 3, NextRank: 1, ToQualify: 0}, g, "7 − 5 + 1 to pass the shared #1")
	mine, g = GapOf(list, orgB, 10)
	assert.Equal(t, 1, mine.Rank)
	assert.Equal(t, Gap{ToQualify: 3}, g)
	mine, g = GapOf(list, orgD, 3)
	assert.Nil(t, mine)
	assert.Equal(t, Gap{ToNext: 6, NextRank: 3, ToQualify: 3}, g, "not ranked yet")

	r := DefaultContestConfig()
	assert.Equal(t, 2.0, r.Stack(2, 0), "monthly only")
	assert.Equal(t, 8.0, r.Stack(2, 4), "monthly × yearly")
	assert.Equal(t, 8.0, r.Stack(4, 4), "capped at maxMultiplier")
	assert.Equal(t, 1.0, r.Stack(0, 0))
}

func TestPublicNameNeverAnEmail(t *testing.T) {
	assert.Equal(t, "John Smith", PublicName(AnnouncePerson, "John Smith", "Acme", "acme42"))
	assert.Equal(t, "Acme", PublicName(AnnounceOrganization, "John Smith", "Acme", "acme42"))
	assert.Equal(t, "acme42", PublicName(AnnounceNickname, "John Smith", "Acme", "acme42"))
	assert.Equal(t, "", PublicName(AnnounceAnonymous, "John Smith", "Acme", "acme42"))
	assert.Equal(t, "acme42", PublicName("", "John Smith", "Acme", "acme42"), "not asked: the opt-in nickname only")
	assert.Equal(t, "", PublicName("", "John Smith", "Acme", ""), "not asked, no nickname: anonymous")
	assert.Equal(t, "", PublicName(AnnouncePerson, "john@acme.com", "Acme", ""), "a name that is an email is withheld")
	assert.Equal(t, "", PublicName(AnnounceOrganization, "", "john@acme.com", ""), "an organization named like an email too")
}

func TestPeriods(t *testing.T) {
	s, e := PeriodBounds(PeriodMonth, time.Date(2026, 12, 29, 23, 0, 0, 0, time.FixedZone("x", -5*3600)))
	assert.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), s, "UTC calendar")
	assert.Equal(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), e)
	s, e = PeriodBounds(PeriodYear, t0)
	assert.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), s)
	assert.Equal(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), e)
	assert.Equal(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), firstFullPeriod(PeriodMonth, t0), "switched on mid-month: the first contest is next month")
	assert.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), firstFullPeriod(PeriodMonth, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
	assert.Equal(t, time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC), prizeEnd(PeriodMonth, time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)), "January's prize lasts February")
	assert.Equal(t, time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC), prizeEnd(PeriodYear, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)))
}

func usdOf(t *testing.T, ev Evaluation) CurrencyValue {
	t.Helper()
	for _, cv := range ev.Currencies {
		if cv.Currency == "USD" {
			return cv
		}
	}
	t.Fatal("no USD")
	return CurrencyValue{}
}

// The prize's value check: each place's multiplier is priced for an organization at the cap whose friends
// all pay the minimum, against referral.max_value_percent.
func TestContestValueCheck(t *testing.T) {
	ctx := context.Background()
	s := GetSettings(ctx)
	c := DefaultConfig()
	ev, err := Evaluate(ctx, c, s)
	require.NoError(t, err)
	assert.Empty(t, usdOf(t, ev).Prizes, "contests off: no prize check")

	rules := DefaultContestConfig()
	rules.Enabled = true
	c.Contests = &rules
	ev, err = Evaluate(ctx, c, s)
	require.NoError(t, err)
	require.True(t, ev.OK, "%+v", ev.Currencies)
	usd := usdOf(t, ev)
	require.Len(t, usd.Prizes, 2)
	// at $9: +90 links, +2 pages, +45 MB per friend = 84.76¢ of capacity = 9.42 % of the payment, × (m − 1)
	assert.Equal(t, PeriodMonth, usd.Prizes[0].Period)
	assert.InDelta(t, 9.42, usd.Prizes[0].Percent, 0.01)
	assert.InDelta(t, 28.25, usd.Prizes[1].Percent, 0.01, "yearly 4×")
	require.NotNil(t, usd.PrizeStacked)
	assert.Equal(t, 8.0, usd.PrizeStacked.Multiplier)
	assert.False(t, usd.PrizeStacked.OK, "8× stacked is over the limit: shown as a note, not refused")
	assert.NotEmpty(t, usd.Notes)

	// a 5× monthly prize is refused
	rules.MaxMultiplier = 10
	rules.Periods.Month.Multipliers = []float64{5}
	ev, err = Evaluate(ctx, c, s)
	require.NoError(t, err)
	assert.False(t, ev.OK)

	// ceilings clamp the prize: with a ceiling just above the bonus the prize is worth little
	rules.Periods.Month.Multipliers = []float64{5}
	c.Ceiling = map[string]int{"max_short_urls": 1200, "max_landing_pages": 25, "storage_mb": 600}
	ev, err = Evaluate(ctx, c, s)
	require.NoError(t, err)
	assert.Less(t, usdOf(t, ev).Prizes[0].Percent, 5.0)

	// shape validation
	bad := DefaultContestConfig()
	bad.Periods.Month.Multipliers = []float64{1.5, 2}
	_, err = CheckConfig(ctx, Config{Contests: &bad}, nil)
	assert.Error(t, err, "multipliers must not grow with the place")
	bad = DefaultContestConfig()
	bad.Scopes = []string{"planet"}
	_, err = CheckConfig(ctx, Config{Contests: &bad}, nil)
	assert.Error(t, err)
	bad = DefaultContestConfig()
	bad.Periods.Year.MinQualified = 0
	_, err = CheckConfig(ctx, Config{Contests: &bad}, nil)
	assert.Error(t, err)
}

func TestContestServerFields(t *testing.T) {
	on := DefaultContestConfig()
	on.Enabled = true
	off := DefaultContestConfig()
	by := uuid.Must(uuid.FromString("00000000-0000-0000-0000-0000000000ff"))
	got, confirmed, err := contestServerFields(nil, nil, by, t0)
	assert.NoError(t, err)
	assert.Nil(t, got)
	assert.False(t, confirmed)

	// switching on without the rules-review confirmation is refused
	_, _, err = contestServerFields(nil, &on, by, t0)
	assert.ErrorIs(t, err, errRulesNotReviewed)
	_, _, err = contestServerFields(&off, &on, by, t0)
	assert.ErrorIs(t, err, errRulesNotReviewed)

	ack := on
	ack.ConfirmRulesReviewed = true
	got, confirmed, err = contestServerFields(nil, &ack, by, t0)
	require.NoError(t, err)
	assert.True(t, confirmed)
	require.NotNil(t, got.Since)
	assert.Equal(t, t0, *got.Since, "switched on now")
	require.NotNil(t, got.RulesReviewedBy)
	assert.Equal(t, by, *got.RulesReviewedBy)
	assert.Equal(t, t0, *got.RulesReviewedAt)
	assert.False(t, got.ConfirmRulesReviewed, "input only, never stored")

	// staying on: no confirmation needed; Since and the review record are kept whatever the editor sends
	forged := on
	other := uuid.Must(uuid.NewV4())
	forged.RulesReviewedBy, forged.Since = &other, &t0
	later, confirmed, err := contestServerFields(got, &forged, uuid.Nil, t0.Add(48*time.Hour))
	require.NoError(t, err)
	assert.False(t, confirmed)
	assert.Equal(t, t0, *later.Since, "kept while on, whatever the editor sends")
	assert.Equal(t, by, *later.RulesReviewedBy, "the editor can't forge who reviewed")

	// switching off needs no confirmation; on again needs a new one
	stopped, _, err := contestServerFields(later, &off, by, t0.Add(72*time.Hour))
	require.NoError(t, err)
	_, _, err = contestServerFields(stopped, &on, by, t0.Add(96*time.Hour))
	assert.ErrorIs(t, err, errRulesNotReviewed)
	again, confirmed, err := contestServerFields(stopped, &ack, by, t0.Add(96*time.Hour))
	require.NoError(t, err)
	assert.True(t, confirmed)
	assert.Equal(t, t0.Add(96*time.Hour), *again.Since, "switched on again: periods missed while off are not closed")
	assert.Equal(t, t0.Add(96*time.Hour), *again.RulesReviewedAt)

	// re-award: on by default, also for contests frozen before the setting existed
	assert.True(t, DefaultContestConfig().Reawards())
	assert.True(t, ContestConfig{}.Reawards())
	assert.False(t, ContestConfig{ReawardOnRevocation: boolp(false)}.Reawards())
	cfg := Config{Contests: &ContestConfig{}}
	require.NotNil(t, cfg.ContestRules().ReawardOnRevocation)
	assert.True(t, *cfg.ContestRules().ReawardOnRevocation)
}

// --- the database part --------------------------------------------------------------------------------

var contestTables = []string{"customer", "organization", "membership", "platform_role", "referral", "entitlement_grant",
	"referral_contest", "referral_contest_entry", "audit_log"}

func mustExec(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, sql, args...)
	require.NoError(t, err, sql)
}

func org(t *testing.T, id uuid.UUID, name, country, admin string) {
	t.Helper()
	cust := uuid.Must(uuid.NewV4())
	mustExec(t, "INSERT INTO customer (id, email, name, status) VALUES ($1, $2, $3, 'active')", cust, admin, name+" Admin")
	mustExec(t, "INSERT INTO organization (id, name, status, expected_country) VALUES ($1, $2, 'active', $3)", id, name, country)
	mustExec(t, "INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $2, 'admin')", cust, id)
}

// friends adds n referrals of org confirmed at at (one second apart), each paying $9 from a paying org in
// payCountry, with a +90 links rate grant each.
func friends(t *testing.T, bonus uuid.UUID, n int, at time.Time, country, payCountry string) []uuid.UUID {
	t.Helper()
	ids := []uuid.UUID{}
	for i := 0; i < n; i++ {
		id, payer := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		mustExec(t, "INSERT INTO organization (id, name, status, expected_country) VALUES ($1, 'payer', 'active', $2)", payer, payCountry)
		ts := at.Add(time.Duration(i) * time.Second)
		mustExec(t, `INSERT INTO referral (id, bonus_org_id, source, status, paying_org_id, currency, counted_minor, qualified_at, hold_until, activated_at, confirmed_at, confirmed_country)
			VALUES ($1, $2, 'link', 'active', $3, 'USD', 900, $4, $4, $4, $4, $5)`, id, bonus, payer, ts, country)
		mustExec(t, `INSERT INTO entitlement_grant (id, org_id, feature, delta, source_kind, source_id, status) VALUES ($1, $2, 'max_short_urls', 90, 'referral', $3, 'active')`,
			uuid.Must(uuid.NewV4()), bonus, id)
		ids = append(ids, id)
	}
	return ids
}

func saveContests(t *testing.T, rules ContestConfig) {
	t.Helper()
	c := DefaultConfig()
	c.Contests = &rules
	b, err := json.Marshal(c)
	require.NoError(t, err)
	mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", b)
}

func contestGrant(t *testing.T, o uuid.UUID) int {
	return testdb.ScanInt(t, `SELECT COALESCE(sum(delta), 0) FROM entitlement_grant WHERE org_id = $1 AND source_kind = 'referral_contest'
		AND status = 'active' AND (valid_until IS NULL OR valid_until > now())`, o)
}

func contestID(t *testing.T, period string, start time.Time, scope, country string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var id uuid.UUID
	require.NoError(t, conn.QueryRow(ctx, "SELECT id FROM referral_contest WHERE period = $1 AND starts_at = $2 AND scope = $3 AND country = $4",
		period, start, scope, country).Scan(&id))
	return id
}

type entryRow struct {
	Rank   int
	Q      int
	Status *string
	M      *float64
	Flags  []string
}

func entry(t *testing.T, contest, o uuid.UUID) *entryRow {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	e := &entryRow{}
	err = conn.QueryRow(ctx, "SELECT rank, qualified, prize_status, prize_multiplier::float8, flags FROM referral_contest_entry WHERE contest_id = $1 AND org_id = $2", contest, o).
		Scan(&e.Rank, &e.Q, &e.Status, &e.M, &e.Flags)
	if err != nil {
		return nil
	}
	return e
}

// Closing: catch-up of missed periods, idempotency, ranking with ties and the minimum, per country, the
// superadmin exclusion, approval → prize grants, expiry, and a revocation that re-ranks a closed contest.
func TestContestCloseAndPrizes(t *testing.T) {
	ctx := context.Background()
	defer func() {
		c := DefaultConfig()
		b, _ := json.Marshal(c)
		mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", b)
	}()
	testdb.WithTables(t, contestTables, func() {
		now := time.Now().UTC()
		cur, _ := PeriodBounds(PeriodMonth, now)
		prev, _ := PeriodBounds(PeriodMonth, cur.Add(-time.Hour))
		prev2, _ := PeriodBounds(PeriodMonth, prev.Add(-time.Hour))

		org(t, orgA, "Alpha", "IL", "a@alpha.test")
		org(t, orgB, "Beta", "IL", "b@beta.test")
		org(t, orgC, "Gamma", "US", "c@gamma.test")
		org(t, orgD, "Delta", "US", "d@delta.test")
		// Delta's admin is a superadmin: excluded
		mustExec(t, "INSERT INTO platform_role (customer_id, role) SELECT customer_id, 'superadmin' FROM membership WHERE organization_id = $1", orgD)

		aIDs := friends(t, orgA, 4, prev.Add(48*time.Hour), "IL", "IL")
		friends(t, orgB, 3, prev.Add(72*time.Hour), "IL", "IL")
		friends(t, orgC, 3, prev.Add(24*time.Hour), "US", "DE") // Gamma's friends all pay from Germany → flagged in US
		friends(t, orgD, 9, prev.Add(time.Hour), "US", "US")
		friends(t, orgB, 1, prev2.Add(time.Hour), "IL", "IL") // the month before: below the minimum
		friends(t, orgC, 2, cur.Add(time.Minute), "US", "US") // this month: not closed yet

		rules := DefaultContestConfig()
		rules.Enabled = true
		since := prev2 // switched on at the start of prev2: prev2 and prev are due
		rules.Since = &since
		saveContests(t, rules)

		// catch-up: both missed months close; a second run (or a second instance) closes nothing
		n, err := CloseDue(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 2, n)
		n, err = CloseDue(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 0, n)
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM referral_contest WHERE scope = 'overall'"))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM referral_contest WHERE starts_at = $1", cur))

		// prev2: one friend, below the minimum of 3 → nobody wins, nothing to review
		k2 := contestID(t, PeriodMonth, prev2, ScopeOverall, "")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM referral_contest_entry WHERE contest_id = $1 AND prize_status IS NOT NULL", k2))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM referral_contest WHERE id = $1 AND status = 'approved'", k2))

		// prev overall: Alpha 4 > Beta 3 = Gamma 3 (same amount; Gamma's last friend came first) ; Delta excluded
		k := contestID(t, PeriodMonth, prev, ScopeOverall, "")
		ea := entry(t, k, orgA)
		require.NotNil(t, ea)
		assert.Equal(t, 1, ea.Rank)
		assert.Equal(t, PrizePending, *ea.Status)
		assert.Equal(t, 2.0, *ea.M)
		assert.Equal(t, 3, entry(t, k, orgB).Rank)
		assert.Equal(t, 2, entry(t, k, orgC).Rank)
		assert.Nil(t, entry(t, k, orgB).Status)
		assert.Nil(t, entry(t, k, orgD), "a superadmin's organization doesn't compete")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM referral_contest WHERE id = $1 AND status = 'proposed'", k))

		// per country: Alpha wins Israel; Gamma wins the US but is flagged (its friends pay from elsewhere)
		kil := contestID(t, PeriodMonth, prev, ScopeCountry, "IL")
		kus := contestID(t, PeriodMonth, prev, ScopeCountry, "US")
		assert.Equal(t, 1, entry(t, kil, orgA).Rank)
		assert.Equal(t, 2, entry(t, kil, orgB).Rank)
		eg := entry(t, kus, orgC)
		assert.Equal(t, 1, eg.Rank)
		assert.Equal(t, []string{FlagFriendsElsewhere}, eg.Flags)

		// no prize before approval
		assert.Equal(t, 0, contestGrant(t, orgA))
		require.NoError(t, ApproveContest(ctx, k, uuid.Nil, now))
		assert.Equal(t, 4*90, contestGrant(t, orgA), "2×: +360 links on top of the 360 the friends earn")
		assert.Error(t, ApproveContest(ctx, k, uuid.Nil, now), "approved once")
		// the Israel prize doesn't stack with the overall one (the higher multiplier applies)
		require.NoError(t, ApproveContest(ctx, kil, uuid.Nil, now))
		assert.Equal(t, 4*90, contestGrant(t, orgA))
		// the prize lasts until the end of the following period (= this month)
		_, curEnd := PeriodBounds(PeriodMonth, now)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM entitlement_grant WHERE org_id = $1 AND source_kind = 'referral_contest' AND valid_until = $2", orgA, curEnd))
		// a reject of the flagged US results: no prize for Gamma
		require.NoError(t, RejectContest(ctx, kus, uuid.Nil, now))
		assert.Equal(t, PrizeRejected, *entry(t, kus, orgC).Status)
		assert.Equal(t, 0, contestGrant(t, orgC))

		// the own-rank card and the public list honour consent and never show emails
		lb, err := LeaderboardFor(ctx, PeriodMonth, "", now)
		require.NoError(t, err)
		require.Len(t, lb.PastWinners, 1)
		assert.Equal(t, "", lb.PastWinners[0].Name, "not asked yet: anonymous")
		assert.Equal(t, "IL", lb.PastWinners[0].Country)
		require.NoError(t, SetConsent(ctx, orgA, adminOf(t, orgA), ConsentInput{Announce: strp(AnnounceOrganization)}))
		lb, err = LeaderboardFor(ctx, PeriodMonth, "", now)
		require.NoError(t, err)
		assert.Equal(t, "Alpha", lb.PastWinners[0].Name)
		raw, _ := json.Marshal(lb)
		assert.NotContains(t, string(raw), "@")
		assert.Error(t, SetConsent(ctx, orgA, adminOf(t, orgA), ConsentInput{Announce: strp(AnnounceNickname)}), "a nickname needs a nickname")
		assert.Error(t, SetConsent(ctx, orgA, adminOf(t, orgA), ConsentInput{DisplayName: strp("me@alpha.test")}), "never an email")
		my, err := MyContestFor(ctx, orgA, now)
		require.NoError(t, err)
		assert.Equal(t, 2.0, my.Multiplier)
		assert.False(t, my.Consent.Ask, "answered")

		// a revocation of one of Alpha's friends after the close (refund): 3 left, re-ranked; still ahead on
		// tie-breaks? Beta 3 / Gamma 3 / Alpha 3 — Gamma's last friend was confirmed first → Gamma wins now;
		// Alpha loses the prize, Gamma (approved overall results) gets it at once
		require.NoError(t, withTx(ctx, func(tx pgx.Tx) error {
			c, err := loadConfig(ctx, tx)
			if err != nil {
				return err
			}
			r, err := loadReferral(ctx, tx, aIDs[3], true)
			if err != nil {
				return err
			}
			return suspend(ctx, tx, r, c, StatusRevoked, strp(ReasonRefunded), now)
		}))
		assert.Equal(t, PrizeRevoked, *entry(t, k, orgA).Status)
		assert.Equal(t, 1, entry(t, k, orgC).Rank)
		assert.Equal(t, PrizeActive, *entry(t, k, orgC).Status, "re-awarded")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM referral_contest WHERE cardinality(vacant_places) > 0"), "re-award on: no place left vacant")
		assert.Equal(t, 5*90, contestGrant(t, orgC), "the multiplier applies to the whole rate bonus (its 2 friends of this month too)")
		// Alpha still wins Israel (3 vs Beta's 3: Alpha's last friend came first) → keeps 2× from there
		assert.Equal(t, PrizeActive, *entry(t, kil, orgA).Status)
		assert.Equal(t, 3*90, contestGrant(t, orgA))

		// expiry: a prize that ended stops counting (the job ends the grant)
		mustExec(t, "UPDATE referral_contest_entry SET prize_until = now() - interval '1 hour' WHERE org_id = $1", orgA)
		_, err = RunDue(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 0, contestGrant(t, orgA))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM entitlement_grant WHERE org_id = $1 AND source_kind = 'referral_contest' AND status = 'active'", orgA))
	})
}

// Re-award off: a revocation after the close that costs the winner the prize leaves the place vacant —
// nobody else gets it, the vacancy is recorded, and a remaining winner never moves up to a better prize.
func TestContestRevocationWithoutReaward(t *testing.T) {
	ctx := context.Background()
	defer func() {
		b, _ := json.Marshal(DefaultConfig())
		mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", b)
	}()
	testdb.WithTables(t, contestTables, func() {
		now := time.Now().UTC()
		cur, _ := PeriodBounds(PeriodMonth, now)
		prev, _ := PeriodBounds(PeriodMonth, cur.Add(-time.Hour))

		org(t, orgA, "Alpha", "IL", "a@alpha.test")
		org(t, orgB, "Beta", "IL", "b@beta.test")
		org(t, orgC, "Gamma", "IL", "c@gamma.test")
		aIDs := friends(t, orgA, 5, prev.Add(24*time.Hour), "IL", "IL")
		friends(t, orgB, 4, prev.Add(48*time.Hour), "IL", "IL")
		friends(t, orgC, 3, prev.Add(72*time.Hour), "IL", "IL")

		// two places (2× / 1.5×), overall only, re-award off
		rules := DefaultContestConfig()
		rules.Enabled = true
		rules.Scopes = []string{ScopeOverall}
		rules.Periods.Month = PeriodRules{Winners: 2, Multipliers: []float64{2, 1.5}, MinQualified: 3}
		rules.Periods.Year = PeriodRules{}
		rules.ReawardOnRevocation = boolp(false)
		since := prev
		rules.Since = &since
		saveContests(t, rules)
		n, err := CloseDue(ctx, now)
		require.NoError(t, err)
		require.Equal(t, 1, n)
		k := contestID(t, PeriodMonth, prev, ScopeOverall, "")
		require.NoError(t, ApproveContest(ctx, k, uuid.Nil, now))
		assert.Equal(t, 2.0, *entry(t, k, orgA).M)
		assert.Equal(t, 1.5, *entry(t, k, orgB).M)
		assert.Nil(t, entry(t, k, orgC).Status)

		// the setting is part of the contest's frozen rules: switching it on now doesn't change this contest
		rules.ReawardOnRevocation = boolp(true)
		saveContests(t, rules)

		// two of Alpha's friends are revoked: Alpha 3 drops to #2 behind Beta 4 — Alpha gets #2's prize, Beta
		// keeps its own (#2's), #1's 2× stays vacant; a third: Alpha 2 is below the minimum and loses the prize,
		// Gamma 3 is #2 now but gets nothing
		revoke := func(id uuid.UUID) {
			require.NoError(t, withTx(ctx, func(tx pgx.Tx) error {
				c, err := loadConfig(ctx, tx)
				if err != nil {
					return err
				}
				r, err := loadReferral(ctx, tx, id, true)
				if err != nil {
					return err
				}
				return suspend(ctx, tx, r, c, StatusRevoked, strp(ReasonRefunded), now)
			}))
		}
		revoke(aIDs[0])
		revoke(aIDs[1])
		ea := entry(t, k, orgA)
		assert.Equal(t, 2, ea.Rank)
		assert.Equal(t, PrizeActive, *ea.Status)
		assert.Equal(t, 1.5, *ea.M, "dropped to #2: #2's prize")
		assert.Equal(t, 3*45, contestGrant(t, orgA))
		assert.Equal(t, 1.5, *entry(t, k, orgB).M)
		revoke(aIDs[2])
		ea = entry(t, k, orgA)
		assert.Equal(t, PrizeRevoked, *ea.Status, "the old winner still loses the prize")
		assert.Equal(t, 0, contestGrant(t, orgA))
		eb := entry(t, k, orgB)
		assert.Equal(t, 1, eb.Rank)
		assert.Equal(t, PrizeActive, *eb.Status)
		assert.Equal(t, 1.5, *eb.M, "#2 moved up to #1 but keeps its own prize")
		ec := entry(t, k, orgC)
		assert.Equal(t, 2, ec.Rank)
		assert.Nil(t, ec.Status, "nobody else gets the prize")
		assert.Equal(t, 0, contestGrant(t, orgC))
		list, err := AdminContests(ctx, "", 10)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, []int{1}, list[0].VacantPlaces, "place #1 stays vacant")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.contest_reranked' AND changes::text LIKE '%vacated%'"))

		// the remaining two friends go too: Alpha drops out of the results entirely; the vacancy stays recorded once
		revoke(aIDs[3])
		revoke(aIDs[4])
		list, err = AdminContests(ctx, "", 10)
		require.NoError(t, err)
		assert.Equal(t, []int{1}, list[0].VacantPlaces)
		assert.Nil(t, entry(t, k, orgC).Status)
	})
}

func adminOf(t *testing.T, o uuid.UUID) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var id uuid.UUID
	require.NoError(t, conn.QueryRow(ctx, "SELECT customer_id FROM membership WHERE organization_id = $1", o).Scan(&id))
	return id
}

// Migration 0060 is idempotent and backfills confirmed_at / confirmed_country.
func TestMigration0060(t *testing.T) {
	sql, err := os.ReadFile("../../db/migrations/0060_referral_contests.sql")
	require.NoError(t, err)
	testdb.WithTables(t, contestTables, func() {
		org(t, orgA, "Alpha", "IL", "a@alpha.test")
		id := uuid.Must(uuid.NewV4())
		mustExec(t, `INSERT INTO referral (id, bonus_org_id, source, status, activated_at) VALUES ($1, $2, 'link', 'active', $3)`, id, orgA, t0)
		for range 2 {
			mustExec(t, string(sql))
		}
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM referral WHERE id = $1 AND confirmed_at = $2 AND confirmed_country = 'IL'", id, t0))
		var ok bool
		ctx := context.Background()
		conn, err := shareddb.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()
		require.NoError(t, conn.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) LIKE '%referral_contest%' FROM pg_constraint WHERE conname = 'entitlement_grant_source_kind_check'`).Scan(&ok))
		assert.True(t, ok)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM information_schema.columns WHERE table_name = 'referral_contest' AND column_name = 'vacant_places'"))
	})
}
