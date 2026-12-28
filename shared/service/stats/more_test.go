package stats

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseFilters(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  []string
		want Filters
		bad  bool
	}{
		{name: "none", raw: nil, want: nil},
		{name: "one", raw: []string{"country:DE"}, want: Filters{"country": {"DE"}}},
		{name: "or within a dim, and across", raw: []string{"country:DE", "device:mobile", "country:FR"},
			want: Filters{"country": {"DE", "FR"}, "device": {"mobile"}}},
		{name: "duplicate counts once", raw: []string{"os:ios", "os:ios"}, want: Filters{"os": {"ios"}}},
		{name: "value keeps colons", raw: []string{"utm_campaign:a:b"}, want: Filters{"utm_campaign": {"a:b"}}},
		{name: "special values", raw: []string{"referrer:(direct)", "source:qr"}, want: Filters{"referrer": {"(direct)"}, "source": {"qr"}}},
		{name: "unknown dimension", raw: []string{"password:x"}, bad: true},
		{name: "sql in the dimension", raw: []string{"country' OR 1=1 --:x"}, bad: true},
		{name: "visitors is not a dimension", raw: []string{"visitors:unique"}, bad: true},
		{name: "no colon", raw: []string{"country"}, bad: true},
		{name: "empty value", raw: []string{"country:"}, bad: true},
		{name: "too long", raw: []string{"ref:" + strings.Repeat("x", 101)}, bad: true},
		{name: "too many", raw: func() []string {
			var r []string
			for i := 0; i <= MaxFilters; i++ {
				r = append(r, "ref:v"+string(rune('a'+i)))
			}
			return r
		}(), bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := ParseFilters(tc.raw)
			if tc.bad {
				assert.ErrorIs(t, err, service.ErrValidation)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, f)
		})
	}
}

func TestFilterClause(t *testing.T) {
	assert.Equal(t, " AND $8::text[] IS NULL", Filters(nil).clause(8))
	assert.Nil(t, Filters(nil).arg())
	f := Filters{"device": {"mobile"}, "country": {"DE", "FR"}}
	c := f.clause(8)
	// sorted dimensions, whitelisted expressions, values only in the parameter
	assert.Equal(t, " AND ('country:' || COALESCE(country::text, '')) = ANY($8::text[])"+
		" AND ('device:' || COALESCE(device::text, '')) = ANY($8::text[])", c)
	assert.NotContains(t, c, "DE")
	assert.Equal(t, []string{"country:DE", "country:FR", "device:mobile"}, f.arg())
}

// tagged inserts n human clicks of key at ts with explicit breakdown values.
func tagged(t *testing.T, n int, key string, org uuid.UUID, ts time.Time, country, device, referrer, utmSource, qr string) {
	t.Helper()
	ensureMonth(t, ts)
	for i := 0; i < n; i++ {
		exec(t, `INSERT INTO click_event (ts, key, org_id, bot, country, referrer, device, os, browser, qr, utm_source)
			VALUES ($1, $2, $3, false, $4, $5, $6, 'windows', 'chrome', NULLIF($7, ''), NULLIF($8, ''))`,
			ts, key, org, country, referrer, device, qr, utmSource)
	}
}

func TestSummarizeFiltersAndSeries(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "campaign", "organization", "click_event", "visitor_secret"}, func() {
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A')", org)
		exec(t, `INSERT INTO shorturl (key, target, organization_id) VALUES ('k1', 'https://e.x', $1), ('k2', 'https://e.x', $1)`, org)
		d := time.Now().UTC().AddDate(0, 0, -3)
		day0 := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
		day1 := day0.AddDate(0, 0, 1)
		// day0 10h: k1 DE mobile x.com x4 (2 of them QR "flyer"); k1 FR desktop x2; k2 DE desktop direct x3 utm=news
		// day1 15h: k1 US mobile x1; k2 DE mobile x2
		tagged(t, 2, "k1", org, day0.Add(10*time.Hour), "DE", "mobile", "x.com", "", "flyer")
		tagged(t, 2, "k1", org, day0.Add(10*time.Hour), "DE", "mobile", "x.com", "", "")
		tagged(t, 2, "k1", org, day0.Add(10*time.Hour), "FR", "desktop", "x.com", "", "")
		tagged(t, 3, "k2", org, day0.Add(10*time.Hour), "DE", "desktop", "(direct)", "news", "")
		tagged(t, 1, "k1", org, day1.Add(15*time.Hour), "US", "mobile", "(direct)", "", "")
		tagged(t, 2, "k2", org, day1.Add(15*time.Hour), "DE", "mobile", "(direct)", "", "")
		clicks(t, 4, "k1", org, day0.Add(10*time.Hour), true, "bots.example", "") // bots, DE desktop

		q := func(f Filters) SummaryQuery {
			return SummaryQuery{Scope: Scope{OrgID: &org, Filters: f}, From: day0, To: day1, Loc: time.UTC, HistoryDays: -1}
		}
		for _, tc := range []struct {
			name    string
			f       Filters
			total   int
			bots    int
			links   []LinkClicks
			country map[string]int
		}{
			{"no filter", nil, 12, 4, []LinkClicks{{"k1", 7}, {"k2", 5}}, map[string]int{"DE": 9, "FR": 2, "US": 1}},
			{"country DE", Filters{"country": {"DE"}}, 9, 4, []LinkClicks{{"k2", 5}, {"k1", 4}}, map[string]int{"DE": 9}},
			{"DE or FR", Filters{"country": {"DE", "FR"}}, 11, 4, nil, nil},
			{"DE and mobile", Filters{"country": {"DE"}, "device": {"mobile"}}, 6, 0, nil, map[string]int{"DE": 6}},
			{"source qr", Filters{"source": {"qr"}}, 2, 0, []LinkClicks{{"k1", 2}}, nil},
			{"source link and referrer direct", Filters{"source": {"link"}, "referrer": {"(direct)"}}, 6, 0, nil, nil},
			{"utm tag", Filters{"utm_source": {"news"}}, 3, 0, []LinkClicks{{"k2", 3}}, nil},
			{"no match", Filters{"country": {"JP"}}, 0, 0, []LinkClicks{}, nil},
			{"value that looks like SQL", Filters{"country": {"DE' OR '1'='1"}}, 0, 0, []LinkClicks{}, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, err := Summarize(ctx, q(tc.f), 3)
				require.NoError(t, err)
				assert.Equal(t, tc.total, s.Total)
				assert.Equal(t, tc.bots, s.Bots)
				if tc.links != nil {
					assert.Equal(t, tc.links, s.Links)
				}
				if tc.country != nil {
					assert.Equal(t, tc.country, s.Dims[DimCountry])
				}
			})
		}

		// the filter narrows the day series and the other breakdowns too
		s, err := Summarize(ctx, q(Filters{"device": {"mobile"}}), 3)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{day0.Format(time.DateOnly): 4, day1.Format(time.DateOnly): 3}, s.ByDay)
		assert.Equal(t, map[string]int{"x.com": 4, "(direct)": 3}, s.Dims[DimReferrer])

		// a breakdown over time: top 2 countries and the rest as (other), with hours on a short range
		sq := q(nil)
		sq.Series, sq.SeriesTop = DimCountry, 2
		s, err = Summarize(ctx, sq, 3)
		require.NoError(t, err)
		require.NotNil(t, s.Series)
		assert.Equal(t, DimCountry, s.Series.Dim)
		assert.Equal(t, []string{"DE", "FR", ValueOther}, s.Series.Values)
		assert.Equal(t, map[string]int{"DE": 9, "FR": 2, ValueOther: 1}, s.Series.Totals)
		assert.Equal(t, map[string]int{day0.Format(time.DateOnly): 7, day1.Format(time.DateOnly): 2}, s.Series.ByDay["DE"])
		assert.Equal(t, 1, s.Series.ByHourDate[ValueOther][day1.Format(time.DateOnly)][15])
		// with a filter, and for a nullable tag (clicks without the tag are left out)
		sq = q(Filters{"device": {"desktop"}})
		sq.Series = DimUTMSource
		s, err = Summarize(ctx, sq, 3)
		require.NoError(t, err)
		assert.Equal(t, []string{"news"}, s.Series.Values)
		assert.Equal(t, map[string]int{"news": 3}, s.Series.Totals)
		// source is computed (link vs qr)
		sq = q(nil)
		sq.Series = DimSource
		s, err = Summarize(ctx, sq, 3)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"link": 10, "qr": 2}, s.Series.Totals)
		// below level 3 there is no series
		s, err = Summarize(ctx, sq, 2)
		require.NoError(t, err)
		assert.Nil(t, s.Series)
		// a long range has no hours
		sq = q(nil)
		sq.From, sq.Series = day0.AddDate(0, 0, -20), DimCountry
		s, err = Summarize(ctx, sq, 3)
		require.NoError(t, err)
		assert.Nil(t, s.Series.ByHourDate)
		assert.NotEmpty(t, s.Series.ByDay)
	})
}

func TestExportFilters(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "campaign", "organization", "click_event", "visitor_secret"}, func() {
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A')", org)
		exec(t, `INSERT INTO shorturl (key, target, organization_id) VALUES ('k1', 'https://e.x', $1)`, org)
		day := time.Now().UTC().AddDate(0, 0, -1).Truncate(24 * time.Hour)
		tagged(t, 3, "k1", org, day.Add(time.Hour), "DE", "mobile", "x.com", "", "")
		tagged(t, 2, "k1", org, day.Add(time.Hour), "FR", "mobile", "x.com", "", "")
		q := SummaryQuery{Scope: Scope{OrgID: &org, Filters: Filters{"country": {"FR"}}}, From: day, To: day, Loc: time.UTC, HistoryDays: -1}
		var rows [][]any
		require.NoError(t, ExportTable(ctx, q, TableDaily, 3, func(r []any) error { rows = append(rows, r); return nil }))
		require.Len(t, rows, 1)
		assert.Equal(t, 2, rows[0][2], "clicks of FR only")
	})
}

func TestLiveClicks(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "campaign", "organization", "click_event"}, func() {
		ctx := context.Background()
		orgA, orgB := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A'), ($2, 'B')", orgA, orgB)
		exec(t, `INSERT INTO shorturl (key, target, organization_id) VALUES ('a1', 'https://e.x', $1), ('b1', 'https://e.x', $2)`, orgA, orgB)
		now := time.Date(2026, 12, 28, 12, 30, 20, 0, time.UTC)
		tagged(t, 2, "a1", orgA, now.Add(-5*time.Second), "DE", "mobile", "x.com", "", "") // the current minute
		tagged(t, 1, "a1", orgA, now.Add(-10*time.Minute), "FR", "desktop", "x.com", "", "")
		tagged(t, 1, "a1", orgA, now.Add(-59*time.Minute), "DE", "mobile", "x.com", "", "") // 11:31:20: the first minute
		tagged(t, 5, "a1", orgA, now.Add(-61*time.Minute), "DE", "mobile", "x.com", "", "") // before the window
		tagged(t, 3, "b1", orgB, now.Add(-time.Minute), "DE", "mobile", "x.com", "", "")    // another org
		clicks(t, 1, "a1", orgA, now.Add(-time.Minute), true, "bots.example", "")

		for _, tc := range []struct {
			name         string
			s            Scope
			total, bots  int
			first, last  int
			minutesTotal int
		}{
			{"org", Scope{OrgID: &orgA}, 4, 1, 1, 2, 4},
			{"filtered", Scope{OrgID: &orgA, Filters: Filters{"country": {"FR"}}}, 1, 0, 0, 0, 1},
			{"keys", Scope{OrgID: &orgA, Keys: []string{"b1"}}, 0, 0, 0, 0, 0},
			{"platform", Scope{}, 7, 1, 1, 2, 7},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l, err := LiveClicks(ctx, tc.s, now)
				require.NoError(t, err)
				require.Len(t, l.Minutes, LiveMinutes)
				assert.Equal(t, time.Date(2026, 12, 28, 11, 31, 0, 0, time.UTC), l.From)
				assert.Equal(t, tc.total, l.Total)
				assert.Equal(t, tc.bots, l.Bots)
				assert.Equal(t, tc.first, l.Minutes[0])
				assert.Equal(t, tc.last, l.Minutes[LiveMinutes-1])
				sum := 0
				for _, n := range l.Minutes {
					sum += n
				}
				assert.Equal(t, tc.minutesTotal, sum)
			})
		}
	})
}

func TestDecayCurve(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "campaign", "organization", "click_event"}, func() {
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A')", org)
		created := time.Now().UTC().AddDate(0, 0, -20).Truncate(time.Hour)
		exec(t, `INSERT INTO shorturl (key, target, organization_id, created_at) VALUES
			('n1', 'https://e.x', $1, $2), ('n2', 'https://e.x', $1, $3), ('old', 'https://e.x', $1, $4)`,
			org, created, created.AddDate(0, 0, 5), created.AddDate(0, 0, -200))
		// n1: 4 clicks 1 h after creation (age 0), 2 at age 3, 1 at age 10; n2: 1 at age 0 (its own creation + 2 h)
		// old: 2 clicks now-ish (age ~220, older than the window); 1 bot at age 0
		tagged(t, 4, "n1", org, created.Add(time.Hour), "DE", "mobile", "x.com", "", "")
		tagged(t, 2, "n1", org, created.Add(3*24*time.Hour+time.Hour), "DE", "mobile", "x.com", "", "")
		tagged(t, 1, "n1", org, created.Add(10*24*time.Hour), "FR", "desktop", "x.com", "", "")
		tagged(t, 1, "n2", org, created.AddDate(0, 0, 5).Add(2*time.Hour), "DE", "mobile", "x.com", "", "")
		tagged(t, 2, "old", org, created.Add(2*time.Hour), "DE", "mobile", "x.com", "", "")
		clicks(t, 1, "n1", org, created.Add(time.Hour), true, "bots.example", "")
		// a click logged a minute before its link was created counts as age 0
		tagged(t, 1, "n2", org, created.AddDate(0, 0, 5).Add(-time.Minute), "DE", "mobile", "x.com", "", "")

		from := created.AddDate(0, 0, -1)
		to := time.Now().UTC()
		q := func(s Scope) SummaryQuery {
			return SummaryQuery{Scope: s, From: from, To: to, Loc: time.UTC, HistoryDays: -1}
		}
		d, err := DecayCurve(ctx, q(Scope{OrgID: &org}), 30, false)
		require.NoError(t, err)
		assert.Equal(t, 30, d.MaxAge)
		require.Len(t, d.ByAge, 31)
		assert.Equal(t, 6, d.ByAge[0])
		assert.Equal(t, 2, d.ByAge[3])
		assert.Equal(t, 1, d.ByAge[10])
		assert.Equal(t, 2, d.Older)
		assert.Equal(t, 11, d.Total)
		assert.Equal(t, 3, d.Links)
		assert.Equal(t, 2, d.Young, "n1 and n2 are under 30 days old; old isn't")
		assert.False(t, d.SinceCreation)

		// since creation: only links created inside the range (from the day before n1), each from day 0 —
		// old (created 200 days ago) and its late clicks drop out
		d, err = DecayCurve(ctx, q(Scope{OrgID: &org}), 30, true)
		require.NoError(t, err)
		assert.True(t, d.SinceCreation)
		assert.Equal(t, 9, d.Total)
		assert.Equal(t, 2, d.Links)
		assert.Equal(t, 0, d.Older)
		assert.Equal(t, 6, d.ByAge[0])

		// one link, and a filter
		d, err = DecayCurve(ctx, q(Scope{OrgID: &org, Keys: []string{"n1"}}), 0, false)
		require.NoError(t, err)
		assert.Equal(t, DefaultDecayDays, d.MaxAge)
		assert.Equal(t, 4, d.ByAge[0])
		assert.Equal(t, 7, d.Total)
		d, err = DecayCurve(ctx, q(Scope{OrgID: &org, Filters: Filters{"country": {"FR"}}}), 30, false)
		require.NoError(t, err)
		assert.Equal(t, 1, d.Total)
		assert.Equal(t, 1, d.ByAge[10])

		// nothing in range
		d, err = DecayCurve(ctx, q(Scope{OrgID: &org, Keys: []string{"none"}}), 30, false)
		require.NoError(t, err)
		assert.Equal(t, 0, d.Total)
		assert.Len(t, d.ByAge, 31)
	})
}
