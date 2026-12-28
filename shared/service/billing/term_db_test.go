package billing

import (
	"context"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
)

func intp(n int) *int { return &n }

func renewalsOf(t *testing.T, org uuid.UUID) (succeeded, failed int) {
	t.Helper()
	for _, p := range payments(t, org) {
		if p.Kind != KindRenewal {
			continue
		}
		switch p.Status {
		case "succeeded":
			succeeded++
		case "failed":
			failed++
		}
	}
	return
}

func auditCount(t *testing.T, org uuid.UUID, action string) int {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var n int
	require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE org_id = $1 AND action = $2", org, action).Scan(&n))
	return n
}

func mustSub(t *testing.T, org uuid.UUID) *Subscription {
	t.Helper()
	sub, err := GetSubscription(context.Background(), org)
	require.NoError(t, err)
	require.NotNil(t, sub)
	return sub
}

func TestFixedTermEndsAfterLastPayment(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)
	assert.Equal(t, 1, sub.PeriodsBilled)
	assert.Nil(t, sub.TermPeriods)
	assert.Nil(t, sub.TermEndsAt)

	adm, err := SetTerm(ctx, org, TermInput{TermPeriods: 3}, t0)
	require.NoError(t, err)
	require.NotNil(t, adm.TermPeriods)
	assert.Equal(t, 3, *adm.TermPeriods)
	assert.Equal(t, 1, adm.PeriodsBilled)
	require.NotNil(t, adm.TermEndsAt)
	assert.Equal(t, t0.AddDate(0, 3, 0), adm.TermEndsAt.UTC())
	assert.Equal(t, 1, auditCount(t, org, "subscription.term_set"))

	// payments 2 and 3 renew as usual (running the loop twice at the same moment charges once)
	for i := 2; i <= 3; i++ {
		due := mustSub(t, org).PeriodEnd
		_, err = RenewDue(ctx, due)
		require.NoError(t, err)
		_, err = RenewDue(ctx, due)
		require.NoError(t, err)
		sub = mustSub(t, org)
		assert.Equal(t, StatusActive, sub.Status)
		assert.Equal(t, i, sub.PeriodsBilled)
		assert.Equal(t, t0.AddDate(0, 3, 0), sub.TermEndsAt.UTC(), "the end stays put")
	}
	assert.True(t, sub.TermReached())
	ok, _ := renewalsOf(t, org)
	assert.Equal(t, 2, ok)

	// at the end of payment 3's period: no charge, the subscription ends, the org is on Free
	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	sub = mustSub(t, org)
	assert.Equal(t, StatusCanceled, sub.Status)
	assert.Equal(t, 0, planOf(t, org))
	ok, failed := renewalsOf(t, org)
	assert.Equal(t, 2, ok, "no extra charge")
	assert.Equal(t, 0, failed)
	assert.Equal(t, 1, auditCount(t, org, "subscription.term_ended"))

	// idempotent: later runs leave it alone
	_, err = RenewDue(ctx, sub.PeriodEnd.AddDate(0, 2, 0))
	require.NoError(t, err)
	assert.Len(t, payments(t, org), 3)
	assert.Equal(t, 1, auditCount(t, org, "subscription.term_ended"))

	// a term can't be set on an ended subscription; a new checkout starts open-ended at payment 1
	_, err = SetTerm(ctx, org, TermInput{TermPeriods: 3}, t0)
	assert.ErrorIs(t, err, service.ErrNotFound)
	sub = subscribe(t, org, 1, Month, t0.AddDate(0, 4, 0))
	assert.Equal(t, 1, sub.PeriodsBilled)
	assert.Nil(t, sub.TermPeriods)
	assert.Nil(t, sub.TermEndsAt)
}

func TestFixedTermFollowUpPlan(t *testing.T) {
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `INSERT INTO plan (plan, name) VALUES (5055, 'Sponsored alumni') ON CONFLICT DO NOTHING;
		INSERT INTO plan_price (plan, currency, monthly_minor) VALUES (5055, 'USD', 0) ON CONFLICT DO NOTHING;
		INSERT INTO entitlement (id, parent_id) VALUES ('def:org:5055', 'root') ON CONFLICT DO NOTHING`)
	conn.Release()
	require.NoError(t, err)

	org := newOrg(t)
	subscribe(t, org, 2, Year, t0)
	_, err = SetTerm(ctx, org, TermInput{TermPeriods: 1, ThenPlan: intp(1)}, t0)
	assert.ErrorIs(t, err, service.ErrValidation, "a paid follow-up needs the customer's checkout")
	adm, err := SetTerm(ctx, org, TermInput{TermPeriods: 1, ThenPlan: intp(5055)}, t0)
	require.NoError(t, err)
	assert.Equal(t, 5055, *adm.TermThenPlan)
	assert.Equal(t, "Sponsored alumni", *adm.TermThenPlanName)
	assert.Equal(t, t0.AddDate(1, 0, 0), adm.TermEndsAt.UTC(), "a one-payment yearly term ends with the current year")

	_, err = RenewDue(ctx, adm.PeriodEnd)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, mustSub(t, org).Status)
	assert.Equal(t, 5055, planOf(t, org))
	ok, _ := renewalsOf(t, org)
	assert.Equal(t, 0, ok)

	// thenPlan 0 is stored as "Free" (NULL)
	org2 := newOrg(t)
	subscribe(t, org2, 1, Month, t0)
	adm, err = SetTerm(ctx, org2, TermInput{TermPeriods: 2, ThenPlan: intp(0)}, t0)
	require.NoError(t, err)
	assert.Nil(t, adm.TermThenPlan)
}

func TestFixedTermPastDueRetries(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)
	_, err := SetTerm(ctx, org, TermInput{TermPeriods: 2}, t0)
	require.NoError(t, err)

	// payment 2 is declined, then paid on the first retry
	require.NoError(t, payment.SetFakeDeclines(ctx, org, true))
	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	sub = mustSub(t, org)
	assert.Equal(t, StatusPastDue, sub.Status)
	assert.Equal(t, 1, sub.PeriodsBilled, "a failed payment doesn't count")
	require.NoError(t, payment.SetFakeDeclines(ctx, org, false))
	_, err = RenewDue(ctx, *sub.NextRetryAt)
	require.NoError(t, err)
	sub = mustSub(t, org)
	assert.Equal(t, StatusActive, sub.Status)
	assert.Equal(t, 2, sub.PeriodsBilled)
	assert.Equal(t, t0.AddDate(0, 2, 0), sub.TermEndsAt.UTC())

	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, mustSub(t, org).Status)
	assert.Equal(t, 0, planOf(t, org))
	ok, failed := renewalsOf(t, org)
	assert.Equal(t, 1, ok)
	assert.Equal(t, 1, failed)

	// a term shortened while a payment beyond it is being retried: the retry isn't charged
	org2 := newOrg(t)
	sub = subscribe(t, org2, 1, Month, t0)
	_, err = SetTerm(ctx, org2, TermInput{TermPeriods: 5}, t0)
	require.NoError(t, err)
	require.NoError(t, payment.SetFakeDeclines(ctx, org2, true))
	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	_, err = SetTerm(ctx, org2, TermInput{TermPeriods: 1}, t0)
	require.NoError(t, err)
	_, err = RenewDue(ctx, *mustSub(t, org2).NextRetryAt)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, mustSub(t, org2).Status)
	assert.Equal(t, 0, planOf(t, org2))
	_, failed = renewalsOf(t, org2)
	assert.Equal(t, 1, failed, "only the first attempt")
}

func TestFixedTermMidTermChanges(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	subscribe(t, org, 1, Month, t0)
	_, err := SetTerm(ctx, org, TermInput{TermPeriods: 3}, t0)
	require.NoError(t, err)

	// an upgrade keeps the end date
	mid := t0.AddDate(0, 0, 10)
	res, err := Checkout(ctx, CheckoutInput{OrgID: org, Plan: 2, Currency: "USD", Period: Month}, mid)
	require.NoError(t, err)
	assert.Equal(t, "applied", res.Status)
	sub := mustSub(t, org)
	assert.Equal(t, 2, sub.Plan)
	assert.Equal(t, 1, sub.PeriodsBilled)
	assert.Equal(t, t0.AddDate(0, 3, 0), sub.TermEndsAt.UTC())

	// the billing period can't change during a term
	_, err = PreviewChange(ctx, &org, 2, "USD", Year, mid)
	assert.ErrorIs(t, err, service.ErrConflict)

	// a downgrade waits for the renewal and keeps counting
	res, err = Checkout(ctx, CheckoutInput{OrgID: org, Plan: 1, Currency: "USD", Period: Month}, mid)
	require.NoError(t, err)
	assert.Equal(t, "scheduled", res.Status)
	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	sub = mustSub(t, org)
	assert.Equal(t, 1, sub.Plan)
	assert.Equal(t, 2, sub.PeriodsBilled)
	assert.Equal(t, t0.AddDate(0, 3, 0), sub.TermEndsAt.UTC())

	// the customer cancels: it ends at the current period end (before the term would)
	_, err = Cancel(ctx, org)
	require.NoError(t, err)
	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, mustSub(t, org).Status)
	assert.Equal(t, 0, planOf(t, org))
	assert.Equal(t, 0, auditCount(t, org, "subscription.term_ended"), "a cancellation, not the term")
}

func TestFixedTermSuperadminChanges(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)

	_, err := SetTerm(ctx, org, TermInput{TermPeriods: 0}, t0)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = SetTerm(ctx, org, TermInput{TermPeriods: MaxTermPeriods + 1}, t0)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = RemoveTerm(ctx, newOrg(t))
	assert.ErrorIs(t, err, service.ErrNotFound)

	adm, err := SetTerm(ctx, org, TermInput{TermPeriods: 12, PeriodsBilled: intp(4)}, t0)
	require.NoError(t, err)
	assert.Equal(t, 4, adm.PeriodsBilled, "a deal that started earlier")
	assert.Equal(t, t0.AddDate(0, 9, 0), adm.TermEndsAt.UTC())

	// extend
	adm, err = SetTerm(ctx, org, TermInput{TermPeriods: 15}, t0)
	require.NoError(t, err)
	assert.Equal(t, 4, adm.PeriodsBilled, "the count is kept")
	assert.Equal(t, t0.AddDate(0, 12, 0), adm.TermEndsAt.UTC())
	assert.Equal(t, 1, auditCount(t, org, "subscription.term_changed"))

	// shorten below the payments made: refused; to the current one: the next renewal ends it
	_, err = SetTerm(ctx, org, TermInput{TermPeriods: 3}, t0)
	assert.ErrorIs(t, err, service.ErrValidation)
	adm, err = SetTerm(ctx, org, TermInput{TermPeriods: 4}, t0)
	require.NoError(t, err)
	assert.Equal(t, sub.PeriodEnd, *adm.TermEndsAt)

	// remove: open-ended again, renews past the old end
	adm, err = RemoveTerm(ctx, org)
	require.NoError(t, err)
	assert.Nil(t, adm.TermPeriods)
	assert.Nil(t, adm.TermEndsAt)
	assert.Equal(t, 1, auditCount(t, org, "subscription.term_removed"))
	_, err = RemoveTerm(ctx, org)
	require.NoError(t, err, "removing twice is fine")
	assert.Equal(t, 1, auditCount(t, org, "subscription.term_removed"))
	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	sub = mustSub(t, org)
	assert.Equal(t, StatusActive, sub.Status)
	assert.Equal(t, 5, sub.PeriodsBilled)

	// a scheduled change of period blocks setting a term
	org2 := newOrg(t)
	subscribe(t, org2, 1, Year, t0)
	_, err = Checkout(ctx, CheckoutInput{OrgID: org2, Plan: 1, Currency: "USD", Period: Month}, t0.Add(time.Hour))
	require.NoError(t, err)
	_, err = SetTerm(ctx, org2, TermInput{TermPeriods: 2}, t0)
	assert.ErrorIs(t, err, service.ErrConflict)
}
