package audit

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// API usage analytics (docs/AUDIT.md, "API usage analytics"): counts over the audit log, shaped like the click
// statistics (docs/ANALYTICS.md) — totals with the previous period, calls and failures per day and hour,
// breakdowns, drill-down filters and one breakdown over time.
//
// What is counted is what the log records: mutating requests (POST/PUT/PATCH/DELETE) of signed-in callers,
// sign-in events and background jobs. Reads (GETs) are not in the log, so they are not counted.
//
// SQL safety: as in the click statistics, a dimension never becomes SQL from the request. Its expression comes
// from statExprs (a whitelist) and filter values travel in one text[] bind parameter of "dim:value" strings.

// Stats dimensions (the keys of Stats.Dims and of ?filter= / ?series=).
const (
	StatKind        = "kind"        // actor kind: user, api_token, support, system, anonymous
	StatToken       = "token"       // API token name
	StatActor       = "actor"       // email (users, a token's owner) or system component
	StatRoute       = "route"       // route template, e.g. "PUT /shorturls/:id"
	StatMethod      = "method"      // POST, PUT, PATCH, DELETE (GET for the few explicit entries of reads)
	StatAction      = "action"      // link.updated, api.post, auth.login, …
	StatObject      = "object"      // object type
	StatResult      = "result"      // success | failure
	StatStatus      = "status"      // exact HTTP status
	StatStatusClass = "statusClass" // 2xx, 3xx, 4xx, 5xx
	StatClient      = "client"      // the user agent's family: a browser or a script/HTTP library
	StatOrg         = "org"         // organization name; the platform view only
)

// StatDims lists the dimensions, in display order.
var StatDims = []string{StatKind, StatToken, StatActor, StatRoute, StatMethod, StatAction, StatObject, StatResult,
	StatStatus, StatStatusClass, StatClient, StatOrg}

// Special values.
const (
	StatValueOther    = "(other)"    // the long tail past a breakdown's top values
	StatValueSupport  = "(support)"  // a support actor, as an organization's own view shows them
	StatValuePlatform = "(platform)" // a platform-level entry (no organization)
)

// clientCase classifies a raw user agent (audit_log keeps it as received). The click statistics parse theirs
// at write time in Go; here a whitelisted CASE keeps filters and series in SQL. Scripts and HTTP libraries
// first (many embed "Mozilla"-free tokens only), then browsers in the click statistics' vocabulary (Edge and
// Opera before Chrome, Chrome before Safari, as their user agents carry each other's tokens).
const clientCase = `CASE
	WHEN user_agent IS NULL OR user_agent = '' THEN NULL
	WHEN user_agent ~* '^curl/' THEN 'curl'
	WHEN user_agent ~* '^wget/' THEN 'wget'
	WHEN user_agent ~* '^(python|aiohttp|httpx)' THEN 'python'
	WHEN user_agent ~* '^(go-http-client|go/)' THEN 'go'
	WHEN user_agent ~* '^(node|axios|undici|got)' THEN 'node'
	WHEN user_agent ~* '^postmanruntime' THEN 'postman'
	WHEN user_agent ~* '^insomnia' THEN 'insomnia'
	WHEN user_agent ~* '^(java|okhttp|apache-httpclient)' THEN 'java'
	WHEN user_agent ~* '^(ruby|faraday)' THEN 'ruby'
	WHEN user_agent ~* '^(php|guzzlehttp)' THEN 'php'
	WHEN user_agent ~* 'powershell' THEN 'powershell'
	WHEN user_agent ~* 'edg(e|a|ios)?/' THEN 'edge'
	WHEN user_agent ~* '(opr/|opera)' THEN 'opera'
	WHEN user_agent ~* '(firefox/|fxios/)' THEN 'firefox'
	WHEN user_agent ~* '(chrome/|crios/|chromium/)' THEN 'chrome'
	WHEN user_agent ~* 'safari/' THEN 'safari'
	ELSE 'other'
END`

// statExprs is each dimension's value as SQL over audit_log's columns. masked is an organization's own view,
// where support staff are anonymous (MaskSupport): their email and user agent don't show.
func statExpr(dim string, masked bool) (string, bool) {
	switch dim {
	case StatKind:
		return "actor_kind", true
	case StatToken:
		return "token_name", true
	case StatActor:
		if masked {
			return "(CASE WHEN actor_kind = 'support' THEN '" + StatValueSupport + "' ELSE COALESCE(actor_email, actor_system) END)", true
		}
		return "COALESCE(actor_email, actor_system)", true
	case StatRoute:
		return "route", true
	case StatMethod:
		return "NULLIF(split_part(route, ' ', 1), '')", true
	case StatAction:
		return "action", true
	case StatObject:
		return "object_type", true
	case StatResult:
		return "result", true
	case StatStatus:
		return "http_status::text", true
	case StatStatusClass:
		return "(CASE WHEN http_status IS NULL THEN NULL ELSE (http_status / 100)::text || 'xx' END)", true
	case StatClient:
		if masked {
			return "(CASE WHEN actor_kind = 'support' THEN NULL ELSE " + clientCase + " END)", true
		}
		return "(" + clientCase + ")", true
	case StatOrg:
		return "COALESCE(org_name, '" + StatValuePlatform + "')", true
	}
	return "", false
}

// IsStatDim reports whether d is a dimension of the API usage statistics. org is only in the platform view.
func IsStatDim(d string, platform bool) bool {
	if d == StatOrg {
		return platform
	}
	_, ok := statExpr(d, false)
	return ok
}

// StatFilters maps a dimension to the values it is narrowed to: dimensions ANDed, values of one ORed.
type StatFilters map[string][]string

// Bounds of a request's filters.
const (
	MaxStatFilters        = 20
	maxStatFilterValueLen = 200 // route templates are longer than click values
)

// ParseStatFilters reads "dim:value" pairs (?filter=). The value is everything after the first colon (a route
// template has colons of its own). Unknown dimensions, empty or overlong values and too many filters are
// validation errors; a repeated pair counts once.
func ParseStatFilters(raw []string, platform bool) (StatFilters, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > MaxStatFilters {
		return nil, fmt.Errorf("%w: at most %d filters", service.ErrValidation, MaxStatFilters)
	}
	f := StatFilters{}
	for _, p := range raw {
		dim, value, ok := strings.Cut(p, ":")
		if !ok || value == "" {
			return nil, fmt.Errorf("%w: a filter is dimension:value, got %q", service.ErrValidation, p)
		}
		if !IsStatDim(dim, platform) {
			return nil, fmt.Errorf("%w: unknown filter dimension %q", service.ErrValidation, dim)
		}
		if len(value) > maxStatFilterValueLen {
			return nil, fmt.Errorf("%w: filter value longer than %d", service.ErrValidation, maxStatFilterValueLen)
		}
		dup := false
		for _, v := range f[dim] {
			dup = dup || v == value
		}
		if !dup {
			f[dim] = append(f[dim], value)
		}
	}
	return f, nil
}

func (f StatFilters) dims() []string {
	out := make([]string, 0, len(f))
	for d, vs := range f {
		if len(vs) > 0 {
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

// arg is the filters' bind parameter, or NULL without filters.
func (f StatFilters) arg() any {
	dims := f.dims()
	if len(dims) == 0 {
		return nil
	}
	var out []string
	for _, d := range dims {
		for _, v := range f[d] {
			out = append(out, d+":"+v)
		}
	}
	return out
}

// StatsQuery is one request: a scope (one organization, or the platform), an inclusive range of local dates
// in Loc, the plan window and the drill-down filters.
type StatsQuery struct {
	OrgID    *uuid.UUID     // nil: the whole platform (superadmin)
	From, To time.Time      // local dates (midnight) in Loc, inclusive
	Loc      *time.Location // the viewer's time zone
	// NotBefore is the plan window (organization admins): nothing older is counted, in either period.
	NotBefore *time.Time
	// Masked is the organization's own view: support staff show as StatValueSupport, without user agent.
	Masked  bool
	Filters StatFilters
	// Compare adds the previous period of the same length (Stats.Previous).
	Compare bool
	// Series asks for one breakdown over time; SeriesTop is how many of its values (0 = 5, at most 10).
	Series    string
	SeriesTop int
}

// StatTotals are the headline numbers of a period.
type StatTotals struct {
	Calls    int `json:"calls"`
	Failures int `json:"failures"`
	Actors   int `json:"actors"` // distinct users (a token counts as its owner) and system components
	Tokens   int `json:"tokens"` // distinct API tokens
}

// StatPeriod is the comparison period: its totals and breakdowns.
type StatPeriod struct {
	From       string                    `json:"from"`
	To         string                    `json:"to"`
	WindowFrom string                    `json:"windowFrom,omitempty"` // set when the plan window cuts the period
	Totals     StatTotals                `json:"totals"`
	Dims       map[string]map[string]int `json:"dims"`
}

// StatSeries is one breakdown over time: the top values per local date (and date and hour for short ranges),
// the rest summed into (other). The shape of the click statistics' series.
type StatSeries struct {
	Dim        string                      `json:"dim"`
	Values     []string                    `json:"values"`
	Totals     map[string]int              `json:"totals"`
	ByDay      map[string]map[string]int   `json:"byDay"`
	ByHourDate map[string]map[string][]int `json:"byHourDate,omitempty"`
}

// Stats is the answer.
type Stats struct {
	From       string `json:"from"`
	To         string `json:"to"`
	TZ         string `json:"tz"`
	WindowFrom string `json:"windowFrom,omitempty"` // RFC 3339; set when the plan window cuts the range
	WindowDays int    `json:"windowDays"`           // the plan's audit window (-1 = unlimited)

	Totals   StatTotals  `json:"totals"`
	Previous *StatPeriod `json:"previous,omitempty"`

	ByDay              map[string]int   `json:"byDay"`              // local date -> calls
	FailuresByDay      map[string]int   `json:"failuresByDay"`      // local date -> failed calls
	ByHourDate         map[string][]int `json:"byHourDate"`         // local date -> [24] calls
	FailuresByHourDate map[string][]int `json:"failuresByHourDate"` // local date -> [24] failed calls

	Dims        map[string]map[string]int `json:"dims"`        // dim -> value -> calls (top 100 + (other))
	DimFailures map[string]map[string]int `json:"dimFailures"` // dim -> value -> failed calls (values of Dims)

	Series *StatSeries `json:"series,omitempty"`
}

// Bounds.
const (
	maxStatValues        = 100
	DefaultStatSeriesTop = 5
	MaxStatSeriesTop     = 10
	statSeriesHourDays   = 7
)

// statsCTE is the entries of the scope and range, with every dimension as a column (d_<dim>). Arguments: $1
// organization, $2/$3 the instant range [from, to), $4 the zone, $5 the filters.
func statsCTE(q StatsQuery) string {
	platform := q.OrgID == nil
	var b strings.Builder
	b.WriteString("WITH a AS (\n\tSELECT (occurred_at AT TIME ZONE $4) AS lt, result, token_id, ")
	if q.Masked {
		b.WriteString("(CASE WHEN actor_kind = 'support' THEN 'support' ELSE COALESCE(actor_id::text, 'system:' || actor_system) END) AS ak")
	} else {
		b.WriteString("COALESCE(actor_id::text, 'system:' || actor_system) AS ak")
	}
	for _, d := range StatDims {
		if d == StatOrg && !platform {
			continue
		}
		expr, _ := statExpr(d, q.Masked)
		fmt.Fprintf(&b, ",\n\t\t%s AS d_%s", expr, strings.ToLower(d))
	}
	b.WriteString("\n\tFROM audit_log\n\tWHERE occurred_at >= $2 AND occurred_at < $3")
	// a literal condition, not "$1 IS NULL OR …", so the planner always sees the organization index
	if platform {
		b.WriteString(" AND $1::uuid IS NULL")
	} else {
		b.WriteString(" AND org_id = $1")
	}
	dims := q.Filters.dims()
	if len(dims) == 0 {
		b.WriteString(" AND $5::text[] IS NULL")
	}
	for _, d := range dims {
		expr, ok := statExpr(d, q.Masked)
		if !ok || (d == StatOrg && !platform) {
			continue // ParseStatFilters refused it already
		}
		// d and its expression come from the whitelist; the values only from the parameter
		fmt.Fprintf(&b, " AND ('%s:' || COALESCE(%s, '')) = ANY($5::text[])", d, expr)
	}
	b.WriteString("\n)")
	return b.String()
}

// instants is the local date range [from, to] as instants [lo, hi), with lo moved to the window when it cuts.
func instants(q StatsQuery, from, to time.Time) (lo, hi time.Time, cut bool) {
	lo = time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, q.Loc)
	hi = time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, q.Loc).AddDate(0, 0, 1)
	if q.NotBefore != nil && lo.Before(*q.NotBefore) {
		lo, cut = *q.NotBefore, true
	}
	return lo, hi, cut
}

func (q StatsQuery) args(lo, hi time.Time) []any {
	var org any
	if q.OrgID != nil {
		org = *q.OrgID
	}
	return []any{org, lo, hi, q.Loc.String(), q.Filters.arg()}
}

// ComputeStats answers a StatsQuery in one round trip (the queries are pipelined).
func ComputeStats(ctx context.Context, q StatsQuery) (*Stats, error) {
	if q.Loc == nil {
		q.Loc = time.UTC
	}
	if q.Series != "" && !IsStatDim(q.Series, q.OrgID == nil) {
		return nil, fmt.Errorf("%w: unknown series dimension %q", service.ErrValidation, q.Series)
	}
	out := &Stats{
		From: q.From.Format(time.DateOnly), To: q.To.Format(time.DateOnly), TZ: q.Loc.String(),
		ByDay: map[string]int{}, FailuresByDay: map[string]int{}, ByHourDate: map[string][]int{}, FailuresByHourDate: map[string][]int{},
		Dims: map[string]map[string]int{}, DimFailures: map[string]map[string]int{},
	}
	lo, hi, cut := instants(q, q.From, q.To)
	if cut {
		out.WindowFrom = lo.UTC().Format(time.RFC3339)
	}
	cte := statsCTE(q)
	args := q.args(lo, hi)

	batch := &pgx.Batch{}
	batch.Queue(cte+`
SELECT GROUPING(d, h)::int, d, h, count(*)::int, (count(*) FILTER (WHERE result = 'failure'))::int,
       count(DISTINCT ak)::int, count(DISTINCT token_id)::int
FROM (SELECT lt::date AS d, extract(hour FROM lt)::int AS h, result, ak, token_id FROM a) x
GROUP BY GROUPING SETS ((d, h), ())`, args...)
	batch.Queue(cte+dimsSQL(q), args...)
	var seriesExpr string
	if q.Series != "" {
		seriesExpr = "d_" + strings.ToLower(q.Series)
		batch.Queue(cte+`
SELECT `+seriesExpr+`, lt::date, extract(hour FROM lt)::int, count(*)::int
FROM a WHERE `+seriesExpr+` IS NOT NULL GROUP BY 1, 2, 3`, args...)
	}
	var prev *StatPeriod
	if q.Compare {
		days := int(q.To.Sub(q.From).Hours()/24+0.5) + 1
		pTo := q.From.AddDate(0, 0, -1)
		pFrom := pTo.AddDate(0, 0, -(days - 1))
		plo, phi, pcut := instants(q, pFrom, pTo)
		if plo.Before(phi) { // a period wholly before the window has nothing to show: no comparison
			prev = &StatPeriod{From: pFrom.Format(time.DateOnly), To: pTo.Format(time.DateOnly), Dims: map[string]map[string]int{}}
			if pcut {
				prev.WindowFrom = plo.UTC().Format(time.RFC3339)
			}
			pargs := q.args(plo, phi)
			batch.Queue(cte+`
SELECT count(*)::int, (count(*) FILTER (WHERE result = 'failure'))::int, count(DISTINCT ak)::int, count(DISTINCT token_id)::int FROM a`, pargs...)
			batch.Queue(cte+dimsSQL(q), pargs...)
		}
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	br := conn.SendBatch(ctx, batch)
	defer func() { _ = br.Close() }()

	if err := readSeries(br, out); err != nil {
		return nil, err
	}
	all, fails, err := readDims(br)
	if err != nil {
		return nil, err
	}
	for d, m := range all {
		out.Dims[d] = topValues(m, maxStatValues)
		f := map[string]int{}
		for v, n := range fails[d] {
			if _, kept := out.Dims[d][v]; !kept {
				v = StatValueOther
			}
			f[v] += n
		}
		if len(f) > 0 {
			out.DimFailures[d] = f
		}
	}
	if q.Series != "" {
		hours := q.To.Sub(q.From) < statSeriesHourDays*24*time.Hour
		if out.Series, err = readStatSeries(br, q.Series, q.SeriesTop, hours); err != nil {
			return nil, err
		}
	}
	if prev != nil {
		t := &prev.Totals
		if err := br.QueryRow().Scan(&t.Calls, &t.Failures, &t.Actors, &t.Tokens); err != nil {
			return nil, fmt.Errorf("failed to read the previous period: %w", err)
		}
		pall, _, err := readDims(br)
		if err != nil {
			return nil, err
		}
		for d, m := range pall {
			prev.Dims[d] = topValues(m, maxStatValues)
		}
		out.Previous = prev
	}
	return out, nil
}

// dimsSQL counts calls and failures per dimension value, every dimension in one scan.
func dimsSQL(q StatsQuery) string {
	var vals []string
	for _, d := range StatDims {
		if d == StatOrg && q.OrgID != nil {
			continue
		}
		vals = append(vals, fmt.Sprintf("('%s', a.d_%s)", d, strings.ToLower(d)))
	}
	return `
SELECT v.dim, v.value, count(*)::int, (count(*) FILTER (WHERE a.result = 'failure'))::int
FROM a CROSS JOIN LATERAL (VALUES ` + strings.Join(vals, ", ") + `) AS v(dim, value)
WHERE v.value IS NOT NULL
GROUP BY 1, 2`
}

func readSeries(br pgx.BatchResults, out *Stats) error {
	rows, err := br.Query()
	if err != nil {
		return fmt.Errorf("failed to query API usage: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var grouping, calls, failures, actors, tokens int
		var d *time.Time
		var h *int
		if err := rows.Scan(&grouping, &d, &h, &calls, &failures, &actors, &tokens); err != nil {
			return fmt.Errorf("failed to read API usage: %w", err)
		}
		if grouping != 0 { // the grand total
			out.Totals = StatTotals{Calls: calls, Failures: failures, Actors: actors, Tokens: tokens}
			continue
		}
		date := d.Format(time.DateOnly)
		out.ByDay[date] += calls
		if out.ByHourDate[date] == nil {
			out.ByHourDate[date] = make([]int, 24)
		}
		out.ByHourDate[date][*h] += calls
		if failures > 0 {
			out.FailuresByDay[date] += failures
			if out.FailuresByHourDate[date] == nil {
				out.FailuresByHourDate[date] = make([]int, 24)
			}
			out.FailuresByHourDate[date][*h] += failures
		}
	}
	return rows.Err()
}

func readDims(br pgx.BatchResults) (all, fails map[string]map[string]int, err error) {
	rows, err := br.Query()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to query API usage breakdowns: %w", err)
	}
	defer rows.Close()
	all, fails = map[string]map[string]int{}, map[string]map[string]int{}
	for rows.Next() {
		var dim, value string
		var n, f int
		if err := rows.Scan(&dim, &value, &n, &f); err != nil {
			return nil, nil, fmt.Errorf("failed to read API usage breakdowns: %w", err)
		}
		if all[dim] == nil {
			all[dim] = map[string]int{}
		}
		all[dim][value] += n
		if f > 0 {
			if fails[dim] == nil {
				fails[dim] = map[string]int{}
			}
			fails[dim][value] += f
		}
	}
	return all, fails, rows.Err()
}

func readStatSeries(br pgx.BatchResults, dim string, top int, hours bool) (*StatSeries, error) {
	rows, err := br.Query()
	if err != nil {
		return nil, fmt.Errorf("failed to query the %s series: %w", dim, err)
	}
	defer rows.Close()
	type cell struct {
		value, date string
		hour, n     int
	}
	var cells []cell
	totals := map[string]int{}
	for rows.Next() {
		var c cell
		var day time.Time
		if err := rows.Scan(&c.value, &day, &c.hour, &c.n); err != nil {
			return nil, fmt.Errorf("failed to read the %s series: %w", dim, err)
		}
		c.date = day.Format(time.DateOnly)
		totals[c.value] += c.n
		cells = append(cells, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if top <= 0 {
		top = DefaultStatSeriesTop
	}
	top = min(top, MaxStatSeriesTop)
	ranked := rank(totals)
	kept := map[string]bool{}
	for _, v := range ranked {
		if len(kept) == top {
			break
		}
		if v != StatValueOther {
			kept[v] = true
		}
	}
	out := &StatSeries{Dim: dim, Values: []string{}, Totals: map[string]int{}, ByDay: map[string]map[string]int{}}
	if hours {
		out.ByHourDate = map[string]map[string][]int{}
	}
	for _, c := range cells {
		v := c.value
		if !kept[v] {
			v = StatValueOther
		}
		out.Totals[v] += c.n
		if out.ByDay[v] == nil {
			out.ByDay[v] = map[string]int{}
		}
		out.ByDay[v][c.date] += c.n
		if hours {
			if out.ByHourDate[v] == nil {
				out.ByHourDate[v] = map[string][]int{}
			}
			if out.ByHourDate[v][c.date] == nil {
				out.ByHourDate[v][c.date] = make([]int, 24)
			}
			out.ByHourDate[v][c.date][c.hour] += c.n
		}
	}
	for _, v := range ranked {
		if kept[v] {
			out.Values = append(out.Values, v)
		}
	}
	if out.Totals[StatValueOther] > 0 {
		out.Values = append(out.Values, StatValueOther)
	}
	return out, nil
}

// rank orders values by count, busiest first (ties by value).
func rank(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return m[a] > m[b] || (m[a] == m[b] && a < b)
	})
	return out
}

// topValues keeps the n largest values and sums the rest into (other).
func topValues(m map[string]int, n int) map[string]int {
	if len(m) <= n {
		return m
	}
	out := make(map[string]int, n+1)
	for i, v := range rank(m) {
		if i < n && v != StatValueOther {
			out[v] = m[v]
		} else {
			out[StatValueOther] += m[v]
		}
	}
	return out
}
