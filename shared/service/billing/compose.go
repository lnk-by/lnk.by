package billing

// Custom plans (docs/BILLING.md, phase 3): an organization admin composes a plan from feature options;
// the plan belongs to the organization and costs the sum of its options. An edit of a plan that is in
// use (subscribed, assigned or ever paid for) is saved as a new plan, so the price lock and the history
// stay exact; the subscription then moves to it through the usual plan change (checkout).

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
)

// DefaultComposedName names a composed plan saved without a name.
const DefaultComposedName = "Custom plan"

// UnsavedPlan is the plan id of a quote for a composition that isn't saved yet.
const UnsavedPlan = -1

// valuesOf reads the values of the composable features (those with options) from resolved entitlements.
func valuesOf(features []FeatureInfo, e entitlement.Entitlements) map[string]string {
	out := map[string]string{}
	for _, info := range features {
		if f, ok := FeatureByKey(info.Feature); ok {
			out[f.Key] = f.ValueOf(e)
		}
	}
	return out
}

// priceValues sums the monthly prices of the options a set of values picks: the option equal to each
// value, else (no such option any more) the cheapest priced option covering it. A feature not in values gets its free value.
// Returns the features no priced option covers (then the sum is incomplete).
func priceValues(features []FeatureInfo, values map[string]string, currency string) (int64, []string) {
	var total int64
	missing := []string{}
	for _, info := range features {
		f, ok := FeatureByKey(info.Feature)
		if !ok {
			continue
		}
		want, ok := values[f.Key]
		if !ok || want == info.FreeValue || f.Covers(info.FreeValue, want) {
			continue
		}
		best, found, exact := int64(0), false, false
		for _, o := range info.Options {
			price, priced := o.Prices[currency]
			if o.Value == want {
				best, found, exact = price, priced, true
				break
			}
			if priced && f.Covers(o.Value, want) && (!found || price < best) {
				best, found = price, true
			}
		}
		if exact && !found {
			best = 0
		}
		if !found {
			missing = append(missing, f.Key)
			continue
		}
		total += best
	}
	return total, missing
}

// validateChoices checks a composition: every feature with options must have exactly one of its
// options, and nothing else may be chosen. Returns the canonical values.
func validateChoices(features []FeatureInfo, choices map[string]string) (map[string]string, error) {
	out := map[string]string{}
	known := map[string]bool{}
	for _, info := range features {
		known[info.Feature] = len(info.Options) > 0
		if len(info.Options) == 0 {
			continue
		}
		f, _ := FeatureByKey(info.Feature)
		raw, ok := choices[info.Feature]
		if !ok {
			return nil, fmt.Errorf("%w: choose an option for %s", service.ErrValidation, info.Feature)
		}
		v, err := f.Normalize(raw)
		if err != nil {
			return nil, err
		}
		found := false
		for _, o := range info.Options {
			if o.Value == v {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: %s: %q is not one of its options", service.ErrValidation, info.Feature, raw)
		}
		out[info.Feature] = v
	}
	for k := range choices {
		if offered, ok := known[k]; !ok || !offered {
			return nil, fmt.Errorf("%w: %q is not a composable feature", service.ErrValidation, k)
		}
	}
	return out, nil
}

func normalizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = DefaultComposedName
	}
	if len(name) > 64 {
		return "", fmt.Errorf("%w: plan name is longer than 64 characters", service.ErrValidation)
	}
	return name, nil
}

// CheaperPlan is a plan for everyone that grants at least the composed limits for less.
type CheaperPlan struct {
	Plan         int    `json:"plan"`
	Name         string `json:"name"`
	MonthlyMinor int64  `json:"monthlyMinor"`
}

// cheaperPlans lists the plans for everyone that cover every chosen value and cost less per month than
// composed, cheapest first.
func cheaperPlans(ctx context.Context, q querier, features []FeatureInfo, values map[string]string, currency string, composed int64) ([]CheaperPlan, error) {
	plans, err := entitlement.ListPlans(ctx)
	if err != nil {
		return nil, err
	}
	out := []CheaperPlan{}
	for _, p := range plans {
		if p.Audience != entitlement.AudienceEveryone {
			continue
		}
		covers := true
		for k, want := range values {
			f, _ := FeatureByKey(k)
			if !f.Covers(f.ValueOf(p.Entitlements), want) {
				covers = false
				break
			}
		}
		if !covers {
			continue
		}
		_, _, price, err := planPriceFor(ctx, q, p.Plan, currency)
		if err != nil {
			continue // no price in this currency
		}
		if price.MonthlyMinor < composed {
			out = append(out, CheaperPlan{Plan: p.Plan, Name: p.Name, MonthlyMinor: price.MonthlyMinor})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].MonthlyMinor < out[j].MonthlyMinor })
	return out, nil
}

// CompositionPreview is the price of an unsaved composition, what choosing it would change, and the
// plans for everyone that give as much for less.
type CompositionPreview struct {
	Preview
	Cheaper []CheaperPlan `json:"cheaper"`
}

// PreviewComposition prices a composition for an organization (nil = nobody signed in) without saving it.
func PreviewComposition(ctx context.Context, orgID *uuid.UUID, name string, choices map[string]string, currency string, period Period, now time.Time) (CompositionPreview, error) {
	if !period.Valid() {
		return CompositionPreview{}, fmt.Errorf("%w: period must be month or year", service.ErrValidation)
	}
	code, ok := payment.NormalizeCurrency(currency)
	if !ok {
		return CompositionPreview{}, fmt.Errorf("%w: %q is not a currency code", service.ErrValidation, currency)
	}
	name, err := normalizeName(name)
	if err != nil {
		return CompositionPreview{}, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return CompositionPreview{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	features, err := listFeaturesIn(ctx, conn)
	if err != nil {
		return CompositionPreview{}, err
	}
	values, err := validateChoices(features, choices)
	if err != nil {
		return CompositionPreview{}, err
	}
	var sub *Subscription
	current := FreePlan
	if orgID != nil {
		if sub, err = loadSubscription(ctx, conn, *orgID, false); err != nil {
			return CompositionPreview{}, err
		}
		if current, err = orgPlan(ctx, conn, *orgID); err != nil {
			return CompositionPreview{}, err
		}
	}
	if err := checkCurrency(ctx, code, sub); err != nil {
		return CompositionPreview{}, err
	}
	monthly, missing := priceValues(features, values, code)
	if len(missing) > 0 {
		return CompositionPreview{}, fmt.Errorf("%w: no %s price for %s", service.ErrValidation, code, strings.Join(missing, ", "))
	}
	adj, promo, err := discountsFor(ctx, orgID, UnsavedPlan, period)
	if err != nil {
		return CompositionPreview{}, err
	}
	s := GetSettings(ctx)
	q := Calculate(PriceInput{
		Plan: UnsavedPlan, PlanName: name, Pricing: entitlement.PricingComposed, Currency: code, Period: period,
		MonthlyMinor: monthly, AnnualDiscountPercent: s.AnnualDiscountPercent,
		Adjustment: adj, Promo: promo, MaxCombinedDiscount: s.MaxCombinedDiscount, Now: now.UTC(),
	})
	ch, err := classify(sub, current, q, now)
	if err != nil {
		// past due: the price is still worth showing; checkout refuses the change later
		ch = Change{Kind: ChangeNew, Effective: "now", ChargeMinor: q.AmountMinor}
		if !errors.Is(err, service.ErrConflict) {
			return CompositionPreview{}, err
		}
	}
	cheaper, err := cheaperPlans(ctx, conn, features, values, code, monthly)
	if err != nil {
		return CompositionPreview{}, err
	}
	if !sub.Live() {
		sub = nil
	}
	return CompositionPreview{Preview: Preview{Quote: q, Change: ch, Subscription: sub}, Cheaper: cheaper}, nil
}

// planInUse reports whether a plan is anybody's plan, a subscription's (current, scheduled or trial),
// or was ever paid for: then an organization's edit must not change it in place.
func planInUse(ctx context.Context, q querier, plan int) (bool, error) {
	var used bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organization WHERE plan = $1)
		OR EXISTS (SELECT 1 FROM customer WHERE plan = $1)
		OR EXISTS (SELECT 1 FROM subscription WHERE plan = $1 OR pending_plan = $1 OR trial_plan = $1)
		OR EXISTS (SELECT 1 FROM payment WHERE (quote->>'plan')::int = $1)`, plan).Scan(&used)
	if err != nil {
		return false, fmt.Errorf("failed to check whether plan %d is in use: %w", plan, err)
	}
	return used, nil
}

// SavedPlan is the result of saving a composition.
type SavedPlan struct {
	Plan      entitlement.PlanInfo `json:"plan"`
	Versioned bool                 `json:"versioned"`          // the edited plan was in use: this is a new plan
	Replaces  *int                 `json:"replaces,omitempty"` // the plan this version replaces
}

// Composer is who saves a composition: the active organization, and whether a superadmin acts for it.
type Composer struct {
	OrgID      uuid.UUID
	Superadmin bool
}

// SaveComposition saves a composed plan for an organization. plan nil creates one (owned by the
// organization, seen and edited by it); otherwise the organization's own composed plan is changed —
// in place while nobody uses it, else as a new plan that replaces it.
func SaveComposition(ctx context.Context, by Composer, plan *int, name string, choices map[string]string) (SavedPlan, error) {
	name, err := normalizeName(name)
	if err != nil {
		return SavedPlan{}, err
	}
	var out SavedPlan
	err = withTx(ctx, func(tx pgx.Tx) error {
		features, err := listFeaturesIn(ctx, tx)
		if err != nil {
			return err
		}
		values, err := validateChoices(features, choices)
		if err != nil {
			return err
		}
		org := by.OrgID
		access := entitlement.Access{
			OwnerOrgID: &org, Audience: entitlement.AudienceOwner, Editors: entitlement.EditorsOwner,
			Section: entitlement.SectionMore, Pricing: entitlement.PricingComposed,
		}
		id := 0
		if plan == nil {
			if id, err = entitlement.CreateComposedTx(ctx, tx, entitlement.ComposedPlan{Name: name, Access: access, Values: values}); err != nil {
				return err
			}
		} else {
			old, err := editablePlan(ctx, tx, by, *plan)
			if err != nil {
				return err
			}
			used, err := planInUse(ctx, tx, *plan)
			if err != nil {
				return err
			}
			if used {
				access = old.Access
				access.OwnerOrgName, access.ReplacedBy = nil, nil
				if id, err = entitlement.CreateComposedTx(ctx, tx, entitlement.ComposedPlan{Name: name, Access: access, Values: values}); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "UPDATE plan SET replaced_by = $2 WHERE plan = $1", *plan, id); err != nil {
					return fmt.Errorf("failed to link the new version: %w", err)
				}
				out.Versioned, out.Replaces = true, plan
			} else {
				id = *plan
				if err := entitlement.UpdateComposedTx(ctx, tx, id, name, values); err != nil {
					return err
				}
			}
		}
		out.Plan, err = entitlement.GetPlanIn(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return SavedPlan{}, err
	}
	return out, nil
}

// editablePlan loads (and locks) a plan the composer may change: the organization's own composed plan,
// edited by its owner (a superadmin may also change one only superadmins edit).
func editablePlan(ctx context.Context, tx pgx.Tx, by Composer, plan int) (entitlement.PlanInfo, error) {
	p, err := entitlement.GetPlanIn(ctx, tx, plan, true)
	if err != nil {
		return p, err
	}
	switch {
	case p.OwnerOrgID == nil || *p.OwnerOrgID != by.OrgID:
		if by.Superadmin {
			return p, fmt.Errorf("%w: plan %d doesn't belong to the active organization; change it in the Plan catalog", service.ErrValidation, plan)
		}
		return p, fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
	case p.Editors != entitlement.EditorsOwner && !by.Superadmin:
		return p, fmt.Errorf("%w: this plan is managed by the platform; use Customize to make your own copy", service.ErrForbidden)
	case p.Audience == entitlement.AudienceEveryone:
		return p, fmt.Errorf("%w: plan %d is published; change it in the Plan catalog", service.ErrValidation, plan)
	case p.Pricing != entitlement.PricingComposed:
		return p, fmt.Errorf("%w: plan %d has a fixed price and can't be changed in the composer", service.ErrValidation, plan)
	}
	return p, nil
}

// DeleteComposition deletes an organization's own composed plan that nobody uses (a draft).
func DeleteComposition(ctx context.Context, by Composer, plan int) error {
	return withTx(ctx, func(tx pgx.Tx) error {
		if _, err := editablePlan(ctx, tx, by, plan); err != nil {
			return err
		}
		used, err := planInUse(ctx, tx, plan)
		if err != nil {
			return err
		}
		if used {
			return fmt.Errorf("%w: plan %d is in use and is kept", service.ErrConflict, plan)
		}
		for _, sql := range []string{
			"UPDATE plan SET replaced_by = NULL WHERE replaced_by = $1",
			"DELETE FROM plan WHERE plan = $1",
		} {
			if _, err := tx.Exec(ctx, sql, plan); err != nil {
				return fmt.Errorf("failed to delete plan %d: %w", plan, err)
			}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM entitlement WHERE id = ANY($1)",
			[]string{entitlement.OrgDefault(plan), entitlement.PersonalDefault(plan)}); err != nil {
			return fmt.Errorf("failed to delete the plan's bundles: %w", err)
		}
		return nil
	})
}

// PlanComposition is a plan expressed as composer options, for Customize and for editing.
type PlanComposition struct {
	Plan     int               `json:"plan"`
	Name     string            `json:"name"`
	Choices  map[string]string `json:"choices"` // feature → the smallest option covering the plan's value
	Inexact  []string          `json:"inexact"` // features no option covers: the largest option is chosen
	Editable bool              `json:"editable"`
}

// ClosestOption returns the smallest option of a feature that covers want, or the largest option (and
// false) when none does. Options must not be empty.
func ClosestOption(f Feature, options []FeatureOption, want string) (string, bool) {
	best, found := "", false
	for _, o := range options {
		if o.Value == want {
			return o.Value, true
		}
		if f.Covers(o.Value, want) && (!found || f.Covers(best, o.Value)) {
			best, found = o.Value, true
		}
	}
	if found {
		return best, true
	}
	largest := options[0].Value
	for _, o := range options[1:] {
		if f.Covers(o.Value, largest) {
			largest = o.Value
		}
	}
	return largest, false
}

// CompositionOf returns a plan's limits as composer options. The plan must be one the organization sees
// (for everyone, its own, or the one it is on); superadmins see every plan.
func CompositionOf(ctx context.Context, org *uuid.UUID, superadmin bool, plan int) (PlanComposition, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return PlanComposition{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	p, err := entitlement.GetPlanIn(ctx, conn, plan, false)
	if err != nil {
		return PlanComposition{}, err
	}
	if !superadmin && !p.VisibleTo(org) {
		on := false
		if org != nil {
			current, err := orgPlan(ctx, conn, *org)
			if err != nil {
				return PlanComposition{}, err
			}
			on = current == plan
		}
		if !on {
			return PlanComposition{}, fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
		}
	}
	features, err := listFeaturesIn(ctx, conn)
	if err != nil {
		return PlanComposition{}, err
	}
	out := PlanComposition{Plan: plan, Name: p.Name, Choices: map[string]string{}, Inexact: []string{}}
	for _, info := range features {
		if len(info.Options) == 0 {
			continue
		}
		f, _ := FeatureByKey(info.Feature)
		v, exact := ClosestOption(f, info.Options, f.ValueOf(p.Entitlements))
		out.Choices[info.Feature] = v
		if !exact {
			out.Inexact = append(out.Inexact, info.Feature)
		}
	}
	out.Editable = org != nil && p.Pricing == entitlement.PricingComposed && p.Audience == entitlement.AudienceOwner &&
		p.OwnerOrgID != nil && *p.OwnerOrgID == *org && (p.Editors == entitlement.EditorsOwner || superadmin)
	return out, nil
}

// checkVisible refuses a plan the organization doesn't see (nil org = nobody signed in), unless it is
// the organization's current plan or its subscription's scheduled one.
func checkVisible(ctx context.Context, q querier, org *uuid.UUID, plan, current int, sub *Subscription) error {
	p, err := entitlement.GetPlanIn(ctx, q, plan, false)
	if err != nil {
		return err
	}
	if p.VisibleTo(org) || (org != nil && plan == current) {
		return nil
	}
	if sub.Live() && (sub.Plan == plan || (sub.PendingPlan != nil && *sub.PendingPlan == plan)) {
		return nil
	}
	return fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
}

// --- superadmin: plan access ---

// AccessInput is a superadmin's change of a plan's access (and name).
type AccessInput struct {
	Name string `json:"name"`
	entitlement.Access
}

// SetPlanAccess changes who owns, sees and edits a plan (publish, make standard, make special). A plan
// switched to a fixed price without a price list gets one from its composed price in every currency
// the composition is complete in, to be adjusted by hand.
func SetPlanAccess(ctx context.Context, plan int, in AccessInput) (entitlement.PlanInfo, error) {
	in.OwnerOrgName, in.ReplacedBy = nil, nil
	if strings.EqualFold(strings.TrimSpace(in.Pricing), entitlement.PricingFixed) {
		if err := seedFixedPrices(ctx, plan); err != nil {
			return entitlement.PlanInfo{}, err
		}
	}
	return entitlement.SetAccess(ctx, plan, in.Name, in.Access)
}

func seedFixedPrices(ctx context.Context, plan int) error {
	return withTx(ctx, func(tx pgx.Tx) error {
		p, err := entitlement.GetPlanIn(ctx, tx, plan, true)
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM plan_price WHERE plan = $1", plan).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		features, err := listFeaturesIn(ctx, tx)
		if err != nil {
			return err
		}
		currencies := map[string]bool{}
		for _, c := range GetSettings(ctx).Currencies {
			currencies[c] = true
		}
		for _, f := range features {
			for _, o := range f.Options {
				for c := range o.Prices {
					currencies[c] = true
				}
			}
		}
		values := valuesOf(features, p.Entitlements)
		seeded := 0
		for c := range currencies {
			amount, missing := priceValues(features, values, c)
			if len(missing) > 0 {
				continue
			}
			if _, err := tx.Exec(ctx, "INSERT INTO plan_price (plan, currency, monthly_minor) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING", plan, c, amount); err != nil {
				return fmt.Errorf("failed to seed the plan price: %w", err)
			}
			seeded++
		}
		if seeded == 0 {
			return fmt.Errorf("%w: plan %d has no prices and its limits can't be priced from feature prices; set its prices first", service.ErrValidation, plan)
		}
		return nil
	})
}

// --- the plans page ---

// CatalogPlan is a plan on the plans page: what it grants, who it belongs to, and what it costs in one
// currency.
type CatalogPlan struct {
	entitlement.PlanInfo
	Own          bool  `json:"own"`                // the organization's own plan
	Current      bool  `json:"current"`            // the plan the organization is on
	Editable     bool  `json:"editable"`           // the organization's admins may change it in the composer
	Replaces     *int  `json:"replaces,omitempty"` // the organization's plan this one is a newer version of
	HasPrice     bool  `json:"hasPrice"`
	MonthlyMinor int64 `json:"monthlyMinor"`
	AnnualMinor  int64 `json:"annualMinor"` // the effective annual price (own, or 12 × monthly less the discount)
}

// CatalogPlans lists the plans an organization (nil = nobody signed in) sees, priced in a currency: the
// plans for everyone, the organization's own (but not versions replaced by a newer one), and the plan it
// is on or scheduled to move to. Who owns a plan is shown to superadmins only.
func CatalogPlans(ctx context.Context, org *uuid.UUID, superadmin bool, currency string) ([]CatalogPlan, error) {
	plans, err := entitlement.ListPlans(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	current, pending := FreePlan, -1
	if org != nil {
		if current, err = orgPlan(ctx, conn, *org); err != nil {
			return nil, err
		}
		sub, err := loadSubscription(ctx, conn, *org, false)
		if err != nil {
			return nil, err
		}
		if sub.Live() && sub.PendingPlan != nil {
			pending = *sub.PendingPlan
		}
	}
	features, err := listFeaturesIn(ctx, conn)
	if err != nil {
		return nil, err
	}
	prices, err := planPrices(ctx, conn, currency)
	if err != nil {
		return nil, err
	}
	settings := GetSettings(ctx)
	replaces := map[int]int{} // newer version → the organization's plan it replaces
	for _, p := range plans {
		if org != nil && p.ReplacedBy != nil && p.OwnerOrgID != nil && *p.OwnerOrgID == *org {
			replaces[*p.ReplacedBy] = p.Plan
		}
	}
	out := []CatalogPlan{}
	for _, p := range plans {
		on := org != nil && (p.Plan == current || p.Plan == pending)
		own := org != nil && p.OwnerOrgID != nil && *p.OwnerOrgID == *org
		switch {
		case on:
		case !p.VisibleTo(org):
			continue
		case own && p.Audience == entitlement.AudienceOwner && p.ReplacedBy != nil:
			continue // an older version of the organization's plan
		}
		cp := CatalogPlan{PlanInfo: p, Own: own, Current: org != nil && p.Plan == current}
		if old, ok := replaces[p.Plan]; ok && own {
			cp.Replaces = &old
		}
		cp.Editable = own && p.Audience == entitlement.AudienceOwner && p.Pricing == entitlement.PricingComposed &&
			(p.Editors == entitlement.EditorsOwner || superadmin)
		if !superadmin {
			cp.OwnerOrgID, cp.OwnerOrgName, cp.ReplacedBy = nil, nil, nil
		}
		in := PriceInput{Plan: p.Plan, Currency: currency, AnnualDiscountPercent: settings.AnnualDiscountPercent, Period: Year}
		if p.Pricing == entitlement.PricingComposed {
			amount, missing := priceValues(features, valuesOf(features, p.Entitlements), currency)
			cp.HasPrice, in.MonthlyMinor = len(missing) == 0, amount
		} else {
			for _, pp := range prices {
				if pp.Plan == p.Plan {
					cp.HasPrice, in.MonthlyMinor, in.AnnualMinor = true, pp.MonthlyMinor, pp.AnnualMinor
				}
			}
		}
		if cp.HasPrice {
			cp.MonthlyMinor = in.MonthlyMinor
			cp.AnnualMinor = Calculate(in).AmountMinor
		}
		out = append(out, cp)
	}
	return out, nil
}
