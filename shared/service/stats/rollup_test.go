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

var rollupTables = []string{"shorturl", "organization", "campaign", "click_event", "click_hourly", "click_rollup_state"}

// TestRollUp: the hourly rollup gives the same counts as raw rows, in any whole-hour zone; it is really read
// (counts survive the raw rows of rolled-up hours, except in a half-hour zone, which reads raw rows); late
// clicks are picked up by the next run; links take their rolled-up hours along when deleted or moved.
func TestRollUp(t *testing.T) {
	testdb.WithTables(t, rollupTables, func() {
		ctx := context.Background()
		org, other := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		exec(t, `INSERT INTO organization (id, name, plan, status) VALUES ($1, 'A', 3, 'active'), ($2, 'B', 3, 'active')`, org, other)
		exec(t, `INSERT INTO shorturl (key, target, organization_id, archived_clicks) VALUES
			('ra', 'https://e.x', $1, 10), ('rb', 'https://e.x', $1, 0), ('rc', 'https://e.x', $2, 0)`, org, other)

		now := time.Now().UTC()
		hour := now.Truncate(time.Hour)
		at := []time.Time{hour.Add(-50 * time.Hour).Add(10 * time.Minute), hour.Add(-30 * time.Hour).Add(59 * time.Minute),
			hour.Add(-5 * time.Hour), hour.Add(5 * time.Minute)} // the last one is in the hour in progress
		for _, ts := range at {
			require.NoError(t, EnsurePartition(ctx, ts))
		}
		clicks(t, 3, "ra", org, at[0], false, "x.com", "")
		clicks(t, 1, "ra", org, at[0], true, "", "")
		clicks(t, 2, "rb", org, at[1], false, "x.com", "")
		clicks(t, 4, "ra", org, at[2], false, "x.com", "")
		clicks(t, 1, "rb", org, at[3], false, "x.com", "")
		clicks(t, 7, "rc", other, at[2], false, "x.com", "")

		from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -4)
		to := from.AddDate(0, 0, 5)
		summary := func(tz string) *Summary {
			t.Helper()
			loc, err := time.LoadLocation(tz)
			require.NoError(t, err)
			s, err := Summarize(ctx, SummaryQuery{Scope: Scope{OrgID: &org}, From: from.In(loc), To: to.In(loc), Loc: loc, HistoryDays: -1}, 3)
			require.NoError(t, err)
			return s
		}
		zones := []string{"UTC", "Asia/Jerusalem", "America/New_York", "Asia/Kolkata"}
		raw := map[string]*Summary{}
		for _, z := range zones {
			raw[z] = summary(z)
		}
		require.Equal(t, 10, raw["UTC"].Total)
		require.Equal(t, 1, raw["UTC"].Bots)
		rawTotals, err := Totals(ctx, Scope{OrgID: &org})
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"ra": 18, "rb": 3}, rawTotals)

		// roll up: the hour in progress and the one before stay out
		through, err := RollUp(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, hour.Add(-RollupLag), through)
		assert.Equal(t, 4, testdb.ScanInt(t, "SELECT count(*) FROM click_hourly"), "ra×2 hours, rb, rc")
		assert.Equal(t, 3, testdb.ScanInt(t, "SELECT clicks FROM click_hourly WHERE key = 'ra' AND hour = $1", at[0].Truncate(time.Hour)))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT bots FROM click_hourly WHERE key = 'ra' AND hour = $1", at[0].Truncate(time.Hour)))
		for _, z := range zones {
			s := summary(z)
			assert.Equal(t, raw[z].Total, s.Total, z)
			assert.Equal(t, raw[z].Bots, s.Bots, z)
			assert.Equal(t, raw[z].ByHourDate, s.ByHourDate, z)
			assert.Equal(t, raw[z].ByDay, s.ByDay, z)
			assert.Equal(t, raw[z].Links, s.Links, z)
			assert.Equal(t, raw[z].Campaigns, s.Campaigns, z)
		}
		totals, err := Totals(ctx, Scope{OrgID: &org})
		require.NoError(t, err)
		assert.Equal(t, rawTotals, totals)

		// a click recorded late, for an hour already rolled up (within RollupRecheck), counts after the next run
		clicks(t, 1, "rb", org, through.Add(-3*time.Hour), false, "", "")
		assert.Equal(t, 10, summary("UTC").Total, "not yet")
		_, err = RollUp(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 11, summary("UTC").Total)
		_, err = RollUp(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 11, summary("UTC").Total, "a rerun doesn't count twice")

		// the counts come from the rollup: without the raw rows of hours rolled up for good (older than the
		// recheck window) they stay, while the breakdowns, read from raw rows, lose them; a half-hour zone can't
		// use UTC hours and reads raw rows only
		exec(t, "DELETE FROM click_event WHERE ts < $1", through.Add(-RollupRecheck))
		s := summary("Asia/Jerusalem")
		assert.Equal(t, 11, s.Total)
		assert.Equal(t, 5, s.Dims[DimReferrer]["x.com"], "breakdowns read raw rows")
		assert.Equal(t, 6, summary("Asia/Kolkata").Total, "half-hour zone: raw rows only")
		totals, err = Totals(ctx, Scope{OrgID: &org})
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"ra": 18, "rb": 4}, totals)
		narrowed, err := Totals(ctx, Scope{OrgID: &org, Keys: []string{"rb"}})
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"rb": 4}, narrowed)

		// a link moving to another organization takes its rolled-up hours along; a deleted one takes them away
		exec(t, "UPDATE shorturl SET organization_id = $1 WHERE key = 'rb'", other)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM click_hourly WHERE key = 'rb' AND org_id = $1", org))
		assert.Equal(t, 7, summary("UTC").Total, "only ra's rolled-up 3+4 are left in the organization")
		exec(t, "DELETE FROM shorturl WHERE key = 'ra'")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM click_hourly WHERE key = 'ra'"))
		assert.Equal(t, 0, summary("UTC").Total)
	})
}
