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
)

// pendingProvider is the fake provider whose charges stay pending (like an invoice paid by bank transfer):
// the outcome arrives later through HandleEvent.
type pendingProvider struct{ payment.Fake }

func (pendingProvider) Charge(_ context.Context, req payment.ChargeRequest) (payment.Result, error) {
	return payment.Result{Status: payment.StatusPending, ProviderRef: "fake_" + req.PaymentID.String()}, nil
}

// renewPending runs the renewal at due with charges left pending and returns the pending payment.
func renewPending(t *testing.T, org uuid.UUID, due func() *Subscription) *Payment {
	t.Helper()
	UseProvider(pendingProvider{})
	defer UseProvider(payment.Fake{})
	_, err := RenewDue(context.Background(), due().PeriodEnd)
	require.NoError(t, err)
	require.Equal(t, StatusPastDue, mustSub(t, org).Status, "a pending charge leaves the subscription past due")
	var pending *Payment
	for _, p := range payments(t, org) {
		if p.Kind == KindRenewal && p.Status == "pending" {
			require.Nil(t, pending, "one pending renewal")
			pending = &p
		}
	}
	require.NotNil(t, pending)
	return pending
}

func paymentByID(t *testing.T, id uuid.UUID) *Payment {
	t.Helper()
	p, err := GetPayment(context.Background(), id)
	require.NoError(t, err)
	return p
}

// A late result for a renewal beyond a term that was shortened and ended in the meantime: the subscription
// stays ended; a success is recorded as paid and flagged for a refund.
func TestLateRenewalResultAfterTermEnded(t *testing.T) {
	ctx := context.Background()
	for _, ev := range []payment.EventType{payment.PaymentSucceeded, payment.PaymentFailed} {
		t.Run(string(ev), func(t *testing.T) {
			org := newOrg(t)
			sub := subscribe(t, org, 1, Month, t0)
			_, err := SetTerm(ctx, org, TermInput{TermPeriods: 3}, t0)
			require.NoError(t, err)
			_, err = RenewDue(ctx, sub.PeriodEnd)
			require.NoError(t, err)
			require.Equal(t, 2, mustSub(t, org).PeriodsBilled)

			// payment 3 is pending; the superadmin shortens the term to 2; the retry ends the subscription
			p := renewPending(t, org, func() *Subscription { return mustSub(t, org) })
			_, err = SetTerm(ctx, org, TermInput{TermPeriods: 2}, t0)
			require.NoError(t, err)
			_, err = RenewDue(ctx, *mustSub(t, org).NextRetryAt)
			require.NoError(t, err)
			ended := mustSub(t, org)
			require.Equal(t, StatusCanceled, ended.Status)
			require.Equal(t, 0, planOf(t, org))
			renewedBefore := auditCount(t, org, "subscription.renewed")

			// then the transfer's result arrives
			require.NoError(t, HandleEvent(ctx, payment.Event{Type: ev, PaymentID: p.ID, ProviderRef: "bank_1", Message: "rejected"}, ended.PeriodEnd.AddDate(0, 0, 2)))
			after := mustSub(t, org)
			assert.Equal(t, StatusCanceled, after.Status, "the ended subscription stays ended")
			assert.Equal(t, 2, after.PeriodsBilled)
			assert.Equal(t, ended.PeriodEnd, after.PeriodEnd)
			assert.Nil(t, after.NextRetryAt)
			assert.Equal(t, 0, planOf(t, org), "the organization stays on Free")
			assert.Equal(t, renewedBefore, auditCount(t, org, "subscription.renewed"))
			assert.Equal(t, 0, auditCount(t, org, "subscription.renewal_failed"))

			got := paymentByID(t, p.ID)
			if ev == payment.PaymentSucceeded {
				assert.Equal(t, "succeeded", got.Status, "the money was taken")
				require.NotNil(t, got.Message)
				assert.Equal(t, PaidAfterEndMessage, *got.Message)
				assert.Equal(t, 1, auditCount(t, org, "billing.payment_after_end"))
				ap, err := AdminGetPayment(ctx, p.ID)
				require.NoError(t, err)
				assert.Equal(t, ap.AmountMinor, ap.RefundableMinor, "the superadmin can refund it")
				require.NotNil(t, ap.Message, "the Payments screen shows the note")
			} else {
				assert.Equal(t, "failed", got.Status)
				assert.Equal(t, 0, auditCount(t, org, "billing.payment_after_end"))
			}

			// idempotent: the payment is no longer pending
			require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.PaymentSucceeded, PaymentID: p.ID}, ended.PeriodEnd.AddDate(0, 0, 3)))
			assert.Equal(t, StatusCanceled, mustSub(t, org).Status)
			assert.LessOrEqual(t, auditCount(t, org, "billing.payment_after_end"), 1)
		})
	}
}

// A late success for a renewal of an earlier run: the customer cancelled while it was pending, the retry
// ended the subscription, and a new checkout started it again. The new run is not touched.
func TestLateRenewalSuccessAfterRestart(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	subscribe(t, org, 1, Month, t0)
	p := renewPending(t, org, func() *Subscription { return mustSub(t, org) })
	_, err := Cancel(ctx, org)
	require.NoError(t, err)
	_, err = RenewDue(ctx, *mustSub(t, org).NextRetryAt)
	require.NoError(t, err)
	require.Equal(t, StatusCanceled, mustSub(t, org).Status)

	restart := t0.AddDate(0, 1, 5)
	fresh := subscribe(t, org, 2, Month, restart)
	require.Equal(t, StatusActive, fresh.Status)

	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.PaymentSucceeded, PaymentID: p.ID}, restart.AddDate(0, 0, 1)))
	after := mustSub(t, org)
	assert.Equal(t, StatusActive, after.Status)
	assert.Equal(t, fresh.PeriodEnd, after.PeriodEnd, "the new run's period doesn't move")
	assert.Equal(t, 1, after.PeriodsBilled)
	assert.Equal(t, 2, after.Plan)
	assert.Equal(t, 2, planOf(t, org))
	got := paymentByID(t, p.ID)
	assert.Equal(t, "succeeded", got.Status)
	require.NotNil(t, got.Message)
	assert.Equal(t, PaidAfterEndMessage, *got.Message)
	assert.Equal(t, 1, auditCount(t, org, "billing.payment_after_end"))
}

// A pending renewal that succeeds while the subscription is still live renews it as before.
func TestPendingRenewalSucceeds(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)
	p := renewPending(t, org, func() *Subscription { return sub })
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.PaymentSucceeded, PaymentID: p.ID}, sub.PeriodEnd.Add(time.Hour)))
	after := mustSub(t, org)
	assert.Equal(t, StatusActive, after.Status)
	assert.Equal(t, 2, after.PeriodsBilled)
	assert.True(t, Month.AddTo(sub.PeriodEnd).Equal(after.PeriodEnd))
	assert.Nil(t, paymentByID(t, p.ID).Message)
	assert.Equal(t, 0, auditCount(t, org, "billing.payment_after_end"))
}

// A customer who cancels a past-due subscription is not charged at the retry; it ends on Free.
func TestPastDueCancelNotChargedAgain(t *testing.T) {
	ctx := context.Background()
	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)
	require.NoError(t, payment.SetFakeDeclines(ctx, org, true))
	defer payment.SetFakeDeclines(ctx, org, false) //nolint:errcheck
	_, err := RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	require.Equal(t, StatusPastDue, mustSub(t, org).Status)
	_, err = Cancel(ctx, org)
	require.NoError(t, err)
	require.NoError(t, payment.SetFakeDeclines(ctx, org, false))

	_, err = RenewDue(ctx, *mustSub(t, org).NextRetryAt)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, mustSub(t, org).Status)
	assert.Equal(t, 0, planOf(t, org))
	ok, failed := renewalsOf(t, org)
	assert.Equal(t, 0, ok, "no charge at the retry")
	assert.Equal(t, 1, failed)
}

// A term reached while past due, with the customer's cancellation and a follow-up plan: the cancellation
// wins, the organization goes to Free.
func TestPastDueCancelWinsOverTermFollowUp(t *testing.T) {
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `INSERT INTO plan (plan, name) VALUES (5055, 'Sponsored alumni') ON CONFLICT DO NOTHING;
		INSERT INTO plan_price (plan, currency, monthly_minor) VALUES (5055, 'USD', 0) ON CONFLICT DO NOTHING;
		INSERT INTO entitlement (id, parent_id) VALUES ('def:org:5055', 'root') ON CONFLICT DO NOTHING`)
	conn.Release()
	require.NoError(t, err)

	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)
	_, err = SetTerm(ctx, org, TermInput{TermPeriods: 5}, t0)
	require.NoError(t, err)
	_, err = RenewDue(ctx, sub.PeriodEnd)
	require.NoError(t, err)
	require.NoError(t, payment.SetFakeDeclines(ctx, org, true))
	defer payment.SetFakeDeclines(ctx, org, false) //nolint:errcheck
	_, err = RenewDue(ctx, mustSub(t, org).PeriodEnd)
	require.NoError(t, err)
	require.Equal(t, StatusPastDue, mustSub(t, org).Status)
	_, err = Cancel(ctx, org)
	require.NoError(t, err)
	_, err = SetTerm(ctx, org, TermInput{TermPeriods: 2, ThenPlan: intp(5055)}, t0)
	require.NoError(t, err)

	_, err = RenewDue(ctx, *mustSub(t, org).NextRetryAt)
	require.NoError(t, err)
	assert.Equal(t, StatusCanceled, mustSub(t, org).Status)
	assert.Equal(t, 0, planOf(t, org), "the customer's cancellation wins over the follow-up plan")
	_, failed := renewalsOf(t, org)
	assert.Equal(t, 1, failed, "no charge at the retry")
}

// Runs the real 0056 backfill against subscriptions with a payment history, twice.
func TestPeriodsBilledBackfillMigration(t *testing.T) {
	ctx := context.Background()
	renew := func(org uuid.UUID, n int) {
		for i := 0; i < n; i++ {
			_, err := RenewDue(ctx, mustSub(t, org).PeriodEnd)
			require.NoError(t, err)
		}
	}
	// a: renewals of one run; b: an earlier run with renewals, then a new run; c: a term (left alone);
	// d: already counted higher than its payments (zero-amount renewals have no payment row)
	a, b, c, d := newOrg(t), newOrg(t), newOrg(t), newOrg(t)
	subscribe(t, a, 1, Month, t0)
	renew(a, 3)
	subscribe(t, b, 1, Month, t0)
	renew(b, 2)
	_, err := Cancel(ctx, b)
	require.NoError(t, err)
	renew(b, 1)
	require.Equal(t, StatusCanceled, mustSub(t, b).Status)
	subscribe(t, b, 1, Month, t0.AddDate(0, 4, 0))
	renew(b, 1)
	subscribe(t, c, 1, Month, t0)
	renew(c, 2)
	_, err = SetTerm(ctx, c, TermInput{TermPeriods: 12, PeriodsBilled: intp(1)}, t0)
	require.NoError(t, err)
	subscribe(t, d, 1, Month, t0)
	renew(d, 1)

	// the loop counted every renewal (each one had a payment); RenewDue renews whatever is due, so the
	// orgs renewed more often than the calls above say
	wantA, wantB := mustSub(t, a).PeriodsBilled, mustSub(t, b).PeriodsBilled
	require.GreaterOrEqual(t, wantA, 4)
	okB, _ := renewalsOf(t, b)
	require.Less(t, wantB, 1+okB, "b has renewals from its earlier run")

	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, "UPDATE subscription SET periods_billed = 1 WHERE org_id = ANY($1)", []uuid.UUID{a, b})
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "UPDATE subscription SET periods_billed = 7 WHERE org_id = $1", d)
	require.NoError(t, err)

	sql, err := os.ReadFile("../../db/migrations/0056_periods_billed_backfill.sql")
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
		assert.Equal(t, wantA, mustSub(t, a).PeriodsBilled)
		assert.Equal(t, wantB, mustSub(t, b).PeriodsBilled, "only the current run")
		assert.Equal(t, 1, mustSub(t, c).PeriodsBilled, "a term's count is left alone")
		assert.Equal(t, 7, mustSub(t, d).PeriodsBilled, "never lowered")
	}
}
