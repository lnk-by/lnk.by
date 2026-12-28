package stats

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func exec(t *testing.T, sql string, args ...any) {
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), sql, args...)
	require.NoError(t, err, sql)
}

// clicks inserts n clicks of key at ts (bots or humans) with the given referrer and QR ref ("" = none).
func clicks(t *testing.T, n int, key string, org uuid.UUID, ts time.Time, bot bool, referrer, qr string) {
	t.Helper()
	for i := 0; i < n; i++ {
		exec(t, `INSERT INTO click_event (ts, key, org_id, bot, country, referrer, device, os, browser, qr)
			VALUES ($1, $2, $3, $4, 'DE', $5, 'desktop', 'windows', 'chrome', NULLIF($6, ''))`, ts, key, org, bot, referrer, qr)
	}
}

func TestParseRange(t *testing.T) {
	f, to, loc, err := ParseRange("2026-01-01", "2026-01-31", "Asia/Jerusalem")
	require.NoError(t, err)
	assert.Equal(t, "Asia/Jerusalem", loc.String())
	assert.Equal(t, "2026-01-01", f.Format(time.DateOnly))
	assert.Equal(t, "2026-01-31", to.Format(time.DateOnly))

	f, to, _, err = ParseRange("", "", "")
	require.NoError(t, err)
	assert.Equal(t, 29*24*time.Hour, to.Sub(f)) // last 30 days, UTC

	for _, bad := range [][3]string{
		{"2026-02-01", "2026-01-01", ""}, // from after to
		{"2020-01-01", "2026-01-01", ""}, // too long
		{"01/01/2026", "", ""},           // bad date
		{"", "", "Mars/Olympus"},         // bad zone
	} {
		_, _, _, err := ParseRange(bad[0], bad[1], bad[2])
		assert.ErrorIs(t, err, service.ErrValidation, bad)
	}
}

func TestSummarize(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "campaign", "organization", "click_event"}, func() {
		ctx := context.Background()
		orgA, orgB := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		camp := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A'), ($2, 'B')", orgA, orgB)
		exec(t, "INSERT INTO campaign (id, name, organization_id) VALUES ($1, 'C', $2)", camp, orgA)
		exec(t, `INSERT INTO shorturl (key, target, organization_id, campaign_id) VALUES
			('a1', 'https://e.x', $1, $3), ('a2', 'https://e.x', $1, NULL), ('b1', 'https://e.x', $2, NULL)`, orgA, orgB, camp)

		// Clicks at known UTC hours (a recent day D, inside every plan's history window):
		//   a1: D 22:00 x5 — 2 bots, 2 QR scans of "flyer", 1 link click, the humans from x.com;
		//       D+1 03:00 x1 — a QR scan of "poster"
		//   a2: D 10:00 x3 — 1 from x.com, 2 direct;  b1 (org B): D 10:00 x7
		d := time.Now().UTC().AddDate(0, 0, -3)
		day, next1 := d.Format(time.DateOnly), d.AddDate(0, 0, 1).Format(time.DateOnly)
		utcDay := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
		clicks(t, 2, "a1", orgA, utcDay.Add(22*time.Hour), true, "bots.example", "")
		clicks(t, 2, "a1", orgA, utcDay.Add(22*time.Hour), false, "x.com", "flyer")
		clicks(t, 1, "a1", orgA, utcDay.Add(22*time.Hour), false, "x.com", "")
		clicks(t, 1, "a1", orgA, utcDay.Add(27*time.Hour), false, "(direct)", "poster")
		clicks(t, 1, "a2", orgA, utcDay.Add(10*time.Hour), false, "x.com", "")
		clicks(t, 2, "a2", orgA, utcDay.Add(10*time.Hour), false, "(direct)", "")
		clicks(t, 7, "b1", orgB, utcDay.Add(10*time.Hour), false, "secret.example", "")

		q := func(s Scope, loc *time.Location, from, to time.Time) SummaryQuery {
			return SummaryQuery{Scope: s, From: from, To: to, Loc: loc, HistoryDays: -1}
		}

		// org A in UTC, one day: 3 humans on a1 at 22h, 3 on a2 at 10h; org B's clicks excluded
		s, err := Summarize(ctx, q(Scope{OrgID: &orgA}, time.UTC, utcDay, utcDay), 3)
		require.NoError(t, err)
		assert.Equal(t, 6, s.Total)
		assert.Equal(t, 2, s.Bots)
		assert.Equal(t, map[string]int{day: 6}, s.ByDay)
		assert.Equal(t, map[string]int{"10": 3, "22": 3}, s.ByHour)
		assert.Equal(t, []LinkClicks{{"a1", 3}, {"a2", 3}}, s.Links)
		assert.Equal(t, map[string]int{"x.com": 4, "(direct)": 2}, s.Dims[DimReferrer])
		assert.Len(t, s.Campaigns, 2)
		// QR vs link and per-code scans per day, for the clicks-over-time chart; other dims are not split
		assert.Equal(t, map[string]map[string]int{"qr": {day: 2}, "link": {day: 4}}, s.DimsByDay[DimSource])
		assert.Equal(t, map[string]map[string]int{"flyer": {day: 2}}, s.DimsByDay[DimQR])
		assert.NotContains(t, s.DimsByDay, DimReferrer)

		// in Tokyo (UTC+9) a1's D 22:00 UTC is 07:00 the next local day, and D+1 03:00 UTC is 12:00
		tokyo, _ := time.LoadLocation("Asia/Tokyo")
		next := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tokyo).AddDate(0, 0, 1)
		nextT := next.Format(time.DateOnly)
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA}, tokyo, next, next), 3)
		require.NoError(t, err)
		assert.Equal(t, 4, s.Total)
		assert.Equal(t, map[string]int{"07": 3, "12": 1}, s.ByHour)
		assert.Equal(t, map[string]int{nextT: 4}, s.ByDay)
		assert.Equal(t, map[string]int{"07": 2, "12": 1}, s.DimsByHour[DimSource]["qr"], "hours in Tokyo")
		assert.Equal(t, map[string]int{nextT: 3}, s.DimsByDay[DimSource]["qr"])
		assert.Equal(t, 2, s.DimsByHourDate[DimQR]["flyer"][nextT][7])

		// the breakdowns by day and hour, two UTC days
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA}, time.UTC, utcDay, utcDay.AddDate(0, 0, 1)), 3)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{day: 2, next1: 1}, s.DimsByDay[DimSource]["qr"])
		assert.Equal(t, map[string]int{"22": 2, "03": 1}, s.DimsByHour[DimSource]["qr"])
		assert.Equal(t, 1, s.DimsByHourDate[DimQR]["poster"][next1][3])
		// below level 3 there are no breakdowns at all...
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA}, time.UTC, utcDay, utcDay), 2)
		require.NoError(t, err)
		assert.Nil(t, s.Dims)
		assert.Nil(t, s.DimsByHour)
		assert.Nil(t, s.DimsByDay)
		// ...unless the plan has QR statistics: then only the QR ones, per day, without hours
		qq := q(Scope{OrgID: &orgA}, time.UTC, utcDay, utcDay.AddDate(0, 0, 1))
		qq.QRStats = true
		s, err = Summarize(ctx, qq, 2)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"qr": 3, "link": 4}, s.Dims[DimSource])
		assert.Equal(t, map[string]int{"flyer": 2, "poster": 1}, s.Dims[DimQR])
		assert.NotContains(t, s.Dims, DimReferrer)
		assert.Equal(t, map[string]int{day: 2, next1: 1}, s.DimsByDay[DimSource]["qr"])
		assert.Nil(t, s.DimsByHour)
		assert.Nil(t, s.DimsByHourDate)
		assert.Nil(t, s.ByHour, "hours need level 3")
		s, err = Summarize(ctx, qq, 1)
		require.NoError(t, err)
		assert.NotNil(t, s.Dims[DimSource], "totals-only plans can have QR statistics too")

		// scopes: campaign, no campaign, keys, platform
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA, CampaignID: &camp}, time.UTC, utcDay, utcDay), 3)
		require.NoError(t, err)
		assert.Equal(t, 3, s.Total)
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA, NoCampaign: true}, time.UTC, utcDay, utcDay), 3)
		require.NoError(t, err)
		assert.Equal(t, 3, s.Total)
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA, Keys: []string{"a2", "b1"}}, time.UTC, utcDay, utcDay), 3)
		require.NoError(t, err)
		assert.Equal(t, 3, s.Total, "b1 belongs to another org")
		s, err = Summarize(ctx, q(Scope{}, time.UTC, utcDay, utcDay), 3)
		require.NoError(t, err)
		assert.Equal(t, 13, s.Total)
		assert.Equal(t, 3, s.LinkCount)

		// plan depth: level 1 has totals only, level 2 adds days
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA}, time.UTC, utcDay, utcDay), 1)
		require.NoError(t, err)
		assert.Equal(t, 6, s.Total)
		assert.Nil(t, s.ByDay)
		assert.Nil(t, s.Dims)
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA}, time.UTC, utcDay, utcDay), 2)
		require.NoError(t, err)
		assert.NotNil(t, s.ByDay)
		assert.Nil(t, s.ByHour)

		// history limit: a 1-day window hides the click 3 days ago and says where history starts
		hq := q(Scope{OrgID: &orgA}, time.UTC, utcDay, utcDay.AddDate(0, 0, 3))
		hq.HistoryDays = 1
		s, err = Summarize(ctx, hq, 3)
		require.NoError(t, err)
		assert.Equal(t, 0, s.Total)
		assert.NotEmpty(t, s.HistoryFrom)
		assert.Equal(t, s.HistoryFrom, s.From)
	})
}

func TestTopN(t *testing.T) {
	m := map[string]int{}
	for i := 0; i < 5; i++ {
		m[fmt.Sprintf("v%d", i)] = i + 1
	}
	assert.Equal(t, map[string]int{"v4": 5, "v3": 4, ValueOther: 6}, topN(m, 2))
	assert.Equal(t, m, topN(m, 10))
}
