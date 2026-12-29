package audit

import (
	"context"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
)

// statsFixture writes a small, known set of entries: org A (5 entries today, 1 yesterday, 1 forty days ago),
// org B (1), and a platform-level sign-in failure. Times are fixed hours of local (UTC) days.
func statsFixture(t *testing.T) (orgA, orgB uuid.UUID, today time.Time) {
	t.Helper()
	orgA, orgB = newID(), newID()
	alice, owner, root := newID(), newID(), newID()
	tok := newID()
	now := time.Now().UTC()
	today = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	at := func(day, hour int) time.Time { return today.AddDate(0, 0, day).Add(time.Duration(hour) * time.Hour) }
	user := &Actor{Kind: ActorUser, UserID: &alice, Email: "alice@x.io"}
	token := &Actor{Kind: ActorAPIToken, UserID: &owner, Email: "owner@x.io", TokenID: &tok, TokenName: "CI bot"}
	support := &Actor{Kind: ActorSupport, UserID: &root, Email: "root@x.io"}
	system := &Actor{Kind: ActorSystem, System: "billing.renewal"}
	entries := []Entry{
		{OrgID: &orgA, OrgName: "A", Actor: token, Action: "link.created", ObjectType: "link", Route: "POST /shorturls", UserAgent: "curl/8.5.0", OccurredAt: at(0, 0)},
		{OrgID: &orgA, OrgName: "A", Actor: token, Action: "api.put", ObjectType: "link", Route: "PUT /shorturls/:id", HTTPStatus: 404, Result: ResultFailure, UserAgent: "python-requests/2.31", OccurredAt: at(0, 0)},
		{OrgID: &orgA, OrgName: "A", Actor: user, Action: "link.updated", ObjectType: "link", Route: "PUT /shorturls/:id", HTTPStatus: 200,
			UserAgent: "Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36 Edg/120.0", OccurredAt: at(0, 0)},
		{OrgID: &orgA, OrgName: "A", Actor: support, Action: "campaign.created", ObjectType: "campaign", Route: "POST /campaigns", HTTPStatus: 201,
			UserAgent: "Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15", OccurredAt: at(0, 0)},
		{OrgID: &orgA, OrgName: "A", Actor: system, Action: "subscription.renewed", ObjectType: "organization", OccurredAt: at(0, 0)},
		{OrgID: &orgA, OrgName: "A", Actor: token, Action: "api.delete", ObjectType: "link", Route: "DELETE /shorturls/:id", HTTPStatus: 500, Result: ResultFailure, UserAgent: "curl/8.5.0", OccurredAt: at(-1, 5)},
		{OrgID: &orgA, OrgName: "A", Actor: user, Action: "link.created", ObjectType: "link", Route: "POST /shorturls", OccurredAt: at(-40, 3)},
		{OrgID: &orgB, OrgName: "B", Actor: user, Action: "link.created", ObjectType: "link", Route: "POST /shorturls", OccurredAt: at(0, 0)},
		{Actor: &Actor{Kind: ActorAnonymous}, Action: "auth.login.failed", Result: ResultFailure, Route: "POST /auth/login", HTTPStatus: 401, OccurredAt: at(0, 0)},
	}
	for _, e := range entries {
		Log(context.Background(), e)
	}
	require.Equal(t, len(entries), testdb.ScanInt(t, "SELECT count(*) FROM audit_log"))
	return orgA, orgB, today
}

func TestStatsScopeTotalsDims(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		orgA, _, today := statsFixture(t)
		ctx := context.Background()
		week := StatsQuery{OrgID: &orgA, From: today.AddDate(0, 0, -6), To: today, Loc: time.UTC}

		// one organization, superadmin's view (not masked)
		s, err := ComputeStats(ctx, week)
		require.NoError(t, err)
		assert.Equal(t, StatTotals{Calls: 6, Failures: 2, Actors: 4, Tokens: 1}, s.Totals, "token owner, alice, root, billing.renewal")
		assert.Equal(t, 5, s.ByDay[today.Format(time.DateOnly)])
		assert.Equal(t, 1, s.FailuresByDay[today.AddDate(0, 0, -1).Format(time.DateOnly)])
		assert.Equal(t, 1, s.FailuresByHourDate[today.AddDate(0, 0, -1).Format(time.DateOnly)][5])
		assert.Equal(t, map[string]int{"api_token": 3, "user": 1, "support": 1, "system": 1}, s.Dims[StatKind])
		assert.Equal(t, map[string]int{"CI bot": 3}, s.Dims[StatToken])
		assert.Equal(t, map[string]int{"POST /shorturls": 1, "PUT /shorturls/:id": 2, "DELETE /shorturls/:id": 1, "POST /campaigns": 1}, s.Dims[StatRoute])
		assert.Equal(t, map[string]int{"PUT /shorturls/:id": 1, "DELETE /shorturls/:id": 1}, s.DimFailures[StatRoute])
		assert.Equal(t, map[string]int{"POST": 2, "PUT": 2, "DELETE": 1}, s.Dims[StatMethod])
		assert.Equal(t, map[string]int{"2xx": 2, "4xx": 1, "5xx": 1}, s.Dims[StatStatusClass])
		assert.Equal(t, map[string]int{"curl": 2, "python": 1, "edge": 1, "safari": 1}, s.Dims[StatClient])
		assert.Equal(t, 1, s.Dims[StatActor]["root@x.io"])
		assert.Equal(t, 3, s.Dims[StatActor]["owner@x.io"], "a token's calls go to its owner too")
		assert.Equal(t, 1, s.Dims[StatActor]["billing.renewal"])
		assert.NotContains(t, s.Dims, StatOrg, "no organization breakdown in one organization's view")
		assert.Empty(t, s.WindowFrom)

		// the organization's own view: support masked, the window clamps (the 40-day-old entry is outside a
		// 30-day window, and so is nothing else this week)
		nb := time.Now().UTC().AddDate(0, 0, -30)
		masked := week
		masked.Masked, masked.NotBefore = true, &nb
		masked.From = today.AddDate(0, 0, -60)
		s, err = ComputeStats(ctx, masked)
		require.NoError(t, err)
		assert.Equal(t, 6, s.Totals.Calls, "the old entry is outside the window")
		assert.NotEmpty(t, s.WindowFrom)
		assert.Equal(t, 1, s.Dims[StatActor][StatValueSupport])
		assert.NotContains(t, s.Dims[StatActor], "root@x.io")
		assert.NotContains(t, s.Dims[StatClient], "safari", "support's user agent is hidden")
		// the support actor counts once, as "support"
		assert.Equal(t, 4, s.Totals.Actors)
		// a masked filter on support's email finds nothing
		masked.Filters = StatFilters{StatActor: {"root@x.io"}}
		s, err = ComputeStats(ctx, masked)
		require.NoError(t, err)
		assert.Equal(t, 0, s.Totals.Calls)

		// without the window the whole range counts
		all := week
		all.From = today.AddDate(0, 0, -60)
		s, err = ComputeStats(ctx, all)
		require.NoError(t, err)
		assert.Equal(t, 7, s.Totals.Calls)

		// the platform: every organization and platform-level entries, with the organization breakdown
		s, err = ComputeStats(ctx, StatsQuery{From: today.AddDate(0, 0, -6), To: today, Loc: time.UTC})
		require.NoError(t, err)
		assert.Equal(t, 8, s.Totals.Calls)
		assert.Equal(t, map[string]int{"A": 6, "B": 1, StatValuePlatform: 1}, s.Dims[StatOrg])
	})
}

func TestStatsFiltersSeriesCompare(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		orgA, _, today := statsFixture(t)
		ctx := context.Background()

		// AND across dimensions, OR within one
		f, err := ParseStatFilters([]string{"kind:api_token", "kind:user", "route:PUT /shorturls/:id"}, false)
		require.NoError(t, err)
		s, err := ComputeStats(ctx, StatsQuery{OrgID: &orgA, From: today.AddDate(0, 0, -6), To: today, Loc: time.UTC, Filters: f})
		require.NoError(t, err)
		assert.Equal(t, 2, s.Totals.Calls)
		assert.Equal(t, 1, s.Totals.Failures)

		f, err = ParseStatFilters([]string{"statusClass:5xx"}, false)
		require.NoError(t, err)
		s, err = ComputeStats(ctx, StatsQuery{OrgID: &orgA, From: today.AddDate(0, 0, -6), To: today, Loc: time.UTC, Filters: f})
		require.NoError(t, err)
		assert.Equal(t, 1, s.Totals.Calls)

		// a breakdown over time: top 1 value + (other), with hours for a short range
		s, err = ComputeStats(ctx, StatsQuery{OrgID: &orgA, From: today.AddDate(0, 0, -1), To: today, Loc: time.UTC, Series: StatKind, SeriesTop: 1})
		require.NoError(t, err)
		require.NotNil(t, s.Series)
		assert.Equal(t, []string{"api_token", StatValueOther}, s.Series.Values)
		assert.Equal(t, map[string]int{"api_token": 3, StatValueOther: 3}, s.Series.Totals)
		assert.Equal(t, 1, s.Series.ByDay["api_token"][today.AddDate(0, 0, -1).Format(time.DateOnly)])
		require.NotNil(t, s.Series.ByHourDate)
		assert.Equal(t, 1, s.Series.ByHourDate["api_token"][today.AddDate(0, 0, -1).Format(time.DateOnly)][5])

		// compare: today vs yesterday
		s, err = ComputeStats(ctx, StatsQuery{OrgID: &orgA, From: today, To: today, Loc: time.UTC, Compare: true})
		require.NoError(t, err)
		require.NotNil(t, s.Previous)
		assert.Equal(t, today.AddDate(0, 0, -1).Format(time.DateOnly), s.Previous.From)
		assert.Equal(t, s.Previous.From, s.Previous.To)
		assert.Equal(t, 5, s.Totals.Calls)
		assert.Equal(t, StatTotals{Calls: 1, Failures: 1, Actors: 1, Tokens: 1}, s.Previous.Totals)
		assert.Equal(t, map[string]int{"api_token": 1}, s.Previous.Dims[StatKind])

		// a previous period wholly before the window: no comparison
		nb := today.Add(time.Hour)
		s, err = ComputeStats(ctx, StatsQuery{OrgID: &orgA, From: today, To: today, Loc: time.UTC, Compare: true, NotBefore: &nb})
		require.NoError(t, err)
		assert.Nil(t, s.Previous)

		// another zone moves the local days: today's midnight UTC is yesterday evening in New York, where
		// yesterday's 05:00 UTC entry is also yesterday (shortly after midnight), and today has nothing
		ny, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)
		nyToday := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, ny)
		s, err = ComputeStats(ctx, StatsQuery{OrgID: &orgA, From: nyToday.AddDate(0, 0, -2), To: nyToday, Loc: ny})
		require.NoError(t, err)
		assert.Equal(t, 6, s.ByDay[nyToday.AddDate(0, 0, -1).Format(time.DateOnly)])
		assert.Equal(t, 0, s.ByDay[nyToday.Format(time.DateOnly)])
	})
}

func TestParseStatFilters(t *testing.T) {
	f, err := ParseStatFilters([]string{"route:PUT /shorturls/:id", "route:PUT /shorturls/:id", "kind:user"}, false)
	require.NoError(t, err)
	assert.Equal(t, StatFilters{StatRoute: {"PUT /shorturls/:id"}, StatKind: {"user"}}, f)
	assert.Equal(t, []string{"kind:user", "route:PUT /shorturls/:id"}, f.arg())

	for _, bad := range [][]string{{"nope:x"}, {"kind:"}, {"kind"}, {"org:A"}} {
		_, err := ParseStatFilters(bad, false)
		assert.ErrorIs(t, err, service.ErrValidation, bad)
	}
	_, err = ParseStatFilters([]string{"org:A"}, true)
	assert.NoError(t, err, "the organization breakdown is the platform view's")

	assert.Equal(t, map[string]int{"a": 5, "b": 4, StatValueOther: 3}, topValues(map[string]int{"a": 5, "b": 4, "c": 2, StatValueOther: 1}, 2))
}

func TestStatsUnknownSeries(t *testing.T) {
	_, err := ComputeStats(context.Background(), StatsQuery{Series: "nope"})
	assert.ErrorIs(t, err, service.ErrValidation)
}
