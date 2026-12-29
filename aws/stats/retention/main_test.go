package main

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

// One invocation creates the partitions ahead and wipes visitor secrets whose period ended.
func TestRetention(t *testing.T) {
	testdb.WithTables(t, []string{"visitor_secret"}, func() {
		t.Setenv("CLICK_ARCHIVE", "")
		require.Equal(t, 1, testdb.ScanInt(t, `WITH ins AS (INSERT INTO visitor_secret (id, org_id, period, starts_at, ends_at, secret)
			VALUES (gen_random_uuid(), NULL, 'day', now() - interval '3 days', now() - interval '2 days', '\x00aa') RETURNING 1)
			SELECT count(*) FROM ins`))

		_, err := retention(context.Background())
		require.NoError(t, err)

		now := time.Now().UTC() // from the 1st: AddDate on Dec 29-31 skips February
		ahead := time.Date(now.Year(), now.Month()+2, 1, 0, 0, 0, 0, time.UTC)
		part := fmt.Sprintf("click_event_y%04dm%02d", ahead.Year(), ahead.Month())
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM pg_class WHERE relname = $1", part), "two months ahead")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM visitor_secret WHERE secret IS NOT NULL"), "expired secret wiped")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM visitor_secret"), "the row stays for its bounds")
	})

	t.Run("a bad CLICK_ARCHIVE fails the invocation", func(t *testing.T) {
		t.Setenv("CLICK_ARCHIVE", "ftp://nowhere/")
		_, err := retention(context.Background())
		assert.Error(t, err)
	})
}
