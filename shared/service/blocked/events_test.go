package blocked

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

var eventTables = []string{"blocked_event", "blocked_attempt"}

func addEvent(t *testing.T, ts time.Time, kind, detector string, n int) {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, "INSERT INTO blocked_event (ts, kind, detector, n) VALUES ($1, $2, $3, $4)", ts, kind, detector, n)
	require.NoError(t, err)
}

func countEvents(t *testing.T, where string, args ...any) int {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var n int
	require.NoError(t, conn.QueryRow(ctx, "SELECT COALESCE(sum(n), 0) FROM blocked_event WHERE "+where, args...).Scan(&n))
	return n
}

// Every flagged attempt is one event tied to its dedup row, though the dedup log keeps one row per value; an
// overridden ('allowed') value adds none.
func TestRecordAddsOneEventPerAttempt(t *testing.T) {
	testdb.WithTables(t, eventTables, func() {
		ctx := context.Background()
		require.NoError(t, Record(ctx, KindTarget, "https://g00gle.com/x", "lookalike of google.com", "heuristic", nil, nil))
		require.NoError(t, Record(ctx, KindTarget, "https://G00GLE.com/x ", "lookalike of google.com", "heuristic", nil, nil))
		require.NoError(t, Record(ctx, KindShortcode, "cnn", "reserved by a brand", "reservation", nil, nil))

		attempts, err := List(ctx, "")
		require.NoError(t, err)
		require.Len(t, attempts, 2)
		var target *Attempt
		for _, a := range attempts {
			if a.Kind == KindTarget {
				target = a
			}
		}
		require.NotNil(t, target)
		assert.Equal(t, 2, target.Attempts)
		assert.Equal(t, 2, countEvents(t, "attempt_id = $1 AND kind = 'target' AND detector = 'heuristic' AND reason = 'lookalike of google.com'", target.ID))
		assert.Equal(t, 1, countEvents(t, "kind = 'shortcode' AND detector = 'reservation'"))

		conn, err := db.Get(ctx) // a superadmin override (SetStatus needs a reviewer account)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "UPDATE blocked_attempt SET status = 'allowed' WHERE id = $1", target.ID)
		conn.Release()
		require.NoError(t, err)
		require.NoError(t, Record(ctx, KindTarget, "https://g00gle.com/x", "lookalike of google.com", "heuristic", nil, nil))
		assert.Equal(t, 2, countEvents(t, "attempt_id = $1", target.ID), "an allowed value adds no event")
	})
}

// Days are the viewer's: an event at 00:30 in Tokyo is that Tokyo day but the previous UTC day. The window is
// zero-filled, oldest first, ending today.
func TestTrendTimeZone(t *testing.T) {
	testdb.WithTables(t, eventTables, func() {
		ctx := context.Background()
		tokyo, err := time.LoadLocation("Asia/Tokyo") // UTC+9, no DST
		require.NoError(t, err)
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, tokyo)
		addEvent(t, time.Date(2026, 6, 14, 15, 30, 0, 0, time.UTC), KindTarget, "heuristic", 1) // Tokyo 06-15 00:30
		addEvent(t, time.Date(2026, 6, 14, 14, 30, 0, 0, time.UTC), KindTarget, "heuristic", 1) // Tokyo 06-14 23:30
		addEvent(t, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), KindTarget, "", 5)             // before the window

		series, err := trendAt(ctx, now, 3, tokyo, "")
		require.NoError(t, err)
		assert.Equal(t, []DayCount{{Date: "2026-06-13"}, {Date: "2026-06-14", Count: 1}, {Date: "2026-06-15", Count: 1}}, series)

		series, err = trendAt(ctx, now, 3, time.UTC, "")
		require.NoError(t, err)
		assert.Equal(t, []DayCount{{Date: "2026-06-13"}, {Date: "2026-06-14", Count: 2}, {Date: "2026-06-15"}}, series)

		_, err = trendAt(ctx, now, 3, time.UTC, "org")
		assert.ErrorIs(t, err, service.ErrValidation)
	})
}

// A breakdown splits each day's count per detector (or kind); backfilled rows count n each.
func TestTrendBreakdown(t *testing.T) {
	testdb.WithTables(t, eventTables, func() {
		ctx := context.Background()
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		addEvent(t, now.Add(-time.Hour), KindTarget, "heuristic", 1)
		addEvent(t, now.Add(-2*time.Hour), KindTarget, "heuristic", 1)
		addEvent(t, now.Add(-3*time.Hour), KindTarget, "webrisk", 1)
		addEvent(t, now.Add(-4*time.Hour), KindShortcode, "reservation", 1)
		addEvent(t, now.AddDate(0, 0, -1).Truncate(24*time.Hour), KindTarget, "", 4)

		series, err := trendAt(ctx, now, 2, time.UTC, ByDetector)
		require.NoError(t, err)
		assert.Equal(t, []DayCount{
			{Date: "2026-06-14", Count: 4, By: map[string]int{"": 4}},
			{Date: "2026-06-15", Count: 4, By: map[string]int{"heuristic": 2, "webrisk": 1, "reservation": 1}},
		}, series)

		series, err = trendAt(ctx, now, 2, time.UTC, ByKind)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"target": 3, "shortcode": 1}, series[1].By)
	})
}

// The click job's purge deletes the events past EventRetentionDays and keeps the rest.
func TestPurgeEvents(t *testing.T) {
	testdb.WithTables(t, eventTables, func() {
		ctx := context.Background()
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		addEvent(t, now.AddDate(0, 0, -EventRetentionDays-1), KindTarget, "heuristic", 3)
		addEvent(t, now.AddDate(0, 0, -EventRetentionDays+1), KindTarget, "heuristic", 2)

		n, err := PurgeEvents(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)
		assert.Equal(t, 2, countEvents(t, "true"))
	})
}
