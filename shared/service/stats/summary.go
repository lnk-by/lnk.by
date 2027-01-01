package stats

import (
	"context"
	"fmt"
	"sort"
	"time"
	_ "time/tzdata" // IANA zones even where the OS has none (slim containers, Lambda)

	"github.com/gofrs/uuid"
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
	// Filters narrows the clicks to some breakdown values (drill-down); nil = all clicks.
	Filters Filters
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
	// CityStats adds the city breakdown (DimCity), at any level: the plan's cityStats switch. Without it the
	// summary has no cities, and an export no city rows.
	CityStats bool
	// Series asks for one breakdown over time (Summary.Series, level 3): a dimension name, "" = none.
	// SeriesTop is how many of its values to chart (0 = DefaultSeriesTop).
	Series    string
	SeriesTop int
}

// Summary is the click statistics of a scope over a date range, humans only (bots are counted
// separately in Bots), with day/hour series in the viewer's time zone.
type Summary struct {
	From        string `json:"from"`
	To          string `json:"to"`
	TZ          string `json:"tz"`
	HistoryFrom string `json:"historyFrom,omitempty"` // set when From was clamped by the plan's history limit

	Total int `json:"total"` // human clicks
	Bots  int `json:"bots"`

	// Visitors are the distinct anonymous visitor codes of the human clicks in range, and Returning those
	// of them seen on an earlier day. A code lives one counting period, so a range spanning periods counts
	// a person once per period (VisitorPeriods). Clicks without a code are not counted.
	Visitors       int                 `json:"visitors"`
	Returning      int                 `json:"returning"`
	VisitorPeriods []VisitorPeriodSpan `json:"visitorPeriods,omitempty"` // the periods overlapping the range (one organization's)

	ByDay      map[string]int            `json:"byDay,omitempty"`      // local date -> clicks
	ByHour     map[string]int            `json:"byHour,omitempty"`     // local hour of day "00".."23" -> clicks
	ByHourDate map[string][]int          `json:"byHourDate,omitempty"` // local date -> [24] clicks
	Dims       map[string]map[string]int `json:"dims,omitempty"`       // dim -> value -> clicks
	// DimsByDay splits the source (QR vs link), qr (code ref) and campaign tag breakdowns (HourlyDims) by
	// local date: dim -> value -> date -> clicks. Only values in Dims appear, so a value folded into (other)
	// there is folded here too.
	DimsByDay map[string]map[string]map[string]int `json:"dimsByDay,omitempty"`
	// DimsByHourDate and DimsByHour are the same breakdowns by local date and hour ([24] clicks) and by
	// local hour of day ("00".."23").
	DimsByHourDate map[string]map[string]map[string][]int `json:"dimsByHourDate,omitempty"`
	DimsByHour     map[string]map[string]map[string]int   `json:"dimsByHour,omitempty"`

	Links     []LinkClicks     `json:"links"`
	LinkCount int              `json:"linkCount"` // links with clicks in range (Links may be cut to TopLinks)
	Campaigns []CampaignClicks `json:"campaigns"`

	// Series is the breakdown asked for with SummaryQuery.Series, over time (level 3).
	Series *DimSeries `json:"series,omitempty"`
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
// the time charts: the HourlyDims.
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

// VisitorPeriodSpan is one counting period of an organization.
type VisitorPeriodSpan struct {
	Period Period    `json:"period"`
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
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

	with, args := clicksCTE(q.Scope), clickArgs(q)
	if err := series(ctx, conn, with, args, out, level); err != nil {
		return nil, err
	}
	if err := perLink(ctx, conn, with, args, out, q.TopLinks); err != nil {
		return nil, err
	}
	if only, ok := summaryDims(q, level); ok {
		if err := dims(ctx, conn, with, args, out, only, level >= 3); err != nil {
			return nil, err
		}
	}
	if level >= 3 && q.Series != "" && (q.Series != DimCity || q.CityStats) {
		hours := q.To.Sub(q.From) < SeriesHourDays*24*time.Hour
		if out.Series, err = dimSeries(ctx, conn, with, args, q.Series, q.SeriesTop, hours); err != nil {
			return nil, err
		}
	}
	// after the breakdowns: their maps are made there
	if err := visitors(ctx, conn, q, out, level >= 3); err != nil {
		return nil, err
	}
	return out, nil
}

// summaryDims are the breakdowns a summary computes (nil = all) and whether it has any: every dimension at
// level 3, below it the QR breakdowns with the qrStats switch (per day; hours need level 3); the city
// breakdown only with the cityStats switch, at any level.
func summaryDims(q SummaryQuery, level int) ([]string, bool) {
	if level >= 3 {
		if q.CityStats {
			return nil, true
		}
		return without(Dims, DimCity), true
	}
	var only []string
	if q.QRStats {
		only = append(only, DimSource, DimQR)
	}
	if q.CityStats {
		only = append(only, DimCity)
	}
	return only, len(only) > 0
}

func without(list []string, drop string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != drop {
			out = append(out, v)
		}
	}
	return out
}

// series fills Total, Bots and (by level) the day and hour series.
func series(ctx context.Context, conn *pgxpool.Conn, with string, args []any, out *Summary, level int) error {
	rows, err := conn.Query(ctx, with+`
SELECT lt::date, extract(hour FROM lt)::int, count(*) FILTER (WHERE NOT bot), count(*) FILTER (WHERE bot)
FROM c GROUP BY 1, 2`, args...)
	if err != nil {
		return fmt.Errorf("failed to query click series: %w", err)
	}
	defer rows.Close()
	byHourDate := map[string][]int{}
	for rows.Next() {
		var day time.Time
		var hour, humans, bots int
		if err := rows.Scan(&day, &hour, &humans, &bots); err != nil {
			return fmt.Errorf("failed to read click series: %w", err)
		}
		out.Total += humans
		out.Bots += bots
		if humans == 0 {
			continue
		}
		date := day.Format(time.DateOnly)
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
SELECT c.key, s.campaign_id, count(*)::int AS n FROM c JOIN shorturl s ON s.key = c.key
WHERE NOT c.bot GROUP BY c.key, s.campaign_id ORDER BY n DESC, c.key`, args...)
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

// dims fills the breakdowns (humans only): Dims for every dimension, and for the HourlyDims also the
// series by local date (DimsByDay) and, with hours, by local date and hour and by hour of day.
//
// only limits the dims (nil = all).
func dims(ctx context.Context, conn *pgxpool.Conn, with string, args []any, out *Summary, only []string, hours bool) error {
	var onlyArg any
	if only != nil {
		onlyArg = only
	}
	rows, err := conn.Query(ctx, with+`
SELECT d.dim, d.value,
       CASE WHEN d.dim = ANY($9) THEN c.lt::date END,
       CASE WHEN d.dim = ANY($9) THEN extract(hour FROM c.lt)::int END,
       count(*)::int
FROM c `+dimsLateral+`
WHERE NOT c.bot AND d.value IS NOT NULL AND ($10::text[] IS NULL OR d.dim = ANY($10))
GROUP BY 1, 2, 3, 4`, append(append([]any{}, args...), HourlyDims, onlyArg)...)
	if err != nil {
		return fmt.Errorf("failed to query breakdowns: %w", err)
	}
	defer rows.Close()
	type cell struct {
		dim, value string
		date       string
		hour       int
		n          int
	}
	all := map[string]map[string]int{}
	var timed []cell
	for rows.Next() {
		var c cell
		var day *time.Time
		var hour *int
		if err := rows.Scan(&c.dim, &c.value, &day, &hour, &c.n); err != nil {
			return fmt.Errorf("failed to read breakdowns: %w", err)
		}
		if all[c.dim] == nil {
			all[c.dim] = map[string]int{}
		}
		all[c.dim][c.value] += c.n
		if day != nil && hour != nil {
			c.date, c.hour = day.Format(time.DateOnly), *hour
			timed = append(timed, c)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	out.Dims = map[string]map[string]int{}
	for dim, m := range all {
		out.Dims[dim] = topN(m, maxDimValues)
	}
	// a value folded into (other) in Dims is folded in the series too
	kept := func(dim, value string) string {
		if _, ok := out.Dims[dim][value]; !ok {
			return ValueOther
		}
		return value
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
	if hours {
		out.DimsByHourDate = map[string]map[string]map[string][]int{}
		out.DimsByHour = map[string]map[string]map[string]int{}
	}
	for _, c := range timed {
		if !dailyDims[c.dim] {
			continue
		}
		value := kept(c.dim, c.value)
		add3(byDay, c.dim, value, c.date, c.n)
		if !hours {
			continue
		}
		if out.DimsByHourDate[c.dim] == nil {
			out.DimsByHourDate[c.dim] = map[string]map[string][]int{}
		}
		if out.DimsByHourDate[c.dim][value] == nil {
			out.DimsByHourDate[c.dim][value] = map[string][]int{}
		}
		if out.DimsByHourDate[c.dim][value][c.date] == nil {
			out.DimsByHourDate[c.dim][value][c.date] = make([]int, 24)
		}
		out.DimsByHourDate[c.dim][value][c.date][c.hour] += c.n
		add3(out.DimsByHour, c.dim, value, fmt.Sprintf("%02d", c.hour), c.n)
	}
	if len(byDay) > 0 {
		out.DimsByDay = byDay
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

// visitors fills Visitors, Returning and VisitorPeriods and, with series, the DimVisitors "breakdown" by
// local date, date and hour, and hour of day. A visitor is returning in a bucket when its code was first
// seen on an earlier local day; the first sighting is looked for from the start of the earliest counting
// period overlapping the range, as a code never outlives its period.
func visitors(ctx context.Context, conn *pgxpool.Conn, q SummaryQuery, out *Summary, series bool) error {
	args := clickArgs(q)
	from, to := args[5].(time.Time), args[6].(time.Time)
	spans, lookback, err := visitorSpans(ctx, conn, q.OrgID, from, to)
	if err != nil {
		return err
	}
	if q.OrgID != nil {
		out.VisitorPeriods = spans
	}
	keyFilter := ""
	if q.CampaignID != nil || q.NoCampaign || q.Keys != nil {
		keyFilter = " AND e.key IN (SELECT key FROM k)"
	}
	rows, err := conn.Query(ctx, clicksCTE(q.Scope)+`, fs AS (
	SELECT e.visitor, min((e.ts AT TIME ZONE $5)::date) AS first_day
	FROM click_event e
	WHERE e.ts >= $9 AND e.ts < $7 AND ($1::uuid IS NULL OR e.org_id = $1) AND NOT e.bot AND e.visitor IS NOT NULL`+keyFilter+`
	GROUP BY e.visitor
), v AS (
	SELECT c.lt::date AS d, extract(hour FROM c.lt)::int AS h, c.visitor, fs.first_day < c.lt::date AS ret
	FROM c JOIN fs ON fs.visitor = c.visitor
	WHERE NOT c.bot
)
SELECT GROUPING(d, h), d, h, count(DISTINCT visitor)::int, (count(DISTINCT visitor) FILTER (WHERE ret))::int
FROM v GROUP BY GROUPING SETS ((d, h), (d), (h), ())`, append(args, lookback)...)
	if err != nil {
		return fmt.Errorf("failed to query visitors: %w", err)
	}
	defer rows.Close()
	type cell struct{ unique, returning int }
	byDay, byHour := map[string]cell{}, map[int]cell{}
	byHourDate := map[string]map[int]cell{}
	for rows.Next() {
		var grouping int
		var d *time.Time
		var h *int
		var c cell
		if err := rows.Scan(&grouping, &d, &h, &c.unique, &c.returning); err != nil {
			return fmt.Errorf("failed to read visitors: %w", err)
		}
		switch grouping { // a bit per column left out of the grouping: d = 2, h = 1
		case 0:
			date := d.Format(time.DateOnly)
			if byHourDate[date] == nil {
				byHourDate[date] = map[int]cell{}
			}
			byHourDate[date][*h] = c
		case 1:
			byDay[d.Format(time.DateOnly)] = c
		case 2:
			byHour[*h] = c
		case 3:
			out.Visitors, out.Returning = c.unique, c.returning
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !series || out.Visitors == 0 {
		return nil
	}
	if out.Dims == nil {
		out.Dims = map[string]map[string]int{}
	}
	out.Dims[DimVisitors] = map[string]int{ValueUnique: out.Visitors, ValueReturning: out.Returning}
	if out.DimsByDay == nil {
		out.DimsByDay = map[string]map[string]map[string]int{}
	}
	if out.DimsByHourDate == nil {
		out.DimsByHourDate = map[string]map[string]map[string][]int{}
	}
	if out.DimsByHour == nil {
		out.DimsByHour = map[string]map[string]map[string]int{}
	}
	days := map[string]map[string]int{ValueUnique: {}, ValueReturning: {}}
	for date, c := range byDay {
		days[ValueUnique][date] = c.unique
		if c.returning > 0 {
			days[ValueReturning][date] = c.returning
		}
	}
	out.DimsByDay[DimVisitors] = days
	hourDates := map[string]map[string][]int{ValueUnique: {}, ValueReturning: {}}
	for date, hours := range byHourDate {
		u, r := make([]int, 24), make([]int, 24)
		for h, c := range hours {
			u[h], r[h] = c.unique, c.returning
		}
		hourDates[ValueUnique][date], hourDates[ValueReturning][date] = u, r
	}
	out.DimsByHourDate[DimVisitors] = hourDates
	hours := map[string]map[string]int{ValueUnique: {}, ValueReturning: {}}
	for h, c := range byHour {
		hours[ValueUnique][fmt.Sprintf("%02d", h)] = c.unique
		if c.returning > 0 {
			hours[ValueReturning][fmt.Sprintf("%02d", h)] = c.returning
		}
	}
	out.DimsByHour[DimVisitors] = hours
	return nil
}

// visitorSpans lists an organization's counting periods overlapping [from, to) and the start of the earliest
// (for the platform, nil, only that start), never more than a year before from.
func visitorSpans(ctx context.Context, conn *pgxpool.Conn, org *uuid.UUID, from, to time.Time) ([]VisitorPeriodSpan, time.Time, error) {
	lookback := from
	if org == nil { // the platform: only the earliest start matters
		var earliest *time.Time
		if err := conn.QueryRow(ctx, "SELECT min(starts_at) FROM visitor_secret WHERE starts_at < $2 AND ends_at > $1", from, to).Scan(&earliest); err != nil {
			return nil, lookback, fmt.Errorf("failed to read visitor periods: %w", err)
		}
		if earliest != nil && earliest.Before(lookback) {
			lookback = *earliest
		}
		if limit := from.AddDate(-1, 0, 0); lookback.Before(limit) {
			lookback = limit
		}
		return nil, lookback, nil
	}
	rows, err := conn.Query(ctx, `SELECT period, starts_at, ends_at FROM visitor_secret
		WHERE org_id = $1 AND starts_at < $3 AND ends_at > $2
		ORDER BY starts_at`, org, from, to)
	if err != nil {
		return nil, lookback, fmt.Errorf("failed to read visitor periods: %w", err)
	}
	defer rows.Close()
	var out []VisitorPeriodSpan
	for rows.Next() {
		var sp VisitorPeriodSpan
		if err := rows.Scan(&sp.Period, &sp.From, &sp.To); err != nil {
			return nil, lookback, err
		}
		if sp.From.Before(lookback) {
			lookback = sp.From
		}
		out = append(out, sp)
	}
	if earliest := from.AddDate(-1, 0, 0); lookback.Before(earliest) {
		lookback = earliest
	}
	return out, lookback, rows.Err()
}
