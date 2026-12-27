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
}

// insertSQL records one click in click_event (docs/CLICK_EVENTS.md). The organization is read from the link
// itself (the source of truth, also for a guest link claimed later: a trigger moves its rows). A QR ref that
// isn't registered on the link is stored as (unknown). Arguments: $1 ts, $2 key, $3 bot, $4 country,
// $5 referrer, $6 device, $7 os, $8 browser, $9 qr (NULL = not a QR scan), $10 ref, $11–$13 utm_*,
// $14 the visitor code (NULL = unknown).
const insertSQL = `INSERT INTO click_event (ts, key, org_id, bot, country, referrer, device, os, browser, qr, ref, utm_source, utm_medium, utm_campaign, visitor)
SELECT $1, $2::text, (SELECT organization_id FROM shorturl WHERE key = $2::text), $3, $4, $5, $6, $7, $8,
	CASE WHEN $9::text IS NULL THEN NULL
	     WHEN EXISTS (SELECT 1 FROM qr_code q WHERE q.key = $2::text AND q.ref = $9::text) THEN $9::text
	     ELSE '` + ValueUnknown + `' END,
	NULLIF($10, ''), NULLIF($11, ''), NULLIF($12, ''), NULLIF($13, ''), $14`

// Click is one click as stored: the event reduced to the values the statistics group by.
type Click struct {
	TS                                     time.Time
	Key                                    string
	Bot                                    bool
	Country, Referrer, Device, OS, Browser string
	QR                                     *string
	Ref, UTMSource, UTMMedium, UTMCampaign string
	Visitor                                *int64 // the anonymous visitor code (visitor.go); set by Process
}

// ClickOf reduces an event to its stored values: the referrer normalized to a host, the user agent to
// device / OS / browser, visitor-supplied tags sanitized and bounded, the country upper-cased (UNKNOWN
// when unresolved). No IP address and no raw user agent are kept.
func ClickOf(e Event) Click {
	ua := useragent.Parse(e.UserAgent)
	country := strings.ToUpper(strings.TrimSpace(e.Country))
	if country == "" || len(country) > 8 {
		country = CountryUnknown
	}
	c := Click{
		TS: e.Timestamp.UTC(), Key: e.Key, Bot: ua.Bot, Country: country,
		Referrer: NormalizeReferrer(e.Referer, e.Host), Device: deviceOf(ua), OS: osOf(ua), Browser: browserOf(ua),
		Ref: Sanitize(e.Ref), UTMSource: Sanitize(e.UTMSource), UTMMedium: Sanitize(e.UTMMedium), UTMCampaign: Sanitize(e.UTMCampaign),
	}
	if e.QR != nil {
		qr := Sanitize(*e.QR)
		c.QR = &qr
	}
	return c
}

func insertStmt(c Click) db.Stmt {
	return db.Stmt{SQL: insertSQL, Args: []any{c.TS, c.Key, c.Bot, c.Country, c.Referrer, c.Device, c.OS, c.Browser,
		c.QR, c.Ref, c.UTMSource, c.UTMMedium, c.UTMCampaign, c.Visitor}}
}

// Process records one click: one row in click_event, and the click's notification events, in one atomic
// round trip. If the click's month has no partition yet (the click job keeps two months ahead; a server
// that runs no job, like the AWS lambdas, relies on this), the partition is created and the click retried.
func Process(ctx context.Context, event Event) error {
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now()
	}
	c := ClickOf(event)
	c.Visitor = visitorOf(ctx, event, c)
	stmts := append([]db.Stmt{insertStmt(c)}, notifyStmts(event)...)
	err := db.BulkExec(ctx, stmts)
	if isNoPartition(err) {
		if perr := EnsurePartition(ctx, event.Timestamp); perr != nil {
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

// EnsurePartition creates the click_event partition of t's (UTC) month if it doesn't exist.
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
