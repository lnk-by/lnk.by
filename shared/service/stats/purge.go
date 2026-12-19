package stats

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/entitlement"
)

// PurgeGraceDays is kept beyond a plan's history limit before stats are deleted, so an org that
// upgrades soon after hitting the limit still gets its recent history back.
const PurgeGraceDays = 30

// Purge deletes click stats older than each organization's statsHistoryDays + PurgeGraceDays: the
// per-day breakdowns, hourly rows (human and bot) and whole months of daily rows. Lifetime totals
// (total_count, useragent_count, country_count) are kept, and so are the current period's rows the
// redirect's limits read. Only active organizations are purged (a blocked or cancelled one keeps its
// stats until it is resolved); unlimited plans are skipped; links without an organization are not
// purged yet. Returns the number of rows deleted.
func Purge(ctx context.Context, now time.Time) (int64, error) {
	orgs, err := orgIDs(ctx)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, org := range orgs {
		ent, err := entitlement.ForOrg(ctx, org)
		if err != nil { // one org's problem must not stop the others
			slog.Warn("stats purge: skipping organization", "org", org, "error", err)
			continue
		}
		if entitlement.Unlimited(ent.StatsHistoryDays) {
			continue
		}
		cutoff := now.UTC().AddDate(0, 0, -(ent.StatsHistoryDays + PurgeGraceDays))
		n, err := PurgeOrg(ctx, org, cutoff)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func orgIDs(ctx context.Context) ([]uuid.UUID, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT id FROM organization WHERE status = 'active'")
	if err != nil {
		return nil, fmt.Errorf("failed to list organizations: %w", err)
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PurgeOrg deletes an organization's stats from before cutoff (a UTC date): breakdown and hourly rows of
// earlier days, and daily rows of months that ended before it. One transaction.
func PurgeOrg(ctx context.Context, org uuid.UUID, cutoff time.Time) (int64, error) {
	day := cutoff.UTC().Format(time.DateOnly)
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to begin purge: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const keys = "SELECT key FROM shorturl WHERE organization_id = $1"
	var total int64
	for _, sql := range []string{
		"DELETE FROM click_dim_daily WHERE key IN (" + keys + ") AND day < $2::date",
		"DELETE FROM click_dim_hourly WHERE key IN (" + keys + ") AND at < $2::date",
		"DELETE FROM hourly_count WHERE key IN (" + keys + ") AND bucket_date < $2::date",
		"DELETE FROM bot_hourly_count WHERE key IN (" + keys + ") AND bucket_date < $2::date",
		"DELETE FROM daily_count WHERE key IN (" + keys + ") AND make_date(yr, mon, 1) + interval '1 month' <= $2::date",
	} {
		tag, err := tx.Exec(ctx, sql, org, day)
		if err != nil {
			return 0, fmt.Errorf("failed to purge stats: %w", err)
		}
		total += tag.RowsAffected()
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("failed to commit purge: %w", err)
	}
	if total > 0 {
		slog.Info("purged old stats", "org", org, "before", day, "rows", total)
	}
	return total, nil
}

// RunPurgeLoop runs Purge now and then every interval until ctx is done. Errors are logged, not fatal.
func RunPurgeLoop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if n, err := Purge(ctx, time.Now()); err != nil {
			slog.Warn("stats purge failed", "error", err, "deleted", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
