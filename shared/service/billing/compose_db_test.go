package billing

import (
	"context"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
)

// freeChoices picks the free option of every feature the composer offers.
func freeChoices(t *testing.T) map[string]string {
	t.Helper()
	features, err := ListFeatures(context.Background())
	require.NoError(t, err)
	out := map[string]string{}
	for _, f := range features {
		if len(f.Options) > 0 {
			out[f.Feature] = f.FreeValue
		}
	}
	return out
}

func with(base map[string]string, kv ...string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

func catalogHas(t *testing.T, org *uuid.UUID, superadmin bool, plan int) (CatalogPlan, bool) {
	t.Helper()
	plans, err := CatalogPlans(context.Background(), org, superadmin, "USD")
	require.NoError(t, err)
	for _, p := range plans {
		if p.Plan == plan {
			return p, true
		}
	}
	return CatalogPlan{}, false
}

func TestComposerValidation(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	by := Composer{OrgID: org}
	free := freeChoices(t)

	missing := with(free)
	delete(missing, "max_short_urls")
	_, err := SaveComposition(ctx, by, nil, "", missing)
	assert.ErrorIs(t, err, service.ErrValidation, "every composable feature needs an option")
	_, err = SaveComposition(ctx, by, nil, "", with(free, "max_short_urls", "501"))
	assert.ErrorIs(t, err, service.ErrValidation, "not one of the options")
	_, err = SaveComposition(ctx, by, nil, "", with(free, "max_owned_organizations", "5"))
	assert.ErrorIs(t, err, service.ErrValidation, "not composable")
	_, err = SaveComposition(ctx, by, nil, "", with(free, "stats_level", "high"))
	assert.ErrorIs(t, err, service.ErrValidation)

	// values are normalized
	saved, err := SaveComposition(ctx, by, nil, "  ", with(free, "custom_keys", "TRUE", "max_short_urls", "0500"))
	require.NoError(t, err)
	assert.Equal(t, DefaultComposedName, saved.Plan.Name)
	assert.True(t, saved.Plan.CustomKeys)
	assert.Equal(t, 500, saved.Plan.MaxShortURLs)
}

func TestComposedPlanLifecycle(t *testing.T) {
	ctx := context.Background()
	orgA, orgB := newOrg(t), newOrg(t)
	a, b := Composer{OrgID: orgA}, Composer{OrgID: orgB}
	free := freeChoices(t)

	// an org admin composes a plan: 500 links ($3) + custom codes ($2) = $5 a month
	saved, err := SaveComposition(ctx, a, nil, "Team", with(free, "max_short_urls", "500", "custom_keys", "true"))
	require.NoError(t, err)
	id := saved.Plan.Plan
	assert.GreaterOrEqual(t, id, entitlement.FirstPlanID)
	assert.False(t, saved.Versioned)
	assert.Equal(t, entitlement.AudienceOwner, saved.Plan.Audience)
	assert.Equal(t, entitlement.EditorsOwner, saved.Plan.Editors)
	assert.Equal(t, entitlement.PricingComposed, saved.Plan.Pricing)
	require.NotNil(t, saved.Plan.OwnerOrgID)
	assert.Equal(t, orgA, *saved.Plan.OwnerOrgID)
	assert.Equal(t, 500, saved.Plan.MaxShortURLs)
	floor, err := entitlement.Floor(ctx)
	require.NoError(t, err)
	assert.Equal(t, floor.MaxOwnedOrganizations, saved.Plan.MaxOwnedOrganizations, "non-composable features inherit from root")

	pv, err := PreviewChange(ctx, &orgA, id, "USD", Month, t0)
	require.NoError(t, err)
	assert.Equal(t, int64(500), pv.Quote.AmountMinor)
	assert.Equal(t, entitlement.PricingComposed, pv.Quote.Pricing)
	pv, err = PreviewChange(ctx, &orgA, id, "USD", Year, t0)
	require.NoError(t, err)
	assert.Equal(t, int64(4980), pv.Quote.AmountMinor, "the system annual discount applies")

	// another organization (or nobody) can't see, price, customize or edit it
	_, err = PreviewChange(ctx, &orgB, id, "USD", Month, t0)
	assert.ErrorIs(t, err, service.ErrNotFound)
	_, err = PreviewChange(ctx, nil, id, "USD", Month, t0)
	assert.ErrorIs(t, err, service.ErrNotFound)
	_, err = CompositionOf(ctx, &orgB, false, id)
	assert.ErrorIs(t, err, service.ErrNotFound)
	_, err = SaveComposition(ctx, b, &id, "Mine", free)
	assert.ErrorIs(t, err, service.ErrNotFound)
	assert.ErrorIs(t, DeleteComposition(ctx, b, id), service.ErrNotFound)
	_, err = Checkout(ctx, CheckoutInput{OrgID: orgB, Plan: id, Currency: "USD", Period: Month}, t0)
	assert.ErrorIs(t, err, service.ErrNotFound)

	// the catalog: the owner sees it as its own and editable; others don't; the owner is for superadmins
	cp, ok := catalogHas(t, &orgA, false, id)
	require.True(t, ok)
	assert.True(t, cp.Own)
	assert.True(t, cp.Editable)
	assert.Equal(t, int64(500), cp.MonthlyMinor)
	assert.Nil(t, cp.OwnerOrgID)
	_, ok = catalogHas(t, &orgB, false, id)
	assert.False(t, ok)
	_, ok = catalogHas(t, nil, false, id)
	assert.False(t, ok)
	cp, ok = catalogHas(t, &orgA, true, id)
	require.True(t, ok)
	require.NotNil(t, cp.OwnerOrgName)

	// Customize: the plan as options
	comp, err := CompositionOf(ctx, &orgA, false, id)
	require.NoError(t, err)
	assert.Equal(t, "500", comp.Choices["max_short_urls"])
	assert.True(t, comp.Editable)
	assert.Empty(t, comp.Inexact)

	// an unused draft is changed in place
	saved, err = SaveComposition(ctx, a, &id, "Team", with(free, "max_short_urls", "10000", "custom_keys", "true"))
	require.NoError(t, err)
	assert.Equal(t, id, saved.Plan.Plan)
	assert.False(t, saved.Versioned)
	assert.Equal(t, 10000, saved.Plan.MaxShortURLs)

	// subscribed: $12 + $2
	sub := subscribe(t, orgA, id, Month, t0)
	assert.Equal(t, int64(1400), sub.Quote.AmountMinor)
	assert.Equal(t, id, planOf(t, orgA))

	// an edit of a plan in use is a new plan; the old one and the locked price stay
	saved, err = SaveComposition(ctx, a, &id, "Team+", with(free, "max_short_urls", "-1", "custom_keys", "true"))
	require.NoError(t, err)
	id2 := saved.Plan.Plan
	assert.NotEqual(t, id, id2)
	assert.True(t, saved.Versioned)
	require.NotNil(t, saved.Replaces)
	assert.Equal(t, id, *saved.Replaces)
	old, err := entitlement.GetPlan(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 10000, old.MaxShortURLs, "the plan in use is unchanged")
	require.NotNil(t, old.ReplacedBy)
	assert.Equal(t, id2, *old.ReplacedBy)
	sub, err = GetSubscription(ctx, orgA)
	require.NoError(t, err)
	assert.Equal(t, id, sub.Plan)
	assert.Equal(t, int64(1400), sub.Quote.AmountMinor)
	_, ok = catalogHas(t, &orgA, false, id)
	assert.True(t, ok, "still the current plan")
	cp, ok = catalogHas(t, &orgA, false, id2)
	require.True(t, ok)
	require.NotNil(t, cp.Replaces)
	assert.Equal(t, id, *cp.Replaces)

	// the subscription moves to the new version through the usual change: an upgrade, prorated, now
	mid := t0.AddDate(0, 1, -10)
	res, err := Checkout(ctx, CheckoutInput{OrgID: orgA, Plan: id2, Currency: "USD", Period: Month}, mid)
	require.NoError(t, err)
	assert.Equal(t, ChangeUpgrade, res.Change.Kind)
	assert.Equal(t, "applied", res.Status)
	assert.Equal(t, int64(4200), res.Quote.AmountMinor)
	assert.Equal(t, id2, planOf(t, orgA))
	assert.Equal(t, -1, (func() int { e, _ := entitlement.ForOrg(ctx, orgA); return e.MaxShortURLs })())
	_, ok = catalogHas(t, &orgA, false, id)
	assert.False(t, ok, "a replaced version disappears from the plans page")

	// a cheaper version waits for the renewal
	saved, err = SaveComposition(ctx, a, &id2, "Team", with(free, "max_short_urls", "500"))
	require.NoError(t, err)
	id3 := saved.Plan.Plan
	res, err = Checkout(ctx, CheckoutInput{OrgID: orgA, Plan: id3, Currency: "USD", Period: Month}, mid)
	require.NoError(t, err)
	assert.Equal(t, "scheduled", res.Status)
	assert.Equal(t, id2, planOf(t, orgA))
	assert.ErrorIs(t, DeleteComposition(ctx, a, id3), service.ErrConflict, "scheduled: in use")
	assert.ErrorIs(t, DeleteComposition(ctx, a, id), service.ErrConflict, "paid for: kept")

	// a draft nobody uses can be deleted
	draft, err := SaveComposition(ctx, a, nil, "Draft", free)
	require.NoError(t, err)
	require.NoError(t, DeleteComposition(ctx, a, draft.Plan.Plan))
	_, err = entitlement.GetPlan(ctx, draft.Plan.Plan)
	assert.ErrorIs(t, err, service.ErrNotFound)

	// the renewal applies the scheduled version at its composed price
	sub, err = GetSubscription(ctx, orgA)
	require.NoError(t, err)
	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	sub, err = GetSubscription(ctx, orgA)
	require.NoError(t, err)
	assert.Equal(t, id3, sub.Plan)
	assert.Equal(t, int64(300), sub.Quote.AmountMinor)
	assert.Equal(t, entitlement.PricingComposed, sub.Quote.Pricing)

	// --- superadmin: publish, make standard ---
	_, err = SetPlanAccess(ctx, id2, AccessInput{Access: entitlement.Access{OwnerOrgID: &orgA, Audience: "everyone", Editors: "owner", Section: "more", Pricing: "composed"}})
	assert.ErrorIs(t, err, service.ErrValidation, "a plan for everyone is edited by superadmins only")
	_, err = SetPlanAccess(ctx, id2, AccessInput{Access: entitlement.Access{Audience: "owner", Editors: "owner", Pricing: "composed"}})
	assert.ErrorIs(t, err, service.ErrValidation, "owner-edited needs an owner")
	pub, err := SetPlanAccess(ctx, id2, AccessInput{Name: "Growth", Access: entitlement.Access{OwnerOrgID: &orgA, Audience: "everyone", Editors: "superadmin", Section: "more", Pricing: "composed"}})
	require.NoError(t, err)
	assert.Equal(t, "Growth", pub.Name)
	assert.Equal(t, entitlement.SectionMore, pub.Section)

	// published: everyone sees it, the owner no longer edits it (Customize makes its own copy)
	pv, err = PreviewChange(ctx, &orgB, id2, "USD", Month, t0)
	require.NoError(t, err)
	assert.Equal(t, int64(4200), pv.Quote.AmountMinor)
	cp, ok = catalogHas(t, nil, false, id2)
	require.True(t, ok)
	assert.False(t, cp.Own)
	assert.Nil(t, cp.OwnerOrgID, "the owner isn't revealed")
	cp, ok = catalogHas(t, &orgA, false, id2)
	require.True(t, ok)
	assert.False(t, cp.Editable)
	_, err = SaveComposition(ctx, a, &id2, "x", free)
	assert.Error(t, err)
	comp, err = CompositionOf(ctx, &orgB, false, id2)
	require.NoError(t, err)
	assert.Equal(t, "-1", comp.Choices["max_short_urls"])
	assert.False(t, comp.Editable)

	// a composed plan doesn't make a currency's price list incomplete
	offered, err := OfferedCurrencies(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"USD"}, offered)

	// standard with a fixed price: the price list starts at the composed price
	std, err := SetPlanAccess(ctx, id2, AccessInput{Access: entitlement.Access{Audience: "everyone", Editors: "superadmin", Section: "main", Pricing: "fixed"}})
	require.NoError(t, err)
	assert.Nil(t, std.OwnerOrgID, "owner cleared")
	pv, err = PreviewChange(ctx, &orgB, id2, "USD", Month, t0)
	require.NoError(t, err)
	assert.Equal(t, int64(4200), pv.Quote.AmountMinor)
	assert.Equal(t, entitlement.PricingFixed, pv.Quote.Pricing)
	_, err = SetPlanPrices(ctx, id2, []PlanPrice{{Currency: "USD", MonthlyMinor: 3500}})
	require.NoError(t, err)
	pv, err = PreviewChange(ctx, &orgB, id2, "USD", Month, t0)
	require.NoError(t, err)
	assert.Equal(t, int64(3500), pv.Quote.AmountMinor)

	// hide it again so other tests see the seeded catalog
	_, err = SetPlanAccess(ctx, id2, AccessInput{Access: entitlement.Access{Audience: "owner", Editors: "superadmin", Pricing: "fixed"}})
	require.NoError(t, err)
}

func TestSpecialPlanForOneOrganization(t *testing.T) {
	ctx := context.Background()
	org, other := newOrg(t), newOrg(t)
	floor, err := entitlement.Floor(ctx)
	require.NoError(t, err)
	e := floor
	e.Name, e.PriceCents, e.MaxShortURLs = "Acme special", 1900, 50000
	special, err := entitlement.Create(ctx, e, entitlement.Access{OwnerOrgID: &org, Audience: "owner", Editors: "superadmin"}, true)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, special.Plan, entitlement.FirstPlanID)

	cp, ok := catalogHas(t, &org, false, special.Plan)
	require.True(t, ok)
	assert.True(t, cp.Own)
	assert.False(t, cp.Editable, "only superadmins edit a special plan")
	assert.Equal(t, int64(1900), cp.MonthlyMinor)
	_, ok = catalogHas(t, &other, false, special.Plan)
	assert.False(t, ok)
	_, err = SaveComposition(ctx, Composer{OrgID: org}, &special.Plan, "x", freeChoices(t))
	assert.ErrorIs(t, err, service.ErrForbidden)

	// the organization pays for it through checkout
	sub := subscribe(t, org, special.Plan, Month, t0)
	assert.Equal(t, int64(1900), sub.Quote.AmountMinor)
	ent, err := entitlement.ForOrg(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, 50000, ent.MaxShortURLs)
	assert.Equal(t, "Acme special", ent.Name)

	// a plan only for its owner can't be offered elsewhere; assigning it (superadmin) still works
	_, err = entitlement.ChangeOrgPlan(ctx, other, special.Plan)
	require.NoError(t, err)
	cp, ok = catalogHas(t, &other, false, special.Plan)
	require.True(t, ok, "the plan an organization is on is shown to it")
	assert.True(t, cp.Current)
	assert.False(t, cp.Own)
}

func TestCompositionPreviewAndCheaperPlans(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	free := freeChoices(t)

	floor, err := entitlement.Floor(ctx)
	require.NoError(t, err)
	e := floor
	e.Plan, e.Name, e.PriceCents, e.MaxShortURLs, e.CustomKeys = 77, "Bundle", 100, -1, true
	_, err = entitlement.Create(ctx, e, entitlement.Access{}, false)
	require.NoError(t, err)
	defer func() { _ = entitlement.Delete(ctx, 77) }()

	pv, err := PreviewComposition(ctx, &org, "", with(free, "max_short_urls", "500", "custom_keys", "true"), "USD", Month, t0)
	require.NoError(t, err)
	assert.Equal(t, UnsavedPlan, pv.Quote.Plan)
	assert.Equal(t, int64(500), pv.Quote.AmountMinor)
	assert.Equal(t, ChangeNew, pv.Change.Kind)
	require.NotEmpty(t, pv.Cheaper)
	assert.Equal(t, 77, pv.Cheaper[0].Plan)
	assert.Equal(t, int64(100), pv.Cheaper[0].MonthlyMinor)

	// the free composition costs nothing and nothing is cheaper
	pv, err = PreviewComposition(ctx, &org, "", free, "USD", Year, t0)
	require.NoError(t, err)
	assert.Equal(t, int64(0), pv.Quote.AmountMinor)
	assert.Empty(t, pv.Cheaper)

	_, err = PreviewComposition(ctx, &org, "", map[string]string{}, "USD", Month, t0)
	assert.ErrorIs(t, err, service.ErrValidation)
}

func TestClosestOption(t *testing.T) {
	count, _ := FeatureByKey("max_short_urls")
	opts := []FeatureOption{{Value: "25"}, {Value: "500"}, {Value: "10000"}, {Value: "-1"}}
	v, exact := ClosestOption(count, opts, "500")
	assert.Equal(t, "500", v)
	assert.True(t, exact)
	v, exact = ClosestOption(count, opts, "2500")
	assert.Equal(t, "10000", v, "the smallest option covering it")
	assert.True(t, exact)
	v, _ = ClosestOption(count, []FeatureOption{{Value: "-1"}, {Value: "25"}, {Value: "10000"}}, "100")
	assert.Equal(t, "10000", v, "order of options doesn't matter")
	v, exact = ClosestOption(count, []FeatureOption{{Value: "25"}, {Value: "500"}}, "-1")
	assert.Equal(t, "500", v, "nothing covers it: the largest")
	assert.False(t, exact)
}

func TestPriceValues(t *testing.T) {
	features := []FeatureInfo{{Feature: "max_short_urls", FreeValue: "25", Options: []FeatureOption{
		{Value: "25", Prices: map[string]int64{"USD": 0}},
		{Value: "500", Prices: map[string]int64{"USD": 300}},
		{Value: "-1", Prices: map[string]int64{"USD": 4000, "ILS": 15000}},
	}}}
	total, missing := priceValues(features, map[string]string{"max_short_urls": "500"}, "USD")
	assert.Equal(t, int64(300), total)
	assert.Empty(t, missing)
	total, _ = priceValues(features, map[string]string{"max_short_urls": "200"}, "USD")
	assert.Equal(t, int64(300), total, "the cheapest covering option")
	_, missing = priceValues(features, map[string]string{"max_short_urls": "500"}, "ILS")
	assert.Equal(t, []string{"max_short_urls"}, missing)
	total, _ = priceValues(features, map[string]string{}, "ILS")
	assert.Equal(t, int64(0), total, "absent = free")
}
