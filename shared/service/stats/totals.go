package stats

import (
	"context"
	"fmt"
	"math"

	"github.com/lnk.by/shared/db"
)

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

// Any reports whether the link has any click limit set.
func (u LimitUsage) Any() bool { return u.Total != nil || u.Day != nil || u.Hour != nil }

// LinkCounts are one link's human clicks: lifetime, today and this hour (UTC, the click-limit windows), and
// the use of the click limits it has set (the same counts against each limit).
type LinkCounts struct {
	Total  int
	Today  int
	Hour   int
	Limits LimitUsage
}

// Counts returns the human clicks of every link in the scope (links without clicks included, as 0), in one
// query for a whole list of links instead of one Retrieve each:
//   - Total: lifetime, the months already dropped (shorturl.archived_clicks - archived_bot_clicks) plus the
//     kept click_event rows that aren't bots, as Retrieve's Total counts them (and as Analytics);
//   - Today / Hour: since the start of the current UTC day / hour (db.DayStartUTC, db.HourStartUTC);
//   - Limits: each set limit with those same counts, which is how the redirect counts them
//     (shorturl.RetrieveValidSQL: human clicks only, same windows).
//
// The caller decides which of these a plan may see.
func Counts(ctx context.Context, s Scope) (map[string]LinkCounts, error) {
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
	SELECT e.key, count(*) AS n,
		count(*) FILTER (WHERE e.ts >= `+db.DayStartUTC+`) AS d,
		count(*) FILTER (WHERE e.ts >= `+db.HourStartUTC+`) AS h
	FROM click_event e
	WHERE ($1::uuid IS NULL OR e.org_id = $1) AND NOT e.bot`+narrow+`
	GROUP BY e.key
)
SELECT s.key, (s.archived_clicks - s.archived_bot_clicks + COALESCE(n.n, 0))::bigint,
	COALESCE(n.d, 0)::bigint, COALESCE(n.h, 0)::bigint, s.total_limit, s.daily_limit, s.hourly_limit
FROM shorturl s JOIN k ON k.key = s.key LEFT JOIN n ON n.key = s.key`, s.OrgID, s.CampaignID, s.NoCampaign, keys)
	if err != nil {
		return nil, fmt.Errorf("failed to query click counts: %w", err)
	}
	defer rows.Close()
	use := func(limit int, used int64) *LimitUse {
		if limit == noLimit {
			return nil
		}
		return &LimitUse{Used: int(used), Limit: limit}
	}
	out := map[string]LinkCounts{}
	for rows.Next() {
		var key string
		var total, day, hour int64
		var totalLimit, dailyLimit, hourlyLimit int
		if err := rows.Scan(&key, &total, &day, &hour, &totalLimit, &dailyLimit, &hourlyLimit); err != nil {
			return nil, fmt.Errorf("failed to read click counts: %w", err)
		}
		out[key] = LinkCounts{
			Total: int(total), Today: int(day), Hour: int(hour),
			Limits: LimitUsage{Total: use(totalLimit, total), Day: use(dailyLimit, day), Hour: use(hourlyLimit, hour)},
		}
	}
	return out, rows.Err()
}
