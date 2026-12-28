package stats

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
)

// The hourly rollup (docs/CLICK_EVENTS.md, "Hourly rollup"): click_hourly holds, per link and UTC hour, the
// human clicks and bots of every hour before click_rollup_state.through. The click job extends it.

// RollupLag keeps the hour in progress and the one before out of the rollup: clicks are still arriving.
const RollupLag = time.Hour

// RollupRecheck is how far back each run recomputes rolled-up hours, so clicks recorded late (an AWS
// invocation retried, a slow insert) still count. Clicks later than this, for hours already rolled up, are
// only in the raw rows: they show in breakdowns and exports, not in the counts.
const RollupRecheck = 24 * time.Hour

// rollupLockID serializes concurrent runs (several server instances, or the server and a lambda).
const rollupLockID = 727_100_001

// RollUp extends click_hourly to the hours closed by now (minus RollupLag), recomputing the last
// RollupRecheck before the previous mark. The first run rolls up every kept click. Returns the new mark.
func RollUp(ctx context.Context, now time.Time) (time.Time, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", rollupLockID); err != nil {
		return time.Time{}, fmt.Errorf("failed to lock the rollup: %w", err)
	}

	target := now.UTC().Truncate(time.Hour).Add(-RollupLag)
	var start time.Time
	var through *time.Time
	if err := tx.QueryRow(ctx, "SELECT through FROM click_rollup_state").Scan(&through); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, fmt.Errorf("failed to read the rollup mark: %w", err)
	}
	if through != nil {
		start = through.UTC().Add(-RollupRecheck)
	} else {
		var first *time.Time
		if err := tx.QueryRow(ctx, "SELECT min(ts) FROM click_event").Scan(&first); err != nil {
			return time.Time{}, fmt.Errorf("failed to find the first click: %w", err)
		}
		start = target
		if first != nil {
			start = first.UTC().Truncate(time.Hour)
		}
	}
	if start.After(target) {
		start = target
	}
	if _, err := tx.Exec(ctx, "DELETE FROM click_hourly WHERE hour >= $1 AND hour < $2", start, target); err != nil {
		return time.Time{}, fmt.Errorf("failed to clear rolled-up hours: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO click_hourly (key, hour, org_id, clicks, bots)
SELECT key, date_trunc('hour', ts AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', org_id,
       count(*) FILTER (WHERE NOT bot), count(*) FILTER (WHERE bot)
FROM click_event WHERE ts >= $1 AND ts < $2
GROUP BY key, 2, org_id
ON CONFLICT (key, hour) DO UPDATE SET clicks = click_hourly.clicks + EXCLUDED.clicks, bots = click_hourly.bots + EXCLUDED.bots`,
		start, target); err != nil {
		return time.Time{}, fmt.Errorf("failed to roll up clicks: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO click_rollup_state (id, through) VALUES (true, $1)
		ON CONFLICT (id) DO UPDATE SET through = GREATEST(click_rollup_state.through, EXCLUDED.through)`, target); err != nil {
		return time.Time{}, fmt.Errorf("failed to move the rollup mark: %w", err)
	}
	return target, tx.Commit(ctx)
}

// rollupSplit is the instant before which q's counts come from click_hourly, in [from, to]: from (all raw)
// when nothing is rolled up yet or the viewer's zone has a non-whole-hour offset in the range (a UTC hour
// would straddle two local hours).
func rollupSplit(ctx context.Context, conn *pgxpool.Conn, loc *time.Location, from, to time.Time) (time.Time, error) {
	for t := from; t.Before(to); t = t.Add(24 * time.Hour) {
		if _, off := t.In(loc).Zone(); off%3600 != 0 {
			return from, nil
		}
	}
	if _, off := to.In(loc).Zone(); off%3600 != 0 {
		return from, nil
	}
	var through *time.Time
	if err := conn.QueryRow(ctx, "SELECT through FROM click_rollup_state").Scan(&through); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return from, fmt.Errorf("failed to read the rollup mark: %w", err)
	}
	switch {
	case through == nil || !through.After(from):
		return from, nil
	case through.After(to):
		return to, nil
	}
	return *through, nil
}

// countsCTE is "WITH k AS (…), h AS (…)": h(key, lt, clicks, bots) holds the scope's human clicks and bots in
// [$6, $7) per link and local hour lt (in the viewer's zone $5), from click_hourly before $8 and from raw
// rows after. Its arguments are clickArgs(q) plus the split ($8, from rollupSplit).
func countsCTE(s Scope) string {
	narrow := ""
	if s.CampaignID != nil || s.NoCampaign || s.Keys != nil {
		narrow = " AND %s.key IN (SELECT key FROM k)"
	}
	keyR, keyE := "", ""
	if narrow != "" {
		keyR, keyE = fmt.Sprintf(narrow, "r"), fmt.Sprintf(narrow, "e")
	}
	return "WITH " + scopeCTE + `, h AS (
	SELECT r.key, (r.hour AT TIME ZONE $5) AS lt, r.clicks, r.bots
	FROM click_hourly r
	WHERE r.hour >= $6 AND r.hour < $8 AND ($1::uuid IS NULL OR r.org_id = $1)` + keyR + `
	UNION ALL
	SELECT e.key, date_trunc('hour', e.ts AT TIME ZONE $5) AS lt,
	       (count(*) FILTER (WHERE NOT e.bot))::int, (count(*) FILTER (WHERE e.bot))::int
	FROM click_event e
	WHERE e.ts >= $8 AND e.ts < $7 AND ($1::uuid IS NULL OR e.org_id = $1)` + keyE + `
	GROUP BY 1, 2
)`
}
