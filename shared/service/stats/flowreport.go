package stats

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// The flow report (docs/FLOWS.md), computed on request from the raw rows like every other statistic: the
// entries of a router / page are the human click rows that went to it (to_router / to_page), its exits the
// click rows that came from it (from_router / from_page) plus its exit_event rows.

// FlowQuery asks for the flow of one source (a router or a page) over a range of local dates.
type FlowQuery struct {
	Kind  string     // SourceRouter | SourcePage
	ID    uuid.UUID  // the router / page
	OrgID *uuid.UUID // the caller's org (nil: platform, superadmin)
	From  time.Time  // local dates (midnight) in Loc, inclusive
	To    time.Time
	Loc   *time.Location
	// HistoryDays is how far back the caller may see (-1 = unlimited); From is clamped to it.
	HistoryDays int
	// CampaignID / NoCampaign narrow a router's flow to the visits that entered through links of one
	// campaign (or of none): a hop row is traced back to its entry row (docs/FLOWS.md, "Campaign filter").
	// Pages can't be narrowed: a page exit can't be traced back to the visit that opened the page.
	CampaignID *uuid.UUID
	NoCampaign bool
}

// FlowReport is where the visits of a router or a page went: its entries, each exit's count, and the
// entries that took no exit.
type FlowReport struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Mode        string `json:"mode,omitempty"` // a router's mode (auto | pick)
	From        string `json:"from"`
	To          string `json:"to"`
	TZ          string `json:"tz"`
	HistoryFrom string `json:"historyFrom,omitempty"`

	// EntryLinks are the short links that open the source now (a router's attached links, a page's links).
	EntryLinks   []string       `json:"entryLinks"`
	Entries      int            `json:"entries"`
	EntriesByDay map[string]int `json:"entriesByDay,omitempty"`
	Exits        []FlowExit     `json:"exits"`
	Exited       int            `json:"exited"` // the sum of the exits
	// NoExit is entries - exited (never below 0): on a page, visitors who left without choosing; on an
	// auto router, visits no branch matched, which went to the link's own target.
	NoExit int `json:"noExit"`
}

// FlowExit is one exit of a source.
type FlowExit struct {
	Kind   string         `json:"kind"` // ExitLink | ExitURL
	ID     string         `json:"id"`   // the short link key, or the URL exit's id / normalized link; (other) for the long tail
	Label  string         `json:"label"`
	Target string         `json:"target,omitempty"` // a link exit's destination, for display
	Clicks int            `json:"clicks"`
	ByDay  map[string]int `json:"byDay,omitempty"` // local date -> clicks
}

// maxURLExits bounds the URL exits a report lists (busiest first): they come from a public beacon, so the
// long tail is summed into one (other) exit.
const maxURLExits = 100

// flowSQL counts a source's entries ('' kind) and exits per local day. Arguments: $1 source id, $2 org (NULL
// = platform), $3 zone, $4/$5 the range as instants, $6 the source kind. Entries are filtered by the rows'
// own org_id; exits by the source alone (the caller has checked the source belongs to the org), because an
// exit row belongs to the picked link's organization, which for a router created before targets were
// restricted to its own organization's links may be another one (or none, a guest link).
const flowSQL = `
WITH c AS (
	SELECT e.key, e.to_router, e.to_page, e.from_router, e.from_page, (e.ts AT TIME ZONE $3)::date AS d
	FROM click_event e
	WHERE e.ts >= $4 AND e.ts < $5 AND NOT e.bot
	  AND ((e.%[1]s = $1 AND ($2::uuid IS NULL OR e.org_id = $2)) OR e.%[2]s = $1)
)
SELECT '' AS kind, '' AS id, d, count(*) FROM c WHERE %[1]s = $1 GROUP BY d
UNION ALL
SELECT '` + ExitLink + `', key, d, count(*) FROM c WHERE %[2]s = $1 GROUP BY key, d
UNION ALL
SELECT x.exit_kind, x.exit_id, (x.ts AT TIME ZONE $3)::date, count(*) FROM exit_event x
WHERE x.src_id = $1 AND x.src_kind = $6 AND x.ts >= $4 AND x.ts < $5 AND ($2::uuid IS NULL OR x.org_id = $2)
GROUP BY 1, 2, 3`

// routerCampaignSQL is flowSQL for a router narrowed to the visits whose entry link is in campaign $7 (or,
// with $8, in none). A hop row copies its entry row's instant, visitor code, country and device, which pairs
// it with the entry; a protected branch's exit_event row (no visitor code) is paired by the instant. The
// entry link's campaign is its current one.
const routerCampaignSQL = `
WITH ent AS (
	SELECT e.ts, e.visitor, e.country, e.device FROM click_event e
	WHERE e.ts >= $4 AND e.ts < $5 AND NOT e.bot AND e.to_router = $1 AND ($2::uuid IS NULL OR e.org_id = $2)
	  AND e.key IN (SELECT s.key FROM shorturl s WHERE CASE WHEN $8 THEN s.campaign_id IS NULL ELSE s.campaign_id = $7::uuid END)
)
SELECT '' AS kind, '' AS id, (ts AT TIME ZONE $3)::date AS d, count(*) FROM ent GROUP BY 3
UNION ALL
SELECT '` + ExitLink + `', h.key, (h.ts AT TIME ZONE $3)::date, count(*) FROM click_event h
WHERE h.ts >= $4 AND h.ts < $5 AND NOT h.bot AND h.from_router = $1
  AND EXISTS (SELECT 1 FROM ent WHERE ent.ts = h.ts AND ent.visitor IS NOT DISTINCT FROM h.visitor
              AND ent.country = h.country AND ent.device = h.device)
GROUP BY 2, 3
UNION ALL
SELECT x.exit_kind, x.exit_id, (x.ts AT TIME ZONE $3)::date, count(*) FROM exit_event x
WHERE x.src_id = $1 AND x.src_kind = $6 AND x.ts >= $4 AND x.ts < $5 AND ($2::uuid IS NULL OR x.org_id = $2)
  AND EXISTS (SELECT 1 FROM ent WHERE ent.ts = x.ts)
GROUP BY 1, 2, 3`

// FlowOf builds a source's FlowReport. level is the plan's stats depth: 1 totals, 2+ per-day series.
// A source outside the caller's org is ErrNotFound.
func FlowOf(ctx context.Context, q FlowQuery, level int) (*FlowReport, error) {
	if q.Loc == nil {
		q.Loc = time.UTC
	}
	out := &FlowReport{Kind: q.Kind, ID: q.ID.String(), TZ: q.Loc.String(), EntryLinks: []string{}, Exits: []FlowExit{}}
	sq := SummaryQuery{Scope: Scope{OrgID: q.OrgID}, From: q.From, To: q.To, Loc: q.Loc, HistoryDays: q.HistoryDays}
	out.HistoryFrom = ClampHistory(&sq)
	out.From, out.To = sq.From.Format(time.DateOnly), sq.To.Format(time.DateOnly)

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var entrySQL, toCol, fromCol string
	narrowed := q.CampaignID != nil || q.NoCampaign
	if narrowed && q.Kind != SourceRouter {
		return nil, fmt.Errorf("%w: only a router's flow can be narrowed by campaign (a page exit can't be traced back to its entry)", service.ErrValidation)
	}
	switch q.Kind {
	case SourceRouter:
		err = conn.QueryRow(ctx, "SELECT name, mode FROM router WHERE id = $1 AND status IS DISTINCT FROM 'deleted' AND ($2::uuid IS NULL OR organization_id = $2)",
			q.ID, q.OrgID).Scan(&out.Name, &out.Mode)
		entrySQL = "SELECT key FROM shorturl WHERE router_id = $1 AND status IS DISTINCT FROM 'deleted' ORDER BY key"
		toCol, fromCol = "to_router", "from_router"
	case SourcePage:
		err = conn.QueryRow(ctx, "SELECT name FROM landingpage WHERE id = $1 AND status IS DISTINCT FROM 'deleted' AND ($2::uuid IS NULL OR organization_id = $2)",
			q.ID, q.OrgID).Scan(&out.Name)
		entrySQL = "SELECT key FROM shorturl WHERE landing_page_id = $1 AND status IS DISTINCT FROM 'deleted' ORDER BY key"
		toCol, fromCol = "to_page", "from_page"
	default:
		return nil, fmt.Errorf("%w: unknown flow source %q (want router or page)", service.ErrValidation, q.Kind)
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("%w: no %s %s", service.ErrNotFound, q.Kind, q.ID)
	case err != nil:
		return nil, fmt.Errorf("failed to read the flow source: %w", err)
	}
	if out.EntryLinks, err = queryStrings(ctx, conn, entrySQL, q.ID); err != nil {
		return nil, err
	}
	if level < 1 {
		return out, nil
	}
	perDay := level >= 2

	type exitKey struct{ kind, id string }
	exits := map[exitKey]*FlowExit{}
	var order []exitKey
	get := func(k exitKey) *FlowExit {
		e := exits[k]
		if e == nil {
			e = &FlowExit{Kind: k.kind, ID: k.id}
			if perDay {
				e.ByDay = map[string]int{}
			}
			exits[k] = e
			order = append(order, k)
		}
		return e
	}
	// a router lists its current branches in order, even before anyone took them
	if q.Kind == SourceRouter {
		if err := routerBranches(ctx, conn, q.ID, func(key, label string) { get(exitKey{ExitLink, key}).Label = label }); err != nil {
			return nil, err
		}
	}

	args := clickArgs(sq) // [org, campaign, noCampaign, keys, zone, from, to]
	var rows pgx.Rows
	if narrowed {
		rows, err = conn.Query(ctx, routerCampaignSQL, q.ID, q.OrgID, args[4], args[5], args[6], q.Kind, q.CampaignID, q.NoCampaign)
	} else {
		rows, err = conn.Query(ctx, fmt.Sprintf(flowSQL, toCol, fromCol), q.ID, q.OrgID, args[4], args[5], args[6], q.Kind)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to query the flow: %w", err)
	}
	if perDay {
		out.EntriesByDay = map[string]int{}
	}
	for rows.Next() {
		var k exitKey
		var day time.Time
		var n int
		if err := rows.Scan(&k.kind, &k.id, &day, &n); err != nil {
			rows.Close()
			return nil, fmt.Errorf("failed to read the flow: %w", err)
		}
		date := day.Format(time.DateOnly)
		if k.kind == "" {
			out.Entries += n
			if perDay {
				out.EntriesByDay[date] += n
			}
			continue
		}
		e := get(k)
		e.Clicks += n
		if perDay {
			e.ByDay[date] += n
		}
		out.Exited += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, k := range order {
		out.Exits = append(out.Exits, *exits[k])
	}
	if err := describeExits(ctx, conn, q, args[5], args[6], out.Exits); err != nil {
		return nil, err
	}
	if q.Kind == SourcePage { // a router keeps its branch order; a page's exits go busiest first
		sort.SliceStable(out.Exits, func(i, j int) bool { return out.Exits[i].Clicks > out.Exits[j].Clicks })
	}
	out.Exits = foldURLExits(out.Exits, perDay)
	out.NoExit = max(out.Entries-out.Exited, 0)
	return out, nil
}

// routerBranches calls add with each current branch of the router (target key, label), in branch order.
func routerBranches(ctx context.Context, conn *pgxpool.Conn, router uuid.UUID, add func(key, label string)) error {
	rows, err := conn.Query(ctx, `SELECT target_key, COALESCE(label, '') FROM router_branch
		WHERE router_id = $1 AND target_key IS NOT NULL ORDER BY position`, router)
	if err != nil {
		return fmt.Errorf("failed to read router branches: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key, label string
		if err := rows.Scan(&key, &label); err != nil {
			return fmt.Errorf("failed to read router branches: %w", err)
		}
		add(key, label)
	}
	return rows.Err()
}

// describeExits fills the targets of link exits and the labels of exits that have none yet: a URL exit's
// latest label in range, a link exit's latest exit_event label (a router's protected branch).
func describeExits(ctx context.Context, conn *pgxpool.Conn, q FlowQuery, from, to any, exits []FlowExit) error {
	var keys []string
	for _, e := range exits {
		if e.Kind == ExitLink {
			keys = append(keys, e.ID)
		}
	}
	targets := map[string]string{}
	if len(keys) > 0 {
		rows, err := conn.Query(ctx, "SELECT key, target FROM shorturl WHERE key = ANY($1)", keys)
		if err != nil {
			return fmt.Errorf("failed to read exit links: %w", err)
		}
		for rows.Next() {
			var k, t string
			if err := rows.Scan(&k, &t); err != nil {
				rows.Close()
				return err
			}
			targets[k] = t
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	labels := map[string]string{}
	rows, err := conn.Query(ctx, `SELECT DISTINCT ON (exit_kind, exit_id) exit_kind || ' ' || exit_id, label FROM exit_event
		WHERE src_id = $1 AND src_kind = $2 AND ts >= $3 AND ts < $4 AND label IS NOT NULL AND ($5::uuid IS NULL OR org_id = $5)
		ORDER BY exit_kind, exit_id, ts DESC`, q.ID, q.Kind, from, to, q.OrgID)
	if err != nil {
		return fmt.Errorf("failed to read exit labels: %w", err)
	}
	for rows.Next() {
		var k, l string
		if err := rows.Scan(&k, &l); err != nil {
			rows.Close()
			return err
		}
		labels[k] = l
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range exits {
		e := &exits[i]
		if e.Kind == ExitLink {
			e.Target = targets[e.ID]
		}
		if e.Label == "" {
			e.Label = labels[e.Kind+" "+e.ID]
		}
	}
	return nil
}

// foldURLExits keeps the busiest maxURLExits URL exits (exits are sorted busiest first) and sums the rest
// into one (other) exit at the end.
func foldURLExits(exits []FlowExit, perDay bool) []FlowExit {
	out := make([]FlowExit, 0, len(exits))
	var other *FlowExit
	urls := 0
	for _, e := range exits {
		if e.Kind != ExitURL {
			out = append(out, e)
			continue
		}
		if urls++; urls <= maxURLExits {
			out = append(out, e)
			continue
		}
		if other == nil {
			other = &FlowExit{Kind: ExitURL, ID: ValueOther, Label: ValueOther}
			if perDay {
				other.ByDay = map[string]int{}
			}
		}
		other.Clicks += e.Clicks
		for d, n := range e.ByDay {
			other.ByDay[d] += n
		}
	}
	if other != nil {
		out = append(out, *other)
	}
	return out
}

// queryStrings runs a one-column text query (never nil).
func queryStrings(ctx context.Context, conn *pgxpool.Conn, sql string, args ...any) ([]string, error) {
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("failed to read rows: %w", err)
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// FlowCSV renders a report as CSV: one row per local date and exit, plus the entries of each date
// (exit "(entries)") and the totals (date "total").
func FlowCSV(r *FlowReport) (string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"date", "exit_kind", "exit", "label", "clicks"})
	dates := map[string]bool{}
	for d := range r.EntriesByDay {
		dates[d] = true
	}
	for _, e := range r.Exits {
		for d := range e.ByDay {
			dates[d] = true
		}
	}
	sorted := make([]string, 0, len(dates))
	for d := range dates {
		sorted = append(sorted, d)
	}
	sort.Strings(sorted)
	for _, d := range sorted {
		if n := r.EntriesByDay[d]; n > 0 {
			_ = w.Write([]string{d, "", "(entries)", "", strconv.Itoa(n)})
		}
		for _, e := range r.Exits {
			if n := e.ByDay[d]; n > 0 {
				_ = w.Write([]string{d, e.Kind, e.ID, e.Label, strconv.Itoa(n)})
			}
		}
	}
	_ = w.Write([]string{"total", "", "(entries)", "", strconv.Itoa(r.Entries)})
	for _, e := range r.Exits {
		_ = w.Write([]string{"total", e.Kind, e.ID, e.Label, strconv.Itoa(e.Clicks)})
	}
	_ = w.Write([]string{"total", "", "(no exit)", "", strconv.Itoa(r.NoExit)})
	w.Flush()
	return b.String(), w.Error()
}
