package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var pool *pgxpool.Pool

func InitFromEnvironment(ctx context.Context) error {
	slog.Info("Connecting to database ", "url", os.Getenv("DB_URL"), "user", os.Getenv("DB_USER"), "password", os.Getenv("DB_PASSWORD"))
	if err := Init(ctx, os.Getenv("DB_URL"), os.Getenv("DB_USER"), os.Getenv("DB_PASSWORD")); err != nil {
		return fmt.Errorf("failed to connect to DB: %w", err)
	}
	return nil
}

const maxPingRetries = 10

func Init(ctx context.Context, dbUrl string, user string, password string) error {
	config, err := pgxpool.ParseConfig(dbUrl)
	if err != nil {
		return fmt.Errorf("failed to parse DB config %q: %w", dbUrl, err)
	}

	config.ConnConfig.User = user
	config.ConnConfig.Password = password

	config.MaxConns = 5
	config.MinConns = 1
	config.MaxConnIdleTime = 5 * time.Minute
	config.HealthCheckPeriod = 30 * time.Second

	pool, err = pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("failed to build DB pool: %w", err)
	}

	// retry pings if Postgres is not ready yet -- can happen under docker compose
	for retries := 0; retries < maxPingRetries; retries++ {
		if err = pool.Ping(ctx); err != nil {
			slog.Info("Waiting for DB pool", "error", err)
			time.Sleep(time.Second)
			continue
		}
		break
	}

	if err != nil {
		return fmt.Errorf("failed to ping DB pool: %w", err)
	}

	return nil
}

func Get(ctx context.Context) (*pgxpool.Conn, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire DB connection: %w", err)
	}

	//if err := conn.Ping(ctx); err != nil {
	//	return nil, fmt.Errorf("failed to ping DB connection: %w", err)
	//}

	return conn, nil
}

func RunScript(ctx context.Context, path string) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("failed to read SQL file: %w", err)
	}

	queries, err := splitSQLStatements(string(content))
	if err != nil {
		return fmt.Errorf("failed to parse SQL script: %w", err)
	}

	conn, err := Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	for _, q := range queries {
		q = strings.TrimSpace(q)
		if q == "" || strings.HasPrefix(q, "--") {
			continue
		}

		if _, err := conn.Exec(ctx, q); err != nil {
			return fmt.Errorf("failed to execute query: %w\nSQL: %s", err, q)
		}

		slog.Info("Executed", "sql", q)
	}

	return nil
}

// Stmt is one SQL statement with its arguments, for BulkExec.
type Stmt struct {
	SQL  string
	Args []any
}

// BulkUpdateWithID runs every receiver's SQL with `$1` = id, atomically in one round trip (see BulkExec).
func BulkUpdateWithID[T any](
	ctx context.Context,
	receivers []func(context.Context, T) string,
	t T,
	id string,
) error {
	stmts := make([]Stmt, 0, len(receivers))
	for _, receiver := range receivers {
		stmts = append(stmts, Stmt{SQL: receiver(ctx, t), Args: []any{id}})
	}
	return BulkExec(ctx, stmts)
}

// BulkExec runs the statements atomically in a single round trip.
//
// Pipelining instead of one Exec per statement (plus a separate Begin and Commit): pgx sends the
// whole batch in one network write and reads the results back together, so this hot path (every
// redirect records a click here) drops from Begin + N×Exec + Commit round trips to one. BEGIN/COMMIT
// are queued around the statements to keep the set atomic: without an explicit transaction, pgx runs
// each pipelined statement in its own implicit transaction. If a statement fails mid-batch the
// transaction aborts and the queued COMMIT executes as a rollback, so there is no partial write.
func BulkExec(ctx context.Context, stmts []Stmt) error {
	conn, err := Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	batch := &pgx.Batch{}
	batch.Queue("BEGIN")
	for _, s := range stmts {
		batch.Queue(s.SQL, s.Args...)
	}
	batch.Queue("COMMIT")

	br := conn.SendBatch(ctx, batch)
	defer func() { _ = br.Close() }()

	// Read every queued result in order and surface the first failure. Once a statement errors
	// the rest fail too ("current transaction is aborted"), so the first error is the real cause.
	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("failed to execute statement %d: %w", i, err)
		}
	}

	return nil
}

var dollarQuotePattern = regexp.MustCompile(`\$\w*\$`)

var errInvalidScript = errors.New("invalid script: unmatched dollar quotes")

func splitSQLStatements(script string) ([]string, error) {
	var stmts []string
	var buf strings.Builder
	var dollarQuotesCount int
	var isInQuotes bool

	for stmt := range strings.SplitSeq(script, ";") {
		dollarQuotes := dollarQuotePattern.FindAllString(stmt, -1)
		dollarQuotesCount += len(dollarQuotes)
		hasOpenQuotes := dollarQuotesCount%2 != 0

		if !isInQuotes && !hasOpenQuotes {
			stmts = appendSQL(stmts, stmt)
			continue
		}

		buf.WriteString(stmt)

		if hasOpenQuotes {
			isInQuotes = true
			buf.WriteRune(';')
			continue
		}

		isInQuotes = false
		stmts = appendSQL(stmts, buf.String())
		buf.Reset()
	}

	if buf.Len() > 0 {
		return nil, errInvalidScript
	}

	return stmts, nil
}

func appendSQL(stmts []string, stmt string) []string {
	if stmt := skipSQLComments(stmt); len(stmt) > 0 {
		stmts = append(stmts, stmt)
	}

	return stmts
}

func skipSQLComments(stmt string) string {
	if stmt == "" {
		return stmt
	}

	var buf strings.Builder
	for line := range strings.SplitSeq(stmt, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "--") {
			continue
		}

		if buf.Len() > 0 {
			buf.WriteRune('\n')
		}
		buf.WriteString(line)
	}

	return buf.String()
}
