package db_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// drop.sql removes everything create.sql makes, so create → drop → create works and leaves nothing behind.
// Run in its own database so the shared test schema stays.
func TestDropSQLUndoesCreateSQL(t *testing.T) {
	ctx := context.Background()
	admin := func(sql string, dest ...any) error {
		conn, err := db.Get(ctx)
		if err != nil {
			return err
		}
		defer conn.Release()
		if len(dest) > 0 {
			return conn.QueryRow(ctx, sql).Scan(dest...)
		}
		_, err = conn.Exec(ctx, sql)
		return err
	}
	var port int
	require.NoError(t, admin("SELECT inet_server_port()", &port))
	require.NoError(t, admin("CREATE DATABASE schema_scripts_check"))
	t.Cleanup(func() { _ = admin("DROP DATABASE IF EXISTS schema_scripts_check WITH (FORCE)") })

	conn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://test:test@localhost:%d/schema_scripts_check?sslmode=disable", port))
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	run := func(name string) {
		t.Helper()
		sql, err := os.ReadFile(filepath.Join(".", name))
		require.NoError(t, err)
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err, name)
	}

	run("create.sql")
	run("drop.sql")
	rows, err := conn.Query(ctx, `
		SELECT 'table ' || n.nspname || '.' || c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE c.relkind IN ('r', 'p', 'v', 'm', 'S') AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast')
		   AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = c.oid AND d.deptype = 'e')
		UNION ALL
		SELECT 'function ' || n.nspname || '.' || p.proname FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		 WHERE n.nspname NOT IN ('pg_catalog', 'information_schema')
		   AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = p.oid AND d.deptype = 'e')
		UNION ALL
		SELECT 'type ' || n.nspname || '.' || t.typname FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
		 WHERE t.typtype IN ('e', 'd', 'c') AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		   AND (t.typrelid = 0 OR (SELECT relkind FROM pg_class WHERE oid = t.typrelid) = 'c')
		   AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = t.oid AND d.deptype = 'e')
		UNION ALL
		SELECT 'schema ' || nspname FROM pg_namespace
		 WHERE nspname NOT IN ('public', 'pg_catalog', 'information_schema', 'pg_toast') AND nspname NOT LIKE 'pg_temp%' AND nspname NOT LIKE 'pg_toast_temp%'
		ORDER BY 1`)
	require.NoError(t, err)
	left, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Empty(t, left, "drop.sql leaves these behind")
	run("create.sql")
}
