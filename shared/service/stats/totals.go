package stats

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
)

// Totals returns the lifetime clicks of every link in the scope (links without clicks included, as 0):
// the months already dropped (shorturl.archived_clicks) plus the kept clicks, bots included, as Retrieve's
// Total counts them. One query for a whole list of links, instead of one Retrieve each. The kept clicks
// come from the hourly rollup before its mark and from raw rows after it.
func Totals(ctx context.Context, s Scope) (map[string]int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var through time.Time // zero: nothing rolled up, all raw
	var mark *time.Time
	if err := conn.QueryRow(ctx, "SELECT through FROM click_rollup_state").Scan(&mark); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("failed to read the rollup mark: %w", err)
	}
	if mark != nil {
		through = *mark
	}
	narrowE, narrowR := "", ""
	if s.CampaignID != nil || s.NoCampaign || s.Keys != nil {
		narrowE, narrowR = " AND e.key IN (SELECT key FROM k)", " AND r.key IN (SELECT key FROM k)"
	}
	var keys any // NULL = no key filter
	if s.Keys != nil {
		keys = s.Keys
	}
	rows, err := conn.Query(ctx, `WITH `+scopeCTE+`, n AS (
	SELECT key, sum(n) AS n FROM (
		SELECT r.key, (r.clicks + r.bots)::bigint AS n FROM click_hourly r
		WHERE r.hour < $5 AND ($1::uuid IS NULL OR r.org_id = $1)`+narrowR+`
		UNION ALL
		SELECT e.key, 1 FROM click_event e
		WHERE e.ts >= $5 AND ($1::uuid IS NULL OR e.org_id = $1)`+narrowE+`
	) u GROUP BY key
)
SELECT s.key, (s.archived_clicks + COALESCE(n.n, 0))::bigint
FROM shorturl s JOIN k ON k.key = s.key LEFT JOIN n ON n.key = s.key`, s.OrgID, s.CampaignID, s.NoCampaign, keys, through)
	if err != nil {
		return nil, fmt.Errorf("failed to query click totals: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var key string
		var n int64
		if err := rows.Scan(&key, &n); err != nil {
			return nil, fmt.Errorf("failed to read click totals: %w", err)
		}
		out[key] = int(n)
	}
	return out, rows.Err()
}
