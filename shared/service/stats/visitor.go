package stats

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/settings"
)

// Visitors (docs/CLICK_EVENTS.md, "Visitors"): each click gets an anonymous visitor code, a keyed hash of
// the IP address and the browser with a secret of the link's organization. The secret is replaced every
// counting period and wiped soon after it ends, so a code can be linked back to a visitor only while its
// period is open. No IP address is stored.

// Period is a visitor counting period, aligned to the calendar in UTC (weeks start on Monday).
type Period string

const (
	PeriodDay     Period = "day"
	PeriodWeek    Period = "week"
	PeriodMonth   Period = "month"
	PeriodQuarter Period = "quarter"
	PeriodYear    Period = "year"
)

// Periods are the counting periods, shortest first, with the plan cap (max_visitor_period_days) each needs.
var Periods = []Period{PeriodDay, PeriodWeek, PeriodMonth, PeriodQuarter, PeriodYear}

var periodDays = map[Period]int{PeriodDay: 1, PeriodWeek: 7, PeriodMonth: 31, PeriodQuarter: 92, PeriodYear: 366}

// Days is the plan cap a period needs (max_visitor_period_days).
func (p Period) Days() int { return periodDays[p] }

// Valid reports whether p is a known period.
func (p Period) Valid() bool { _, ok := periodDays[p]; return ok }

// Start is the start of p's period holding t.
func (p Period) Start(t time.Time) time.Time {
	t = t.UTC()
	y, m, d := t.Date()
	switch p {
	case PeriodWeek:
		day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	case PeriodMonth:
		return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	case PeriodQuarter:
		return time.Date(y, m-(m-1)%3, 1, 0, 0, 0, 0, time.UTC)
	case PeriodYear:
		return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// End is the end (exclusive) of p's period holding t.
func (p Period) End(t time.Time) time.Time {
	s := p.Start(t)
	switch p {
	case PeriodWeek:
		return s.AddDate(0, 0, 7)
	case PeriodMonth:
		return s.AddDate(0, 1, 0)
	case PeriodQuarter:
		return s.AddDate(0, 3, 0)
	case PeriodYear:
		return s.AddDate(1, 0, 0)
	}
	return s.AddDate(0, 0, 1)
}

// LongestAllowed is the longest period a plan cap (max_visitor_period_days) allows; at least a day.
func LongestAllowed(maxDays int) Period {
	out := PeriodDay
	for _, p := range Periods {
		if p.Days() <= maxDays {
			out = p
		}
	}
	return out
}

// capTo shortens p to the plan cap.
func capTo(p Period, maxDays int) Period {
	if p.Days() > maxDays {
		return LongestAllowed(maxDays)
	}
	return p
}

// PlatformPeriod is the platform default (the visitors.period System setting).
func PlatformPeriod(ctx context.Context) Period {
	if p := Period(settings.Value(ctx, settings.KeyVisitorPeriod)); p.Valid() {
		return p
	}
	return PeriodMonth
}

// VisitorPolicy is an organization's counting period with what it resolves to.
type VisitorPolicy struct {
	Period    *Period `json:"period"`          // the organization's choice; null = the platform default
	Platform  Period  `json:"platformDefault"` // the platform default
	PlanMax   Period  `json:"planMax"`         // the longest period the plan allows
	Effective Period  `json:"effective"`       // what applies
	// Current is the open period's start and end (empty before the first click of the period).
	CurrentFrom *time.Time `json:"currentFrom,omitempty"`
	CurrentTo   *time.Time `json:"currentTo,omitempty"`
}

// planMaxDays is an organization's cap (nil: links without an organization → the platform floor).
func planMaxDays(ctx context.Context, orgID *uuid.UUID) int {
	var e entitlement.Entitlements
	var err error
	if orgID != nil {
		e, err = entitlement.ForOrg(ctx, *orgID)
	}
	if orgID == nil || err != nil {
		e, err = entitlement.Floor(ctx)
	}
	if err != nil || e.MaxVisitorPeriodDays < 1 {
		return 1
	}
	return e.MaxVisitorPeriodDays
}

// VisitorPolicyFor loads an organization's policy (nil = links without an organization).
func VisitorPolicyFor(ctx context.Context, orgID *uuid.UUID) (VisitorPolicy, error) {
	p := VisitorPolicy{Platform: PlatformPeriod(ctx), PlanMax: LongestAllowed(planMaxDays(ctx, orgID))}
	conn, err := db.Get(ctx)
	if err != nil {
		return p, err
	}
	defer conn.Release()
	if orgID != nil {
		var chosen *string
		err := conn.QueryRow(ctx, "SELECT visitor_period FROM organization WHERE id = $1", *orgID).Scan(&chosen)
		if errors.Is(err, pgx.ErrNoRows) {
			return p, fmt.Errorf("%w: organization %v", service.ErrNotFound, orgID)
		}
		if err != nil {
			return p, err
		}
		if chosen != nil {
			c := Period(*chosen)
			p.Period = &c
		}
	}
	want := p.Platform
	if p.Period != nil {
		want = *p.Period
	}
	p.Effective = capTo(want, p.PlanMax.Days())
	var from, to time.Time
	err = conn.QueryRow(ctx, `SELECT starts_at, ends_at FROM visitor_secret
		WHERE org_id IS NOT DISTINCT FROM $1 AND secret IS NOT NULL AND starts_at <= now() AND ends_at > now()
		ORDER BY starts_at DESC LIMIT 1`, orgID).Scan(&from, &to)
	if err == nil {
		p.CurrentFrom, p.CurrentTo = &from, &to
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return p, err
	}
	return p, nil
}

// SetOrgVisitorPeriod stores an organization's choice (nil = the platform default), not longer than its
// plan allows. When the period that applies changes, the open secret is wiped now and the next click
// starts a new one: visitors before and after the change are counted apart.
func SetOrgVisitorPeriod(ctx context.Context, orgID uuid.UUID, period *Period) (VisitorPolicy, error) {
	if period != nil {
		if !period.Valid() {
			return VisitorPolicy{}, fmt.Errorf("%w: period must be one of day, week, month, quarter, year", service.ErrValidation)
		}
		if max := LongestAllowed(planMaxDays(ctx, &orgID)); period.Days() > max.Days() {
			return VisitorPolicy{}, fmt.Errorf("%w: your plan allows a visitor counting period of at most a %s", service.ErrValidation, max)
		}
	}
	before, err := VisitorPolicyFor(ctx, &orgID)
	if err != nil {
		return VisitorPolicy{}, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return VisitorPolicy{}, err
	}
	var v any
	if period != nil {
		v = string(*period)
	}
	_, err = conn.Exec(ctx, "UPDATE organization SET visitor_period = $2, updated_at = now() WHERE id = $1", orgID, v)
	conn.Release()
	if err != nil {
		return VisitorPolicy{}, err
	}
	after, err := VisitorPolicyFor(ctx, &orgID)
	if err != nil {
		return VisitorPolicy{}, err
	}
	if after.Effective != before.Effective {
		if err := closeSecret(ctx, &orgID, time.Now()); err != nil {
			return VisitorPolicy{}, err
		}
		return VisitorPolicyFor(ctx, &orgID)
	}
	return after, nil
}

// closeSecret ends and wipes an organization's open secret at `at`. The caller passes the time it places
// the next secret with, so that secret starts where this one ends (insertSecret). The database clock would
// be a little later: the next secret would then miss this end, start at its period's start, and on a day
// both periods start (the 1st, day after month) collide with this secret's start and not be created.
func closeSecret(ctx context.Context, orgID *uuid.UUID, at time.Time) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, `UPDATE visitor_secret SET ends_at = $2, secret = NULL
		WHERE org_id IS NOT DISTINCT FROM $1 AND secret IS NOT NULL AND ends_at > $2`, orgID, at)
	forgetSecret(orgID)
	return err
}

// ---- secrets ----

// secretGrace is how long a secret outlives its period, for clicks recorded a little late.
const secretGrace = time.Hour

// recheckEvery is how often a process re-reads a cached secret: another instance may have closed it (the
// organization changed its period), or the period that applies may have changed (plan or platform default).
const recheckEvery = 5 * time.Minute

type secretEntry struct {
	key        []byte
	period     Period
	start, end time.Time
	checked    time.Time
}

var (
	secretMu    sync.Mutex
	secretCache = map[uuid.UUID]secretEntry{} // uuid.Nil = links without an organization
)

func cacheKey(orgID *uuid.UUID) uuid.UUID {
	if orgID == nil {
		return uuid.Nil
	}
	return *orgID
}

func forgetSecret(orgID *uuid.UUID) {
	secretMu.Lock()
	delete(secretCache, cacheKey(orgID))
	secretMu.Unlock()
}

// secretFor returns the secret of the organization's period holding ts (nil when there is none any more:
// a click too late for a wiped secret), creating the current period's secret when needed.
func secretFor(ctx context.Context, orgID *uuid.UUID, ts time.Time) (*secretEntry, error) {
	now := time.Now()
	k := cacheKey(orgID)
	secretMu.Lock()
	e, ok := secretCache[k]
	secretMu.Unlock()
	if ok && !ts.Before(e.start) && ts.Before(e.end) && now.Sub(e.checked) < recheckEvery {
		return &e, nil
	}

	found, err := loadSecret(ctx, orgID, ts, now)
	if err != nil {
		return nil, err
	}
	current := ts.After(now.Add(-secretGrace))
	if !current {
		return found, nil // an old click: its own period's secret, or none
	}
	pol, err := VisitorPolicyFor(ctx, orgID)
	if err != nil && !errors.Is(err, service.ErrNotFound) {
		return nil, err
	}
	if err != nil { // the organization is gone: no code
		return nil, nil
	}
	if found != nil && found.period != pol.Effective && found.end.After(now) {
		// the period that applies changed (setting, plan or platform default): start over
		if err := closeSecret(ctx, orgID, now); err != nil {
			return nil, err
		}
		found = nil
	}
	if found == nil {
		if found, err = createSecret(ctx, orgID, pol.Effective, now); err != nil {
			return nil, err
		}
	}
	if found != nil && found.end.After(now) {
		found.checked = now
		secretMu.Lock()
		secretCache[k] = *found
		secretMu.Unlock()
	}
	return found, nil
}

// loadSecret reads the organization's secret for a click at ts; one that can't be decrypted is closed at now.
func loadSecret(ctx context.Context, orgID *uuid.UUID, ts, now time.Time) (*secretEntry, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	var e secretEntry
	var sealed []byte
	err = conn.QueryRow(ctx, `SELECT period, starts_at, ends_at, secret FROM visitor_secret
		WHERE org_id IS NOT DISTINCT FROM $1 AND starts_at <= $2 AND ends_at > $2 AND secret IS NOT NULL
		ORDER BY starts_at DESC LIMIT 1`, orgID, ts).Scan(&e.period, &e.start, &e.end, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the visitor secret: %w", err)
	}
	if e.key, err = unseal(sealed); err != nil {
		// the application key changed: this secret can't be used; the caller starts a new one
		slog.Warn("visitors: a secret can't be decrypted (was VISITOR_KEY changed?); starting a new one", "org", orgID)
		if cerr := closeSecret(ctx, orgID, now); cerr != nil {
			return nil, cerr
		}
		return nil, nil
	}
	return &e, nil
}

// createSecret starts the organization's secret: from the start of the current period, or from the end of
// a secret closed earlier in it, to the end of the period. Racing instances agree through the unique start.
// Expired secrets of every organization are wiped on the way.
func createSecret(ctx context.Context, orgID *uuid.UUID, p Period, now time.Time) (*secretEntry, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	sealed, err := seal(key)
	if err != nil {
		return nil, err
	}
	if err := WipeExpiredSecrets(ctx, now); err != nil {
		return nil, fmt.Errorf("failed to wipe expired visitor secrets: %w", err)
	}
	if err := insertSecret(ctx, orgID, p, now, sealed); err != nil {
		return nil, err
	}
	return loadSecret(ctx, orgID, now, now)
}

func insertSecret(ctx context.Context, orgID *uuid.UUID, p Period, now time.Time, sealed []byte) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	start := p.Start(now)
	var lastEnd *time.Time
	if err := conn.QueryRow(ctx, "SELECT max(ends_at) FROM visitor_secret WHERE org_id IS NOT DISTINCT FROM $1 AND ends_at <= $2",
		orgID, now).Scan(&lastEnd); err != nil {
		return err
	}
	if lastEnd != nil && lastEnd.After(start) {
		start = *lastEnd
	}
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `INSERT INTO visitor_secret (id, org_id, period, starts_at, ends_at, secret)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`, id, orgID, string(p), start, p.End(now), sealed); err != nil {
		return fmt.Errorf("failed to create a visitor secret: %w", err)
	}
	return nil
}

// WipeExpiredSecrets wipes the secrets whose period (and grace) has ended; the click job runs it too.
func WipeExpiredSecrets(ctx context.Context, now time.Time) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, "UPDATE visitor_secret SET secret = NULL WHERE secret IS NOT NULL AND ends_at < $1", now.Add(-secretGrace))
	return err
}

// ---- the application key: secrets are stored encrypted ----

var (
	appKeyOnce sync.Once
	appKey     []byte // nil = stored unencrypted
)

// applicationKey is VISITOR_KEY, else derived from SESSION_SECRET; with neither, secrets are stored as is.
func applicationKey() []byte {
	appKeyOnce.Do(func() {
		if v := strings.TrimSpace(os.Getenv("VISITOR_KEY")); v != "" {
			k := sha256.Sum256([]byte("lnk.by visitor key\x00" + v))
			appKey = k[:]
		} else if v := os.Getenv("SESSION_SECRET"); v != "" {
			k := sha256.Sum256([]byte("lnk.by visitor secrets\x00" + v))
			appKey = k[:]
		} else {
			slog.Warn("visitors: neither VISITOR_KEY nor SESSION_SECRET is set; visitor secrets are stored unencrypted")
		}
	})
	return appKey
}

// seal encrypts a secret: 0x01 | nonce | AES-256-GCM ciphertext, or 0x00 | secret without a key.
func seal(secret []byte) ([]byte, error) {
	k := applicationKey()
	if k == nil {
		return append([]byte{0}, secret...), nil
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return append(append([]byte{1}, nonce...), gcm.Seal(nil, nonce, secret, nil)...), nil
}

func unseal(sealed []byte) ([]byte, error) {
	if len(sealed) == 0 {
		return nil, errors.New("empty secret")
	}
	switch sealed[0] {
	case 0:
		return sealed[1:], nil
	case 1:
		k := applicationKey()
		if k == nil {
			return nil, errors.New("encrypted secret, no application key")
		}
		block, err := aes.NewCipher(k)
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		if len(sealed) < 1+gcm.NonceSize() {
			return nil, errors.New("short secret")
		}
		return gcm.Open(nil, sealed[1:1+gcm.NonceSize()], sealed[1+gcm.NonceSize():], nil)
	}
	return nil, errors.New("unknown secret format")
}

// ---- the code ----

// visitorCode hashes the visitor's IP address and browser with the period's secret: the full user agent
// for periods up to a week, the browser, OS and device families for longer ones (browsers update their
// user agent about every 4 weeks, which would make the same person a new visitor).
func visitorCode(key []byte, p Period, ip string, c Click, userAgent string) int64 {
	browser := userAgent
	if p.Days() > PeriodWeek.Days() {
		browser = c.Device + "/" + c.OS + "/" + c.Browser
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(ip))
	m.Write([]byte{0})
	m.Write([]byte(browser))
	return int64(binary.BigEndian.Uint64(m.Sum(nil)[:8]))
}

// visitorOf is the click's visitor code, nil when it can't be made (no IP, or no secret for a late click).
// Errors are logged, not returned: a click is never lost for its visitor code.
func visitorOf(ctx context.Context, e Event, c Click) *int64 {
	ip := strings.TrimSpace(e.IP)
	if ip == "" {
		return nil
	}
	s, err := secretFor(ctx, e.OrgID, c.TS)
	if err != nil {
		slog.Warn("visitors: no visitor code for a click", "key", e.Key, "error", err)
		return nil
	}
	if s == nil {
		return nil
	}
	v := visitorCode(s.key, s.period, ip, c, e.UserAgent)
	return &v
}
