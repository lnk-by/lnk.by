package stats

import (
	"context"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
)

// Counts: every link of the scope with its human clicks lifetime / today / this hour (UTC, the click-limit
// windows) and the use of its set limits, the same counts; bots never count, other orgs' links never appear.
func TestCounts(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "campaign", "organization", "click_event"}, func() {
		ctx := context.Background()
		org, other := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A'), ($2, 'B')", org, other)
		exec(t, `INSERT INTO shorturl (key, target, organization_id, total_limit, daily_limit, archived_clicks, archived_bot_clicks)
			VALUES ('lim', 'https://e.x', $1, 20, 5, 10, 3)`, org)
		exec(t, `INSERT INTO shorturl (key, target, organization_id) VALUES ('free', 'https://e.x', $1), ('theirs', 'https://e.x', $2)`, org, other)

		// the database's clock decides the windows, as for the redirect
		conn, err := db.Get(ctx)
		require.NoError(t, err)
		var now time.Time
		require.NoError(t, conn.QueryRow(ctx, "SELECT now()").Scan(&now))
		conn.Release()
		now = now.UTC()
		hourStart := now.Truncate(time.Hour)
		dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		earlier, yesterday := hourStart.Add(-time.Second), dayStart.Add(-time.Second)
		for _, ts := range []time.Time{now, earlier, yesterday} {
			ensureMonth(t, ts)
		}
		clicks(t, 2, "lim", org, now, false, "", "")
		clicks(t, 4, "lim", org, now, true, "", "") // bots: in no count, against no limit
		clicks(t, 1, "lim", org, earlier, false, "", "")
		clicks(t, 1, "lim", org, yesterday, false, "", "")
		clicks(t, 1, "theirs", other, now, false, "", "")
		today := 2
		if !earlier.Before(dayStart) { // the hour before this one is still today (not at 00:xx UTC)
			today++
		}

		got, err := Counts(ctx, Scope{OrgID: &org})
		require.NoError(t, err)
		total := 10 - 3 + 2 + 1 + 1 // archived humans + kept humans
		assert.Equal(t, map[string]LinkCounts{
			"lim": {Total: total, Today: today, Hour: 2, Limits: LimitUsage{
				Total: &LimitUse{Used: total, Limit: 20},
				Day:   &LimitUse{Used: today, Limit: 5},
			}},
			"free": {},
		}, got)
		assert.False(t, got["free"].Limits.Any())

		// narrowed by keys; the platform (no org) sees every link
		got, err = Counts(ctx, Scope{OrgID: &org, Keys: []string{"free"}})
		require.NoError(t, err)
		assert.Equal(t, map[string]LinkCounts{"free": {}}, got)
		got, err = Counts(ctx, Scope{})
		require.NoError(t, err)
		assert.Len(t, got, 3)
		assert.Equal(t, LinkCounts{Total: 1, Today: 1, Hour: 1}, got["theirs"])
	})
}
