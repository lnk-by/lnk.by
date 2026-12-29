package blocked

import (
	"context"
	"fmt"
	"time"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// The flagged-attempt time series (docs/FRAUD_EVENTS.md). blocked_attempt is deduplicated per value, so
// it can't say when the attempts happened; blocked_event keeps one raw row per flagged attempt (written by
// Record) and the trend is aggregated on read, like click_event and the audit log.

// EventRetentionDays is how long blocked_event rows are kept: the trend chart reads up to a year, plus a
// month of slack (as the audit log's default of 13 months). PurgeEvents enforces it.
const EventRetentionDays = 400

// Breakdowns a trend may be split by (the blocked_event column).
const (
	ByDetector = "detector"
	ByKind     = "kind"
)

// DayCount is one day's flagged-attempt total for the trend chart.
type DayCount struct {
	Date  string         `json:"date"` // YYYY-MM-DD in the requested time zone
	Count int            `json:"count"`
	By    map[string]int `json:"by,omitempty"` // the count per detector / kind, when a breakdown was asked for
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

// Trend returns the flagged attempts of each of the last `days` days ending today in loc, oldest first,
// zero-filled. by is "", ByDetector or ByKind; with a breakdown each day also carries its count per value.
func Trend(ctx context.Context, days int, loc *time.Location, by string) ([]DayCount, error) {
	return trendAt(ctx, time.Now(), days, loc, by)
}

func trendAt(ctx context.Context, now time.Time, days int, loc *time.Location, by string) ([]DayCount, error) {
	if days < 1 || days > 366 {
		days = 30
	}
	if loc == nil {
		loc = time.UTC
	}
	group := "''"
	switch by {
	case "":
	case ByDetector, ByKind:
		group = by // a whitelisted column name
	default:
		return nil, fmt.Errorf("%w: by must be %q or %q", service.ErrValidation, ByDetector, ByKind)
	}
	local := now.In(loc)
	start := time.Date(local.Year(), local.Month(), local.Day()-(days-1), 0, 0, 0, 0, loc)

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx,
		"SELECT to_char(ts AT TIME ZONE $1, 'YYYY-MM-DD'), "+group+", sum(n) FROM blocked_event WHERE ts >= $2 GROUP BY 1, 2",
		loc.String(), start)
	if err != nil {
		return nil, fmt.Errorf("failed to read blocked_event: %w", err)
	}
	defer rows.Close()

	out := make([]DayCount, days)
	index := make(map[string]int, days)
	for i := range out {
		d := start.AddDate(0, 0, i).Format(time.DateOnly)
		out[i].Date, index[d] = d, i
	}
	for rows.Next() {
		var date, value string
		var n int
		if err := rows.Scan(&date, &value, &n); err != nil {
			return nil, err
		}
		i, ok := index[date]
		if !ok {
			continue // later than today (a clock ahead of ours)
		}
		out[i].Count += n
		if by != "" {
			if out[i].By == nil {
				out[i].By = map[string]int{}
			}
			out[i].By[value] += n
		}
	}
	return out, rows.Err()
}

// PurgeEvents deletes the blocked_event rows older than EventRetentionDays before now. The click job runs it
// daily. Returns the number of rows deleted.
func PurgeEvents(ctx context.Context, now time.Time) (int64, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, "DELETE FROM blocked_event WHERE ts < $1", now.AddDate(0, 0, -EventRetentionDays))
	if err != nil {
		return 0, fmt.Errorf("failed to purge blocked_event: %w", err)
	}
	return tag.RowsAffected(), nil
}
