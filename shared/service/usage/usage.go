// Package usage reports how much of its plan an organization has used (docs/USAGE.md): per countable
// limit what is used, what the plan gives, what the bonus (Referral bonus, superadmin comps) adds and the
// effective limit. The web shows it as usage meters with Upgrade / Invite-a-friend buttons.
package usage

import (
	"context"
	"errors"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/sealedcontext"
	"github.com/lnk.by/shared/service/settings"
)

// Meter is one countable limit. Limit is the effective value (Plan + Bonus); -1 = unlimited (then Plan is
// -1 and Bonus 0, as in entitlements: a bonus adds nothing to unlimited).
type Meter struct {
	Used  int64 `json:"used"`
	Plan  int   `json:"plan"`
	Bonus int   `json:"bonus"`
	Limit int   `json:"limit"`
	// UsedBytes is the exact stored size, for storageMb only (Used is in MB, rounded up).
	UsedBytes *int64 `json:"usedBytes,omitempty"`
}

// Usage is an organization's meters, by entitlement JSON field name (maxShortURLs, storageMb, …).
type Usage struct {
	OrgID  uuid.UUID        `json:"orgId"`
	Meters map[string]Meter `json:"meters"`
	// Campaign is "links in this campaign" against maxUrlsPerCampaign, when a campaign was asked for.
	Campaign *Meter `json:"campaign,omitempty"`
	// NudgeThresholdPct: the meters show Upgrade / Invite a friend from this share used (0 = always).
	NudgeThresholdPct int `json:"nudgeThresholdPct"`
	// IsAdmin: the caller may change the plan and earn the bonus for this organization.
	IsAdmin bool `json:"isAdmin"`
}

// counter is one count: the entitlement field it is measured against and its query ($1 = org), or — for
// a module that owns its schema (notify) — the module's own count function.
type counter struct {
	field string
	sql   string
	limit func(e *entitlement.Entitlements) int
	count func(ctx context.Context, org uuid.UUID) (int, error)
}

// Each count matches what the create path enforces (enforceOrgLimit and friends), so a meter at 100 % means
// the next create is refused.
var counters = []counter{
	{"maxShortURLs", "SELECT count(*) FROM shorturl WHERE organization_id = $1 AND status = 'active'", func(e *entitlement.Entitlements) int { return e.MaxShortURLs }, nil},
	{"maxCampaigns", "SELECT count(*) FROM campaign WHERE organization_id = $1 AND status = 'active'", func(e *entitlement.Entitlements) int { return e.MaxCampaigns }, nil},
	{"maxLandingPages", "SELECT count(*) FROM landingpage WHERE organization_id = $1 AND status = 'active'", func(e *entitlement.Entitlements) int { return e.MaxLandingPages }, nil},
	{"maxRouters", "SELECT count(*) FROM router WHERE organization_id = $1 AND status != 'deleted'", func(e *entitlement.Entitlements) int { return e.MaxRouters }, nil},
	{"maxApiTokens", "SELECT count(*) FROM api_token WHERE organization_id = $1", func(e *entitlement.Entitlements) int { return e.MaxAPITokens }, nil},
	// seats: members + pending invitations (the invitation route refuses at members + pending >= maxSeats)
	{"maxSeats", `SELECT (SELECT count(*) FROM membership WHERE organization_id = $1)
		+ (SELECT count(*) FROM sealed_context WHERE kind = '` + sealedcontext.KindOrgInvite + `' AND organization_id = $1
		   AND now() < valid_until AND used_count < max_uses)`, func(e *entitlement.Entitlements) int { return e.MaxSeats }, nil},
	// the notify schema belongs to the notify module (boundary_test): its own count, outside the batch
	{"maxNotificationSubscriptions", "", func(e *entitlement.Entitlements) int { return e.MaxNotificationSubscriptions }, notify.CountSubscriptions},
	{"maxBrandProtections", "SELECT count(*) FROM protected_entry WHERE organization_id = $1", func(e *entitlement.Entitlements) int { return e.MaxBrandProtections }, nil},
	{"maxMonitoredHosts", "SELECT count(*) FROM health_host_sub WHERE organization_id = $1", func(e *entitlement.Entitlements) int { return e.MaxMonitoredHosts }, nil},
	{"storageMb", "SELECT COALESCE(SUM(bytes), 0)::bigint FROM upload WHERE organization_id = $1", func(e *entitlement.Entitlements) int { return e.StorageMB }, nil},
	// AI assistant questions asked this calendar month (UTC) — the same row POST /assistant/ask counts in
	{"assistantQuestionsMonthly", `SELECT COALESCE((SELECT questions FROM assistant_usage WHERE organization_id = $1
		AND month = date_trunc('month', now() AT TIME ZONE 'UTC')::date), 0)`, func(e *entitlement.Entitlements) int { return e.AssistantQuestionsMonthly }, nil},
	// conversions (leads, sales, refunds) recorded this calendar month (UTC) — the row the track endpoints count in
	{"conversionsMonthly", `SELECT COALESCE((SELECT conversions FROM conversion_usage WHERE organization_id = $1
		AND month = date_trunc('month', now() AT TIME ZONE 'UTC')::date), 0)`, func(e *entitlement.Entitlements) int { return e.ConversionsMonthly }, nil},
}

// Fields are the meters Usage reports, in display order.
func Fields() []string {
	out := make([]string, 0, len(counters))
	for _, c := range counters {
		out = append(out, c.field)
	}
	return out
}

const mb = 1024 * 1024

// NudgeThreshold is the usage.nudge_threshold_pct setting (0..100; default 0 = always show the buttons).
func NudgeThreshold(ctx context.Context) int {
	if n, ok := settings.Int(ctx, settings.KeyUsageNudgeThreshold); ok && n >= 0 && n <= 100 {
		return n
	}
	return 0
}

func meter(used int64, e *entitlement.Entitlements, field string, limit int) Meter {
	m := Meter{Used: used, Limit: limit, Plan: limit}
	if !entitlement.Unlimited(limit) {
		m.Bonus = max(0, min(limit, e.Bonus[field]))
		m.Plan = limit - m.Bonus
	}
	return m
}

// ForOrg counts everything in one round trip (a pgx.Batch; notification subscriptions are counted by the
// notify module, which owns that schema) and pairs it with the organization's effective entitlements. campaign (optional) adds "links in this campaign"; ErrNotFound when it isn't the org's.
func ForOrg(ctx context.Context, org uuid.UUID, campaign *uuid.UUID) (*Usage, error) {
	ent, err := entitlement.ForOrg(ctx, org)
	if err != nil {
		return nil, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	b := &pgx.Batch{}
	for _, c := range counters {
		if c.count == nil {
			b.Queue(c.sql, org)
		}
	}
	if campaign != nil {
		b.Queue(`SELECT c.organization_id = $2,
			(SELECT count(*) FROM shorturl s WHERE s.campaign_id = c.id AND s.status = 'active')
			FROM campaign c WHERE c.id = $1`, *campaign, org)
	}
	br := conn.SendBatch(ctx, b)
	defer br.Close() //nolint:errcheck

	u := &Usage{OrgID: org, Meters: make(map[string]Meter, len(counters)), NudgeThresholdPct: NudgeThreshold(ctx)}
	for _, c := range counters {
		if c.count != nil {
			continue
		}
		var n int64
		if err := br.QueryRow().Scan(&n); err != nil {
			return nil, fmt.Errorf("failed to count %s: %w", c.field, err)
		}
		m := meter(n, &ent, c.field, c.limit(&ent))
		if c.field == "storageMb" {
			bytes := n
			m.UsedBytes = &bytes
			m.Used = (n + mb - 1) / mb
		}
		u.Meters[c.field] = m
	}
	if campaign != nil {
		var mine bool
		var n int64
		err := br.QueryRow().Scan(&mine, &n)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !mine) {
			return nil, fmt.Errorf("%w: campaign %v", service.ErrNotFound, *campaign)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to count the campaign's links: %w", err)
		}
		m := meter(n, &ent, "maxUrlsPerCampaign", ent.MaxURLsPerCampaign)
		u.Campaign = &m
	}
	if err := br.Close(); err != nil {
		return nil, err
	}
	for _, c := range counters {
		if c.count == nil {
			continue
		}
		n, err := c.count(ctx, org)
		if err != nil {
			return nil, fmt.Errorf("failed to count %s: %w", c.field, err)
		}
		u.Meters[c.field] = meter(int64(n), &ent, c.field, c.limit(&ent))
	}
	return u, nil
}
