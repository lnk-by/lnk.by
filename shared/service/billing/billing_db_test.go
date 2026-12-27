package billing

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		UseProvider(payment.Fake{})
		return m.Run()
	}())
}

func newOrg(t *testing.T) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := uuid.Must(uuid.NewV4())
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, "INSERT INTO organization (id, name, status) VALUES ($1, $2, 'active')", id, "Org "+id.String()[:8])
	require.NoError(t, err)
	return id
}

func planOf(t *testing.T, org uuid.UUID) int {
	t.Helper()
	ent, err := entitlement.ForOrg(context.Background(), org)
	require.NoError(t, err)
	return ent.Plan
}

func payments(t *testing.T, org uuid.UUID) []Payment {
	t.Helper()
	ps, err := ListPayments(context.Background(), org)
	require.NoError(t, err)
	return ps
}

// subscribe takes org through a first checkout of plan and pays on the fake page.
func subscribe(t *testing.T, org uuid.UUID, plan int, period Period, now time.Time) *Subscription {
	t.Helper()
	ctx := context.Background()
	res, err := Checkout(ctx, CheckoutInput{OrgID: org, Plan: plan, Currency: "USD", Period: period}, now)
	require.NoError(t, err)
	require.Equal(t, "redirect", res.Status)
	require.Equal(t, payment.FakeCheckoutPath(*res.PaymentID), res.URL)
	assert.Equal(t, 0, planOf(t, org), "nothing changes before the payment")
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.CheckoutSucceeded, PaymentID: *res.PaymentID, ProviderRef: "fake_cust"}, now))
	sub, err := GetSubscription(ctx, org)
	require.NoError(t, err)
	require.NotNil(t, sub)
	return sub
}

var t0 = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

func TestSeededCatalog(t *testing.T) {
	ctx := context.Background()
	prices, err := ListPlanPrices(ctx)
	require.NoError(t, err)
	byPlan := map[int]int64{}
	for _, p := range prices {
		assert.Equal(t, "USD", p.Currency)
		byPlan[p.Plan] = p.MonthlyMinor
	}
	assert.Equal(t, map[int]int64{0: 0, 1: 900, 2: 2900, 3: 9900}, byPlan)

	features, err := ListFeatures(ctx)
	require.NoError(t, err)
	assert.Len(t, features, len(Features))
	for _, f := range features {
		require.NotEmpty(t, f.Options, f.Feature)
		found := false
		for _, o := range f.Options {
			if o.Value == f.FreeValue {
				found = true
				assert.Equal(t, int64(0), o.Prices["USD"], f.Feature)
			}
		}
		assert.True(t, found, "%s has its free option", f.Feature)
	}

	cmp, err := CompareWithComposition(ctx, "USD")
	require.NoError(t, err)
	require.Len(t, cmp, 4)
	assert.Equal(t, int64(0), cmp[0].Composed.AmountMinor) // Free = an empty composition
	for _, c := range cmp[1:] {
		assert.Empty(t, c.Composed.Missing, c.Name)
		assert.Greater(t, c.Composed.AmountMinor, *c.PriceMinor, "%s is a bundle discount", c.Name)
		assert.False(t, c.CostsMore)
		assert.Positive(t, c.SavingPercent)
	}

	offered, err := OfferedCurrencies(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"USD"}, offered)
}

func TestFeatureOptionsValidation(t *testing.T) {
	ctx := context.Background()
	_, err := SetFeatureOptions(ctx, "max_owned_organizations", nil)
	assert.ErrorIs(t, err, service.ErrValidation, "not composable")
	_, err = SetFeatureOptions(ctx, "custom_keys", []FeatureOption{{Value: "true", Prices: map[string]int64{"USD": 200}}})
	assert.ErrorIs(t, err, service.ErrValidation, "no free option")
	_, err = SetFeatureOptions(ctx, "custom_keys", []FeatureOption{{Value: "false", Prices: map[string]int64{"USD": 1}}, {Value: "true"}})
	assert.ErrorIs(t, err, service.ErrValidation, "the free option must cost 0")
	_, err = SetFeatureOptions(ctx, "stats_level", []FeatureOption{{Value: "1"}, {Value: "7"}})
	assert.ErrorIs(t, err, service.ErrValidation, "out of range")
	_, err = SetFeatureOptions(ctx, "max_seats", []FeatureOption{{Value: "2"}, {Value: "02"}})
	assert.ErrorIs(t, err, service.ErrValidation, "duplicate after normalizing")

	info, err := SetFeatureOptions(ctx, "custom_keys", []FeatureOption{
		{Value: "TRUE", Sort: 1, Prices: map[string]int64{"usd": 250, "ILS": 900}},
		{Value: "false", Sort: 0, Prices: map[string]int64{"USD": 0, "ILS": 0}},
	})
	require.NoError(t, err)
	assert.Equal(t, "false", info.Options[0].Value)
	assert.Equal(t, map[string]int64{"USD": 250, "ILS": 900}, info.Options[1].Prices)
	all, err := ListFeatures(ctx)
	require.NoError(t, err)
	for _, f := range all {
		if f.Feature == "custom_keys" {
			assert.Equal(t, info.Options, f.Options)
		}
	}
	// restore the seed
	_, err = SetFeatureOptions(ctx, "custom_keys", []FeatureOption{{Value: "false", Prices: map[string]int64{"USD": 0}}, {Value: "true", Sort: 1, Prices: map[string]int64{"USD": 200}}})
	require.NoError(t, err)
}

func TestFeatureCovers(t *testing.T) {
	count, _ := FeatureByKey("max_short_urls")
	assert.True(t, count.Covers("-1", "10000"))
	assert.True(t, count.Covers("500", "500"))
	assert.False(t, count.Covers("500", "-1"))
	assert.False(t, count.Covers("500", "501"))
	ttl, _ := FeatureByKey("max_ttl_seconds")
	assert.True(t, ttl.Covers("0", "31536000"))
	assert.False(t, ttl.Covers("31536000", "0"))
	b, _ := FeatureByKey("custom_keys")
	assert.True(t, b.Covers("true", "false"))
	assert.False(t, b.Covers("false", "true"))
	ttls, _ := FeatureByKey("api_token_ttls")
	assert.True(t, ttls.Covers("30d,90d,365d,never", "30d,90d,365d"))
	assert.False(t, ttls.Covers("30d,90d,365d", "30d,never"))
	days, _ := FeatureByKey("preview_refresh_min_days")
	assert.True(t, days.Covers("1", "7"), "a shorter minimum interval gives more")
	assert.False(t, days.Covers("30", "7"))
	_, err := days.Normalize("0")
	assert.Error(t, err)
}

func TestPlanPricesAndSettings(t *testing.T) {
	ctx := context.Background()
	// ILS can't be offered while plans have no ILS price
	_, err := SetSettings(ctx, Settings{AnnualDiscountPercent: 17, Currencies: []string{"USD", "ILS"}}, uuid.Nil)
	assert.ErrorIs(t, err, service.ErrValidation)

	for plan, price := range map[int]int64{0: 0, 1: 3500, 2: 10900, 3: 36900} {
		_, err := SetPlanPrices(ctx, plan, []PlanPrice{{Currency: "usd", MonthlyMinor: map[int]int64{0: 0, 1: 900, 2: 2900, 3: 9900}[plan]}, {Currency: "ILS", MonthlyMinor: price}})
		require.NoError(t, err)
	}
	cap := 60
	s, err := SetSettings(ctx, Settings{AnnualDiscountPercent: 20, MaxCombinedDiscount: &cap, Currencies: []string{"usd", "ils", "USD"}}, uuid.Nil)
	require.NoError(t, err)
	assert.Equal(t, Settings{AnnualDiscountPercent: 20, MaxCombinedDiscount: &cap, Currencies: []string{"USD", "ILS"}}, s)
	offered, err := OfferedCurrencies(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"USD", "ILS"}, offered)

	// an offered currency can't be dropped from a plan
	_, err = SetPlanPrices(ctx, 1, []PlanPrice{{Currency: "USD", MonthlyMinor: 900}})
	assert.ErrorIs(t, err, service.ErrValidation)

	pv, err := PreviewChange(ctx, nil, 1, "ILS", Year, t0)
	require.NoError(t, err)
	assert.Equal(t, int64(33600), pv.Quote.AmountMinor) // 42000 less 20 %
	assert.Equal(t, ChangeNew, pv.Change.Kind)

	// a plan's own annual price wins over the system discount
	annual := int64(30000)
	_, err = SetPlanPrices(ctx, 1, []PlanPrice{{Currency: "USD", MonthlyMinor: 900}, {Currency: "ILS", MonthlyMinor: 3500, AnnualMinor: &annual}})
	require.NoError(t, err)
	pv, err = PreviewChange(ctx, nil, 1, "ILS", Year, t0)
	require.NoError(t, err)
	assert.Equal(t, int64(30000), pv.Quote.AmountMinor)

	// back to USD only with the default discount and no cap
	_, err = SetSettings(ctx, Settings{AnnualDiscountPercent: 17, Currencies: []string{"USD"}}, uuid.Nil)
	require.NoError(t, err)
	_, err = PreviewChange(ctx, nil, 1, "ILS", Month, t0)
	assert.ErrorIs(t, err, service.ErrValidation, "ILS is no longer offered")
	for plan := 0; plan <= 3; plan++ {
		_, err := SetPlanPrices(ctx, plan, []PlanPrice{{Currency: "USD", MonthlyMinor: map[int]int64{0: 0, 1: 900, 2: 2900, 3: 9900}[plan]}})
		require.NoError(t, err)
	}
	assert.Nil(t, GetSettings(ctx).MaxCombinedDiscount)
}

func TestCheckoutAndUpgradeWithProration(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)

	// a declined first payment changes nothing
	res, err := Checkout(ctx, CheckoutInput{OrgID: org, Plan: 1, Currency: "USD", Period: Month}, t0)
	require.NoError(t, err)
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.CheckoutFailed, PaymentID: *res.PaymentID, Message: "declined"}, t0))
	sub, err := GetSubscription(ctx, org)
	require.NoError(t, err)
	assert.Nil(t, sub)
	assert.Equal(t, 0, planOf(t, org))
	// a late duplicate event is ignored
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.CheckoutSucceeded, PaymentID: *res.PaymentID}, t0))
	assert.Equal(t, 0, planOf(t, org))

	sub = subscribe(t, org, 1, Month, t0)
	assert.Equal(t, StatusActive, sub.Status)
	assert.Equal(t, 1, sub.Plan)
	assert.Equal(t, int64(900), sub.Quote.AmountMinor)
	assert.Equal(t, t0.AddDate(0, 1, 0), sub.PeriodEnd.UTC())
	assert.Equal(t, 1, planOf(t, org))

	// choosing it again is a no-op
	_, err = Checkout(ctx, CheckoutInput{OrgID: org, Plan: 1, Currency: "USD", Period: Month}, t0)
	assert.ErrorIs(t, err, service.ErrConflict)

	// upgrade to Pro 10 days before the end of a 31-day March: (29 − 9) × 10/31 = 6.45
	mid := t0.AddDate(0, 1, -10)
	pv, err := PreviewChange(ctx, &org, 2, "USD", Month, mid)
	require.NoError(t, err)
	assert.Equal(t, Change{Kind: ChangeUpgrade, Effective: "now", ChargeMinor: 645}, pv.Change)
	res, err = Checkout(ctx, CheckoutInput{OrgID: org, Plan: 2, Currency: "USD", Period: Month}, mid)
	require.NoError(t, err)
	assert.Equal(t, "applied", res.Status)
	assert.Equal(t, 2, planOf(t, org))
	sub, err = GetSubscription(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, int64(2900), sub.Quote.AmountMinor)
	assert.Equal(t, t0.AddDate(0, 1, 0), sub.PeriodEnd.UTC(), "same period")
	ps := payments(t, org)
	require.Len(t, ps, 3)
	assert.Equal(t, KindProration, ps[0].Kind)
	assert.Equal(t, int64(645), ps[0].AmountMinor)
	assert.Equal(t, "succeeded", ps[0].Status)

	// currency is locked while subscribed
	_, err = PreviewChange(ctx, &org, 3, "EUR", Month, mid)
	assert.ErrorIs(t, err, service.ErrValidation)

	// monthly → annual: a new year starts now, the rest of the month is credited
	late := t0.AddDate(0, 1, -5) // 5 of 31 days left: credit 29.00 × 5/31 = 4.68
	pv, err = PreviewChange(ctx, &org, 2, "USD", Year, late)
	require.NoError(t, err)
	assert.Equal(t, ChangeUpgrade, pv.Change.Kind)
	assert.Equal(t, int64(468), pv.Change.CreditMinor)
	assert.Equal(t, int64(28884-468), pv.Change.ChargeMinor) // 348.00 less 17 % = 288.84
	_, err = Checkout(ctx, CheckoutInput{OrgID: org, Plan: 2, Currency: "USD", Period: Year}, late)
	require.NoError(t, err)
	sub, err = GetSubscription(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, Year, sub.Period)
	assert.Equal(t, late, sub.PeriodStart.UTC())
	assert.Equal(t, late.AddDate(1, 0, 0), sub.PeriodEnd.UTC())

	// annual → monthly waits for the end of the year
	pv, err = PreviewChange(ctx, &org, 2, "USD", Month, late)
	require.NoError(t, err)
	assert.Equal(t, Change{Kind: ChangeDowngrade, Effective: "period_end"}, pv.Change)
}

func TestDowngradeAtPeriodEndAndPriceLock(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	subscribe(t, org, 2, Month, t0)

	res, err := Checkout(ctx, CheckoutInput{OrgID: org, Plan: 1, Currency: "USD", Period: Month}, t0.AddDate(0, 0, 3))
	require.NoError(t, err)
	assert.Equal(t, "scheduled", res.Status)
	assert.Equal(t, 2, planOf(t, org), "keeps what it paid for")
	sub, err := GetSubscription(ctx, org)
	require.NoError(t, err)
	require.NotNil(t, sub.PendingPlan)
	assert.Equal(t, 1, *sub.PendingPlan)
	assert.Equal(t, "Starter", *sub.PendingPlanName)

	// a catalog price change doesn't touch the locked quote...
	_, err = SetPlanPrices(ctx, 1, []PlanPrice{{Currency: "USD", MonthlyMinor: 1100}})
	require.NoError(t, err)
	defer func() { _, _ = SetPlanPrices(ctx, 1, []PlanPrice{{Currency: "USD", MonthlyMinor: 900}}) }()
	sub, err = GetSubscription(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, int64(2900), sub.Quote.AmountMinor)

	// nothing is due before the renewal date
	n, err := RenewDue(ctx, sub.PeriodEnd.Add(-time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 0, n)

	// ...until the renewal, which applies the downgrade at the new price
	n, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 1)
	assert.Equal(t, 1, planOf(t, org))
	renewedSub, err := GetSubscription(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, StatusActive, renewedSub.Status)
	assert.Nil(t, renewedSub.PendingPlan)
	assert.Equal(t, int64(1100), renewedSub.Quote.AmountMinor)
	assert.Equal(t, sub.PeriodEnd, renewedSub.PeriodStart)
	assert.Equal(t, sub.PeriodEnd.AddDate(0, 1, 0), renewedSub.PeriodEnd)
	ps := payments(t, org)
	assert.Equal(t, KindRenewal, ps[0].Kind)
	assert.Equal(t, int64(1100), ps[0].AmountMinor)
	assert.Equal(t, "succeeded", ps[0].Status)

	// choosing the current plan again after scheduling a change resumes it
	_, err = Checkout(ctx, CheckoutInput{OrgID: org, Plan: 0, Currency: "USD", Period: Month}, renewedSub.PeriodStart)
	require.NoError(t, err)
	res, err = Checkout(ctx, CheckoutInput{OrgID: org, Plan: 1, Currency: "USD", Period: Month}, renewedSub.PeriodStart)
	require.NoError(t, err)
	assert.Equal(t, ChangeResume, res.Change.Kind)

	// a downgrade to Free ends the subscription at the renewal, without a charge
	_, err = Checkout(ctx, CheckoutInput{OrgID: org, Plan: 0, Currency: "USD", Period: Month}, renewedSub.PeriodStart)
	require.NoError(t, err)
	_, err = RenewDue(ctx, renewedSub.PeriodEnd)
	require.NoError(t, err)
	final, err := GetSubscription(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, final.Status)
	assert.Equal(t, 0, planOf(t, org))
	assert.Len(t, payments(t, org), len(ps))
}

func TestFailedRenewalsRetryThenFree(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)
	require.NoError(t, payment.SetFakeDeclines(ctx, org, true))
	end := sub.PeriodEnd

	_, err := RenewDue(ctx, end)
	require.NoError(t, err)
	sub, err = GetSubscription(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, StatusPastDue, sub.Status)
	assert.Equal(t, 1, sub.RetryCount)
	assert.True(t, end.AddDate(0, 0, 1).Equal(*sub.NextRetryAt))
	assert.Equal(t, 1, planOf(t, org), "keeps the plan while retrying")

	// plan changes wait until the payment is settled
	_, err = Checkout(ctx, CheckoutInput{OrgID: org, Plan: 2, Currency: "USD", Period: Month}, end)
	assert.ErrorIs(t, err, service.ErrConflict)

	for i, days := range []int{1, 3} {
		_, err = RenewDue(ctx, end.AddDate(0, 0, days))
		require.NoError(t, err)
		sub, err = GetSubscription(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, i+2, sub.RetryCount)
		assert.True(t, end.AddDate(0, 0, RetryDays[i+1]).Equal(*sub.NextRetryAt))
	}
	_, err = RenewDue(ctx, end.AddDate(0, 0, 7))
	require.NoError(t, err)
	sub, err = GetSubscription(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, sub.Status)
	assert.Equal(t, 0, planOf(t, org))
	failed := 0
	for _, p := range payments(t, org) {
		if p.Kind == KindRenewal {
			assert.Equal(t, "failed", p.Status)
			failed++
		}
	}
	assert.Equal(t, 4, failed)

	// the audit log: the plan the payment bought, three failed renewals, then the downgrade — by the system
	count := func(sql string) int {
		conn, err := shareddb.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()
		var n int
		require.NoError(t, conn.QueryRow(ctx, sql, org).Scan(&n))
		return n
	}
	assert.Equal(t, 1, count(`SELECT count(*) FROM audit_log WHERE org_id = $1 AND action = 'plan.changed' AND actor_system = 'billing'
		AND changes->'plan'->>'before' = '0' AND changes->'plan'->>'after' = '1'`))
	assert.Equal(t, 3, count(`SELECT count(*) FROM audit_log WHERE org_id = $1 AND action = 'subscription.renewal_failed' AND actor_kind = 'system'`))
	assert.Equal(t, 1, count(`SELECT count(*) FROM audit_log WHERE org_id = $1 AND action = 'plan.changed' AND actor_system = 'billing.renewal'
		AND changes->'plan'->>'after' = '0' AND changes->'reason'->>'after' = 'renewal payment failed'`))
}

func TestRetrySucceedsAfterDeclineIsLifted(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)
	require.NoError(t, payment.SetFakeDeclines(ctx, org, true))
	_, err := RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	require.NoError(t, payment.SetFakeDeclines(ctx, org, false))

	got, err := ExpireNow(ctx, org, sub.PeriodEnd.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, StatusActive, got.Status)
	assert.Equal(t, 0, got.RetryCount)
	assert.Equal(t, sub.PeriodEnd, got.PeriodStart, "the new period starts at the renewal date")
}

func TestCancelAtEnd(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	_, err := Cancel(ctx, org)
	assert.ErrorIs(t, err, service.ErrNotFound)

	sub := subscribe(t, org, 3, Year, t0)
	assert.Equal(t, int64(98604), sub.Quote.AmountMinor) // 1188.00 less 17 %
	sub, err = Cancel(ctx, org)
	require.NoError(t, err)
	assert.True(t, sub.CancelAtEnd)
	assert.Equal(t, 3, planOf(t, org))
	sub, err = Resume(ctx, org)
	require.NoError(t, err)
	assert.False(t, sub.CancelAtEnd)
	_, err = Cancel(ctx, org)
	require.NoError(t, err)

	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	sub, err = GetSubscription(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, sub.Status)
	assert.Equal(t, 0, planOf(t, org))

	// a new checkout after cancelling starts a fresh subscription on the same row
	sub = subscribe(t, org, 1, Month, t0.AddDate(1, 1, 0))
	assert.Equal(t, StatusActive, sub.Status)
	assert.Equal(t, 1, planOf(t, org))
}

func TestFreeChoiceWithoutSubscription(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	_, err := Checkout(ctx, CheckoutInput{OrgID: org, Plan: 0, Currency: "USD", Period: Month}, t0)
	assert.ErrorIs(t, err, service.ErrConflict, "already free")

	// an organization a superadmin put on Pro (no subscription) can step down to Free at once
	_, err = entitlement.ChangeOrgPlan(ctx, org, 2)
	require.NoError(t, err)
	res, err := Checkout(ctx, CheckoutInput{OrgID: org, Plan: 0, Currency: "USD", Period: Month}, t0)
	require.NoError(t, err)
	assert.Equal(t, "applied", res.Status)
	assert.Equal(t, 0, planOf(t, org))
}

func TestRemainingDays(t *testing.T) {
	start := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	r, total := remainingDays(start, end, start)
	assert.Equal(t, int64(28), r)
	assert.Equal(t, int64(28), total)
	r, _ = remainingDays(start, end, end.Add(-time.Hour))
	assert.Equal(t, int64(1), r, "a started day counts")
	r, _ = remainingDays(start, end, end.Add(time.Hour))
	assert.Equal(t, int64(0), r)
	r, _ = remainingDays(start, end, start.Add(-48*time.Hour))
	assert.Equal(t, int64(28), r, "never more than the period")
}
