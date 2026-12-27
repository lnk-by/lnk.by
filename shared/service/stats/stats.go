package stats

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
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
	// hint. Empty here becomes UNKNOWN in the counter. Carried on the event so the geo receiver stays
	// a pure SQL builder and the (rare) org-hint DB read happens off the counter-write path.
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

// The daily/hourly tables carry the period in their key, so these receivers must create the
// row for the current period on its first click and bump one column thereafter. They use an
// UPDATE-first upsert (a data-modifying CTE): the common case is a cheap in-place UPDATE of an
// unindexed counter column; only the period's first click falls through to the INSERT (which
// keeps ON CONFLICT to cover the concurrent-first-click race). This avoids the speculative
// index insertion that a plain INSERT ... ON CONFLICT does on every hit. Everything is UTC so
// the increment and the redirect's limit check address the same bucket. total/useragent/country
// are one row per key (seeded on create), so they stay plain UPDATEs.
//
// Postgres-specific (data-modifying CTE + ON CONFLICT) — the app is already Postgres-only (pgx,
// JSONB, …), so this adds no new portability constraint.
var receivers []func(context.Context, Event) string = []func(context.Context, Event) string{
	func(ctx context.Context, e Event) string {
		return "UPDATE total_count SET total = total + 1 WHERE key = $1"
	},
	func(ctx context.Context, e Event) string {
		t := e.Timestamp.UTC()
		col := fmt.Sprintf("d%02d", t.Day())
		return fmt.Sprintf(
			"WITH up AS (UPDATE daily_count SET %[1]s = %[1]s + 1 WHERE key = $1 AND yr = %[2]d AND mon = %[3]d RETURNING 1) "+
				"INSERT INTO daily_count (key, yr, mon, %[1]s) SELECT $1, %[2]d, %[3]d, 1 WHERE NOT EXISTS (SELECT 1 FROM up) "+
				"ON CONFLICT (key, yr, mon) DO UPDATE SET %[1]s = daily_count.%[1]s + 1",
			col, t.Year(), int(t.Month()))
	},
	func(ctx context.Context, e Event) string {
		t := e.Timestamp.UTC()
		col := fmt.Sprintf("hour%02d", t.Hour())
		return fmt.Sprintf(
			"WITH up AS (UPDATE hourly_count SET %[1]s = %[1]s + 1 WHERE key = $1 AND bucket_date = '%[2]s' RETURNING 1) "+
				"INSERT INTO hourly_count (key, bucket_date, %[1]s) SELECT $1, '%[2]s', 1 WHERE NOT EXISTS (SELECT 1 FROM up) "+
				"ON CONFLICT (key, bucket_date) DO UPDATE SET %[1]s = hourly_count.%[1]s + 1",
			col, t.Format("2006-01-02"))
	},
	updateUserAgentBasedStatistics,
	geoReceiver,
}

// Process records one click: the counters every click feeds (total/daily/hourly, which the redirect's
// limits read, and the lifetime useragent/country rows), then either the per-day breakdowns (a human)
// or the bot-only hourly counter (a bot), and the click's notification events. One atomic round trip.
func Process(ctx context.Context, event Event) error {
	slog.Info("Processing stats", "key", event.Key, "ts", event.Timestamp)
	stmts := make([]db.Stmt, 0, len(receivers)+1)
	for _, r := range receivers {
		stmts = append(stmts, db.Stmt{SQL: r(ctx, event), Args: []any{event.Key}})
	}
	if IsBot(event.UserAgent) {
		stmts = append(stmts, botHourlyStmt(event))
	} else {
		stmts = append(stmts, dimStmt(event))
	}
	// Notifications ride in the same batch: no extra round trip, and nothing is written unless the
	// organization subscribed (docs/NOTIFICATIONS.md, "Clicks").
	stmts = append(stmts, notifyStmts(event)...)
	return db.BulkExec(ctx, stmts)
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

// Seed SQLs for the one-row-per-key counter tables. daily_count/hourly_count are NOT seeded —
// their rows are created lazily per period by the UPSERT receivers above.
var (
	CreateTotalSQL     service.CreateSQL[*Event] = "INSERT INTO total_count (key) VALUES ($1)"
	CreateUserAgentSQL service.CreateSQL[*Event] = "INSERT INTO useragent_count (key) VALUES ($1)"
	CreateCountrySQL   service.CreateSQL[*Event] = "INSERT INTO country_count (key) VALUES ($1)"
)
