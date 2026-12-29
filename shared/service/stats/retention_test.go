package stats

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/blocked"
	testdb "github.com/lnk.by/shared/test/db"
)

// TestRetention: a month past the longest finite plan history (+ grace) is folded into archived_clicks (its
// bots into archived_bot_clicks too, so totals and total limits keep counting humans only) and dropped; an unlimited plan's clicks are archived first, and without an archive the month is kept.
func TestRetention(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "organization", "click_event", "exit_event", "click_archive", "blocked_event"}, func() {
		ctx := context.Background()
		free, unlimited := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		exec(t, `INSERT INTO organization (id, name, plan, status) VALUES ($1, 'Free', 0, 'active'), ($2, 'Enterprise', 3, 'active')`, free, unlimited)
		exec(t, `INSERT INTO shorturl (key, target, organization_id, archived_clicks, total_limit) VALUES
			('f', 'https://e.x', $1, 4, 100), ('u', 'https://e.x', $2, 0, DEFAULT)`, free, unlimited)

		// with 30 days of history + 30 of grace, a month that ended 3 months ago has expired; partitions are
		// created relative to the real clock, so "now" is today
		now := time.Now().UTC()
		month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		old := month.AddDate(0, -4, 9).Add(8 * time.Hour)
		recent := now.AddDate(0, 0, -5)
		oldName := "click_event_y" + old.Format("2006m01")
		require.NoError(t, EnsurePartition(ctx, old))
		oldExits := "exit_event_y" + old.Format("2006m01")
		defer exec(t, "DROP TABLE IF EXISTS "+oldName+", "+oldExits)
		clicks(t, 2, "f", free, old, false, "x.com", "")
		clicks(t, 1, "f", free, old, true, "x.com", "") // a bot: never a human click, before or after the drop
		clicks(t, 3, "u", unlimited, old, false, "x.com", "flyer")
		clicks(t, 1, "f", free, recent, false, "x.com", "")
		// flows (docs/FLOWS.md): the month's exit rows go with it, archived in the same file
		page := uuid.Must(uuid.NewV4())
		exitRow(t, 2, old.Add(time.Hour), unlimited, SourcePage, page, ExitURL, "tel:+1", "Call")
		exitRow(t, 1, old.Add(time.Hour), free, SourcePage, uuid.Must(uuid.NewV4()), ExitURL, "tel:+2", "")
		exitRow(t, 1, recent, unlimited, SourcePage, page, ExitURL, "tel:+1", "Call")

		// the job also purges the flagged-attempt events past their window (docs/FRAUD_EVENTS.md)
		exec(t, `INSERT INTO blocked_event (ts, kind) VALUES ($1, 'target'), ($2, 'target')`,
			now.AddDate(0, 0, -blocked.EventRetentionDays-1), recent)

		// no archive: the June month holds an unlimited plan's clicks, so it is kept
		rep, err := RunRetention(ctx, RetentionConfig{AheadMonths: 2}, now)
		require.NoError(t, err)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM blocked_event"))
		assert.Equal(t, []string{old.Format("2006-01")}, rep.Kept)
		assert.Equal(t, 6, testdb.ScanInt(t, "SELECT count(*) FROM "+oldName))
		fKeys := Scope{Keys: []string{"f"}}
		before, err := Counts(ctx, fKeys)
		require.NoError(t, err)
		assert.Equal(t, 7, before["f"].Total) // 4 archived + 2 + 1 humans; the bot isn't counted
		assert.Equal(t, 7, before["f"].Limits.Total.Used)

		dir := t.TempDir()
		store := audit.NewFileStore(dir)
		rep, err = RunRetention(ctx, RetentionConfig{Store: store, AheadMonths: 2}, now)
		require.NoError(t, err)
		assert.Equal(t, []string{old.Format("2006-01")}, rep.Dropped)
		assert.Empty(t, rep.Kept)
		assert.Equal(t, 1, rep.Files)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM pg_class WHERE relname = $1", oldName))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM pg_class WHERE relname = $1", oldExits))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM exit_event"), "the recent exit is kept")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event"), "the recent click is kept")
		// lifetime totals keep counting the dropped clicks
		assert.Equal(t, 7, testdb.ScanInt(t, "SELECT archived_clicks FROM shorturl WHERE key = 'f'"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT archived_bot_clicks FROM shorturl WHERE key = 'f'"))
		assert.Equal(t, 3, testdb.ScanInt(t, "SELECT archived_clicks FROM shorturl WHERE key = 'u'"))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT archived_bot_clicks FROM shorturl WHERE key = 'u'"))
		s, err := Retrieve(ctx, "f", time.Time{})
		require.NoError(t, err)
		assert.Equal(t, 7, s.Total)
		// dropping the month changes neither the lifetime total nor the total limit's use: the bot stays out
		after, err := Counts(ctx, fKeys)
		require.NoError(t, err)
		assert.Equal(t, before, after)
		// the unlimited plan's clicks are in the archive, recorded and verified
		assert.Equal(t, 3, testdb.ScanInt(t, "SELECT clicks FROM click_archive WHERE org_id = $1 AND month = $2::date", unlimited, month.AddDate(0, -4, 0).Format(time.DateOnly)))
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT exits FROM click_archive WHERE org_id = $1", unlimited))
		f, err := os.Open(filepath.Join(dir, ArchiveKey(old, unlimited)))
		require.NoError(t, err)
		defer func() { _ = f.Close() }()
		gz, err := gzip.NewReader(f)
		require.NoError(t, err)
		sc := bufio.NewScanner(gz)
		var lines []ArchivedClick
		for sc.Scan() {
			var c ArchivedClick
			require.NoError(t, json.Unmarshal(sc.Bytes(), &c))
			lines = append(lines, c)
		}
		require.Len(t, lines, 5)
		for _, l := range lines[3:] {
			require.NotNil(t, l.Exit, "the exit rows follow the clicks")
			assert.Empty(t, l.Key)
			assert.Equal(t, ArchivedExit{SrcKind: SourcePage, SrcID: page, ExitKind: ExitURL, ExitID: "tel:+1", Label: ptr("Call")}, *l.Exit)
		}
		assert.Equal(t, "u", lines[0].Key)
		assert.Nil(t, lines[0].Exit)
		assert.True(t, old.Equal(lines[0].TS))
		require.NotNil(t, lines[0].QR)
		assert.Equal(t, "flyer", *lines[0].QR)
		// partitions are kept two months ahead
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM pg_class WHERE relname = $1",
			"click_event_y"+month.AddDate(0, 2, 0).Format("2006m01")))

		// a second run has nothing left to do
		rep, err = RunRetention(ctx, RetentionConfig{Store: store, AheadMonths: 2}, now)
		require.NoError(t, err)
		assert.Empty(t, rep.Dropped)
	})
}
