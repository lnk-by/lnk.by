package stats

import (
	"context"
	"fmt"

	"github.com/lnk.by/shared/db"
)

// Totals returns the lifetime clicks of every link in the scope (links without clicks included, as 0):
// the months already dropped (shorturl.archived_clicks) plus the kept click_event rows, bots included,
// as Retrieve's Total counts them. One query for a whole list of links, instead of one Retrieve each.
func Totals(ctx context.Context, s Scope) (map[string]int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	narrow := ""
	if s.CampaignID != nil || s.NoCampaign || s.Keys != nil {
		narrow = " AND e.key IN (SELECT key FROM k)"
	}
	var keys any // NULL = no key filter
	if s.Keys != nil {
		keys = s.Keys
	}
	rows, err := conn.Query(ctx, `WITH `+scopeCTE+`, n AS (
	SELECT e.key, count(*) AS n FROM click_event e
	WHERE ($1::uuid IS NULL OR e.org_id = $1)`+narrow+`
	GROUP BY e.key
)
SELECT s.key, (s.archived_clicks + COALESCE(n.n, 0))::bigint
FROM shorturl s JOIN k ON k.key = s.key LEFT JOIN n ON n.key = s.key`, s.OrgID, s.CampaignID, s.NoCampaign, keys)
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
