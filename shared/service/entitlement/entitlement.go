// Package entitlement maps an organization's numeric plan level to the concrete
// capabilities it unlocks. Plans are numeric and ordered — 0 = free, higher = more
// entitled — and the plan level is stored on the organization.
//
// What each level grants is DATA, not code: rows in the `plans` table, managed at runtime
// by a superadmin (see the /plans API). This lets the operator define tier names, prices
// and limits without a code change or redeploy — development never has to guess them.
// The built-in `free` tier below is only a fail-safe fallback for an empty table; billing
// (Stripe) wiring is still out of scope.
package entitlement

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Entitlements describes one plan tier: its display identity (name, price) and the
// concrete capabilities it unlocks. Numeric limits use -1 for "unlimited".
type Entitlements struct {
	Plan         int    `json:"plan"`         // numeric plan level (0 = free, higher = more)
	Name         string `json:"name"`         // display name, e.g. "Free", "Pro"
	PriceCents   int    `json:"priceCents"`   // price per period in minor units (cents); 0 = free
	Currency     string `json:"currency"`     // ISO 4217 code, e.g. "USD"
	MaxShortURLs int    `json:"maxShortURLs"` // max active short URLs per org; -1 = unlimited
	CustomKeys   bool   `json:"customKeys"`   // may choose a custom short code
	// MaxCampaigns and MaxURLsPerCampaign cap campaign usage; -1 = unlimited.
	MaxCampaigns       int `json:"maxCampaigns"`
	MaxURLsPerCampaign int `json:"maxUrlsPerCampaign"`
	// MaxTTLSeconds caps a link's lifetime; 0 = unlimited. NOT yet enforced — valid_until
	// is not settable at create (see the shorturl TODO); carried for the catalog/UI.
	MaxTTLSeconds int `json:"maxTtlSeconds"`
	// StatsLevel controls how much of the (always-collected) stats the UI reveals:
	// 0 none, 1 total, 2 +daily, 3 +hourly/geo. Presentation only — no backend gating.
	StatsLevel int `json:"statsLevel"`
	// SmartRouting allows conditional / transparent routing (routers with conditions or auto mode).
	SmartRouting bool `json:"smartRouting"`
}

// columns is the plans column list, in struct-field order, shared by every query.
const columns = "plan, name, price_cents, currency, max_short_urls, custom_keys, " +
	"max_campaigns, max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing"

func (e *Entitlements) ptrs() []any {
	return []any{
		&e.Plan, &e.Name, &e.PriceCents, &e.Currency, &e.MaxShortURLs, &e.CustomKeys,
		&e.MaxCampaigns, &e.MaxURLsPerCampaign, &e.MaxTTLSeconds, &e.StatsLevel, &e.SmartRouting,
	}
}

// free is the built-in fallback used only when the plans table has no row at or below the
// requested level (e.g. an empty table). It guarantees resolution never fails closed.
var free = Entitlements{
	Plan: 0, Name: "Free", Currency: "USD", MaxShortURLs: 25, CustomKeys: false,
	MaxCampaigns: 1, MaxURLsPerCampaign: 5, MaxTTLSeconds: 0, StatsLevel: 1,
}

// For resolves the entitlements for a plan level: the highest defined tier at or below the
// level, so a level above the top tier gets the top tier (never under-served) and the
// returned Plan echoes the requested level. Falls back to the built-in free tier if no
// tier is defined at or below the level.
func For(ctx context.Context, plan int) (Entitlements, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var e Entitlements
	q := "SELECT " + columns + " FROM plans WHERE plan <= $1 ORDER BY plan DESC LIMIT 1"
	switch err := conn.QueryRow(ctx, q, plan).Scan(e.ptrs()...); {
	case errors.Is(err, pgx.ErrNoRows):
		f := free
		f.Plan = plan
		return f, nil
	case err != nil:
		return Entitlements{}, fmt.Errorf("failed to resolve plan entitlements: %w", err)
	}
	e.Plan = plan // echo the requested level, not the clamped tier
	return e, nil
}

// List returns every defined plan tier ascending by level — for a pricing page or the
// superadmin plan manager.
func List(ctx context.Context) ([]Entitlements, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, "SELECT "+columns+" FROM plans ORDER BY plan")
	if err != nil {
		return nil, fmt.Errorf("failed to list plans: %w", err)
	}
	defer rows.Close()

	out := []Entitlements{}
	for rows.Next() {
		var e Entitlements
		if err := rows.Scan(e.ptrs()...); err != nil {
			return nil, fmt.Errorf("failed to scan plan: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// validate checks a tier before it is written.
func (e *Entitlements) validate() error {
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
	default:
		return nil
	}
}

// Create inserts a new plan tier; the level must not already exist (ErrConflict otherwise).
func Create(ctx context.Context, e Entitlements) (Entitlements, error) {
	if err := e.validate(); err != nil {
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

	tag, err := conn.Exec(ctx,
		"INSERT INTO plans ("+columns+") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) ON CONFLICT (plan) DO NOTHING",
		e.Plan, e.Name, e.PriceCents, e.Currency, e.MaxShortURLs, e.CustomKeys,
		e.MaxCampaigns, e.MaxURLsPerCampaign, e.MaxTTLSeconds, e.StatsLevel, e.SmartRouting)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to create plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Entitlements{}, fmt.Errorf("%w: plan %d already exists", service.ErrConflict, e.Plan)
	}
	return e, nil
}

// Update replaces the fields of an existing plan tier; the level must exist (ErrNotFound
// otherwise). The plan level itself is the identity and is not changed here.
func Update(ctx context.Context, plan int, e Entitlements) (Entitlements, error) {
	e.Plan = plan
	if err := e.validate(); err != nil {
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

	tag, err := conn.Exec(ctx,
		"UPDATE plans SET name = $2, price_cents = $3, currency = $4, max_short_urls = $5, custom_keys = $6, "+
			"max_campaigns = $7, max_urls_per_campaign = $8, max_ttl_seconds = $9, stats_level = $10, smart_routing = $11 WHERE plan = $1",
		e.Plan, e.Name, e.PriceCents, e.Currency, e.MaxShortURLs, e.CustomKeys,
		e.MaxCampaigns, e.MaxURLsPerCampaign, e.MaxTTLSeconds, e.StatsLevel, e.SmartRouting)
	if err != nil {
		return Entitlements{}, fmt.Errorf("failed to update plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Entitlements{}, fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
	}
	return e, nil
}

// Delete removes a plan tier. Orgs still on a deleted level resolve down to the next lower
// tier (or the built-in free fallback), so deletion never leaves an org un-served.
func Delete(ctx context.Context, plan int) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, "DELETE FROM plans WHERE plan = $1", plan)
	if err != nil {
		return fmt.Errorf("failed to delete plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
	}
	return nil
}

// Unlimited reports whether a numeric limit (e.g. MaxShortURLs) means "no limit".
func Unlimited(limit int) bool {
	return limit < 0
}
