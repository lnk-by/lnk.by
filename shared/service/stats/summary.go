package stats

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // IANA zones even where the OS has none (slim containers, Lambda)

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Scope selects the links a summary covers. OrgID nil means every link on the platform (superadmin).
// CampaignID / NoCampaign / Keys narrow it further.
type Scope struct {
	OrgID      *uuid.UUID
	CampaignID *uuid.UUID
	NoCampaign bool     // only links without a campaign
	Keys       []string // only these links (still within the org)
}

// SummaryQuery is one summary request: a scope, an inclusive range of local dates, and the viewer's zone.
type SummaryQuery struct {
	Scope
	From, To time.Time      // local dates (midnight) in Loc, inclusive
	Loc      *time.Location // viewer's time zone
	// HistoryDays is how far back the caller may see (-1 = unlimited); From is clamped to it.
	HistoryDays int
	// TopLinks bounds Links (the busiest first); 0 means 100.
	TopLinks int
	// QRStats adds the QR breakdowns (source and qr, per day) below level 3: the plan's qrStats switch.
	QRStats bool
}

// Summary is the click statistics of a scope over a date range, humans only (bots are counted
// separately in Bots), with day/hour series in the viewer's time zone.
type Summary struct {
	From        string `json:"from"`
	To          string `json:"to"`
	TZ          string `json:"tz"`
	HistoryFrom string `json:"historyFrom,omitempty"` // set when From was clamped by the plan's history limit
	DimsSince   string `json:"dimsSince,omitempty"`   // first day breakdowns exist (they start with analytics v2)

	Total int `json:"total"` // human clicks
	Bots  int `json:"bots"`

	ByDay      map[string]int            `json:"byDay,omitempty"`      // local date -> clicks
	ByHour     map[string]int            `json:"byHour,omitempty"`     // local hour of day "00".."23" -> clicks
	ByHourDate map[string][]int          `json:"byHourDate,omitempty"` // local date -> [24] clicks
	Dims       map[string]map[string]int `json:"dims,omitempty"`       // dim -> value -> clicks
	// DimsByDay splits the source (QR vs link), qr (code ref) and campaign tag breakdowns by day: dim -> value -> date
	// -> clicks. Dates are local from DimsHourlySince on and UTC days before it. Only values in Dims appear,
	// so a value folded into (other) there is folded here too.
	DimsByDay map[string]map[string]map[string]int `json:"dimsByDay,omitempty"`
	// DimsByHourDate and DimsByHour are the same breakdowns by local date and hour ([24] clicks) and by
	// local hour of day ("00".."23"), counted from DimsHourlySince on.
	DimsByHourDate  map[string]map[string]map[string][]int `json:"dimsByHourDate,omitempty"`
	DimsByHour      map[string]map[string]map[string]int   `json:"dimsByHour,omitempty"`
	DimsHourlySince string                                 `json:"dimsHourlySince,omitempty"` // local date the hourly breakdowns start

	Links     []LinkClicks     `json:"links"`
	LinkCount int              `json:"linkCount"` // links with clicks in range (Links may be cut to TopLinks)
	Campaigns []CampaignClicks `json:"campaigns"`
}

type LinkClicks struct {
	Key    string `json:"key"`
	Clicks int    `json:"clicks"`
}

type CampaignClicks struct {
	ID     *uuid.UUID `json:"id"` // nil: links without a campaign
	Clicks int        `json:"clicks"`
}

// dailyDims are the breakdowns also returned per day and hour (DimsByDay, DimsByHourDate, DimsByHour), for
// the time charts: the HourlyDims, which click_dim_hourly holds.
var dailyDims = func() map[string]bool {
	m := map[string]bool{}
	for _, d := range HourlyDims {
		m[d] = true
	}
	return m
}()

// maxDimValues bounds each breakdown in a response; the long tail is summed into (other).
const maxDimValues = 100

// MaxRangeDays bounds a summary's range.
const MaxRangeDays = 731

// ParseRange validates a request's from/to (YYYY-MM-DD, local dates) and tz; empty from/to mean the
// last 30 days ending today in tz.
func ParseRange(from, to, tz string) (time.Time, time.Time, *time.Location, error) {
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.Time{}, time.Time{}, nil, fmt.Errorf("%w: unknown time zone %q", service.ErrValidation, tz)
	}
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	parse := func(s string, def time.Time) (time.Time, error) {
		if s == "" {
			return def, nil
		}
		t, err := time.ParseInLocation(time.DateOnly, s, loc)
		if err != nil {
			return time.Time{}, fmt.Errorf("%w: bad date %q (want YYYY-MM-DD)", service.ErrValidation, s)
		}
		return t, nil
	}
	t, err := parse(to, today)
	if err != nil {
		return time.Time{}, time.Time{}, nil, err
	}
	f, err := parse(from, t.AddDate(0, 0, -29))
	if err != nil {
		return time.Time{}, time.Time{}, nil, err
	}
	if f.After(t) {
		return time.Time{}, time.Time{}, nil, fmt.Errorf("%w: from is after to", service.ErrValidation)
	}
	if t.Sub(f) > MaxRangeDays*24*time.Hour {
		return time.Time{}, time.Time{}, nil, fmt.Errorf("%w: range longer than %d days", service.ErrValidation, MaxRangeDays)
	}
	return f, t, loc, nil
}

// scopeCTE selects the scope's links: k(key, campaign_id). Arguments $1 org, $2 campaign, $3 no-campaign,
// $4 keys (NULL = all).
const scopeCTE = `k AS (
	SELECT s.key, s.campaign_id FROM shorturl s
	WHERE ($1::uuid IS NULL OR s.organization_id = $1)
	  AND ($2::uuid IS NULL OR s.campaign_id = $2)
	  AND (NOT $3::bool OR s.campaign_id IS NULL)
	  AND ($4::text[] IS NULL OR s.key = ANY($4))
)`

// hoursCTE turns the scope's hourly rows (and bot rows) into one row per link and UTC hour, with the
// hour as a timestamp in the viewer's zone: hrs(key, lt, n, bots). $5 zone, $6/$7 the UTC dates that can
// hold the range, $8/$9 the local range [from, to+1day).
func hoursCTE() string {
	vals := make([]string, 24)
	for h := 0; h < 24; h++ {
		vals[h] = fmt.Sprintf("(%d, h.hour%02d, COALESCE(b.hour%02d, 0))", h, h, h)
	}
	return `hrs AS (
	SELECT h.key, ((h.bucket_date + x.hr * interval '1 hour') AT TIME ZONE 'UTC') AT TIME ZONE $5 AS lt, x.n, x.bots
	FROM hourly_count h
	JOIN k ON k.key = h.key
	LEFT JOIN bot_hourly_count b ON b.key = h.key AND b.bucket_date = h.bucket_date
	CROSS JOIN LATERAL (VALUES ` + strings.Join(vals, ", ") + `) AS x(hr, n, bots)
	WHERE h.bucket_date BETWEEN $6::date AND $7::date AND x.n > 0
), r AS (
	SELECT * FROM hrs WHERE lt >= $8::timestamp AND lt < $9::timestamp
)`
}

// Summarize computes a Summary. levels: 1 totals, 2 +days, 3 +hours and breakdowns (the plan's statsLevel).
func Summarize(ctx context.Context, q SummaryQuery, level int) (*Summary, error) {
	if q.Loc == nil {
		q.Loc = time.UTC
	}
	out := &Summary{TZ: q.Loc.String(), Links: []LinkClicks{}, Campaigns: []CampaignClicks{}}
	out.HistoryFrom = ClampHistory(&q)
	out.From, out.To = q.From.Format(time.DateOnly), q.To.Format(time.DateOnly)
	if level < 1 {
		return out, nil
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var keys any // NULL = no key filter
	if q.Keys != nil {
		keys = q.Keys
	}
	end := q.To.AddDate(0, 0, 1)
	// UTC dates whose hours can fall in the local range (zones are within ±14h of UTC).
	args := []any{q.OrgID, q.CampaignID, q.NoCampaign, keys, q.Loc.String(),
		q.From.UTC().AddDate(0, 0, -1).Format(time.DateOnly), end.UTC().Format(time.DateOnly),
		q.From.Format("2006-01-02 15:04:05"), end.Format("2006-01-02 15:04:05")}
	with := "WITH " + scopeCTE + ", " + hoursCTE()

	if err := series(ctx, conn, with, args, out, level); err != nil {
		return nil, err
	}
	if err := perLink(ctx, conn, with, args, out, q.TopLinks); err != nil {
		return nil, err
	}
	switch {
	case level >= 3:
		if err := dims(ctx, conn, args, q, out, nil, true); err != nil {
			return nil, err
		}
	case level >= 1 && q.QRStats:
		// QR statistics on their own: only the QR breakdowns, per day (hours need level 3)
		if err := dims(ctx, conn, args, q, out, []string{DimSource, DimQR}, false); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// series fills Total, Bots and (by level) the day and hour series.
func series(ctx context.Context, conn *pgxpool.Conn, with string, args []any, out *Summary, level int) error {
	rows, err := conn.Query(ctx, with+`
SELECT to_char(lt, 'YYYY-MM-DD'), extract(hour FROM lt)::int, sum(n)::int, sum(bots)::int FROM r GROUP BY 1, 2`, args...)
	if err != nil {
		return fmt.Errorf("failed to query click series: %w", err)
	}
	defer rows.Close()
	byHourDate := map[string][]int{}
	for rows.Next() {
		var date string
		var hour, n, bots int
		if err := rows.Scan(&date, &hour, &n, &bots); err != nil {
			return fmt.Errorf("failed to read click series: %w", err)
		}
		humans := max(n-bots, 0)
		out.Total += humans
		out.Bots += min(bots, n)
		if humans == 0 {
			continue
		}
		if byHourDate[date] == nil {
			byHourDate[date] = make([]int, 24)
		}
		byHourDate[date][hour] += humans
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if level >= 2 {
		out.ByDay = map[string]int{}
		for d, hours := range byHourDate {
			for _, n := range hours {
				out.ByDay[d] += n
			}
		}
	}
	if level >= 3 {
		out.ByHourDate = byHourDate
		out.ByHour = map[string]int{}
		for _, hours := range byHourDate {
			for h, n := range hours {
				if n > 0 {
					out.ByHour[fmt.Sprintf("%02d", h)] += n
				}
			}
		}
	}
	return nil
}

// perLink fills Links (busiest first, cut to top) and Campaigns.
func perLink(ctx context.Context, conn *pgxpool.Conn, with string, args []any, out *Summary, top int) error {
	rows, err := conn.Query(ctx, with+`
SELECT r.key, k.campaign_id, sum(r.n - r.bots)::int AS c FROM r JOIN k ON k.key = r.key
GROUP BY r.key, k.campaign_id HAVING sum(r.n - r.bots) > 0 ORDER BY c DESC, r.key`, args...)
	if err != nil {
		return fmt.Errorf("failed to query per-link clicks: %w", err)
	}
	defer rows.Close()
	if top <= 0 {
		top = 100
	}
	camp := map[uuid.UUID]int{}
	none := 0
	for rows.Next() {
		var l LinkClicks
		var cid *uuid.UUID
		if err := rows.Scan(&l.Key, &cid, &l.Clicks); err != nil {
			return fmt.Errorf("failed to read per-link clicks: %w", err)
		}
		out.LinkCount++
		if len(out.Links) < top {
			out.Links = append(out.Links, l)
		}
		if cid == nil {
			none += l.Clicks
		} else {
			camp[*cid] += l.Clicks
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, n := range camp {
		out.Campaigns = append(out.Campaigns, CampaignClicks{ID: &id, Clicks: n})
	}
	if none > 0 {
		out.Campaigns = append(out.Campaigns, CampaignClicks{Clicks: none})
	}
	sort.Slice(out.Campaigns, func(i, j int) bool { return out.Campaigns[i].Clicks > out.Campaigns[j].Clicks })
	return nil
}

// dims fills the breakdowns. They are stored per UTC day, so the local range is read as UTC days; with a
// non-UTC zone the edges can be off by the zone's offset. The source, qr and tag breakdowns are also stored per
// UTC hour (click_dim_hourly, from migration 0035 on): from the first full day of those, their per-day
// series is built from the hours in the viewer's zone, and their hour series come only from there.
//
// only limits the dims (nil = all); hours=false leaves the hour series out (DimsByHourDate, DimsByHour),
// though the per-day series still come from the hours where they exist.
func dims(ctx context.Context, conn *pgxpool.Conn, args []any, q SummaryQuery, out *Summary, only []string, hours bool) error {
	dayArgs := append(append([]any{}, args[:4]...), q.From.Format(time.DateOnly), q.To.Format(time.DateOnly), only)
	rows, err := conn.Query(ctx, "WITH "+scopeCTE+`
SELECT d.dim, d.value, d.day, sum(d.clicks)::int FROM click_dim_daily d JOIN k ON k.key = d.key
WHERE d.day BETWEEN $5::date AND $6::date AND ($7::text[] IS NULL OR d.dim = ANY($7)) GROUP BY 1, 2, 3`, dayArgs...)
	if err != nil {
		return fmt.Errorf("failed to query breakdowns: %w", err)
	}
	defer rows.Close()
	type dayRow struct {
		dim, value string
		day        time.Time
		n          int
	}
	all := map[string]map[string]int{}
	var daily []dayRow // only the dims in dailyDims
	for rows.Next() {
		var r dayRow
		if err := rows.Scan(&r.dim, &r.value, &r.day, &r.n); err != nil {
			return fmt.Errorf("failed to read breakdowns: %w", err)
		}
		if all[r.dim] == nil {
			all[r.dim] = map[string]int{}
		}
		all[r.dim][r.value] += r.n
		if dailyDims[r.dim] {
			daily = append(daily, r)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	out.Dims = map[string]map[string]int{}
	for dim, m := range all {
		out.Dims[dim] = topN(m, maxDimValues)
	}
	// a value folded into (other) in Dims is folded in the series too (only a cut dim folds: a value can
	// have hours in range while its UTC days are not)
	kept := func(dim, value string) string {
		if _, ok := out.Dims[dim][value]; !ok && len(all[dim]) > maxDimValues {
			return ValueOther
		}
		return value
	}

	// the hourly breakdowns start with migration 0035; days before the first full one come from daily rows
	var hoursSince *time.Time
	if err := conn.QueryRow(ctx, "SELECT min(at) FROM click_dim_hourly").Scan(&hoursSince); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("failed to read hourly breakdown start: %w", err)
	}
	cutoff := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC) // no hourly rows: daily rows only
	if hoursSince != nil {
		cutoff = hoursSince.Truncate(24 * time.Hour)
		if !cutoff.Equal(*hoursSince) {
			cutoff = cutoff.AddDate(0, 0, 1)
		}
		out.DimsHourlySince = hoursSince.In(q.Loc).Format(time.DateOnly)
	}

	add3 := func(m map[string]map[string]map[string]int, dim, value, k string, n int) {
		if m[dim] == nil {
			m[dim] = map[string]map[string]int{}
		}
		if m[dim][value] == nil {
			m[dim][value] = map[string]int{}
		}
		m[dim][value][k] += n
	}
	byDay := map[string]map[string]map[string]int{}
	for _, r := range daily {
		if r.day.Before(cutoff) {
			add3(byDay, r.dim, kept(r.dim, r.value), r.day.Format(time.DateOnly), r.n)
		}
	}

	if hoursSince != nil {
		hrs, err := conn.Query(ctx, "WITH "+scopeCTE+`, h AS (
	SELECT h.dim, h.value, h.at, ((h.at AT TIME ZONE 'UTC') AT TIME ZONE $5) AS lt, h.clicks
	FROM click_dim_hourly h JOIN k ON k.key = h.key
	WHERE h.at >= $6::date AND h.at < $7::date + 1
)
SELECT dim, value, to_char(lt, 'YYYY-MM-DD'), extract(hour FROM lt)::int, at >= $10::timestamp, sum(clicks)::int
FROM h WHERE lt >= $8::timestamp AND lt < $9::timestamp GROUP BY 1, 2, 3, 4, 5`,
			append(append([]any{}, args...), cutoff.Format("2006-01-02 15:04:05"))...)
		if err != nil {
			return fmt.Errorf("failed to query hourly breakdowns: %w", err)
		}
		defer hrs.Close()
		if hours {
			out.DimsByHourDate = map[string]map[string]map[string][]int{}
			out.DimsByHour = map[string]map[string]map[string]int{}
		}
		for hrs.Next() {
			var dim, value, date string
			var hour, n int
			var full bool
			if err := hrs.Scan(&dim, &value, &date, &hour, &full, &n); err != nil {
				return fmt.Errorf("failed to read hourly breakdowns: %w", err)
			}
			value = kept(dim, value)
			if full {
				add3(byDay, dim, value, date, n)
			}
			if !hours {
				continue
			}
			if out.DimsByHourDate[dim] == nil {
				out.DimsByHourDate[dim] = map[string]map[string][]int{}
			}
			if out.DimsByHourDate[dim][value] == nil {
				out.DimsByHourDate[dim][value] = map[string][]int{}
			}
			if out.DimsByHourDate[dim][value][date] == nil {
				out.DimsByHourDate[dim][value][date] = make([]int, 24)
			}
			out.DimsByHourDate[dim][value][date][hour] += n
			add3(out.DimsByHour, dim, value, fmt.Sprintf("%02d", hour), n)
		}
		if err := hrs.Err(); err != nil {
			return err
		}
	}
	if len(byDay) > 0 {
		out.DimsByDay = byDay
	}

	var since *time.Time
	switch err := conn.QueryRow(ctx, "SELECT min(day) FROM click_dim_daily").Scan(&since); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("failed to read breakdown start: %w", err)
	case since != nil:
		out.DimsSince = since.Format(time.DateOnly)
	}
	return nil
}

// topN keeps the n largest values and sums the rest into (other).
func topN(m map[string]int, n int) map[string]int {
	if len(m) <= n {
		return m
	}
	type kv struct {
		k string
		v int
	}
	s := make([]kv, 0, len(m))
	for k, v := range m {
		s = append(s, kv{k, v})
	}
	sort.Slice(s, func(i, j int) bool { return s[i].v > s[j].v || (s[i].v == s[j].v && s[i].k < s[j].k) })
	out := make(map[string]int, n+1)
	for i, e := range s {
		if i < n && e.k != ValueOther {
			out[e.k] = e.v
		} else {
			out[ValueOther] += e.v
		}
	}
	return out
}
