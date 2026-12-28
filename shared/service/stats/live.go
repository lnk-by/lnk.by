package stats

import (
	"context"
	"fmt"
	"time"

	"github.com/lnk.by/shared/db"
)

// Live view and link decay (docs/ANALYTICS.md, "More analytics"). Both read click_event through clicksCTE
// like every other statistic.

// LiveMinutes is the live view's window.
const LiveMinutes = 60

// Live is the clicks of a scope in the last hour, per minute (humans; bots counted apart).
type Live struct {
	From    time.Time `json:"from"`    // the first minute's start (UTC); Minutes[i] is From + i minutes
	Minutes []int     `json:"minutes"` // LiveMinutes human clicks, oldest first; the last is the current minute
	Total   int       `json:"total"`   // human clicks in the window
	Bots    int       `json:"bots"`
}

// LiveClicks counts s's clicks in the LiveMinutes minutes ending with the current minute of now. The range
// is the last hour only, so the query touches the current month's partition (and the previous one in the
// first hour of a month) through the (org_id, ts) / (key, ts) indexes.
func LiveClicks(ctx context.Context, s Scope, now time.Time) (*Live, error) {
	to := now.UTC().Truncate(time.Minute).Add(time.Minute)
	from := to.Add(-LiveMinutes * time.Minute)
	out := &Live{From: from, Minutes: make([]int, LiveMinutes)}

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, clicksCTE(s)+`
SELECT extract(epoch FROM date_trunc('minute', ts))::bigint, count(*) FILTER (WHERE NOT bot)::int, count(*) FILTER (WHERE bot)::int
FROM c GROUP BY 1`, scopeArgs(s, time.UTC, from, to)...)
	if err != nil {
		return nil, fmt.Errorf("failed to query live clicks: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var epoch int64
		var humans, bots int
		if err := rows.Scan(&epoch, &humans, &bots); err != nil {
			return nil, fmt.Errorf("failed to read live clicks: %w", err)
		}
		if i := int((epoch - from.Unix()) / 60); i >= 0 && i < LiveMinutes {
			out.Minutes[i] += humans
		}
		out.Total += humans
		out.Bots += bots
	}
	return out, rows.Err()
}

// Decay bounds.
const (
	DefaultDecayDays = 90
	MaxDecayDays     = 365
)

// Decay is a scope's human clicks in a range by the age of their link when clicked: ByAge[a] counts clicks
// made a whole days (24 h) after the link was created, summed over the scope's links. Clicks of links older
// than MaxAge days fall into Older. The half-life (the age by which half of the clicks happened) is left to
// the reader (web: lib/decay.ts), as it depends on whether Older counts.
type Decay struct {
	MaxAge int   `json:"maxAge"`
	ByAge  []int `json:"byAge"` // MaxAge+1 entries, age 0..MaxAge
	Older  int   `json:"older"` // clicks at an age above MaxAge
	Total  int   `json:"total"` // human clicks in the range (sum of ByAge and Older)
	Links  int   `json:"links"` // links with clicks in the range
}

// DecayCurve computes q's Decay (call ClampHistory first). maxAge outside 1..MaxDecayDays means
// DefaultDecayDays.
func DecayCurve(ctx context.Context, q SummaryQuery, maxAge int) (*Decay, error) {
	if q.Loc == nil {
		q.Loc = time.UTC
	}
	if maxAge < 1 || maxAge > MaxDecayDays {
		maxAge = DefaultDecayDays
	}
	out := &Decay{MaxAge: maxAge, ByAge: make([]int, maxAge+1)}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	args := clickArgs(q)
	// a click logged before its link's created_at (a clock skew, a re-created custom key) is age 0
	rows, err := conn.Query(ctx, clicksCTE(q.Scope)+`, a AS (
	SELECT c.key, LEAST(GREATEST(0, floor(extract(epoch FROM c.ts - s.created_at) / 86400)), $`+fmt.Sprint(len(args)+1)+`::int + 1)::int AS age
	FROM c JOIN shorturl s ON s.key = c.key
	WHERE NOT c.bot
)
SELECT GROUPING(age), age, count(*)::int, count(DISTINCT key)::int FROM a GROUP BY GROUPING SETS ((age), ())`,
		append(args, maxAge)...)
	if err != nil {
		return nil, fmt.Errorf("failed to query link decay: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var grouping, n, links int
		var age *int
		if err := rows.Scan(&grouping, &age, &n, &links); err != nil {
			return nil, fmt.Errorf("failed to read link decay: %w", err)
		}
		switch {
		case grouping == 1:
			out.Total, out.Links = n, links
		case *age > maxAge:
			out.Older += n
		default:
			out.ByAge[*age] += n
		}
	}
	return out, rows.Err()
}
