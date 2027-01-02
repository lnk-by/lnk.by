package entitlement

import (
	"context"
	"crypto/rand"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Bundle is a sparse capability override row: a nil field means "inherit from parent". It is the
// editable unit behind the per-org / per-member / per-customer and seed/default editors.
type Bundle struct {
	ID       string  `json:"id"`
	ParentID *string `json:"parentId,omitempty"`

	MaxShortURLs       *int  `json:"maxShortURLs"`
	CustomKeys         *bool `json:"customKeys"`
	MaxCampaigns       *int  `json:"maxCampaigns"`
	MaxURLsPerCampaign *int  `json:"maxUrlsPerCampaign"`
	MaxTTLSeconds      *int  `json:"maxTtlSeconds"`
	StatsLevel         *int  `json:"statsLevel"`
	SmartRouting       *bool `json:"smartRouting"`

	MaxSeats                     *int    `json:"maxSeats"`
	MaxOwnedOrganizations        *int    `json:"maxOwnedOrganizations"`
	MaxLandingPages              *int    `json:"maxLandingPages"`
	MaxRouters                   *int    `json:"maxRouters"`
	MaxBrandProtections          *int    `json:"maxBrandProtections"`
	CustomQR                     *bool   `json:"customQR"`
	FormRelay                    *bool   `json:"formRelay"`
	BrandProtection              *bool   `json:"brandProtection"`
	MaxBlockedAttempts           *int    `json:"maxBlockedAttempts"`
	MaxQRCodesPerLink            *int    `json:"maxQRCodesPerLink"`
	StatsHistoryDays             *int    `json:"statsHistoryDays"`
	CustomQRRefs                 *bool   `json:"customQRRefs"`
	MaxAPITokens                 *int    `json:"maxApiTokens"`
	APITokenTTLs                 *string `json:"apiTokenTtls"`
	QRStats                      *bool   `json:"qrStats"`
	PreviewRefreshMinDays        *int    `json:"previewRefreshMinDays"`
	LinkPasswords                *bool   `json:"linkPasswords"`
	MaxNotificationSubscriptions *int    `json:"maxNotificationSubscriptions"`
	AuditDays                    *int    `json:"auditDays"`
	MaxVisitorPeriodDays         *int    `json:"maxVisitorPeriodDays"`
	MaxUploadMB                  *int    `json:"maxUploadMb"`
	StorageMB                    *int    `json:"storageMb"`
	AssistantQuestionsMonthly    *int    `json:"assistantQuestionsMonthly"`
	CityStats                    *bool   `json:"cityStats"`
	ConversionsMonthly           *int    `json:"conversionsMonthly"`
	MaxMonitoredHosts            *int    `json:"maxMonitoredHosts"`
	HealthCheckMinutes           *int    `json:"healthCheckMinutes"`
}

// execQuerier is the subset of *pgxpool.Conn and pgx.Tx the bundle helpers need.
type execQuerier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// newBundleID returns a 16-char base-62 id (~95 bits) for an override row — distinct from the
// readable seed ids (root/anon/def:*), which is how a row dump tells overrides from defaults.
func newBundleID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = base62[int(b[i])%len(base62)]
	}
	return string(b)
}

// GetBundle loads one bundle (its own override values, nil = inherited).
func GetBundle(ctx context.Context, id string) (*Bundle, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	b := &Bundle{}
	err = conn.QueryRow(ctx, `SELECT id, parent_id, max_short_urls, custom_keys, max_campaigns,
		max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing,
		max_seats, max_owned_organizations, max_landing_pages, max_routers, max_brand_protections, custom_qr, form_relay, brand_protection, max_blocked_attempts, max_qr_codes_per_link, stats_history_days, custom_qr_refs, max_api_tokens, api_token_ttls, qr_stats, preview_refresh_min_days, link_passwords, max_notification_subscriptions, audit_days, max_visitor_period_days, max_upload_mb, storage_mb, assistant_questions_monthly, city_stats, conversions_monthly, max_monitored_hosts, health_check_minutes
		FROM entitlement WHERE id = $1`, id).
		Scan(&b.ID, &b.ParentID, &b.MaxShortURLs, &b.CustomKeys, &b.MaxCampaigns,
			&b.MaxURLsPerCampaign, &b.MaxTTLSeconds, &b.StatsLevel, &b.SmartRouting,
			&b.MaxSeats, &b.MaxOwnedOrganizations, &b.MaxLandingPages, &b.MaxRouters,
			&b.MaxBrandProtections, &b.CustomQR, &b.FormRelay, &b.BrandProtection, &b.MaxBlockedAttempts, &b.MaxQRCodesPerLink, &b.StatsHistoryDays, &b.CustomQRRefs, &b.MaxAPITokens, &b.APITokenTTLs, &b.QRStats, &b.PreviewRefreshMinDays, &b.LinkPasswords, &b.MaxNotificationSubscriptions, &b.AuditDays, &b.MaxVisitorPeriodDays, &b.MaxUploadMB, &b.StorageMB, &b.AssistantQuestionsMonthly, &b.CityStats, &b.ConversionsMonthly, &b.MaxMonitoredHosts, &b.HealthCheckMinutes)
	if err != nil {
		return nil, wrapNoRows(err, "entitlement bundle %q", id)
	}
	return b, nil
}

// validateBundle range-checks the non-nil (overridden) fields; nil fields inherit and are skipped.
func validateBundle(b *Bundle) error {
	if b.MaxShortURLs != nil && *b.MaxShortURLs < -1 {
		return fmt.Errorf("%w: maxShortURLs must be >= -1", service.ErrValidation)
	}
	if b.MaxCampaigns != nil && *b.MaxCampaigns < -1 {
		return fmt.Errorf("%w: maxCampaigns must be >= -1", service.ErrValidation)
	}
	if b.MaxURLsPerCampaign != nil && *b.MaxURLsPerCampaign < -1 {
		return fmt.Errorf("%w: maxUrlsPerCampaign must be >= -1", service.ErrValidation)
	}
	if b.MaxTTLSeconds != nil && *b.MaxTTLSeconds < 0 {
		return fmt.Errorf("%w: maxTtlSeconds must be >= 0", service.ErrValidation)
	}
	if b.APITokenTTLs != nil {
		norm, err := NormalizeTokenTTLs(*b.APITokenTTLs)
		if err != nil {
			return err
		}
		b.APITokenTTLs = &norm
	}
	if b.PreviewRefreshMinDays != nil && *b.PreviewRefreshMinDays < 1 {
		return fmt.Errorf("%w: previewRefreshMinDays must be >= 1", service.ErrValidation)
	}
	if b.MaxVisitorPeriodDays != nil && (*b.MaxVisitorPeriodDays < 1 || *b.MaxVisitorPeriodDays > 366) {
		return fmt.Errorf("%w: maxVisitorPeriodDays must be between 1 and 366", service.ErrValidation)
	}
	if b.MaxUploadMB != nil && (*b.MaxUploadMB < 1 || *b.MaxUploadMB > MaxUploadCeilingMB) {
		return fmt.Errorf("%w: maxUploadMb must be between 1 and %d", service.ErrValidation, MaxUploadCeilingMB)
	}
	if b.StatsLevel != nil && (*b.StatsLevel < 0 || *b.StatsLevel > 3) {
		return fmt.Errorf("%w: statsLevel must be between 0 and 3", service.ErrValidation)
	}
	for name, v := range map[string]*int{
		"maxSeats": b.MaxSeats, "maxOwnedOrganizations": b.MaxOwnedOrganizations, "maxLandingPages": b.MaxLandingPages,
		"maxRouters": b.MaxRouters, "maxBrandProtections": b.MaxBrandProtections, "maxBlockedAttempts": b.MaxBlockedAttempts,
		"maxQRCodesPerLink": b.MaxQRCodesPerLink, "statsHistoryDays": b.StatsHistoryDays, "maxApiTokens": b.MaxAPITokens,
		"maxNotificationSubscriptions": b.MaxNotificationSubscriptions, "auditDays": b.AuditDays, "storageMb": b.StorageMB, "assistantQuestionsMonthly": b.AssistantQuestionsMonthly, "conversionsMonthly": b.ConversionsMonthly, "maxMonitoredHosts": b.MaxMonitoredHosts,
	} {
		if v != nil && *v < -1 {
			return fmt.Errorf("%w: %s must be >= -1 (-1 = unlimited)", service.ErrValidation, name)
		}
	}
	return nil
}

// UpdateBundle replaces a bundle's override values wholesale: a nil field CLEARS the override
// (re-inherit), a set field pins it. Parent and id are never changed here.
func UpdateBundle(ctx context.Context, id string, b *Bundle) error {
	if err := validateBundle(b); err != nil {
		return err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, `UPDATE entitlement SET max_short_urls = $2, custom_keys = $3,
		max_campaigns = $4, max_urls_per_campaign = $5, max_ttl_seconds = $6, stats_level = $7, smart_routing = $8,
		max_seats = $9, max_owned_organizations = $10, max_landing_pages = $11, max_routers = $12,
		max_brand_protections = $13, custom_qr = $14, form_relay = $15, brand_protection = $16, max_blocked_attempts = $17,
		max_qr_codes_per_link = $18, stats_history_days = $19, custom_qr_refs = $20, max_api_tokens = $21, api_token_ttls = $22, qr_stats = $23, preview_refresh_min_days = $24, link_passwords = $25, max_notification_subscriptions = $26, audit_days = $27, max_visitor_period_days = $28, max_upload_mb = $29, storage_mb = $30, assistant_questions_monthly = $31, city_stats = $32, conversions_monthly = $33, max_monitored_hosts = $34, health_check_minutes = $35
		WHERE id = $1`, id, b.MaxShortURLs, b.CustomKeys, b.MaxCampaigns, b.MaxURLsPerCampaign,
		b.MaxTTLSeconds, b.StatsLevel, b.SmartRouting,
		b.MaxSeats, b.MaxOwnedOrganizations, b.MaxLandingPages, b.MaxRouters,
		b.MaxBrandProtections, b.CustomQR, b.FormRelay, b.BrandProtection, b.MaxBlockedAttempts, b.MaxQRCodesPerLink, b.StatsHistoryDays, b.CustomQRRefs, b.MaxAPITokens, b.APITokenTTLs, b.QRStats, b.PreviewRefreshMinDays, b.LinkPasswords, b.MaxNotificationSubscriptions, b.AuditDays, b.MaxVisitorPeriodDays, b.MaxUploadMB, b.StorageMB, b.AssistantQuestionsMonthly, b.CityStats, b.ConversionsMonthly, b.MaxMonitoredHosts, b.HealthCheckMinutes)
	if err != nil {
		return fmt.Errorf("failed to update bundle %q: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: entitlement bundle %q", service.ErrNotFound, id)
	}
	return nil
}

// insertBundle creates an empty override bundle with the given parent and returns its id.
func insertBundle(ctx context.Context, q execQuerier, parentID string) (string, error) {
	id := newBundleID()
	if _, err := q.Exec(ctx, "INSERT INTO entitlement (id, parent_id) VALUES ($1, $2)", id, parentID); err != nil {
		return "", fmt.Errorf("failed to create entitlement bundle: %w", err)
	}
	return id, nil
}

// ProvisionOrgTx creates an org's empty override bundle (parent def:org:<plan>) and points the org
// at it. Called inside the org-creation transaction so a new org can be granted overrides later.
func ProvisionOrgTx(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, plan int) (string, error) {
	id, err := insertBundle(ctx, tx, OrgDefault(plan))
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, "UPDATE organization SET entitlement_id = $1 WHERE id = $2", id, orgID); err != nil {
		return "", fmt.Errorf("failed to attach bundle to organization %v: %w", orgID, err)
	}
	return id, nil
}

// ProvisionCustomerTx creates a customer's personal override bundle (parent def:usr:<plan>) and
// points the customer at it. Called inside the customer-registration transaction.
func ProvisionCustomerTx(ctx context.Context, tx pgx.Tx, customerID uuid.UUID, plan int) (string, error) {
	id, err := insertBundle(ctx, tx, PersonalDefault(plan))
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, "UPDATE customer SET entitlement_id = $1 WHERE id = $2", id, customerID); err != nil {
		return "", fmt.Errorf("failed to attach bundle to customer %v: %w", customerID, err)
	}
	return id, nil
}

// OrgBundleID returns the org's override bundle id, provisioning one lazily if absent (for orgs
// created before the entitlement tree, or whose provisioning was skipped).
func OrgBundleID(ctx context.Context, orgID uuid.UUID) (string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var plan int
	var eid *string
	err = conn.QueryRow(ctx, "SELECT plan, entitlement_id FROM organization WHERE id = $1 AND status = 'active'", orgID).Scan(&plan, &eid)
	if err != nil {
		return "", wrapNoRows(err, "organization %v", orgID)
	}
	if eid != nil && *eid != "" {
		return *eid, nil
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	id, err := ProvisionOrgTx(ctx, tx, orgID, plan)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("failed to commit: %w", err)
	}
	return id, nil
}

// CustomerBundleID returns the customer's personal override bundle id, provisioning one lazily.
func CustomerBundleID(ctx context.Context, customerID uuid.UUID) (string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var plan int
	var eid *string
	err = conn.QueryRow(ctx, "SELECT plan, entitlement_id FROM customer WHERE id = $1 AND status = 'active'", customerID).Scan(&plan, &eid)
	if err != nil {
		return "", wrapNoRows(err, "customer %v", customerID)
	}
	if eid != nil && *eid != "" {
		return *eid, nil
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	id, err := ProvisionCustomerTx(ctx, tx, customerID, plan)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("failed to commit: %w", err)
	}
	return id, nil
}

// MemberBundleID returns a member's override bundle id within an org, provisioning one lazily
// (and the org's bundle too, since it is the member bundle's parent). Errors if not a member.
func MemberBundleID(ctx context.Context, orgID, customerID uuid.UUID) (string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var plan int
	var memEID, orgEID *string
	err = conn.QueryRow(ctx, `
		SELECT o.plan, o.entitlement_id, m.entitlement_id
		  FROM membership m JOIN organization o ON o.id = m.organization_id
		 WHERE m.organization_id = $1 AND m.customer_id = $2 AND o.status = 'active'`,
		orgID, customerID).Scan(&plan, &orgEID, &memEID)
	if err != nil {
		return "", wrapNoRows(err, "membership %v/%v", orgID, customerID)
	}
	if memEID != nil && *memEID != "" {
		return *memEID, nil
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	parent := ""
	if orgEID != nil && *orgEID != "" {
		parent = *orgEID
	} else {
		if parent, err = ProvisionOrgTx(ctx, tx, orgID, plan); err != nil {
			return "", err
		}
	}
	id, err := insertBundle(ctx, tx, parent)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, "UPDATE membership SET entitlement_id = $1 WHERE organization_id = $2 AND customer_id = $3", id, orgID, customerID); err != nil {
		return "", fmt.Errorf("failed to attach bundle to membership %v/%v: %w", orgID, customerID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("failed to commit: %w", err)
	}
	return id, nil
}

// ChangeOrgPlan sets an org's billing tier and repoints its override bundle's parent at the new
// tier default, so inherited capabilities follow while explicit overrides are preserved.
func ChangeOrgPlan(ctx context.Context, orgID uuid.UUID, plan int) (Entitlements, error) {
	if plan < 0 {
		return Entitlements{}, fmt.Errorf("%w: plan must be >= 0", service.ErrValidation)
	}
	if err := changePlan(ctx, "organization", orgID, plan, OrgDefault(plan)); err != nil {
		return Entitlements{}, err
	}
	return ForOrg(ctx, orgID)
}

// ChangeCustomerPlan is ChangeOrgPlan for an independent (org-less) user's personal tier.
func ChangeCustomerPlan(ctx context.Context, customerID uuid.UUID, plan int) (Entitlements, error) {
	if plan < 0 {
		return Entitlements{}, fmt.Errorf("%w: plan must be >= 0", service.ErrValidation)
	}
	if err := changePlan(ctx, "customer", customerID, plan, PersonalDefault(plan)); err != nil {
		return Entitlements{}, err
	}
	return ForCustomer(ctx, customerID)
}

// changePlan updates <table>.plan and repoints the subject's bundle parent (a no-op if the
// subject has no bundle yet — resolution falls back to the computed default id either way).
func changePlan(ctx context.Context, table string, id uuid.UUID, plan int, defaultID string) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := changePlanIn(ctx, tx, table, id, plan, defaultID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SetOrgPlanTx is ChangeOrgPlan inside the caller's transaction (billing applies a paid plan together
// with the subscription it records). It does not resolve the result.
func SetOrgPlanTx(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, plan int) error {
	if plan < 0 {
		return fmt.Errorf("%w: plan must be >= 0", service.ErrValidation)
	}
	return changePlanIn(ctx, tx, "organization", orgID, plan, OrgDefault(plan))
}

func changePlanIn(ctx context.Context, tx execQuerier, table string, id uuid.UUID, plan int, defaultID string) error {
	tag, err := tx.Exec(ctx, "UPDATE "+table+" SET plan = $2 WHERE id = $1 AND status = 'active'", id, plan)
	if err != nil {
		return fmt.Errorf("failed to set plan on %s %v: %w", table, id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: %s %v", service.ErrNotFound, table, id)
	}
	if _, err := tx.Exec(ctx,
		"UPDATE entitlement SET parent_id = $1 WHERE id = (SELECT entitlement_id FROM "+table+" WHERE id = $2)",
		defaultID, id); err != nil {
		return fmt.Errorf("failed to repoint bundle for %s %v: %w", table, id, err)
	}
	return nil
}
