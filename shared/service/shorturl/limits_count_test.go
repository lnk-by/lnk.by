package shorturl

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/test/db"
)

// limitTestLink creates a link from body and returns its key with helpers to record clicks and read what
// the redirect lookup (RetrieveValidSQL) sees.
type limitTestLink struct {
	t   *testing.T
	key string
}

func newLimitTestLink(t *testing.T, body string) *limitTestLink {
	t.Helper()
	url, err := CreateShortURL(context.Background(), []byte(body), nil, nil)
	require.NoError(t, err)
	return &limitTestLink{t: t, key: url.Key}
}

func (l *limitTestLink) exec(sql string, args ...any) {
	l.t.Helper()
	conn, err := sdb.Get(context.Background())
	require.NoError(l.t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), sql, args...)
	require.NoError(l.t, err)
}

func (l *limitTestLink) clicks(n int, bot bool) {
	l.t.Helper()
	for i := 0; i < n; i++ {
		l.exec(`INSERT INTO click_event (ts, key, bot, country, referrer, device, os, browser)
			VALUES (now(), $1, $2, 'UNKNOWN', '(direct)', 'desktop', 'other', 'other')`, l.key, bot)
	}
}

func (l *limitTestLink) archive(humans, bots int) {
	l.t.Helper()
	l.exec("UPDATE shorturl SET archived_clicks = $2, archived_bot_clicks = $3 WHERE key = $1", l.key, humans+bots, bots)
}

func (l *limitTestLink) lookup() *ShortURL {
	l.t.Helper()
	got, err := service.RetrieveValue(context.Background(), RetrieveValidSQL, l.key)
	require.NoError(l.t, err)
	return got
}

// TestTotalLimitArchivedBoundary: the total's count stops at the cap left after the archived months'
// human clicks, at, one below and above the limit, with bots (live and archived) never counted.
func TestTotalLimitArchivedBoundary(t *testing.T) {
	cases := []struct {
		name                         string
		archivedHumans, archivedBots int
		humans, bots                 int
		left                         int  // exact; ignored when overArchived
		overArchived                 bool // archived alone past the limit: anything ≤ 0
		usedUp                       []string
		exceeded                     bool
	}{
		{name: "archived one below, no live clicks", archivedHumans: 4, archivedBots: 3, left: 1, usedUp: []string{LimitTotal}},
		{name: "archived one below, one live click", archivedHumans: 4, archivedBots: 3, humans: 1, left: 0, exceeded: true},
		{name: "archived exactly at the limit", archivedHumans: 5, archivedBots: 3, left: 0, exceeded: true},
		{name: "archived at the limit, live clicks not counted", archivedHumans: 5, humans: 3, bots: 2, left: 0, exceeded: true},
		{name: "archived above the limit", archivedHumans: 7, humans: 2, overArchived: true, exceeded: true},
		{name: "bots under the cap use up nothing", archivedHumans: 2, archivedBots: 9, humans: 2, bots: 10, left: 1, usedUp: []string{LimitTotal}},
		{name: "live clicks past the limit stop at it", humans: 8, bots: 2, left: 0, exceeded: true},
		{name: "two left", archivedHumans: 1, humans: 2, bots: 4, left: 2},
	}
	db.WithTables(t, statsTables, func() {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				l := newLimitTestLink(t, `{"target":"http://example.com","totalLimit":5}`)
				l.archive(c.archivedHumans, c.archivedBots)
				l.clicks(c.bots, true)
				l.clicks(c.humans, false)
				got := l.lookup()
				if c.overArchived {
					assert.LessOrEqual(t, got.TotalLimit, 0)
				} else {
					assert.Equal(t, c.left, got.TotalLimit)
				}
				assert.Equal(t, []int{math.MaxInt32, math.MaxInt32}, []int{got.DailyLimit, got.HourlyLimit}, "unset limits stay unlimited")
				assert.Equal(t, c.usedUp, LimitsUsedUp(got), "the click that uses the total up is reported")
				period, retry := LimitExceeded(got, time.Now())
				if c.exceeded {
					assert.Equal(t, LimitTotal, period)
					assert.True(t, retry.IsZero(), "a lifetime total never resets")
				} else {
					assert.Empty(t, period)
				}
			})
		}
	})
}

// TestHourlyLimitStopsAtLimit: an hourly cap alone counts this hour's human clicks up to the cap; bots
// don't count, the click that uses it up is reported, and clicks past it keep reading 0 left.
func TestHourlyLimitStopsAtLimit(t *testing.T) {
	db.WithTables(t, statsTables, func() {
		l := newLimitTestLink(t, `{"target":"http://example.com","hourlyLimit":3}`)
		l.clicks(10, true)
		l.clicks(2, false)
		got := l.lookup()
		assert.Equal(t, []int{math.MaxInt32, math.MaxInt32, 1}, []int{got.TotalLimit, got.DailyLimit, got.HourlyLimit})
		assert.Equal(t, []string{LimitHour}, LimitsUsedUp(got))
		period, _ := LimitExceeded(got, time.Now())
		assert.Empty(t, period, "one left: the click still goes through")

		l.clicks(1, false)
		got = l.lookup()
		assert.Equal(t, 0, got.HourlyLimit)
		assert.Empty(t, LimitsUsedUp(got), "already used up: not reported again")
		now := time.Now()
		period, retry := LimitExceeded(got, now)
		assert.Equal(t, LimitHour, period)
		assert.Equal(t, now.UTC().Truncate(time.Hour).Add(time.Hour), retry, "retry at the next hour")

		l.clicks(5, false) // clicks that got through concurrently
		assert.Equal(t, 0, l.lookup().HourlyLimit, "counting stops at the limit: never negative")
	})
}

// TestZeroLimitMeansNone: a limit of 0 sent by the client means no limit, so the lookup counts nothing for
// it however many clicks there are. A 0 stored directly (never written by the API) reads as used up.
func TestZeroLimitMeansNone(t *testing.T) {
	db.WithTables(t, statsTables, func() {
		l := newLimitTestLink(t, `{"target":"http://example.com","totalLimit":0,"dailyLimit":0,"hourlyLimit":0}`)
		l.clicks(4, false)
		got := l.lookup()
		assert.Equal(t, []int{math.MaxInt32, math.MaxInt32, math.MaxInt32}, []int{got.TotalLimit, got.DailyLimit, got.HourlyLimit})
		assert.Empty(t, LimitsUsedUp(got))

		l.exec("UPDATE shorturl SET hourly_limit = 0, total_limit = 0 WHERE key = $1", l.key)
		got = l.lookup()
		assert.Equal(t, []int{0, math.MaxInt32, 0}, []int{got.TotalLimit, got.DailyLimit, got.HourlyLimit})
		period, _ := LimitExceeded(got, time.Now())
		assert.Equal(t, LimitTotal, period)
	})
}
