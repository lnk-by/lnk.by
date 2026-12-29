package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/orgchange"
	"github.com/lnk.by/shared/service/referral"
)

// RetryDays: after a failed renewal the charge is tried again this many days after the renewal date;
// when the last retry fails too, the organization moves to the Free plan (its data is kept).
var RetryDays = []int{1, 3, 7}

// RunRenewalLoop runs RenewDue now and then every interval until ctx is done, followed by the Referral
// bonus job (holds, waiting slots, resume windows; docs/REFERRALS.md). Errors are logged.
func RunRenewalLoop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if n, err := RenewDue(ctx, time.Now()); err != nil {
			slog.Warn("billing renewals failed", "error", err, "processed", n)
		} else if n > 0 {
			slog.Info("billing renewals", "processed", n)
		}
		if n, err := ExpireCheckouts(ctx, time.Now()); err != nil {
			slog.Warn("billing: expiring abandoned checkouts failed", "error", err)
		} else if n > 0 {
			slog.Info("billing: abandoned checkouts expired", "count", n)
		}
		if n, err := referral.RunDue(ctx, time.Now()); err != nil {
			slog.Warn("referral job failed", "error", err, "changed", n)
		} else if n > 0 {
			slog.Info("referral job", "changed", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RenewDue processes every subscription whose renewal date (or, past due, whose next retry) has come:
// it applies a scheduled change or cancellation, computes the new quote, charges it and moves the
// period forward, or schedules a retry. Each subscription is handled in its own transaction, locked
// with SKIP LOCKED so several instances can run the loop. Returns how many were processed.
func RenewDue(ctx context.Context, now time.Time) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	processed := []uuid.UUID{}
	n := 0
	for {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return n, fmt.Errorf("failed to begin transaction: %w", err)
		}
		sub, err := scanSubscription(tx.QueryRow(ctx, "SELECT "+subscriptionCols+subscriptionFrom+`
			WHERE ((s.status = 'active' AND s.period_end <= $1) OR (s.status = 'past_due' AND s.next_retry_at <= $1))
			  AND NOT (s.id = ANY($2))
			ORDER BY s.period_end LIMIT 1 FOR UPDATE OF s SKIP LOCKED`, now, processed))
		if errors.Is(err, pgx.ErrNoRows) {
			_ = tx.Rollback(ctx)
			return n, nil
		}
		if err != nil {
			_ = tx.Rollback(ctx)
			return n, fmt.Errorf("failed to pick a due subscription: %w", err)
		}
		processed = append(processed, sub.ID)
		if err := renewOne(ctx, tx, sub, now); err != nil {
			_ = tx.Rollback(ctx)
			slog.Warn("billing renewal failed", "subscription", sub.ID, "org", sub.OrgID, "error", err)
			continue
		}
		if err := tx.Commit(ctx); err != nil {
			slog.Warn("billing renewal commit failed", "subscription", sub.ID, "error", err)
			continue
		}
		orgchange.Changed(sub.OrgID) // renewed, past due or ended: re-check its alerts (docs/INBOX.md)
		syncProviderSchedule(ctx, sub.OrgID)
		n++
	}
}

func renewOne(ctx context.Context, tx pgx.Tx, sub *Subscription, now time.Time) error {
	q := sub.Quote
	// 0. the customer's cancellation: active at the renewal date, or past due at the next retry (a
	// cancelled subscription is not charged again); it wins over a fixed term: to Free
	if sub.CancelAtEnd {
		return endWith(ctx, tx, sub, FreePlan, "subscription canceled")
	}
	// 1. a fixed term whose last payment is behind it ends
	if sub.TermReached() {
		return endTerm(ctx, tx, sub, now)
	}
	if sub.Status == StatusActive {
		// 2. a scheduled change takes effect
		if sub.PendingPlan != nil || sub.PendingPeriod != nil {
			if sub.PendingPlan != nil {
				sub.Plan = *sub.PendingPlan
			}
			if sub.PendingPeriod != nil {
				sub.Period = *sub.PendingPeriod
			}
			if _, err := tx.Exec(ctx, "UPDATE subscription SET plan = $2, period = $3, pending_plan = NULL, pending_period = NULL WHERE id = $1",
				sub.ID, sub.Plan, string(sub.Period)); err != nil {
				return fmt.Errorf("failed to apply the scheduled change: %w", err)
			}
			if err := setPlan(ctx, tx, sub.OrgID, sub.Plan, renewalComponent, "scheduled change"); err != nil {
				return err
			}
		}
		// 3. the new price: catalog, personal price and promo as of now
		var err error
		if q, err = quoteIn(ctx, tx, &sub.OrgID, sub.Plan, sub.Currency, sub.Period, now); err != nil {
			slog.Warn("billing: can't price a renewal", "subscription", sub.ID, "error", err)
			return renewalFailed(ctx, tx, sub, now)
		}
		if q.ListMinor == 0 {
			// moved to a free plan: nothing more to bill
			return end(ctx, tx, sub, sub.Plan)
		}
		raw, err := json.Marshal(q)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE subscription SET quote = $2 WHERE id = $1", sub.ID, raw); err != nil {
			return fmt.Errorf("failed to save the renewal quote: %w", err)
		}
	}
	if q.AmountMinor == 0 {
		return renewed(ctx, tx, sub, q, nil, now)
	}

	// 4. charge it
	prov, err := providerFor(sub.Provider)
	if err != nil {
		return err
	}
	key := renewalKey(sub)
	// a charge of this renewal attempt is still pending (its result arrives as an event): don't charge
	// again; look again tomorrow
	var waiting bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM payment WHERE idempotency_key = $1 AND status = 'pending')", key).Scan(&waiting); err != nil {
		return fmt.Errorf("failed to look for a pending renewal charge: %w", err)
	}
	if waiting {
		slog.Warn("billing: a renewal charge is still pending; not charging again", "subscription", sub.ID, "org", sub.OrgID)
		_, err := tx.Exec(ctx, "UPDATE subscription SET status = 'past_due', next_retry_at = $2 WHERE id = $1", sub.ID, now.Add(24*time.Hour))
		return err
	}
	pid, err := insertPayment(ctx, tx, sub.OrgID, &sub.ID, KindRenewal, q, q.AmountMinor, prov.Name(), &key, nil)
	if err != nil {
		return err
	}
	ref := ""
	if sub.ProviderRef != nil {
		ref = *sub.ProviderRef
	}
	r, err := prov.Charge(ctx, payment.ChargeRequest{
		PaymentID: pid, OrgID: sub.OrgID, ProviderRef: ref, Amount: q.Money(), Description: describe(q) + " (renewal)", IdempotencyKey: key,
	})
	if err != nil {
		r = payment.Result{Status: payment.StatusFailed, Message: err.Error()}
	}
	// 5. move the period forward, or schedule a retry
	switch r.Status {
	case payment.StatusSucceeded:
		if err := finishPayment(ctx, tx, pid, "succeeded", r.ProviderRef, ""); err != nil {
			return err
		}
		return renewed(ctx, tx, sub, q, &pid, now)
	case payment.StatusPending:
		// the outcome arrives later as an event (e.g. an invoice paid by bank transfer); look again tomorrow
		_, err := tx.Exec(ctx, "UPDATE subscription SET status = 'past_due', next_retry_at = $2 WHERE id = $1", sub.ID, now.Add(24*time.Hour))
		return err
	default:
		if err := finishPayment(ctx, tx, pid, "failed", r.ProviderRef, r.Message); err != nil {
			return err
		}
		return renewalFailed(ctx, tx, sub, now)
	}
}

// CheckoutExpiry: a first payment still pending this long after its checkout started is marked failed. A
// hosted payment page may never report that the customer abandoned it.
const CheckoutExpiry = 24 * time.Hour

// CheckoutExpiredMessage is the note on an expired checkout payment.
const CheckoutExpiredMessage = "Checkout expired: no payment result arrived within 24 hours."

// expiredCheckout reports a first payment that ExpireCheckouts marked failed.
func expiredCheckout(p *Payment) bool {
	return p.Kind == KindInitial && p.Status == "failed" && p.Message != nil && *p.Message == CheckoutExpiredMessage
}

// ExpireCheckouts marks first payments pending for longer than CheckoutExpiry as failed. A success that
// arrives later follows "Late payment results": the payment is finalized and flagged for a refund, and no
// subscription starts (the customer checks out again). Returns how many expired.
func ExpireCheckouts(ctx context.Context, now time.Time) (int64, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, `UPDATE payment SET status = 'failed', message = $2
		WHERE kind = 'initial' AND status = 'pending' AND created_at < $1`, now.Add(-CheckoutExpiry), CheckoutExpiredMessage)
	if err != nil {
		return 0, fmt.Errorf("failed to expire checkouts: %w", err)
	}
	return tag.RowsAffected(), nil
}

// renewalComponent is the system actor of the renewal loop's audit entries.
const renewalComponent = "billing.renewal"

// renewed starts the next period at the old renewal date with the quote that was paid.
func renewed(ctx context.Context, tx pgx.Tx, sub *Subscription, q Quote, pid *uuid.UUID, now time.Time) error {
	raw, err := json.Marshal(q)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE subscription SET status = 'active', quote = $2, period_start = period_end, period_end = $3,
		retry_count = 0, next_retry_at = NULL, periods_billed = periods_billed + 1 WHERE id = $1`, sub.ID, raw, sub.Period.AddTo(sub.PeriodEnd)); err != nil {
		return fmt.Errorf("failed to renew the subscription: %w", err)
	}
	if err := referralPaid(ctx, tx, sub.OrgID, pid, q, now); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Entry{
		Action: "subscription.renewed", OrgID: &sub.OrgID, ObjectType: "subscription", ObjectID: sub.ID.String(),
		Actor:   &audit.Actor{Kind: audit.ActorSystem, System: renewalComponent},
		Changes: audit.Fields(renewedFields(sub, q)),
	})
}

func renewedFields(sub *Subscription, q Quote) map[string]any {
	f := map[string]any{"plan": sub.Plan, "period": string(sub.Period), "amountMinor": q.AmountMinor, "currency": q.Currency}
	if sub.TermPeriods != nil {
		f["payment"] = sub.PeriodsBilled + 1
		f["termPeriods"] = *sub.TermPeriods
	}
	return f
}

// renewalFailed schedules the next retry, or after the last one moves the organization to Free.
func renewalFailed(ctx context.Context, tx pgx.Tx, sub *Subscription, now time.Time) error {
	attempt := sub.RetryCount + 1
	if sub.Status == StatusActive {
		attempt = 1
	}
	if attempt > len(RetryDays) {
		slog.Info("billing: last renewal retry failed; moving to the Free plan", "org", sub.OrgID)
		return end(ctx, tx, sub, FreePlan)
	}
	next := sub.PeriodEnd.AddDate(0, 0, RetryDays[attempt-1])
	if next.Before(now) {
		next = now.Add(time.Hour)
	}
	if _, err := tx.Exec(ctx, "UPDATE subscription SET status = 'past_due', retry_count = $2, next_retry_at = $3 WHERE id = $1",
		sub.ID, attempt, next); err != nil {
		return fmt.Errorf("failed to schedule a retry: %w", err)
	}
	return audit.Record(ctx, tx, audit.Entry{
		Action: "subscription.renewal_failed", OrgID: &sub.OrgID, ObjectType: "subscription", ObjectID: sub.ID.String(),
		Actor: &audit.Actor{Kind: audit.ActorSystem, System: renewalComponent}, Result: audit.ResultFailure,
		Changes: audit.Fields(map[string]any{"attempt": attempt, "nextRetryAt": next.UTC().Format(time.RFC3339)}),
	})
}

// end closes a subscription and puts the organization on plan (data is kept; limits apply as for any
// downgrade).
func end(ctx context.Context, tx pgx.Tx, sub *Subscription, plan int) error {
	reason := "subscription ended"
	if sub.Status == StatusPastDue {
		reason = "renewal payment failed"
	}
	return endWith(ctx, tx, sub, plan, reason)
}

// endWith is end with the reason recorded on the plan change.
func endWith(ctx context.Context, tx pgx.Tx, sub *Subscription, plan int, reason string) error {
	if _, err := tx.Exec(ctx, `UPDATE subscription SET status = 'canceled', cancel_at_end = false, pending_plan = NULL,
		pending_period = NULL, next_retry_at = NULL WHERE id = $1`, sub.ID); err != nil {
		return fmt.Errorf("failed to end the subscription: %w", err)
	}
	// the Referral bonus this organization's payment earned someone is paused
	if err := referral.OnSubscriptionEndedTx(ctx, tx, sub.OrgID, time.Now()); err != nil {
		return err
	}
	err := setPlan(ctx, tx, sub.OrgID, plan, renewalComponent, reason)
	if errors.Is(err, service.ErrNotFound) {
		return nil // a blocked or deleted organization keeps its plan pointer; nothing to bill either way
	}
	return err
}

// ExpireNow is a development aid for test providers (the subscription's provider must be one): it makes an organization's renewal (or, past
// due, its next retry) due now and runs the renewals.
func ExpireNow(ctx context.Context, orgID uuid.UUID, now time.Time) (*Subscription, error) {
	cur, err := GetSubscription(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, fmt.Errorf("%w: the organization has no paid subscription", service.ErrNotFound)
	}
	prov, err := providerFor(cur.Provider)
	if err != nil {
		return nil, err
	}
	if !prov.Test() {
		return nil, fmt.Errorf("%w: only with a test payment provider", service.ErrForbidden)
	}
	err = withTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE subscription SET
				period_start = CASE WHEN status = 'active' THEN period_start - (period_end - $2) ELSE period_start END,
				period_end   = CASE WHEN status = 'active' THEN $2 ELSE period_end END,
				next_retry_at = CASE WHEN status = 'past_due' THEN $2 ELSE next_retry_at END
			WHERE org_id = $1 AND status IN ('active', 'past_due')`, orgID, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: the organization has no paid subscription", service.ErrNotFound)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, err := RenewDue(ctx, now); err != nil {
		return nil, err
	}
	return GetSubscription(ctx, orgID)
}
