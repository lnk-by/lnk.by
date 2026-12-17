package blocked

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/db"
)

// DayCount is one day's flagged-attempt total for the trend chart.
type DayCount struct {
	Date  string `json:"date"` // YYYY-MM-DD (UTC)
	Count int    `json:"count"`
}

// AnonymousFlagged is the total number of flagged URL attempts with no account to attribute them to
// (anonymous "quick shorten"). These never move any per-account counter, so this is the only place
// they're tallied for the moderation view. Sums the dedup log's attempt counts for target blocks.
func AnonymousFlagged(ctx context.Context) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	err = conn.QueryRow(ctx,
		"SELECT COALESCE(SUM(attempts), 0) FROM blocked_attempt WHERE kind = 'target' AND customer_id IS NULL").Scan(&n)
	return n, err
}

// RecordDaily bumps the platform-wide flagged-attempt counter for the UTC day of t. Same UPDATE-first
// upsert as the click daily_count, but global (one row per year/month). Best-effort.
func RecordDaily(ctx context.Context, t time.Time) error {
	u := t.UTC()
	col := fmt.Sprintf("d%02d", u.Day())
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, fmt.Sprintf(
		"WITH up AS (UPDATE fraud_daily SET %[1]s = %[1]s + 1 WHERE yr = $1 AND mon = $2 RETURNING 1) "+
			"INSERT INTO fraud_daily (yr, mon, %[1]s) SELECT $1, $2, 1 WHERE NOT EXISTS (SELECT 1 FROM up) "+
			"ON CONFLICT (yr, mon) DO UPDATE SET %[1]s = fraud_daily.%[1]s + 1", col),
		u.Year(), int(u.Month()))
	return err
}

// Trend returns the flagged-attempt count for each of the last `days` days ending today (UTC),
// oldest first, zero-filled for days with no attempts.
func Trend(ctx context.Context, days int) ([]DayCount, error) {
	if days < 1 || days > 366 {
		days = 30
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	today := time.Now().UTC().Truncate(24 * time.Hour)
	start := today.AddDate(0, 0, -(days - 1))

	type ym struct{ yr, mon int }
	// 1-indexed [day] -> count, per month spanning the window.
	months := map[ym]*[32]int{}
	for d := start; !d.After(today); d = d.AddDate(0, 0, 1) {
		months[ym{d.Year(), int(d.Month())}] = &[32]int{}
	}
	for key, arr := range months {
		var cols [31]int
		ptrs := make([]any, 31)
		for i := range cols {
			ptrs[i] = &cols[i]
		}
		err := conn.QueryRow(ctx,
			"SELECT d01,d02,d03,d04,d05,d06,d07,d08,d09,d10,d11,d12,d13,d14,d15,d16,d17,d18,d19,d20,d21,d22,d23,d24,d25,d26,d27,d28,d29,d30,d31 "+
				"FROM fraud_daily WHERE yr = $1 AND mon = $2", key.yr, key.mon).Scan(ptrs...)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // no attempts that month -> stays zero
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read fraud_daily: %w", err)
		}
		for i := 0; i < 31; i++ {
			arr[i+1] = cols[i]
		}
	}

	out := make([]DayCount, 0, days)
	for d := start; !d.After(today); d = d.AddDate(0, 0, 1) {
		out = append(out, DayCount{Date: d.Format("2006-01-02"), Count: months[ym{d.Year(), int(d.Month())}][d.Day()]})
	}
	return out, nil
}
