package db_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// External test package (db_test) so it can import test/db, which imports db.

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := testdb.Start(context.Background())
			defer stop()

			return m.Run()
		}(),
	)
}

func TestGet(t *testing.T) {
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()

	var one int
	require.NoError(t, conn.QueryRow(context.Background(), "SELECT 1").Scan(&one))
	assert.Equal(t, 1, one)
}

func TestBulkUpdateWithID(t *testing.T) {
	ctx := context.Background()

	setup, err := db.Get(ctx)
	require.NoError(t, err)
	_, err = setup.Exec(ctx, "CREATE TABLE IF NOT EXISTS bulk_test (id TEXT PRIMARY KEY, n INT NOT NULL DEFAULT 0)")
	require.NoError(t, err)
	_, err = setup.Exec(ctx, "INSERT INTO bulk_test (id) VALUES ('x') ON CONFLICT (id) DO NOTHING")
	require.NoError(t, err)
	setup.Release()

	receivers := []func(context.Context, string) string{
		func(context.Context, string) string { return "UPDATE bulk_test SET n = n + 1 WHERE id = $1" },
		func(context.Context, string) string { return "UPDATE bulk_test SET n = n + 10 WHERE id = $1" },
	}
	require.NoError(t, db.BulkUpdateWithID(ctx, receivers, "x", "x"))

	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var n int
	require.NoError(t, conn.QueryRow(ctx, "SELECT n FROM bulk_test WHERE id = 'x'").Scan(&n))
	assert.Equal(t, 11, n) // 0 + 1 + 10, applied atomically in one transaction
}

func TestRunScript(t *testing.T) {
	ctx := context.Background()

	path := filepath.Join(t.TempDir(), "script.sql")
	script := "CREATE TABLE IF NOT EXISTS script_test (id INT);\n-- a comment\nINSERT INTO script_test (id) VALUES (42);\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o600))

	require.NoError(t, db.RunScript(ctx, path))

	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var id int
	require.NoError(t, conn.QueryRow(ctx, "SELECT id FROM script_test").Scan(&id))
	assert.Equal(t, 42, id)
}

func TestRunScriptMissingFile(t *testing.T) {
	err := db.RunScript(context.Background(), filepath.Join(t.TempDir(), "does-not-exist.sql"))
	assert.Error(t, err)
}
