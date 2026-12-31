// Package entitlement resolves what an actor is allowed to do and how much — short-URL quotas,
// custom keys, smart routing, stats depth. Capability is kept SEPARATE from billing (what a
// customer pays) and from authorization (who may act at all). See docs/ENTITLEMENTS.md.
//
// Two tables back this:
//   - plan        : the billing SKU (plan, name, price, currency) — no capabilities.
//   - entitlement : a self-referential capability tree. Each row is a bundle of NULLABLE
//     capabilities plus a parent_id to inherit from. NULL = "ask my parent".
//
// A subject (org / member / customer) points at its own override bundle, whose chain of
// parents ends at a seed default (def:org:N / def:usr:N) and ultimately 'root' (fully
// populated, so resolution always terminates). Resolving = walk parent_id, first non-null wins.
package entitlement

import (
	"context"
	"errors"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
)

// Seed-row IDs — the only coupling between code and DB. Mirrored by the INSERTs in create.sql
// and migration 0020. 'root' is the absolute floor (every column non-null); 'anonymous' is the
// logged-out floor; def:org:N / def:usr:N are the defaults a tier hands an org / solo user.
const (
	EntRoot = "root"
	EntAnon = "anonymous"
)

// OrgDefault / PersonalDefault name the default bundle a plan tier grants, per context. The
// tier->bundle link is this naming convention, not an FK, so `plan` stays a pure billing table.
func OrgDefault(plan int) string      { return fmt.Sprintf("def:org:%d", plan) }
func PersonalDefault(plan int) string { return fmt.Sprintf("def:usr:%d", plan) }

// Entitlements is the RESOLVED, fully-populated view handed to callers and the UI: the subject's
// billing identity (Plan/Name/Price) plus its effective capabilities (after inheritance +
// overrides). Its shape is deliberately stable — the enforcement call sites and the frontend
// consume exactly these fields. Numeric limits use -1 (or 0 for TTL) for "unlimited".
type Entitlements struct {
	Plan         int    `json:"plan"`
	Name         string `json:"name"`
	PriceCents   int    `json:"priceCents"`
	Currency     string `json:"currency"`
	MaxShortURLs int    `json:"maxShortURLs"`
	CustomKeys   bool   `json:"customKeys"`

	MaxCampaigns       int  `json:"maxCampaigns"`
	MaxURLsPerCampaign int  `json:"maxUrlsPerCampaign"`
	MaxTTLSeconds      int  `json:"maxTtlSeconds"`
	StatsLevel         int  `json:"statsLevel"`
	SmartRouting       bool `json:"smartRouting"`

	MaxSeats              int    `json:"maxSeats"`              // members per org; -1 = unlimited
	MaxOwnedOrganizations int    `json:"maxOwnedOrganizations"` // orgs a user may create (per-user); -1 = unlimited
	MaxLandingPages       int    `json:"maxLandingPages"`       // -1 = unlimited
	MaxRouters            int    `json:"maxRouters"`            // -1 = unlimited
	MaxBrandProtections   int    `json:"maxBrandProtections"`
	CustomQR              bool   `json:"customQR"`              // branded QR (logo/colours)
	FormRelay             bool   `json:"formRelay"`             // server-side form forwarding
	BrandProtection       bool   `json:"brandProtection"`       // may request brand/short-code protection
	MaxBlockedAttempts    int    `json:"maxBlockedAttempts"`    // flagged URL-creation attempts tolerated before auto-block; -1 = never
	MaxQRCodesPerLink     int    `json:"maxQRCodesPerLink"`     // QR codes (each with its own ref) per short link; -1 = unlimited
	StatsHistoryDays      int    `json:"statsHistoryDays"`      // days of click stats kept and shown; -1 = unlimited
	CustomQRRefs          bool   `json:"customQRRefs"`          // may choose a QR code's ref (?qr=<ref>) or derive it from the name; otherwise refs are qr, qr-2, …
	MaxAPITokens          int    `json:"maxApiTokens"`          // API tokens per organization; 0 = no API access, -1 = unlimited
	APITokenTTLs          string `json:"apiTokenTtls"`          // lifetimes a new API token may get: "30d,90d,365d,never" (<n>h, <n>d, never); the first is the default
	QRStats               bool   `json:"qrStats"`               // QR scans vs link clicks and scans per QR code, also below statsLevel 3 (hours need 3)
	PreviewRefreshMinDays int    `json:"previewRefreshMinDays"` // fastest automatic link-preview refresh allowed, in days (lower = more); >= 1
	LinkPasswords         bool   `json:"linkPasswords"`         // may protect a short link with a password (docs/LINK_PASSWORD.md)
	// MaxNotificationSubscriptions: notification subscriptions (webhooks, Slack, Teams, …) per organization; -1 = unlimited
	MaxNotificationSubscriptions int `json:"maxNotificationSubscriptions"`
	// AuditDays: days of audit log an org admin may view; 0 = no audit view, -1 = unlimited
	AuditDays int `json:"auditDays"`
	// MaxVisitorPeriodDays: the longest visitor counting period, in days (1 day, 7 week, 31 month, 92 3 months,
	// 366 year); an organization may choose this period or a shorter one (docs/CLICK_EVENTS.md, "Visitors")
	MaxVisitorPeriodDays int `json:"maxVisitorPeriodDays"`
	// MaxUploadMB: the largest file a member may upload, in MB (1..MaxUploadCeilingMB); docs/UPLOADS.md
	MaxUploadMB int `json:"maxUploadMb"`
	// StorageMB: the total size of the organization's stored uploads, in MB; -1 = unlimited
	StorageMB int `json:"storageMb"`
	// AssistantQuestionsMonthly: questions the organization may ask the AI assistant ("Ask lnk.by") per
	// calendar month (UTC); 0 = not available, -1 = unlimited (docs/HELP_ASSISTANT.md)
	AssistantQuestionsMonthly int `json:"assistantQuestionsMonthly"`
	// CityStats: the Cities breakdown of click statistics (docs/ANALYTICS.md, "Cities")
	CityStats bool `json:"cityStats"`
	// ConversionsMonthly: conversions (leads, sales, refunds) the organization may record per calendar month
	// (UTC); 0 = conversion tracking is not available, -1 = unlimited (docs/CONVERSIONS.md)
	ConversionsMonthly int `json:"conversionsMonthly"`
	// MaxMonitoredHosts: hosts the organization monitors with its own slots (docs/LINK_HEALTH.md); 0 = none, -1 = unlimited
	MaxMonitoredHosts int `json:"maxMonitoredHosts"`
	// HealthCheckMinutes: the shortest interval its monitored hosts are checked at, in minutes (lower = more); >= 1
	HealthCheckMinutes int `json:"healthCheckMinutes"`

	// Bonus is what additive grants (Referral bonus, superadmin comps) add to the numeric fields above, by
	// JSON field name; the fields already include it, so base = field - bonus. Only ForOrg / ForMember
	// fill it (docs/REFERRALS.md).
	Bonus map[string]int `json:"bonus,omitempty"`
	// BonusFlags are the on/off fields a grant turned on (JSON field names).
	BonusFlags []string `json:"bonusFlags,omitempty"`
}

// MaxUploadCeilingMB is the platform's largest upload whatever the plan says: an upload is read into
// memory (and an image decoded), so this also bounds what one request may cost.
const MaxUploadCeilingMB = 100

// DefaultPreviewRefreshMinDays is the root (Free) value of previewRefreshMinDays: automatic link-preview
// refresh at most every 30 days.
const DefaultPreviewRefreshMinDays = 30

// DefaultHealthCheckMinutes is the root (floor) value of healthCheckMinutes: hosts checked at most hourly.
const DefaultHealthCheckMinutes = 60

// resolveCapsSQL walks the parent chain from a start bundle and takes the nearest (lowest depth)
// non-null value per column. The final COALESCE is an ultimate floor so a missing/empty chain
// still yields concrete values — resolution never fails closed.
const resolveCapsSQL = `
WITH RECURSIVE chain AS (
    SELECT id, parent_id, 0 AS depth,
           max_short_urls, custom_keys, max_campaigns, max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing,
           max_seats, max_owned_organizations, max_landing_pages, max_routers, max_brand_protections, custom_qr, form_relay, brand_protection, max_blocked_attempts, max_qr_codes_per_link, stats_history_days, custom_qr_refs, max_api_tokens, api_token_ttls, qr_stats, preview_refresh_min_days, link_passwords, max_notification_subscriptions, audit_days, max_visitor_period_days, max_upload_mb, storage_mb, assistant_questions_monthly, city_stats, conversions_monthly, max_monitored_hosts, health_check_minutes
      FROM entitlement WHERE id = $1
  UNION ALL
    SELECT e.id, e.parent_id, c.depth + 1,
           e.max_short_urls, e.custom_keys, e.max_campaigns, e.max_urls_per_campaign, e.max_ttl_seconds, e.stats_level, e.smart_routing,
           e.max_seats, e.max_owned_organizations, e.max_landing_pages, e.max_routers, e.max_brand_protections, e.custom_qr, e.form_relay, e.brand_protection, e.max_blocked_attempts, e.max_qr_codes_per_link, e.stats_history_days, e.custom_qr_refs, e.max_api_tokens, e.api_token_ttls, e.qr_stats, e.preview_refresh_min_days, e.link_passwords, e.max_notification_subscriptions, e.audit_days, e.max_visitor_period_days, e.max_upload_mb, e.storage_mb, e.assistant_questions_monthly, e.city_stats, e.conversions_monthly, e.max_monitored_hosts, e.health_check_minutes
      FROM entitlement e JOIN chain c ON e.id = c.parent_id
     WHERE c.depth < 16
)
SELECT
    COALESCE((SELECT max_short_urls        FROM chain WHERE max_short_urls        IS NOT NULL ORDER BY depth LIMIT 1), 25),
    COALESCE((SELECT custom_keys           FROM chain WHERE custom_keys           IS NOT NULL ORDER BY depth LIMIT 1), false),
    COALESCE((SELECT max_campaigns         FROM chain WHERE max_campaigns         IS NOT NULL ORDER BY depth LIMIT 1), 1),
    COALESCE((SELECT max_urls_per_campaign FROM chain WHERE max_urls_per_campaign IS NOT NULL ORDER BY depth LIMIT 1), 5),
    COALESCE((SELECT max_ttl_seconds       FROM chain WHERE max_ttl_seconds       IS NOT NULL ORDER BY depth LIMIT 1), 0),
    COALESCE((SELECT stats_level           FROM chain WHERE stats_level           IS NOT NULL ORDER BY depth LIMIT 1), 1),
    COALESCE((SELECT smart_routing         FROM chain WHERE smart_routing         IS NOT NULL ORDER BY depth LIMIT 1), false),
    COALESCE((SELECT max_seats             FROM chain WHERE max_seats             IS NOT NULL ORDER BY depth LIMIT 1), 2),
    COALESCE((SELECT max_owned_organizations     FROM chain WHERE max_owned_organizations     IS NOT NULL ORDER BY depth LIMIT 1), 1),
    COALESCE((SELECT max_landing_pages     FROM chain WHERE max_landing_pages     IS NOT NULL ORDER BY depth LIMIT 1), 3),
    COALESCE((SELECT max_routers           FROM chain WHERE max_routers           IS NOT NULL ORDER BY depth LIMIT 1), 1),
    COALESCE((SELECT max_brand_protections FROM chain WHERE max_brand_protections IS NOT NULL ORDER BY depth LIMIT 1), 0),
    COALESCE((SELECT custom_qr             FROM chain WHERE custom_qr             IS NOT NULL ORDER BY depth LIMIT 1), false),
    COALESCE((SELECT form_relay            FROM chain WHERE form_relay            IS NOT NULL ORDER BY depth LIMIT 1), false),
    COALESCE((SELECT brand_protection      FROM chain WHERE brand_protection      IS NOT NULL ORDER BY depth LIMIT 1), false),
    COALESCE((SELECT max_blocked_attempts  FROM chain WHERE max_blocked_attempts  IS NOT NULL ORDER BY depth LIMIT 1), 3),
    COALESCE((SELECT max_qr_codes_per_link FROM chain WHERE max_qr_codes_per_link IS NOT NULL ORDER BY depth LIMIT 1), 1),
    COALESCE((SELECT stats_history_days    FROM chain WHERE stats_history_days    IS NOT NULL ORDER BY depth LIMIT 1), 30),
    COALESCE((SELECT custom_qr_refs FROM chain WHERE custom_qr_refs IS NOT NULL ORDER BY depth LIMIT 1), false),
    COALESCE((SELECT max_api_tokens FROM chain WHERE max_api_tokens IS NOT NULL ORDER BY depth LIMIT 1), 0),
    COALESCE((SELECT api_token_ttls FROM chain WHERE api_token_ttls IS NOT NULL ORDER BY depth LIMIT 1), '30d,90d,365d'),
    COALESCE((SELECT qr_stats       FROM chain WHERE qr_stats       IS NOT NULL ORDER BY depth LIMIT 1), false),
    COALESCE((SELECT preview_refresh_min_days FROM chain WHERE preview_refresh_min_days IS NOT NULL ORDER BY depth LIMIT 1), 30),
    COALESCE((SELECT link_passwords FROM chain WHERE link_passwords IS NOT NULL ORDER BY depth LIMIT 1), false),
    COALESCE((SELECT max_notification_subscriptions FROM chain WHERE max_notification_subscriptions IS NOT NULL ORDER BY depth LIMIT 1), 0),
    COALESCE((SELECT audit_days FROM chain WHERE audit_days IS NOT NULL ORDER BY depth LIMIT 1), 0),
    COALESCE((SELECT max_visitor_period_days FROM chain WHERE max_visitor_period_days IS NOT NULL ORDER BY depth LIMIT 1), 1),
    COALESCE((SELECT max_upload_mb FROM chain WHERE max_upload_mb IS NOT NULL ORDER BY depth LIMIT 1), 10),
    COALESCE((SELECT storage_mb FROM chain WHERE storage_mb IS NOT NULL ORDER BY depth LIMIT 1), 100),
    COALESCE((SELECT assistant_questions_monthly FROM chain WHERE assistant_questions_monthly IS NOT NULL ORDER BY depth LIMIT 1), 0),
    COALESCE((SELECT city_stats FROM chain WHERE city_stats IS NOT NULL ORDER BY depth LIMIT 1), false),
    COALESCE((SELECT conversions_monthly FROM chain WHERE conversions_monthly IS NOT NULL ORDER BY depth LIMIT 1), 0),
    COALESCE((SELECT max_monitored_hosts FROM chain WHERE max_monitored_hosts IS NOT NULL ORDER BY depth LIMIT 1), 0),
    COALESCE((SELECT health_check_minutes FROM chain WHERE health_check_minutes IS NOT NULL ORDER BY depth LIMIT 1), 60)
`

// capQuerier is satisfied by both *pgxpool.Conn and pgx.Tx, so resolution works inside a tx.
type capQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// resolveCaps fills the capability fields of e by walking the chain from startID.
func resolveCaps(ctx context.Context, q capQuerier, startID string, e *Entitlements) error {
	return q.QueryRow(ctx, resolveCapsSQL, startID).Scan(
		&e.MaxShortURLs, &e.CustomKeys, &e.MaxCampaigns, &e.MaxURLsPerCampaign,
		&e.MaxTTLSeconds, &e.StatsLevel, &e.SmartRouting,
		&e.MaxSeats, &e.MaxOwnedOrganizations, &e.MaxLandingPages, &e.MaxRouters,
		&e.MaxBrandProtections, &e.CustomQR, &e.FormRelay, &e.BrandProtection, &e.MaxBlockedAttempts,
		&e.MaxQRCodesPerLink, &e.StatsHistoryDays, &e.CustomQRRefs, &e.MaxAPITokens, &e.APITokenTTLs, &e.QRStats, &e.PreviewRefreshMinDays, &e.LinkPasswords, &e.MaxNotificationSubscriptions, &e.AuditDays, &e.MaxVisitorPeriodDays, &e.MaxUploadMB, &e.StorageMB, &e.AssistantQuestionsMonthly, &e.CityStats, &e.ConversionsMonthly, &e.MaxMonitoredHosts, &e.HealthCheckMinutes)
}

// clampSQL picks the plan $1 itself when it exists. A missing plan below 1000 (the hand-numbered
// tiers, where a higher number is more) falls back to the highest platform tier below it. Ids from
// 1000 up come from a sequence and are not ranks: a missing one is not clamped (its def:org:N bundle,
// which deleting a plan leaves in place, still resolves).
const clampSQL = `COALESCE((SELECT plan FROM plan WHERE plan = $1),
	(SELECT plan FROM plan WHERE $1 < 1000 AND plan <= $1 AND owner_org_id IS NULL ORDER BY plan DESC LIMIT 1))`

// planIdentity fills Name/PriceCents/Currency from the billing catalog, clamping to the highest
// tier at or below the level (so a level above the top tier still gets a name), defaulting to a
// free identity when the catalog is empty.
func planIdentity(ctx context.Context, q capQuerier, plan int, e *Entitlements) error {
	err := q.QueryRow(ctx, "SELECT name, price_cents, currency FROM plan WHERE plan = (SELECT "+clampSQL+")", plan).
		Scan(&e.Name, &e.PriceCents, &e.Currency)
	if errors.Is(err, pgx.ErrNoRows) {
		e.Name, e.PriceCents, e.Currency = "Free", 0, "USD"
		return nil
	}
	e.Plan = plan
	return err
}

// defaultID returns the id of the default bundle for a plan, CLAMPED to the highest seeded tier
// at or below the level (so a level above the catalog still gets the top tier's defaults, never
// the bare floor). personal selects def:usr:N over def:org:N.
func defaultID(ctx context.Context, q capQuerier, plan int, personal bool) string {
	cp := plan
	var p *int
	if err := q.QueryRow(ctx, "SELECT "+clampSQL, plan).Scan(&p); err == nil && p != nil {
		cp = *p
	}
	if personal {
		return PersonalDefault(cp)
	}
	return OrgDefault(cp)
}

// fallbackStart picks the subject's own bundle when it has one, else the clamped tier default.
func fallbackStart(ctx context.Context, q capQuerier, eid *string, plan int, personal bool) string {
	if eid != nil && *eid != "" {
		return *eid
	}
	return defaultID(ctx, q, plan, personal)
}

// For resolves a plan tier's DEFAULT entitlements (its def:org:N bundle, no subject override) —
// used to display "what this plan grants" in the catalog.
func For(ctx context.Context, plan int) (Entitlements, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return resolve(ctx, conn, defaultID(ctx, conn, plan, false), plan)
}

// ForOrg resolves an organization's EFFECTIVE entitlements: its override bundle (if any), else
// the def:org:<plan> default, up to root. This is what enforcement uses.
func ForOrg(ctx context.Context, orgID uuid.UUID) (Entitlements, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var plan int
	var eid *string
	err = conn.QueryRow(ctx, "SELECT plan, entitlement_id FROM organization WHERE id = $1 AND status = 'active'", orgID).Scan(&plan, &eid)
	if errors.Is(err, pgx.ErrNoRows) {
		return Entitlements{}, fmt.Errorf("organization %v not found", orgID)
	}
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to load organization %v: %w", orgID, err)
	}
	e, err := resolve(ctx, conn, fallbackStart(ctx, conn, eid, plan, false), plan)
	if err != nil {
		return Entitlements{}, err
	}
	if err := applyGrants(ctx, conn, orgID, &e, nil); err != nil {
		return Entitlements{}, err
	}
	return e, nil
}

// ForMember resolves a member's EFFECTIVE entitlements within an org: member override, else org
// override, else def:org:<plan>, up to root.
func ForMember(ctx context.Context, orgID, customerID uuid.UUID) (Entitlements, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var plan int
	var orgEID, memEID *string
	err = conn.QueryRow(ctx, `
		SELECT o.plan, o.entitlement_id, m.entitlement_id
		  FROM organization o
		  LEFT JOIN membership m ON m.organization_id = o.id AND m.customer_id = $2
		 WHERE o.id = $1 AND o.status = 'active'`, orgID, customerID).Scan(&plan, &orgEID, &memEID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Entitlements{}, fmt.Errorf("organization %v not found", orgID)
	}
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to load membership %v/%v: %w", orgID, customerID, err)
	}
	start := memEID
	if start == nil {
		start = orgEID
	}
	e, err := resolve(ctx, conn, fallbackStart(ctx, conn, start, plan, false), plan)
	if err != nil {
		return Entitlements{}, err
	}
	// grants add to the organization's value only: a member's own explicit override wins
	skip, err := memberExplicit(ctx, conn, memEID)
	if err != nil {
		return Entitlements{}, err
	}
	if err := applyGrants(ctx, conn, orgID, &e, skip); err != nil {
		return Entitlements{}, err
	}
	return e, nil
}

// ForCustomer resolves an independent (org-less) user's EFFECTIVE entitlements: personal
// override, else def:usr:<plan>, up to root.
func ForCustomer(ctx context.Context, customerID uuid.UUID) (Entitlements, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var plan int
	var eid *string
	err = conn.QueryRow(ctx, "SELECT plan, entitlement_id FROM customer WHERE id = $1 AND status = 'active'", customerID).Scan(&plan, &eid)
	if errors.Is(err, pgx.ErrNoRows) {
		return Entitlements{}, fmt.Errorf("customer %v not found", customerID)
	}
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to load customer %v: %w", customerID, err)
	}
	return resolve(ctx, conn, fallbackStart(ctx, conn, eid, plan, true), plan)
}

// Floor resolves the root bundle: the absolute floor every chain ends in (and the free option of
// every composable feature in billing).
func Floor(ctx context.Context) (Entitlements, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	e := Entitlements{}
	if err := resolveCaps(ctx, conn, EntRoot, &e); err != nil {
		return Entitlements{}, fmt.Errorf("failed to resolve the floor: %w", err)
	}
	return e, nil
}

// ForAnon resolves the anonymous / logged-out floor.
func ForAnon(ctx context.Context) (Entitlements, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return resolve(ctx, conn, EntAnon, 0)
}

// resolve assembles caps (from the tree) + billing identity (from the catalog) for a start bundle.
func resolve(ctx context.Context, q capQuerier, startID string, plan int) (Entitlements, error) {
	e := Entitlements{Plan: plan}
	if err := resolveCaps(ctx, q, startID, &e); err != nil {
		return Entitlements{}, fmt.Errorf("failed to resolve entitlements from %q: %w", startID, err)
	}
	if err := planIdentity(ctx, q, plan, &e); err != nil {
		return Entitlements{}, fmt.Errorf("failed to resolve plan %d identity: %w", plan, err)
	}
	return e, nil
}

// Unlimited reports whether a numeric limit means "no limit".
func Unlimited(limit int) bool { return limit < 0 }
