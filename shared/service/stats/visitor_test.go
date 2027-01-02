package stats

import (
	"context"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

func TestPeriodBounds(t *testing.T) {
	ts := time.Date(2026, 8, 13, 15, 4, 0, 0, time.UTC) // a Thursday
	for _, tc := range []struct {
		p          Period
		start, end string
	}{
		{PeriodDay, "2026-08-13", "2026-08-14"},
		{PeriodWeek, "2026-08-10", "2026-08-17"},
		{PeriodMonth, "2026-08-01", "2026-09-01"},
		{PeriodQuarter, "2026-07-01", "2026-10-01"},
		{PeriodYear, "2026-01-01", "2027-01-01"},
	} {
		assert.Equal(t, tc.start, tc.p.Start(ts).Format(time.DateOnly), tc.p)
		assert.Equal(t, tc.end, tc.p.End(ts).Format(time.DateOnly), tc.p)
	}
	// a Sunday belongs to the week that started on Monday
	assert.Equal(t, "2026-08-10", PeriodWeek.Start(time.Date(2026, 8, 16, 23, 0, 0, 0, time.UTC)).Format(time.DateOnly))
}

func TestLongestAllowed(t *testing.T) {
	assert.Equal(t, PeriodDay, LongestAllowed(0))
	assert.Equal(t, PeriodDay, LongestAllowed(6))
	assert.Equal(t, PeriodWeek, LongestAllowed(7))
	assert.Equal(t, PeriodMonth, LongestAllowed(31))
	assert.Equal(t, PeriodMonth, LongestAllowed(91))
	assert.Equal(t, PeriodYear, LongestAllowed(366))
	assert.Equal(t, PeriodDay, capTo(PeriodYear, 1))
	assert.Equal(t, PeriodWeek, capTo(PeriodWeek, 92))
}

func TestSealUnseal(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	sealed, err := seal(secret)
	require.NoError(t, err)
	got, err := unseal(sealed)
	require.NoError(t, err)
	assert.Equal(t, secret, got)
	_, err = unseal([]byte{9, 1, 2})
	assert.Error(t, err)
}

func TestVisitorCode(t *testing.T) {
	k1, k2 := []byte("key-one"), []byte("key-two")
	c := ClickOf(Event{UserAgent: chromeUA})
	a := visitorCode(k1, PeriodDay, "203.0.113.7", c, chromeUA)
	assert.Equal(t, a, visitorCode(k1, PeriodDay, "203.0.113.7", c, chromeUA), "stable within a secret")
	assert.NotEqual(t, a, visitorCode(k2, PeriodDay, "203.0.113.7", c, chromeUA), "another secret, another code")
	assert.NotEqual(t, a, visitorCode(k1, PeriodDay, "203.0.113.8", c, chromeUA), "another IP")
	// long periods hash the browser families, so a browser update keeps the code
	updated := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/121.0.0.0 Safari/537.36"
	assert.NotEqual(t, a, visitorCode(k1, PeriodDay, "203.0.113.7", ClickOf(Event{UserAgent: updated}), updated))
	assert.Equal(t, visitorCode(k1, PeriodMonth, "203.0.113.7", c, chromeUA),
		visitorCode(k1, PeriodMonth, "203.0.113.7", ClickOf(Event{UserAgent: updated}), updated))
}

// TestVisitors: clicks get codes per organization and period; the summary counts unique and returning
// visitors; changing the period starts a new secret; the plan caps the period.
func TestVisitors(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "organization", "click_event", "visitor_secret"}, func() {
		ctx := context.Background()
		orgA, orgB := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		exec(t, `INSERT INTO organization (id, name, plan, status) VALUES ($1, 'A', 3, 'active'), ($2, 'B', 3, 'active')`, orgA, orgB)
		exec(t, `INSERT INTO shorturl (key, target, organization_id) VALUES ('va', 'https://e.x', $1), ('vb', 'https://e.x', $2)`, orgA, orgB)
		forgetSecret(&orgA)
		forgetSecret(&orgB)

		now := time.Now().UTC()
		click := func(key string, org uuid.UUID, ip string, ts time.Time, ua string) {
			t.Helper()
			require.NoError(t, Process(ctx, Event{Key: key, OrgID: &org, IP: ip, UserAgent: ua, Timestamp: ts}))
		}
		click("va", orgA, "198.51.100.1", now, chromeUA)
		click("va", orgA, "198.51.100.1", now, chromeUA) // the same visitor again
		click("va", orgA, "198.51.100.2", now, chromeUA)
		click("va", orgA, "198.51.100.3", now, botUA) // a bot: coded, but not counted
		click("vb", orgB, "198.51.100.1", now, chromeUA)

		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(DISTINCT visitor) FROM click_event WHERE key = 'va' AND NOT bot"))
		// the same person on another organization's link gets another code (another secret)
		assert.Equal(t, 0, testdb.ScanInt(t, `SELECT count(*) FROM click_event a JOIN click_event b ON a.visitor = b.visitor
			WHERE a.key = 'va' AND b.key = 'vb'`))
		// the platform default is a month (plan 3 allows a year)
		pol, err := VisitorPolicyFor(ctx, &orgA)
		require.NoError(t, err)
		assert.Equal(t, PeriodMonth, pol.Effective)
		assert.Equal(t, PeriodYear, pol.PlanMax)
		require.NotNil(t, pol.CurrentFrom)
		assert.Equal(t, PeriodMonth.Start(now), pol.CurrentFrom.UTC())

		// a returning visitor: seen yesterday (within the month) and today — inserted with the same code
		if PeriodMonth.Start(now).Before(now.AddDate(0, 0, -1)) {
			exec(t, "SELECT click_ensure_partition($1::date)", now.AddDate(0, 0, -1).Format(time.DateOnly))
			exec(t, `INSERT INTO click_event (ts, key, org_id, bot, country, referrer, device, os, browser, visitor)
				SELECT ts - interval '1 day', key, org_id, bot, country, referrer, device, os, browser, visitor
				FROM click_event WHERE key = 'va' AND NOT bot LIMIT 1`)
		}
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		s, err := Summarize(ctx, SummaryQuery{Scope: Scope{OrgID: &orgA}, From: day, To: day, Loc: time.UTC, HistoryDays: -1}, 3)
		require.NoError(t, err)
		assert.Equal(t, 2, s.Visitors)
		assert.Equal(t, 3, s.Total)
		require.Len(t, s.VisitorPeriods, 1)
		assert.Equal(t, PeriodMonth, s.VisitorPeriods[0].Period)
		assert.Equal(t, 2, s.Dims[DimVisitors][ValueUnique])
		assert.Equal(t, 2, s.DimsByDay[DimVisitors][ValueUnique][day.Format(time.DateOnly)])
		assert.Equal(t, 2, s.DimsByHour[DimVisitors][ValueUnique][now.Format("15")])
		if PeriodMonth.Start(now).Before(now.AddDate(0, 0, -1)) {
			assert.Equal(t, 1, s.Returning, "seen yesterday")
			assert.Equal(t, 1, s.DimsByDay[DimVisitors][ValueReturning][day.Format(time.DateOnly)])
		}
		// the export counts the same way, per row
		var daily [][]any
		require.NoError(t, ExportTable(ctx, SummaryQuery{Scope: Scope{OrgID: &orgA}, From: day, To: day, Loc: time.UTC, HistoryDays: -1}, TableDaily, 3,
			func(row []any) error { daily = append(daily, row); return nil }))
		require.Len(t, daily, 1)
		assert.Equal(t, []string{"date", "key", "clicks", "bots", "visitors", "returning"}, Columns(TableDaily, 3, false))
		assert.Equal(t, 2, daily[0][4], "visitors")
		if PeriodMonth.Start(now).Before(now.AddDate(0, 0, -1)) {
			assert.Equal(t, 1, daily[0][5], "returning")
		}

		// below level 3: the counts, not the series
		s, err = Summarize(ctx, SummaryQuery{Scope: Scope{OrgID: &orgA}, From: day, To: day, Loc: time.UTC, HistoryDays: -1}, 1)
		require.NoError(t, err)
		assert.Equal(t, 2, s.Visitors)
		assert.Nil(t, s.DimsByDay)

		// changing the period wipes the open secret: the same person now gets a new code
		before := testdb.ScanInt(t, "SELECT count(DISTINCT visitor) FROM click_event WHERE key = 'va' AND NOT bot")
		week := PeriodWeek
		pol, err = SetOrgVisitorPeriod(ctx, orgA, &week)
		require.NoError(t, err)
		assert.Equal(t, PeriodWeek, pol.Effective)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM visitor_secret WHERE org_id = $1 AND secret IS NOT NULL", orgA), "wiped now; the next click starts the new one")
		click("va", orgA, "198.51.100.1", time.Now().UTC(), chromeUA)
		assert.Equal(t, before+1, testdb.ScanInt(t, "SELECT count(DISTINCT visitor) FROM click_event WHERE key = 'va' AND NOT bot"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM visitor_secret WHERE org_id = $1 AND secret IS NOT NULL AND period = 'week'", orgA))

		// the plan caps the period: the free plan allows a day
		exec(t, "UPDATE organization SET plan = 0 WHERE id = $1", orgB)
		year := PeriodYear
		_, err = SetOrgVisitorPeriod(ctx, orgB, &year)
		assert.Error(t, err)
		pol, err = VisitorPolicyFor(ctx, &orgB)
		require.NoError(t, err)
		assert.Equal(t, PeriodDay, pol.Effective, "the month default is cut to the plan's day")
		// the next click notices (after the recheck) and starts a day secret
		forgetSecret(&orgB)
		click("vb", orgB, "198.51.100.1", time.Now().UTC(), chromeUA)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM visitor_secret WHERE org_id = $1 AND secret IS NOT NULL AND period = 'day'", orgB))

		// a click without an IP has no code; expired secrets are wiped
		click("va", orgA, "", time.Now().UTC(), chromeUA)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = 'va' AND visitor IS NULL"))
		exec(t, "UPDATE visitor_secret SET ends_at = now() - interval '2 hours', starts_at = now() - interval '3 hours' WHERE org_id = $1 AND secret IS NOT NULL", orgB)
		require.NoError(t, WipeExpiredSecrets(ctx, time.Now()))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM visitor_secret WHERE org_id = $1 AND secret IS NOT NULL", orgB))
	})
}

// TestSecretSwitchOnPeriodStart: when the period changes on a day the old and the new period start together
// (the 1st: a day and a month), the new secret still starts, where the closed one ended, instead of colliding
// with the closed secret's start.
func TestSecretSwitchOnPeriodStart(t *testing.T) {
	testdb.WithTables(t, []string{"organization", "visitor_secret"}, func() {
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		exec(t, `INSERT INTO organization (id, name, plan, status) VALUES ($1, 'S', 3, 'active')`, org)
		first := time.Now().UTC().AddDate(0, 2, 0)
		now := time.Date(first.Year(), first.Month(), 1, 10, 0, 0, 0, time.UTC)
		require.Equal(t, PeriodMonth.Start(now), PeriodDay.Start(now))

		sealed, err := seal([]byte("0123456789abcdef0123456789abcdef"))
		require.NoError(t, err)
		require.NoError(t, insertSecret(ctx, &org, PeriodMonth, now, sealed))
		require.NoError(t, closeSecret(ctx, &org, now))
		require.NoError(t, insertSecret(ctx, &org, PeriodDay, now, sealed))

		s, err := loadSecret(ctx, &org, now, now)
		require.NoError(t, err)
		require.NotNil(t, s, "the day secret was created")
		assert.Equal(t, PeriodDay, s.period)
		assert.True(t, s.start.Equal(now), "starts where the month secret was closed: %v", s.start)
		assert.True(t, s.end.Equal(PeriodDay.End(now)))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM visitor_secret WHERE org_id = $1 AND period = 'month' AND secret IS NOT NULL", org))
	})
}
