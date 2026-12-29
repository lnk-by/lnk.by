package stats

import (
	"context"
	"fmt"
	"math"

	"github.com/lnk.by/shared/db"
)

// Totals returns the lifetime human clicks of every link in the scope (links without clicks included, as
// 0): the months already dropped (shorturl.archived_clicks - archived_bot_clicks) plus the kept click_event
// rows that aren't bots, as Retrieve's Total counts them (and as Analytics, which excludes bots). One query for a whole list of links, instead of one Retrieve each.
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
	WHERE ($1::uuid IS NULL OR e.org_id = $1) AND NOT e.bot`+narrow+`
	GROUP BY e.key
)
SELECT s.key, (s.archived_clicks - s.archived_bot_clicks + COALESCE(n.n, 0))::bigint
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

// noLimit is a click limit that isn't set (math.MaxInt32, shorturl's column default).
const noLimit = math.MaxInt32

// LimitUse is how much of one click limit is used: human clicks counted against it, and the limit.
type LimitUse struct {
	Used  int `json:"used"`
	Limit int `json:"limit"`
}

// LimitUsage is the use of a link's click limits; a limit that isn't set is nil.
type LimitUsage struct {
	Total *LimitUse `json:"total,omitempty"`
	Day   *LimitUse `json:"day,omitempty"`
	Hour  *LimitUse `json:"hour,omitempty"`
}

// LimitUsages returns the click-limit use of every link in the scope that has a limit set (links without
// limits are left out), counted as the redirect counts them (shorturl.RetrieveValidSQL): human clicks only,
// the lifetime total with the dropped months' human clicks (archived_clicks - archived_bot_clicks), today
// and this hour in UTC. One query for a whole list; only the limits that are set read click rows.
func LimitUsages(ctx context.Context, s Scope) (map[string]LimitUsage, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var keys any // NULL = no key filter
	if s.Keys != nil {
		keys = s.Keys
	}
	rows, err := conn.Query(ctx, `WITH `+scopeCTE+`
SELECT s.key, s.total_limit, s.daily_limit, s.hourly_limit,
	CASE WHEN s.total_limit = $5 THEN 0
		ELSE s.archived_clicks - s.archived_bot_clicks + (SELECT count(*) FROM click_event c WHERE c.key = s.key AND NOT c.bot) END,
	CASE WHEN s.daily_limit = $5 THEN 0
		ELSE (SELECT count(*) FROM click_event c WHERE c.key = s.key AND NOT c.bot
		      AND c.ts >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC') END,
	CASE WHEN s.hourly_limit = $5 THEN 0
		ELSE (SELECT count(*) FROM click_event c WHERE c.key = s.key AND NOT c.bot
		      AND c.ts >= date_trunc('hour', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC') END
FROM shorturl s JOIN k ON k.key = s.key
WHERE s.total_limit <> $5 OR s.daily_limit <> $5 OR s.hourly_limit <> $5`, s.OrgID, s.CampaignID, s.NoCampaign, keys, noLimit)
	if err != nil {
		return nil, fmt.Errorf("failed to query click-limit use: %w", err)
	}
	defer rows.Close()
	out := map[string]LimitUsage{}
	for rows.Next() {
		var key string
		var total, day, hour int
		var usedTotal, usedDay, usedHour int64
		if err := rows.Scan(&key, &total, &day, &hour, &usedTotal, &usedDay, &usedHour); err != nil {
			return nil, fmt.Errorf("failed to read click-limit use: %w", err)
		}
		use := func(limit int, used int64) *LimitUse {
			if limit == noLimit {
				return nil
			}
			return &LimitUse{Used: int(used), Limit: limit}
		}
		out[key] = LimitUsage{Total: use(total, usedTotal), Day: use(day, usedDay), Hour: use(hour, usedHour)}
	}
	return out, rows.Err()
}
