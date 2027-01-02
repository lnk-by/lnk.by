package entitlement

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// A plan tier is presented to the catalog API/UI as a resolved Entitlements: billing identity
// (plan/name/price/currency) plus the capabilities its default bundle grants. Editing a tier
// writes the billing row AND the tier's two default bundles (def:org:N, def:usr:N), so the
// superadmin console shows the plan<->capability relationship as one object.

// validate checks a tier's values before it is written, and puts its token lifetimes in canonical form
// (none given: 30d,90d,365d). A missing previewRefreshMinDays (0) takes the platform floor's 30 days, a missing
// healthCheckMinutes (0) the floor's 60 minutes.
func validate(e *Entitlements) error {
	if e.PreviewRefreshMinDays == 0 {
		e.PreviewRefreshMinDays = DefaultPreviewRefreshMinDays
	}
	if e.HealthCheckMinutes == 0 {
		e.HealthCheckMinutes = DefaultHealthCheckMinutes
	}
	if strings.TrimSpace(e.APITokenTTLs) == "" {
		e.APITokenTTLs = DefaultTokenTTLs
	}
	norm, err := NormalizeTokenTTLs(e.APITokenTTLs)
	if err != nil {
		return err
	}
	e.APITokenTTLs = norm
	switch {
	case e.Plan < 0:
		return fmt.Errorf("%w: plan must be >= 0", service.ErrValidation)
	case e.Name == "":
		return fmt.Errorf("%w: plan name is required", service.ErrValidation)
	case e.PriceCents < 0:
		return fmt.Errorf("%w: priceCents must be >= 0", service.ErrValidation)
	case e.MaxShortURLs < -1:
		return fmt.Errorf("%w: maxShortURLs must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxCampaigns < -1:
		return fmt.Errorf("%w: maxCampaigns must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxURLsPerCampaign < -1:
		return fmt.Errorf("%w: maxUrlsPerCampaign must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxTTLSeconds < 0:
		return fmt.Errorf("%w: maxTtlSeconds must be >= 0 (0 = unlimited)", service.ErrValidation)
	case e.StatsLevel < 0 || e.StatsLevel > 3:
		return fmt.Errorf("%w: statsLevel must be between 0 and 3", service.ErrValidation)
	case e.MaxSeats < -1:
		return fmt.Errorf("%w: maxSeats must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxOwnedOrganizations < -1:
		return fmt.Errorf("%w: maxOwnedOrganizations must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxLandingPages < -1:
		return fmt.Errorf("%w: maxLandingPages must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxRouters < -1:
		return fmt.Errorf("%w: maxRouters must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxBrandProtections < -1:
		return fmt.Errorf("%w: maxBrandProtections must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxBlockedAttempts < -1:
		return fmt.Errorf("%w: maxBlockedAttempts must be >= -1 (-1 = never auto-block)", service.ErrValidation)
	case e.MaxQRCodesPerLink < -1:
		return fmt.Errorf("%w: maxQRCodesPerLink must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxAPITokens < -1:
		return fmt.Errorf("%w: maxApiTokens must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.MaxNotificationSubscriptions < -1:
		return fmt.Errorf("%w: maxNotificationSubscriptions must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.StatsHistoryDays < -1:
		return fmt.Errorf("%w: statsHistoryDays must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.PreviewRefreshMinDays < 1:
		return fmt.Errorf("%w: previewRefreshMinDays must be >= 1", service.ErrValidation)
	case e.MaxMonitoredHosts < -1:
		return fmt.Errorf("%w: maxMonitoredHosts must be >= -1 (-1 = unlimited)", service.ErrValidation)
	case e.HealthCheckMinutes < 1:
		return fmt.Errorf("%w: healthCheckMinutes must be >= 1", service.ErrValidation)
	default:
		return nil
	}
}

// List returns every billing tier ascending, each with the capabilities of its org default bundle.
func List(ctx context.Context) ([]Entitlements, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, "SELECT plan, name, price_cents, currency FROM plan ORDER BY sort, plan")
	if err != nil {
		return nil, fmt.Errorf("failed to list plans: %w", err)
	}
	// Collect the billing rows first — we can't start a new query on the same conn mid-iteration.
	out := []Entitlements{}
	for rows.Next() {
		var e Entitlements
		if err := rows.Scan(&e.Plan, &e.Name, &e.PriceCents, &e.Currency); err != nil {
			rows.Close()
			return nil, fmt.Errorf("failed to scan plan: %w", err)
		}
		out = append(out, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := resolveCaps(ctx, conn, OrgDefault(out[i].Plan), &out[i]); err != nil {
			return nil, fmt.Errorf("failed to resolve plan %d: %w", out[i].Plan, err)
		}
	}
	return out, nil
}

// Create inserts a new plan with its access and default bundles. With autoID the id comes from
// plan_id_seq (1000 up); otherwise e.Plan must not already exist.
func Create(ctx context.Context, e Entitlements, a Access, autoID bool) (PlanInfo, error) {
	if autoID {
		e.Plan = 0
	}
	if err := validate(&e); err != nil {
		return PlanInfo{}, err
	}
	if err := normalizeAccess(&a); err != nil {
		return PlanInfo{}, err
	}
	if e.Currency == "" {
		e.Currency = "USD"
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return PlanInfo{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return PlanInfo{}, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	if autoID {
		if e.Plan, err = nextPlanID(ctx, tx); err != nil {
			return PlanInfo{}, err
		}
	}
	if a.OwnerOrgID != nil {
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM organization WHERE id = $1)", *a.OwnerOrgID).Scan(&exists); err != nil {
			return PlanInfo{}, err
		}
		if !exists {
			return PlanInfo{}, fmt.Errorf("%w: organization %v", service.ErrValidation, *a.OwnerOrgID)
		}
	}
	if a.Sort == 0 && e.Plan < FirstPlanID {
		a.Sort = e.Plan
	}
	tag, err := tx.Exec(ctx, `INSERT INTO plan (plan, name, price_cents, currency, owner_org_id, audience, editors, section, pricing, sort)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (plan) DO NOTHING`,
		e.Plan, e.Name, e.PriceCents, e.Currency, a.OwnerOrgID, a.Audience, a.Editors, a.Section, a.Pricing, a.Sort)
	if err != nil {
		return PlanInfo{}, fmt.Errorf("failed to create plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return PlanInfo{}, fmt.Errorf("%w: plan %d already exists", service.ErrConflict, e.Plan)
	}
	// The price list (docs/BILLING.md) starts with the given price in the given currency.
	if a.Pricing == PricingFixed {
		if _, err := tx.Exec(ctx, "INSERT INTO plan_price (plan, currency, monthly_minor) VALUES ($1, $2, $3) ON CONFLICT (plan, currency) DO NOTHING",
			e.Plan, e.Currency, e.PriceCents); err != nil {
			return PlanInfo{}, fmt.Errorf("failed to create plan price: %w", err)
		}
	}
	if err := upsertDefaults(ctx, tx, e); err != nil {
		return PlanInfo{}, err
	}
	out, err := GetPlanIn(ctx, tx, e.Plan, false)
	if err != nil {
		return PlanInfo{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PlanInfo{}, fmt.Errorf("failed to commit plan: %w", err)
	}
	return out, nil
}

// Update replaces an existing tier's name and default-bundle capabilities. Prices are not changed
// here: they live in plan_price and are edited through the billing catalog (PUT /plans/:plan/prices).
func Update(ctx context.Context, plan int, e Entitlements) (Entitlements, error) {
	e.Plan = plan
	if err := validate(&e); err != nil {
		return Entitlements{}, err
	}
	if e.Currency == "" {
		e.Currency = "USD"
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	err = tx.QueryRow(ctx, "UPDATE plan SET name = $2 WHERE plan = $1 RETURNING price_cents, currency", e.Plan, e.Name).
		Scan(&e.PriceCents, &e.Currency)
	if errors.Is(err, pgx.ErrNoRows) {
		return Entitlements{}, fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
	}
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to update plan: %w", err)
	}
	if err := upsertDefaults(ctx, tx, e); err != nil {
		return Entitlements{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Entitlements{}, fmt.Errorf("failed to commit plan: %w", err)
	}
	return e, nil
}

// Delete removes a billing tier. Its def:org:N / def:usr:N bundles are intentionally LEFT in
// place: orgs/customers still on that level keep resolving (and planIdentity clamps their name
// down to the next lower tier), so deletion never leaves a subject un-served.
func Delete(ctx context.Context, plan int) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, "DELETE FROM plan WHERE plan = $1", plan)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" { // foreign_key_violation: a subscription uses it
		return fmt.Errorf("%w: plan %d has subscriptions; move them to another plan first", service.ErrConflict, plan)
	}
	if err != nil {
		return fmt.Errorf("failed to delete plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
	}
	return nil
}

// upsertDefaults writes the tier's org and personal default bundles from e's capability values.
func upsertDefaults(ctx context.Context, tx pgx.Tx, e Entitlements) error {
	for _, id := range []string{OrgDefault(e.Plan), PersonalDefault(e.Plan)} {
		_, err := tx.Exec(ctx, `
			INSERT INTO entitlement (id, parent_id, max_short_urls, custom_keys, max_campaigns, max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing,
				max_seats, max_owned_organizations, max_landing_pages, max_routers, max_brand_protections, custom_qr, form_relay, brand_protection, max_blocked_attempts,
				max_qr_codes_per_link, stats_history_days, custom_qr_refs, max_api_tokens, api_token_ttls, qr_stats, preview_refresh_min_days, link_passwords, max_notification_subscriptions, audit_days, max_visitor_period_days, max_upload_mb, storage_mb, assistant_questions_monthly, city_stats, conversions_monthly, max_monitored_hosts, health_check_minutes)
			VALUES ($1, 'root', $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35)
			ON CONFLICT (id) DO UPDATE SET
				max_short_urls = EXCLUDED.max_short_urls, custom_keys = EXCLUDED.custom_keys,
				max_campaigns = EXCLUDED.max_campaigns, max_urls_per_campaign = EXCLUDED.max_urls_per_campaign,
				max_ttl_seconds = EXCLUDED.max_ttl_seconds, stats_level = EXCLUDED.stats_level, smart_routing = EXCLUDED.smart_routing,
				max_seats = EXCLUDED.max_seats, max_owned_organizations = EXCLUDED.max_owned_organizations,
				max_landing_pages = EXCLUDED.max_landing_pages, max_routers = EXCLUDED.max_routers,
				max_brand_protections = EXCLUDED.max_brand_protections, custom_qr = EXCLUDED.custom_qr,
				form_relay = EXCLUDED.form_relay, brand_protection = EXCLUDED.brand_protection, max_blocked_attempts = EXCLUDED.max_blocked_attempts,
				max_qr_codes_per_link = EXCLUDED.max_qr_codes_per_link, stats_history_days = EXCLUDED.stats_history_days, custom_qr_refs = EXCLUDED.custom_qr_refs, max_api_tokens = EXCLUDED.max_api_tokens, api_token_ttls = EXCLUDED.api_token_ttls, qr_stats = EXCLUDED.qr_stats, preview_refresh_min_days = EXCLUDED.preview_refresh_min_days, link_passwords = EXCLUDED.link_passwords, max_notification_subscriptions = EXCLUDED.max_notification_subscriptions, audit_days = EXCLUDED.audit_days, max_visitor_period_days = EXCLUDED.max_visitor_period_days, max_upload_mb = EXCLUDED.max_upload_mb, storage_mb = EXCLUDED.storage_mb, assistant_questions_monthly = EXCLUDED.assistant_questions_monthly, city_stats = EXCLUDED.city_stats, conversions_monthly = EXCLUDED.conversions_monthly, max_monitored_hosts = EXCLUDED.max_monitored_hosts, health_check_minutes = EXCLUDED.health_check_minutes`,
			id, e.MaxShortURLs, e.CustomKeys, e.MaxCampaigns, e.MaxURLsPerCampaign, e.MaxTTLSeconds, e.StatsLevel, e.SmartRouting,
			e.MaxSeats, e.MaxOwnedOrganizations, e.MaxLandingPages, e.MaxRouters, e.MaxBrandProtections, e.CustomQR, e.FormRelay, e.BrandProtection, e.MaxBlockedAttempts,
			e.MaxQRCodesPerLink, e.StatsHistoryDays, e.CustomQRRefs, e.MaxAPITokens, e.APITokenTTLs, e.QRStats, e.PreviewRefreshMinDays, e.LinkPasswords, e.MaxNotificationSubscriptions, e.AuditDays, e.MaxVisitorPeriodDays, e.MaxUploadMB, e.StorageMB, e.AssistantQuestionsMonthly, e.CityStats, e.ConversionsMonthly, e.MaxMonitoredHosts, e.HealthCheckMinutes)
		if err != nil {
			return fmt.Errorf("failed to upsert default bundle %q: %w", id, err)
		}
	}
	return nil
}

// errNoRows lets callers in this package test for a missing row without importing pgx directly.
var errNoRows = pgx.ErrNoRows

func wrapNoRows(err error, msg string, args ...any) error {
	if errors.Is(err, errNoRows) {
		return fmt.Errorf("%w: "+msg, append([]any{service.ErrNotFound}, args...)...)
	}
	return err
}
