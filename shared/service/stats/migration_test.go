package stats

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
)

// TestMigration0058: archived_bot_clicks is added at 0 to the links that exist (their archived months stay
// counted as human), archived_clicks is untouched, and running the migration again changes nothing. It runs
// on a shorturl from before the migration in a scratch schema, so the shared test schema is left alone.
func TestMigration0058(t *testing.T) {
	ctx := context.Background()
	sql, err := os.ReadFile("../../db/migrations/0058_archived_bot_clicks.sql")
	require.NoError(t, err)
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	run := func(q string) {
		t.Helper()
		_, err := conn.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	scan := func(q string) int {
		t.Helper()
		var n int
		require.NoError(t, conn.QueryRow(ctx, q).Scan(&n), q)
		return n
	}
	run("DROP SCHEMA IF EXISTS m0058 CASCADE; CREATE SCHEMA m0058")
	defer func() {
		_, _ = conn.Exec(ctx, "RESET search_path; DROP SCHEMA IF EXISTS m0058 CASCADE")
	}()
	run("SET search_path TO m0058")
	run(`CREATE TABLE shorturl (key VARCHAR(16) PRIMARY KEY, archived_clicks BIGINT NOT NULL DEFAULT 0);
		INSERT INTO shorturl (key, archived_clicks) VALUES ('m', 9)`)
	for range 2 {
		run(string(sql))
		assert.Equal(t, 9, scan("SELECT archived_clicks FROM shorturl WHERE key = 'm'"))
		assert.Equal(t, 0, scan("SELECT archived_bot_clicks FROM shorturl WHERE key = 'm'"))
	}
	assert.Equal(t, 1, scan(`SELECT count(*) FROM information_schema.columns WHERE table_schema = 'm0058'
		AND table_name = 'shorturl' AND column_name = 'archived_bot_clicks' AND data_type = 'bigint' AND is_nullable = 'NO'`))
}
