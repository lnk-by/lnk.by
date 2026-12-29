package blocked

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
)

// TestMigration0061: fraud_daily's history becomes one blocked_event per non-zero day (ts = 00:00 UTC, n = the
// day's count), fraud_daily is dropped, and running the migration again changes nothing. It runs on the tables
// from before the migration (fraud_daily created by its own 0027) in a scratch schema, so the shared test
// schema is left alone.
func TestMigration0061(t *testing.T) {
	ctx := context.Background()
	create, err := os.ReadFile("../../db/migrations/0027_fraud_daily.sql")
	require.NoError(t, err)
	migrate, err := os.ReadFile("../../db/migrations/0061_blocked_events.sql")
	require.NoError(t, err)
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	run := func(q string) {
		t.Helper()
		_, err := conn.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	run("DROP SCHEMA IF EXISTS m0061 CASCADE; CREATE SCHEMA m0061")
	defer func() {
		_, _ = conn.Exec(ctx, "RESET search_path; DROP SCHEMA IF EXISTS m0061 CASCADE")
	}()
	run("SET search_path TO m0061")
	run(`CREATE TABLE organization (id UUID PRIMARY KEY);
		CREATE TABLE customer (id UUID PRIMARY KEY);
		CREATE TABLE blocked_attempt (id UUID PRIMARY KEY)`)
	run(string(create))
	run(`INSERT INTO fraud_daily (yr, mon, d01, d15, d31) VALUES (2026, 1, 3, 0, 7);
		INSERT INTO fraud_daily (yr, mon, d28) VALUES (2026, 2, 1)`)

	type day struct {
		Date     string
		N        int
		Kind     string
		Detector string
	}
	for range 2 {
		run(string(migrate))
		rows, err := conn.Query(ctx, `SELECT to_char(ts AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI'), n, kind, detector
			FROM blocked_event ORDER BY ts`)
		require.NoError(t, err)
		var got []day
		for rows.Next() {
			var d day
			require.NoError(t, rows.Scan(&d.Date, &d.N, &d.Kind, &d.Detector))
			got = append(got, d)
		}
		require.NoError(t, rows.Err())
		assert.Equal(t, []day{
			{"2026-01-01 00:00", 3, "target", ""},
			{"2026-01-31 00:00", 7, "target", ""},
			{"2026-02-28 00:00", 1, "target", ""},
		}, got)
		var exists bool
		require.NoError(t, conn.QueryRow(ctx, "SELECT to_regclass('m0061.fraud_daily') IS NOT NULL").Scan(&exists))
		assert.False(t, exists, "fraud_daily is dropped")
	}
}
