package stats

import (
	"strings"
	"time"
)

// The query layer over click_event (docs/CLICK_EVENTS.md). Every summary and export reads the clicks of a
// scope and range through clicksCTE, so a rollup (a nightly click_daily) can later be put behind it without
// touching the API.

// scopeCTE selects the scope's links: k(key, campaign_id). Arguments $1 org, $2 campaign, $3 no-campaign,
// $4 keys (NULL = all).
const scopeCTE = `k AS (
	SELECT s.key, s.campaign_id FROM shorturl s
	WHERE ($1::uuid IS NULL OR s.organization_id = $1)
	  AND ($2::uuid IS NULL OR s.campaign_id = $2)
	  AND (NOT $3::bool OR s.campaign_id IS NULL)
	  AND ($4::text[] IS NULL OR s.key = ANY($4))
)`

// clicksCTE is "WITH k AS (…), c AS (…)": c holds the scope's clicks in [$6, $7) (timestamptz) with lt, the
// click's time in the viewer's zone $5, narrowed by the scope's drill-down filters ($8, see Filters). The
// org filter uses click_event's own org_id (kept in step with the link by a trigger) and its (org_id, ts)
// index; the link filter is added only when the scope narrows below the organization (a campaign, links
// without one, or chosen keys).
func clicksCTE(s Scope) string {
	var b strings.Builder
	b.WriteString("WITH " + scopeCTE + `, c AS (
	SELECT e.key, e.bot, e.country, e.region, e.city, e.referrer, e.device, e.os, e.browser, e.qr, e.ref,
	       e.utm_source, e.utm_medium, e.utm_campaign, e.visitor, e.ts, (e.ts AT TIME ZONE $5) AS lt
	FROM click_event e
	WHERE e.ts >= $6 AND e.ts < $7 AND ($1::uuid IS NULL OR e.org_id = $1)`)
	if s.CampaignID != nil || s.NoCampaign || s.Keys != nil {
		b.WriteString(" AND e.key IN (SELECT key FROM k)")
	}
	b.WriteString(s.Filters.clause(8))
	b.WriteString("\n)")
	return b.String()
}

// clickArgs are clicksCTE's arguments for q: scope, zone, the local range [From, To+1 day) as instants, and
// the filters. Queries number their own arguments from len(clickArgs(q))+1.
func clickArgs(q SummaryQuery) []any {
	from := time.Date(q.From.Year(), q.From.Month(), q.From.Day(), 0, 0, 0, 0, q.Loc)
	to := time.Date(q.To.Year(), q.To.Month(), q.To.Day(), 0, 0, 0, 0, q.Loc).AddDate(0, 0, 1)
	return scopeArgs(q.Scope, q.Loc, from, to)
}

// scopeArgs are clicksCTE's arguments for a scope, a zone and an instant range [from, to).
func scopeArgs(s Scope, loc *time.Location, from, to time.Time) []any {
	var keys any // NULL = no key filter
	if s.Keys != nil {
		keys = s.Keys
	}
	return []any{s.OrgID, s.CampaignID, s.NoCampaign, keys, loc.String(), from, to, s.Filters.arg()}
}

// dimsLateral unnests a click (row alias c) into its breakdown values: d(dim, value); value is NULL for a
// tag the click doesn't carry.
const dimsLateral = `CROSS JOIN LATERAL (VALUES
	('` + DimReferrer + `', c.referrer::text), ('` + DimCountry + `', c.country::text), ('` + DimDevice + `', c.device::text),
	('` + DimCity + `', ` + cityExpr + `),
	('` + DimOS + `', c.os::text), ('` + DimBrowser + `', c.browser::text),
	('` + DimSource + `', CASE WHEN c.qr IS NULL THEN 'link' ELSE 'qr' END), ('` + DimQR + `', c.qr::text),
	('` + DimRef + `', c.ref::text), ('` + DimUTMSource + `', c.utm_source::text), ('` + DimUTMMedium + `', c.utm_medium::text),
	('` + DimUTMCampaign + `', c.utm_campaign::text)
) AS d(dim, value)`
