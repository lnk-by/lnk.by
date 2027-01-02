package stats

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mileusna/useragent"

	"github.com/lnk.by/shared/db"
)

type Event struct {
	Key       string    `json:"key"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	Referer   string    `json:"referer,omitempty"`
	Timestamp time.Time `json:"timestamp"`
	Language  string    `json:"language,omitempty"`
	// Country is the visitor's resolved ISO-3166 alpha-2 code, decided at the transport boundary
	// (see ResolveCountry): an upstream geo header, else MaxMind on IP, else the org's expectedCountry
	// hint. Empty is stored as UNKNOWN. Resolved before Process, so the (rare) org-hint DB read stays off
	// the insert.
	Country string `json:"country,omitempty"`
	// Region and City are the visitor's first-level subdivision and city (English names), from an edge
	// header or the local GeoIP database when it has cities (see ResolveLocation). Empty = unknown.
	Region string `json:"region,omitempty"`
	City   string `json:"city,omitempty"`
	// OrgID is the owning organization of the clicked link, carried so the org's expectedCountry hint
	// can be consulted when Country can't be resolved. On AWS the mmdb + DB live in the stats-record
	// lambda, not redirect, so redirect leaves Country empty and this lets that lambda finish the job.
	OrgID *uuid.UUID `json:"orgId,omitempty"`
	// Host is the host the short link was requested on, so a referrer from our own host counts as direct.
	Host string `json:"host,omitempty"`
	// QR is the ?qr= ref of a QR-code scan (nil: not a QR scan; "" when ?qr has no value).
	QR *string `json:"qr,omitempty"`
	// Ref is ?ref= (or ?via=) on the short link; UTM* are its utm_* parameters. Raw; sanitized on write.
	Ref         string `json:"ref,omitempty"`
	UTMSource   string `json:"utmSource,omitempty"`
	UTMMedium   string `json:"utmMedium,omitempty"`
	UTMCampaign string `json:"utmCampaign,omitempty"`
	// ShortURL and Target describe the link for notifications (link.clicked carries a full snapshot).
	ShortURL string `json:"shortUrl,omitempty"`
	Target   string `json:"target,omitempty"`
	// LimitsReached are the click limits this click used up (LimitTotal, LimitDay, LimitHour): the
	// redirect saw exactly one click left. Each becomes one link.limit_reached notification.
	LimitsReached []string `json:"limitsReached,omitempty"`

	// Flows (docs/FLOWS.md). FromPage is a ?from=p.<page> tag: the click is an exit of that landing page
	// (kept only when the page is active and in the link's organization). ToRouter is the router the link
	// went through, ToPage the landing page it opened. Hops are the router steps the redirect took after
	// this link: each is recorded as a click of the link the router picked.
	FromPage *uuid.UUID `json:"fromPage,omitempty"`
	ToRouter *uuid.UUID `json:"toRouter,omitempty"`
	ToPage   *uuid.UUID `json:"toPage,omitempty"`
	Hops     []Hop      `json:"hops,omitempty"`

	// ClickID is the id the redirect sent to the target as lnk_cid (docs/CONVERSIONS.md); 0 = none (the link
	// doesn't track conversions, the visitor is a bot, or the target couldn't take a parameter). It travels to
	// the stats lambda on AWS with the rest of the event.
	ClickID int64 `json:"clickId,omitempty"`
}

// SetQuery fills the tracking fields (QR, Ref, UTM*) from the short link's query string. The
// shortener consumes these; they are not forwarded to the target.
func (e *Event) SetQuery(q map[string]string) {
	if v, ok := q["qr"]; ok {
		e.QR = &v
	}
	e.Ref = q["ref"]
	if e.Ref == "" {
		e.Ref = q["via"]
	}
	e.UTMSource, e.UTMMedium, e.UTMCampaign = q["utm_source"], q["utm_medium"], q["utm_campaign"]
	e.FromPage = ParseFrom(q[FromParam])
}

// insertSQL records one click in click_event (docs/CLICK_EVENTS.md). The organization is read from the link
// itself (the source of truth, also for a guest link claimed later: a trigger moves its rows). A QR ref that
// isn't registered on the link is stored as (unknown). Arguments: $1 ts, $2 key, $3 bot, $4 country,
// $5 referrer, $6 device, $7 os, $8 browser, $9 qr (NULL = not a QR scan), $10 ref, $11–$13 utm_*,
// $14 the visitor code (NULL = unknown), and the flow columns (docs/FLOWS.md): $15 to_router, $16 to_page,
// $17 from_router, $18 from_page. from_page comes from the visitor (?from=p.<id>), so it is kept only when the
// page is active and belongs to the link's organization (NULL never matches). $19 region and $20 city
// ('' = unknown, stored as NULL; docs/ANALYTICS.md, "Cities"), and $21 the click id (NULL = none,
// docs/CONVERSIONS.md).
const insertSQL = `INSERT INTO click_event (ts, key, org_id, bot, country, referrer, device, os, browser, qr, ref, utm_source, utm_medium, utm_campaign, visitor,
	to_router, to_page, from_router, from_page, region, city, click_id)
SELECT $1, $2::text, s.organization_id, $3, $4, $5, $6, $7, $8,
	CASE WHEN $9::text IS NULL THEN NULL
	     WHEN EXISTS (SELECT 1 FROM qr_code q WHERE q.key = $2::text AND q.ref = $9::text) THEN $9::text
	     ELSE '` + ValueUnknown + `' END,
	NULLIF($10, ''), NULLIF($11, ''), NULLIF($12, ''), NULLIF($13, ''), $14,
	$15::uuid, $16::uuid, $17::uuid,
	(SELECT p.id FROM landingpage p WHERE p.id = $18::uuid AND p.status = 'active' AND p.organization_id = s.organization_id),
	NULLIF($19::text, ''), NULLIF($20::text, ''), $21::bigint
FROM (SELECT (SELECT organization_id FROM shorturl WHERE key = $2::text) AS organization_id) s`

// Click is one click as stored: the event reduced to the values the statistics group by.
type Click struct {
	TS                                     time.Time
	Key                                    string
	Bot                                    bool
	Country, Referrer, Device, OS, Browser string
	Region, City                           string // "" = unknown (NULL)
	QR                                     *string
	Ref, UTMSource, UTMMedium, UTMCampaign string
	Visitor                                *int64 // the anonymous visitor code (visitor.go); set by Process
	// flows (docs/FLOWS.md): where the link took the visitor, and how the visitor got to it
	ToRouter, ToPage, FromRouter, FromPage *uuid.UUID
	ClickID                                *int64 // the conversion-tracking click id (NULL = none); router hops carry none
}

// ClickOf reduces an event to its stored values: the referrer normalized to a host, the user agent to
// device / OS / browser, visitor-supplied tags sanitized and bounded, the country upper-cased (UNKNOWN
// when unresolved), the region and city cleaned and bounded (kept only with a known country and a city).
// No IP address, no coordinates and no raw user agent are kept.
func ClickOf(e Event) Click {
	ua := useragent.Parse(e.UserAgent)
	country := strings.ToUpper(strings.TrimSpace(e.Country))
	if country == "" || len(country) > 8 {
		country = CountryUnknown
	}
	c := Click{
		TS: e.Timestamp.UTC(), Key: e.Key, Bot: IsBot(e.UserAgent), Country: country,
		Referrer: NormalizeReferrer(e.Referer, e.Host), Device: deviceOf(ua), OS: osOf(ua), Browser: browserOf(ua),
		Ref: Sanitize(e.Ref), UTMSource: Sanitize(e.UTMSource), UTMMedium: Sanitize(e.UTMMedium), UTMCampaign: Sanitize(e.UTMCampaign),
		ToRouter: e.ToRouter, ToPage: e.ToPage, FromPage: e.FromPage,
	}
	if country != CountryUnknown {
		if c.City = cleanPlace(e.City); c.City != "" {
			c.Region = cleanPlace(e.Region)
		}
	}
	if e.ClickID > 0 {
		id := e.ClickID
		c.ClickID = &id
	}
	if e.QR != nil {
		qr := Sanitize(*e.QR)
		c.QR = &qr
	}
	return c
}

func insertStmt(c Click) db.Stmt {
	return db.Stmt{SQL: insertSQL, Args: []any{c.TS, c.Key, c.Bot, c.Country, c.Referrer, c.Device, c.OS, c.Browser,
		c.QR, c.Ref, c.UTMSource, c.UTMMedium, c.UTMCampaign, c.Visitor, c.ToRouter, c.ToPage, c.FromRouter, c.FromPage, c.Region, c.City, c.ClickID}}
}

// Process records one click: one row in click_event, one more for each router hop the redirect took after
// it (docs/FLOWS.md), and the click's notification events, in one atomic round trip.
func Process(ctx context.Context, event Event) error {
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now()
	}
	c := ClickOf(event)
	c.Visitor = visitorOf(ctx, event, c)
	stmts := append([]db.Stmt{insertStmt(c)}, hopStmts(c, event.Hops)...)
	return execPartitioned(ctx, event.Timestamp, append(stmts, notifyStmts(event)...))
}

// execPartitioned runs stmts in one round trip. If the month of ts has no partition yet (the click job keeps
// two months ahead; a server that runs no job, like the AWS lambdas, relies on this), the partitions are
// created and the statements retried.
func execPartitioned(ctx context.Context, ts time.Time, stmts []db.Stmt) error {
	err := db.BulkExec(ctx, stmts)
	if isNoPartition(err) {
		if perr := EnsurePartition(ctx, ts); perr != nil {
			return fmt.Errorf("%w (and creating the partition failed: %v)", err, perr)
		}
		err = db.BulkExec(ctx, stmts)
	}
	return err
}

// isNoPartition reports Postgres' "no partition of relation ... found for row".
func isNoPartition(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23514" && strings.Contains(pg.Message, "no partition")
}

// EnsurePartition creates the click_event and exit_event partitions of t's (UTC) month if they don't exist.
func EnsurePartition(ctx context.Context, t time.Time) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, "SELECT click_ensure_partition($1::date)", t.UTC().Format(time.DateOnly))
	return err
}

func (e *Event) FieldsPtrs() []any {
	return []any{&e.Key}
}

func (e *Event) FieldsVals() []any {
	return []any{e.Key}
}

func (e *Event) Validate() error {
	if e.Key == "" {
		return errors.New("key is required")
	}

	return nil
}

func (u *Event) Generate() {
}
