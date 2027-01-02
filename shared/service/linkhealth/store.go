package linkhealth

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
)

// target is a claimed health_target row.
type target struct {
	ID       int64
	Kind     Kind
	Host     string
	URL      string
	Interval time.Duration
	counters
}

// claimSQL claims up to $2 due targets for node $1 and pushes their next check one interval ahead, so no other
// node takes them (FOR UPDATE SKIP LOCKED: concurrent claimers skip each other's rows). URL targets are capped
// at $3 per host per round (the window over the locked candidates); host targets always go. A node that dies
// mid-round loses nothing: its targets come due again after one interval.
const claimSQL = `
UPDATE health_target t SET claimed_by = $1, claimed_at = now(), next_check_at = now() + make_interval(secs => t.interval_seconds)
 WHERE t.id IN (
	SELECT id FROM (
		SELECT id, kind, next_check_at, row_number() OVER (PARTITION BY host, kind ORDER BY next_check_at, id) AS n
		  FROM (SELECT id, kind, host, next_check_at FROM health_target
		         WHERE next_check_at <= now()
		         ORDER BY next_check_at, id
		         LIMIT $2 * 4
		         FOR UPDATE SKIP LOCKED) c
	) r
	WHERE kind = 'host' OR n <= $3
	ORDER BY next_check_at, id
	LIMIT $2)
RETURNING t.id, t.kind, t.host, t.url, t.interval_seconds, t.state, t.cause, t.fails, t.oks`

// claim takes a batch of due targets for node.
func claim(ctx context.Context, node string, batch, urlCap int) ([]target, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, claimSQL, node, batch, urlCap)
	if err != nil {
		return nil, fmt.Errorf("failed to claim health targets: %w", err)
	}
	defer rows.Close()
	var out []target
	for rows.Next() {
		var t target
		var secs int
		var state, cause string
		if err := rows.Scan(&t.ID, &t.Kind, &t.Host, &t.URL, &secs, &state, &cause, &t.Fails, &t.OKs); err != nil {
			return nil, err
		}
		t.Interval, t.State, t.Cause = time.Duration(secs)*time.Second, State(state), Cause(cause)
		out = append(out, t)
	}
	return out, rows.Err()
}

// saved is a target whose confirmed state changed.
type saved struct {
	Kind Kind
	Host string
	URL  string
	From State
	To   State
}

// save writes the results of a round. Each result moves the target's counters (advance); while a change is
// being confirmed the next check comes after Retry instead of the interval. Returns the confirmed changes.
func save(ctx context.Context, results map[*target]Result, th Thresholds, now time.Time) ([]saved, error) {
	if len(results) == 0 {
		return nil, nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var changes []saved
	b := &pgx.Batch{}
	for t, r := range results {
		next, changed, confirming := advance(t.counters, r, th)
		chain, _ := json.Marshal(r.Chain)
		if r.Chain == nil {
			chain = []byte("[]")
		}
		var nextAt *time.Time
		if confirming {
			at := now.Add(th.Retry)
			nextAt = &at
		}
		var changedAt *time.Time
		if changed {
			changedAt = &now
			changes = append(changes, saved{Kind: t.Kind, Host: t.Host, URL: t.URL, From: t.State, To: next.State})
		}
		b.Queue(`UPDATE health_target SET state = $2, cause = $3, fails = $4, oks = $5, last_status = $6, last_error = $7,
			last_cause = $8, last_checked_at = $9, chain = $10, elapsed_ms = $11,
			last_change_at = COALESCE($12, last_change_at),
			next_check_at = CASE WHEN $13::timestamptz IS NULL THEN next_check_at ELSE LEAST(next_check_at, $13) END,
			claimed_by = NULL, claimed_at = NULL
			WHERE id = $1`,
			t.ID, string(next.State), string(next.Cause), next.Fails, next.OKs, r.Status, r.Err,
			string(r.Cause), now, chain, int(r.Elapsed/time.Millisecond), changedAt, nextAt)
	}
	if err := conn.SendBatch(ctx, b).Close(); err != nil {
		return nil, fmt.Errorf("failed to save health results: %w", err)
	}
	return changes, nil
}
