package db

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lnk.by/shared/db"
	"github.com/stretchr/testify/assert"
)

var conn *pgx.Conn

func panicErr(message string, err error) {
	panic(fmt.Errorf("%s: %w", message, err))
}

// schemaPath resolves a SQL file under shared/db/ relative to THIS source file
// (via runtime.Caller), so it works regardless of the test's working directory
// — tests at any package depth can call Start.
func schemaPath(name string) string {
	_, thisFile, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(thisFile), "..", "..", "db", name)
}

// freePort asks the OS for an available TCP port, so packages can run in parallel (go test ./...)
// without a shared fixed port. Another process can take the port between closing the listener and
// embedded Postgres binding it: startOnFreePort retries on a new port when that happens.
func freePort() int {
	l, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		panicErr("failed to find a free port", err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// Start runs a fresh embedded Postgres with the schema (create.sql) applied, points shared/db at it,
// and returns the function that drops the schema and stops it.
func Start(ctx context.Context) func() {
	_, stop := StartWithURL(ctx)
	return stop
}

// StartWithURL is Start that also returns the database URL, for a process other than this one
// (the browser tests' server, shared/test/e2eserver) to connect to.
func StartWithURL(ctx context.Context) (string, func()) {
	tempDir, port, postgres := startOnFreePort()

	dbUrl := fmt.Sprintf("postgres://test:test@localhost:%d/postgres?sslmode=disable", port)

	// Connect using pgx
	var err error
	conn, err = pgx.Connect(ctx, dbUrl)
	if err != nil {
		if stopErr := postgres.Stop(); stopErr != nil {
			err = errors.Join(err, stopErr)
		}
		panicErr("failed to connect to DB", err)
	}

	// Run create.sql
	if err := runSQLFile(ctx, conn, schemaPath("create.sql")); err != nil {
		if stopErr := postgres.Stop(); stopErr != nil {
			err = errors.Join(err, stopErr)
		}
		panicErr("failed to run create.sql", err)
	}

	// create.sql makes click partitions for this month (UTC) and the next two. Tests insert clicks a few days
	// back, which early in a month fall in the previous one: give it a partition too.
	if _, err := conn.Exec(ctx, "SELECT click_ensure_partition((date_trunc('month', now() AT TIME ZONE 'UTC') - interval '1 month')::date)"); err != nil {
		if stopErr := postgres.Stop(); stopErr != nil {
			err = errors.Join(err, stopErr)
		}
		panicErr("failed to create last month's click partition", err)
	}

	if err := db.Init(ctx, dbUrl, "test", "test"); err != nil {
		panicErr("failed to initialize DB", err)
	}

	return dbUrl, func() {
		// Run drop.sql for cleanup
		if err := runSQLFile(ctx, conn, schemaPath("drop.sql")); err != nil {
			fmt.Printf("Warning: Failed to run drop.sql: %v\n", err)
		}

		_ = conn.Close(ctx)
		_ = postgres.Stop()
		_ = os.RemoveAll(tempDir)
	}
}

// startAttempts bounds how many ports startOnFreePort tries before giving up.
const startAttempts = 5

// startOnFreePort starts embedded Postgres in a new temp dir on a free port, and returns the dir, the
// port and the running database. When the port was taken before Postgres could bind it, it tries
// again in a fresh dir on another port.
func startOnFreePort() (string, int, *embeddedpostgres.EmbeddedPostgres) {
	var err error
	for attempt := 1; attempt <= startAttempts; attempt++ {
		tempDir, mkErr := os.MkdirTemp("", "pgdata-*")
		if mkErr != nil {
			panicErr("failed to create temp dir", mkErr)
		}
		port := freePort()
		postgres := embeddedpostgres.NewDatabase(
			embeddedpostgres.DefaultConfig().
				// Pin a currently-published Postgres binary. The library's built-in default (16.4.0)
				// is no longer fetchable from the upstream binary repository, so a cold CI runner
				// can't download it — it only passes locally off a warm cache. 16.9.0 is the current
				// 16.x the newer library ships as V16.
				Version(embeddedpostgres.PostgresVersion(pgVersion)).
				Username("test").
				Password("test").
				RuntimePath(tempDir).
				Port(uint32(port)),
		)
		if err = startPostgres(postgres); err == nil {
			return tempDir, port, postgres
		}
		_ = os.RemoveAll(tempDir)
		if !portTaken(err) {
			break
		}
	}
	panicErr("failed to start embedded Postgres", err)
	return "", 0, nil
}

// portTaken reports whether Postgres failed to start because its port was already in use.
func portTaken(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Address already in use")
}

// pgVersion is the pinned Postgres binary (see Start).
const pgVersion = "16.9.0"

// startPostgres starts the embedded Postgres, downloading its binary at most once per machine.
//
// `go test ./...` runs every package's TestMain at the same time. On a cold machine (a fresh CI runner)
// each would download the same ~30 MB archive from Maven Central at once: that gets throttled, and the
// library reports any non-200 answer as "no version found matching <version>". It also writes the
// archive in place, so a package could read another's half-written download. So while the archive is
// not cached, packages take turns on a file lock: the first downloads, the rest find it cached. A
// failed download is retried with back-off.
func startPostgres(pg *embeddedpostgres.EmbeddedPostgres) error {
	if !binaryCached() {
		unlock := lockDownload()
		defer unlock()
	}
	var err error
	for attempt := 1; attempt <= 4; attempt++ {
		if err = pg.Start(); err == nil || !downloadFailed(err) {
			return err
		}
		fmt.Printf("embedded Postgres %s: download failed (attempt %d): %v\n", pgVersion, attempt, err)
		time.Sleep(time.Duration(attempt*attempt) * 3 * time.Second)
	}
	return err
}

// downloadFailed tells the library's fetch errors (any non-200 answer, or no connection) from others.
func downloadFailed(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "no version found matching") || strings.Contains(msg, "unable to connect to")
}

// cacheDir is where the library keeps downloaded binaries by default.
func cacheDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".embedded-postgres-go")
	}
	return ".embedded-postgres-go"
}

func binaryCached() bool {
	matches, _ := filepath.Glob(filepath.Join(cacheDir(), "embedded-postgres-binaries-*-"+pgVersion+".txz"))
	return len(matches) > 0
}

func runSQLFile(ctx context.Context, conn *pgx.Conn, path string) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	_, err = conn.Exec(ctx, string(content))
	return err
}

// truncateTable empties a table. The server under test does some work in the
// background after a request returns (a new link's preview is fetched and
// stored asynchronously), and that write can still be in flight when a test
// cleans up. Its insert and this TRUNCATE ... CASCADE lock the same tables in
// opposite order, so Postgres may abort one of them as a deadlock (40P01) or a
// lock timeout (55P03). Retry those: the background write finishes (or fails
// on the missing row) within moments.
func truncateTable(t *testing.T, table string) {
	stmt := fmt.Sprintf("TRUNCATE TABLE %s RESTART IDENTITY CASCADE", table)
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if _, err = conn.Exec(t.Context(), stmt); err == nil || !retryableLockError(err) {
			break
		}
		time.Sleep(time.Duration(50*(attempt+1)) * time.Millisecond)
	}
	assert.NoError(t, err)
}

func retryableLockError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40P01" || pgErr.Code == "55P03")
}

// ScanInt runs a single-row, single-column query and returns the int result.
// Handy for asserting database state directly in tests.
func ScanInt(t *testing.T, sql string, args ...any) int {
	var n int
	err := conn.QueryRow(t.Context(), sql, args...).Scan(&n)
	assert.NoError(t, err)
	return n
}

func WithTable(t *testing.T, table string, f func()) {
	WithTables(t, []string{table}, f)
}

// WithTables truncates each named table before and after f runs. Use it when a
// test needs fixtures across more than one table (e.g. a customer that owns a
// campaign, or an organization a customer belongs to).
func WithTables(t *testing.T, tables []string, f func()) {
	truncate := func() {
		for _, table := range tables {
			truncateTable(t, table)
		}
	}
	truncate()
	defer truncate()

	f()
}
