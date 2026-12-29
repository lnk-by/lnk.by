package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
)

// TestMigration0062: on a database with the drift a migrated database has (no updated_at triggers on
// organization and landingpage; the legacy plans table, entitlement.max_organizations and the
// valid_statuses type still there), the migration adds working triggers and drops the leftovers, and a
// second run changes nothing and does not fail. It runs in a scratch schema, so the shared test schema is
// left alone.
func TestMigration0062(t *testing.T) {
	ctx := context.Background()
	sql, err := os.ReadFile("migrations/0062_schema_drift_cleanup.sql")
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
	run("DROP SCHEMA IF EXISTS m0062 CASCADE; CREATE SCHEMA m0062")
	defer func() {
		_, _ = conn.Exec(ctx, "RESET search_path; DROP SCHEMA IF EXISTS m0062 CASCADE")
	}()
	run("SET search_path TO m0062")
	run(`CREATE FUNCTION set_updated_at() RETURNS TRIGGER AS $$
		BEGIN NEW.updated_at = now(); RETURN NEW; END; $$ LANGUAGE plpgsql`)
	run(`CREATE TABLE organization (id INT PRIMARY KEY, name TEXT, updated_at TIMESTAMPTZ NOT NULL DEFAULT now());
		CREATE TABLE landingpage (id INT PRIMARY KEY, title TEXT, updated_at TIMESTAMPTZ NOT NULL DEFAULT now());
		CREATE TABLE entitlement (id TEXT PRIMARY KEY, max_owned_organizations INT, max_organizations INT);
		CREATE TABLE plans (plan INT PRIMARY KEY, name TEXT);
		CREATE TYPE valid_statuses AS ENUM ('active', 'cancelled', 'deleted');
		INSERT INTO organization VALUES (1, 'o', '2000-01-01');
		INSERT INTO landingpage VALUES (1, 'p', '2000-01-01');
		INSERT INTO entitlement VALUES ('e', 3, 7);
		INSERT INTO plans VALUES (0, 'free')`)

	for i := range 2 {
		run(string(sql))
		for _, table := range []string{"organization", "landingpage"} {
			assert.Equal(t, 1, scan(`SELECT count(*) FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
				JOIN pg_namespace n ON n.oid = c.relnamespace JOIN pg_proc p ON p.oid = tg.tgfoid
				WHERE n.nspname = 'm0062' AND c.relname = '`+table+`'
				AND tg.tgname = 'set_updated_at_`+table+`_trigger' AND p.proname = 'set_updated_at'`), "run %d: %s", i+1, table)
		}
		assert.Equal(t, 0, scan(`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'm0062' AND table_name = 'plans'`))
		assert.Equal(t, 0, scan(`SELECT count(*) FROM information_schema.columns WHERE table_schema = 'm0062'
			AND table_name = 'entitlement' AND column_name = 'max_organizations'`))
		assert.Equal(t, 0, scan(`SELECT count(*) FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
			WHERE n.nspname = 'm0062' AND t.typname = 'valid_statuses'`))
		assert.Equal(t, 3, scan("SELECT max_owned_organizations FROM entitlement WHERE id = 'e'"))
	}

	// The triggers work: an UPDATE bumps updated_at.
	run("UPDATE organization SET name = 'o2' WHERE id = 1; UPDATE landingpage SET title = 'p2' WHERE id = 1")
	for _, table := range []string{"organization", "landingpage"} {
		assert.Equal(t, 1, scan("SELECT count(*) FROM "+table+" WHERE id = 1 AND updated_at > '2001-01-01'"), table)
	}
}
