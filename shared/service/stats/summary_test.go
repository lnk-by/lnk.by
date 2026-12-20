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
	tables := append([]string{"shorturl", "campaign", "organization"}, countTables...)
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		orgA, orgB := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		camp := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A'), ($2, 'B')", orgA, orgB)
		exec(t, "INSERT INTO campaign (id, name, organization_id) VALUES ($1, 'C', $2)", camp, orgA)
		exec(t, `INSERT INTO shorturl (key, target, organization_id, campaign_id) VALUES
			('a1', 'https://e.x', $1, $3), ('a2', 'https://e.x', $1, NULL), ('b1', 'https://e.x', $2, NULL)`, orgA, orgB, camp)

		// Clicks at known UTC hours (a recent day, inside every plan's history window):
		//   a1: day D 22:00 UTC x5, of which 2 bots;  a2: day D 10:00 UTC x3;  b1: day D 10:00 UTC x7
		d := time.Now().UTC().AddDate(0, 0, -3)
		day := d.Format(time.DateOnly)
		exec(t, "INSERT INTO hourly_count (key, bucket_date, hour22) VALUES ('a1', $1, 5)", day)
		exec(t, "INSERT INTO bot_hourly_count (key, bucket_date, hour22) VALUES ('a1', $1, 2)", day)
		exec(t, "INSERT INTO hourly_count (key, bucket_date, hour10) VALUES ('a2', $1, 3), ('b1', $1, 7)", day)
		exec(t, `INSERT INTO click_dim_daily (key, day, dim, value, clicks) VALUES
			('a1', $1, 'referrer', 'x.com', 3), ('a2', $1, 'referrer', 'x.com', 1), ('a2', $1, 'referrer', '(direct)', 2),
			('b1', $1, 'referrer', 'secret.example', 7),
			('a1', $1, 'source', 'qr', 2), ('a1', $1, 'source', 'link', 1), ('a1', $1, 'qr', 'flyer', 2),
			('a1', $2, 'source', 'qr', 1), ('a1', $2, 'qr', 'poster', 1)`, day, d.AddDate(0, 0, 1).Format(time.DateOnly))

		utcDay := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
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
		// QR vs link and per-code scans per UTC day, for the clicks-over-time chart; other dims are not split
		assert.Equal(t, map[string]map[string]int{"qr": {day: 2}, "link": {day: 1}}, s.DimsByDay[DimSource])
		assert.Equal(t, map[string]map[string]int{"flyer": {day: 2}}, s.DimsByDay[DimQR])
		assert.NotContains(t, s.DimsByDay, DimReferrer)

		// in Tokyo (UTC+9) a1's 22:00 UTC is 07:00 the next local day
		tokyo, _ := time.LoadLocation("Asia/Tokyo")
		next := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tokyo).AddDate(0, 0, 1)
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA}, tokyo, next, next), 3)
		require.NoError(t, err)
		assert.Equal(t, 3, s.Total)
		assert.Equal(t, map[string]int{"07": 3}, s.ByHour)
		assert.Equal(t, map[string]int{next.Format(time.DateOnly): 3}, s.ByDay)

		// hourly QR breakdowns (from migration 0035): they start at D 22:00 UTC, so day D still comes from
		// the daily rows and D+1 on from the hours, in the viewer's zone; hours come only from them
		next1 := d.AddDate(0, 0, 1).Format(time.DateOnly)
		exec(t, `INSERT INTO click_dim_hourly (key, at, dim, value, clicks) VALUES
			('a1', $1::date + interval '22 hours', 'source', 'qr', 2), ('a1', $1::date + interval '22 hours', 'qr', 'flyer', 2),
			('a1', $2::date + interval '3 hours', 'source', 'qr', 1), ('a1', $2::date + interval '3 hours', 'qr', 'poster', 1),
			('b1', $2::date + interval '3 hours', 'source', 'qr', 9)`, day, next1)
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA}, time.UTC, utcDay, utcDay.AddDate(0, 0, 1)), 3)
		require.NoError(t, err)
		assert.Equal(t, day, s.DimsHourlySince)
		assert.Equal(t, map[string]int{day: 2, next1: 1}, s.DimsByDay[DimSource]["qr"], "day D from daily rows, D+1 from hours")
		assert.Equal(t, map[string]int{"22": 2, "03": 1}, s.DimsByHour[DimSource]["qr"])
		assert.Equal(t, 1, s.DimsByHourDate[DimQR]["poster"][next1][3])
		s, err = Summarize(ctx, q(Scope{OrgID: &orgA}, tokyo, next, next), 3)
		require.NoError(t, err)
		nextT := next.Format(time.DateOnly)
		assert.Equal(t, map[string]int{"07": 2, "12": 1}, s.DimsByHour[DimSource]["qr"], "hours in Tokyo")
		assert.Equal(t, map[string]int{nextT: 1}, s.DimsByDay[DimSource]["qr"])
		assert.Equal(t, 2, s.DimsByHourDate[DimQR]["flyer"][nextT][7])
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
		assert.Equal(t, map[string]int{"qr": 3, "link": 1}, s.Dims[DimSource])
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
