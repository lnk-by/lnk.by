package entitlement

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
)

// Additive grants (docs/REFERRALS.md, "The additive grant layer"): rows of entitlement_grant add capacity on
// top of whatever the plan and overrides resolve to, and survive plan changes. They apply in ForOrg and
// ForMember only — For(plan), the catalog and billing never see them, so a bonus can't leak into a plan.

// GrantFeature is a capability a grant may add to: an entitlement column, its JSON name and how to reach
// the resolved field.
type GrantFeature struct {
	Column string `json:"feature"`
	JSON   string `json:"json"`
	Bool   bool   `json:"bool"`
	num    func(e *Entitlements) *int
	flag   func(e *Entitlements) *bool
}

// GrantFeatures are the capabilities grants may add to: org-wide counters and on/off features. Per-item
// limits, retention and access levels are left out on purpose (see docs/REFERRALS.md, "Rewardable
// capabilities").
var GrantFeatures = []GrantFeature{
	{Column: "max_short_urls", JSON: "maxShortURLs", num: func(e *Entitlements) *int { return &e.MaxShortURLs }},
	{Column: "max_landing_pages", JSON: "maxLandingPages", num: func(e *Entitlements) *int { return &e.MaxLandingPages }},
	{Column: "max_campaigns", JSON: "maxCampaigns", num: func(e *Entitlements) *int { return &e.MaxCampaigns }},
	{Column: "max_routers", JSON: "maxRouters", num: func(e *Entitlements) *int { return &e.MaxRouters }},
	{Column: "max_notification_subscriptions", JSON: "maxNotificationSubscriptions", num: func(e *Entitlements) *int { return &e.MaxNotificationSubscriptions }},
	{Column: "max_seats", JSON: "maxSeats", num: func(e *Entitlements) *int { return &e.MaxSeats }},
	{Column: "max_api_tokens", JSON: "maxApiTokens", num: func(e *Entitlements) *int { return &e.MaxAPITokens }},
	{Column: "max_brand_protections", JSON: "maxBrandProtections", num: func(e *Entitlements) *int { return &e.MaxBrandProtections }},
	{Column: "storage_mb", JSON: "storageMb", num: func(e *Entitlements) *int { return &e.StorageMB }},
	{Column: "assistant_questions_monthly", JSON: "assistantQuestionsMonthly", num: func(e *Entitlements) *int { return &e.AssistantQuestionsMonthly }},
	{Column: "conversions_monthly", JSON: "conversionsMonthly", num: func(e *Entitlements) *int { return &e.ConversionsMonthly }},
	{Column: "max_monitored_hosts", JSON: "maxMonitoredHosts", num: func(e *Entitlements) *int { return &e.MaxMonitoredHosts }},
	{Column: "custom_keys", JSON: "customKeys", Bool: true, flag: func(e *Entitlements) *bool { return &e.CustomKeys }},
	{Column: "custom_qr", JSON: "customQR", Bool: true, flag: func(e *Entitlements) *bool { return &e.CustomQR }},
	{Column: "qr_stats", JSON: "qrStats", Bool: true, flag: func(e *Entitlements) *bool { return &e.QRStats }},
	{Column: "city_stats", JSON: "cityStats", Bool: true, flag: func(e *Entitlements) *bool { return &e.CityStats }},
	{Column: "link_passwords", JSON: "linkPasswords", Bool: true, flag: func(e *Entitlements) *bool { return &e.LinkPasswords }},
	{Column: "smart_routing", JSON: "smartRouting", Bool: true, flag: func(e *Entitlements) *bool { return &e.SmartRouting }},
	{Column: "custom_qr_refs", JSON: "customQRRefs", Bool: true, flag: func(e *Entitlements) *bool { return &e.CustomQRRefs }},
}

// GrantFeatureByColumn finds a grantable capability by its entitlement column.
func GrantFeatureByColumn(col string) (GrantFeature, bool) {
	for _, f := range GrantFeatures {
		if f.Column == col {
			return f, true
		}
	}
	return GrantFeature{}, false
}

// grantSQL sums the organization's active grants per feature, keeping referral-made grants apart from
// superadmin comps (only the former are clamped to the ceiling).
const grantSQL = `
SELECT feature, source_kind = 'superadmin' AS comp, COALESCE(SUM(delta), 0), COALESCE(bool_or(flag), false)
  FROM entitlement_grant
 WHERE org_id = $1 AND status = 'active' AND (valid_until IS NULL OR valid_until > now())
 GROUP BY feature, source_kind = 'superadmin'`

type grantRow struct {
	feature string
	comp    bool
	delta   int
	flag    bool
}

// ceiling reads the referral bonus ceiling (referral_config 'default'.config.ceiling): the most referral
// bonus per numeric feature an organization may have. A missing row or key means no ceiling.
func ceiling(ctx context.Context, q capQuerier) map[string]int {
	var raw []byte
	err := q.QueryRow(ctx, "SELECT config->'ceiling' FROM referral_config WHERE id = 'default'").Scan(&raw)
	out := map[string]int{}
	if err != nil || len(raw) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

// rowQuerier is what applyGrants needs: QueryRow and Query (both *pgxpool.Conn and pgx.Tx).
type rowQuerier interface {
	capQuerier
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// applyGrants adds the organization's active grants to e and records the bonus for display. Columns in
// skip (a member's own explicit override) are left alone. Unlimited stays unlimited.
func applyGrants(ctx context.Context, q rowQuerier, orgID uuid.UUID, e *Entitlements, skip map[string]bool) error {
	rows, err := q.Query(ctx, grantSQL, orgID)
	if err != nil {
		return fmt.Errorf("failed to load grants: %w", err)
	}
	list := []grantRow{}
	for rows.Next() {
		var g grantRow
		if err := rows.Scan(&g.feature, &g.comp, &g.delta, &g.flag); err != nil {
			rows.Close()
			return err
		}
		list = append(list, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	ceil := ceiling(ctx, q)
	sums := map[string]int{}
	flags := map[string]bool{}
	for _, g := range list {
		f, ok := GrantFeatureByColumn(g.feature)
		if !ok || skip[g.feature] {
			continue
		}
		if f.Bool {
			flags[f.Column] = flags[f.Column] || g.flag
			continue
		}
		d := max(g.delta, 0)
		if !g.comp {
			if c, ok := ceil[f.Column]; ok && c >= 0 && d > c {
				d = c
			}
		}
		sums[f.Column] += d
	}
	for _, f := range GrantFeatures {
		if f.Bool {
			if flags[f.Column] && !*f.flag(e) {
				*f.flag(e) = true
				e.BonusFlags = append(e.BonusFlags, f.JSON)
			}
			continue
		}
		d := sums[f.Column]
		if d <= 0 || Unlimited(*f.num(e)) {
			continue
		}
		*f.num(e) += d
		if e.Bonus == nil {
			e.Bonus = map[string]int{}
		}
		e.Bonus[f.JSON] = d
	}
	return nil
}

// memberExplicit returns the grantable columns a member's own bundle sets explicitly: an admin's
// deliberate restriction wins over the organization's bonus.
func memberExplicit(ctx context.Context, q capQuerier, bundleID *string) (map[string]bool, error) {
	out := map[string]bool{}
	if bundleID == nil || *bundleID == "" {
		return out, nil
	}
	cols := ""
	for i, f := range GrantFeatures {
		if i > 0 {
			cols += ", "
		}
		cols += f.Column + " IS NOT NULL"
	}
	vals := make([]bool, len(GrantFeatures))
	ptrs := make([]any, len(vals))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	err := q.QueryRow(ctx, "SELECT "+cols+" FROM entitlement WHERE id = $1", *bundleID).Scan(ptrs...)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the member bundle: %w", err)
	}
	for i, f := range GrantFeatures {
		if vals[i] {
			out[f.Column] = true
		}
	}
	return out, nil
}
