package billing

import (
	"context"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
)

// syncingProvider is the fake provider with its own billing schedule (like Paddle): it records SyncSchedule.
type syncingProvider struct {
	payment.Fake
	calls *[]*time.Time
}

func (s syncingProvider) SyncSchedule(_ context.Context, _ string, next *time.Time) error {
	*s.calls = append(*s.calls, next)
	return nil
}

func TestProviderScheduleIsSynced(t *testing.T) {
	ctx := context.Background()
	var calls []*time.Time
	UseProvider(syncingProvider{calls: &calls})
	defer UseProvider(payment.Fake{})

	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)
	require.Len(t, calls, 1, "a started subscription tells the provider its renewal date")
	require.NotNil(t, calls[0])
	assert.True(t, calls[0].Equal(sub.PeriodEnd))

	// (RenewDue processes every due subscription of the test database; look for this one's calls)
	has := func(want *time.Time) bool {
		for _, c := range calls {
			if (c == nil && want == nil) || (c != nil && want != nil && c.Equal(*want)) {
				return true
			}
		}
		return false
	}
	_, err := RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	renewed := mustSub(t, org).PeriodEnd
	assert.True(t, has(&renewed), "and after each renewal")

	_, err = Cancel(ctx, org)
	require.NoError(t, err)
	calls = nil
	_, err = RenewDue(ctx, renewed)
	require.NoError(t, err)
	require.Equal(t, StatusCanceled, mustSub(t, org).Status)
	assert.True(t, has(nil), "an ended subscription: nil")
}

func TestProviderNoLongerConfigured(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	subscribe(t, org, 1, Month, t0)
	reg, err := Registry()
	require.NoError(t, err)
	defer UseRegistry(reg)
	UseRegistry(payment.NewRegistry("other", stubProvider{name: "other"}))

	_, err = Checkout(ctx, CheckoutInput{OrgID: org, Plan: 2, Currency: "USD", Period: Month}, t0.Add(time.Hour))
	require.ErrorIs(t, err, service.ErrConflict)
	assert.Contains(t, err.Error(), `"fake", which is not configured`)
}

type stubProvider struct {
	payment.Fake
	name string
}

func (s stubProvider) Name() string { return s.name }

func TestAbandonedCheckoutExpires(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	res, err := Checkout(ctx, CheckoutInput{OrgID: org, Plan: 1, Currency: "USD", Period: Month, BillingCountry: "IL"}, t0)
	require.NoError(t, err)
	pid := *res.PaymentID

	n, err := ExpireCheckouts(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, "pending", paymentByID(t, pid).Status, "a fresh checkout is left alone")
	_ = n

	_, err = ExpireCheckouts(ctx, time.Now().Add(CheckoutExpiry+time.Minute))
	require.NoError(t, err)
	p := paymentByID(t, pid)
	require.Equal(t, "failed", p.Status)
	assert.Equal(t, CheckoutExpiredMessage, *p.Message)

	// paid after all: recorded, flagged for a refund, nothing applied
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.CheckoutSucceeded, PaymentID: pid, ProviderRef: "late"}, t0.Add(48*time.Hour)))
	p = paymentByID(t, pid)
	assert.Equal(t, "succeeded", p.Status)
	assert.Equal(t, PaidAfterEndMessage, *p.Message)
	assert.Equal(t, 1, auditCount(t, org, "billing.payment_after_end"))
	assert.Nil(t, mustSubOrNil(t, org), "no subscription started")
	assert.Equal(t, 0, planOf(t, org))
}

func mustSubOrNil(t *testing.T, org uuid.UUID) *Subscription {
	t.Helper()
	s, err := GetSubscription(context.Background(), org)
	require.NoError(t, err)
	return s
}

func TestBillingCountryIsKept(t *testing.T) {
	org := newOrg(t)
	ctx := context.Background()
	res, err := Checkout(ctx, CheckoutInput{OrgID: org, Plan: 1, Currency: "USD", Period: Month, BillingCountry: "il", Provider: "fake"}, t0)
	require.NoError(t, err)
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.CheckoutSucceeded, PaymentID: *res.PaymentID, ProviderRef: "c", PaymentRef: "txn_1"}, t0))
	sub := mustSub(t, org)
	require.NotNil(t, sub.BillingCountry)
	assert.Equal(t, "IL", *sub.BillingCountry)
	assert.Equal(t, "c", *sub.ProviderRef, "the saved method on the subscription")
	ap, err := AdminGetPayment(ctx, *res.PaymentID)
	require.NoError(t, err)
	assert.Equal(t, "txn_1", *ap.ProviderRef, "the payment's own reference on the payment")

	_, err = Checkout(ctx, CheckoutInput{OrgID: newOrg(t), Plan: 1, Currency: "USD", Period: Month, BillingCountry: "IL", Provider: "paddle"}, t0)
	assert.ErrorIs(t, err, service.ErrValidation, "not offered for IL here")
}

func TestPendingRenewalIsNotChargedTwice(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	subscribe(t, org, 1, Month, t0)
	p := renewPending(t, org, func() *Subscription { return mustSub(t, org) })
	UseProvider(pendingProvider{})
	defer UseProvider(payment.Fake{})
	_, err := RenewDue(ctx, *mustSub(t, org).NextRetryAt)
	require.NoError(t, err)
	pending := 0
	for _, x := range payments(t, org) {
		if x.Kind == KindRenewal && x.Status == "pending" {
			pending++
		}
	}
	assert.Equal(t, 1, pending, "still the one pending charge")
	assert.Equal(t, "pending", paymentByID(t, p.ID).Status)
}

func TestRefundFailedLater(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	subscribe(t, org, 1, Month, t0)
	var initial Payment
	for _, x := range payments(t, org) {
		if x.Kind == KindInitial {
			initial = x
		}
	}
	res, err := Refund(ctx, RefundInput{PaymentID: initial.ID, Reason: "test"})
	require.NoError(t, err)
	ap, _ := AdminGetPayment(ctx, initial.ID)
	require.Equal(t, int64(0), ap.RefundableMinor)

	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.RefundFailed, PaymentID: res.Refund.ID, Message: "rejected"}, t0))
	assert.Equal(t, "failed", paymentByID(t, res.Refund.ID).Status)
	ap, _ = AdminGetPayment(ctx, initial.ID)
	assert.Equal(t, initial.AmountMinor, ap.RefundableMinor, "refundable again")
	assert.Equal(t, 1, auditCount(t, org, "billing.refund_failed"))
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.RefundFailed, PaymentID: res.Refund.ID}, t0))
	assert.Equal(t, 1, auditCount(t, org, "billing.refund_failed"), "idempotent")
}
