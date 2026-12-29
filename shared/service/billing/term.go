package billing

// Fixed-term subscriptions (docs/BILLING.md, "Fixed-term subscriptions"): "N payments, then it stops by
// itself". The term is counted in payments of the subscription's own period: the current period is
// payment periods_billed of term_periods. When the period of the last payment ends, the renewal loop
// doesn't charge again; it ends the subscription and moves the organization to term_then_plan (a free
// plan; NULL = Free). A superadmin sets, changes and removes terms (SetTerm / RemoveTerm).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/orgchange"
)

// MaxTermPeriods bounds a term (100 years of monthly payments).
const MaxTermPeriods = 1200

// TermReached reports a fixed term whose last payment is the current period (or behind it): nothing more
// is charged, and the subscription ends at PeriodEnd.
func (s *Subscription) TermReached() bool {
	return s != nil && s.TermPeriods != nil && s.PeriodsBilled >= *s.TermPeriods
}

// termEnd is when a fixed term ends: the end of the last payment's period, counted from the current period
// the same way renewals move it (Period.AddTo from the renewal date). nil = no term.
func (s *Subscription) termEnd() *time.Time {
	if s.TermPeriods == nil {
		return nil
	}
	t := s.PeriodEnd
	for i := s.PeriodsBilled; i < *s.TermPeriods; i++ {
		t = s.Period.AddTo(t)
	}
	return &t
}

// TermInput is a superadmin's term for an organization's subscription.
type TermInput struct {
	// TermPeriods is the number of payments in the term (1..MaxTermPeriods), counting the payments
	// already made.
	TermPeriods int `json:"termPeriods"`
	// PeriodsBilled says which payment the current period is (1..TermPeriods); nil keeps the count.
	PeriodsBilled *int `json:"periodsBilled"`
	// ThenPlan is the free plan the organization moves to when the term ends; nil or 0 = Free.
	ThenPlan *int `json:"thenPlan"`
}

// isFreePlan reports whether plan costs nothing in currency for period (a plan with no price there counts
// as not free).
func isFreePlan(ctx context.Context, q querier, orgID uuid.UUID, plan int, currency string, period Period, now time.Time) bool {
	if plan == FreePlan {
		return true
	}
	qt, err := quoteIn(ctx, q, &orgID, plan, currency, period, now)
	return err == nil && qt.ListMinor == 0
}

func termFields(s *Subscription) map[string]any {
	if s.TermPeriods == nil {
		return map[string]any{"termPeriods": nil, "periodsBilled": s.PeriodsBilled}
	}
	f := map[string]any{"termPeriods": *s.TermPeriods, "periodsBilled": s.PeriodsBilled, "thenPlan": FreePlan}
	if s.TermThenPlan != nil {
		f["thenPlan"] = *s.TermThenPlan
	}
	if s.TermEndsAt != nil {
		f["endsAt"] = s.TermEndsAt.UTC().Format(time.RFC3339)
	}
	return f
}

func termChanges(before, after *Subscription) map[string]audit.Change {
	b, a := termFields(before), termFields(after)
	out := map[string]audit.Change{}
	for _, k := range []string{"termPeriods", "periodsBilled", "thenPlan", "endsAt"} {
		if fmt.Sprint(b[k]) != fmt.Sprint(a[k]) {
			out[k] = audit.Change{Before: b[k], After: a[k]}
		}
	}
	return out
}

// liveForTerm loads and locks an organization's subscription for a term change.
func liveForTerm(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (*Subscription, error) {
	sub, err := loadSubscription(ctx, tx, orgID, true)
	if err != nil {
		return nil, err
	}
	if !sub.Live() {
		return nil, fmt.Errorf("%w: the organization has no paid subscription", service.ErrNotFound)
	}
	return sub, nil
}

// SetTerm gives an organization's live subscription a fixed term, or changes it (extend, shorten, another
// follow-up plan). Callers gate it to superadmins. A term that ends with the current period stops the next
// renewal; a past-due retry of a payment beyond the new term is not charged either.
func SetTerm(ctx context.Context, orgID uuid.UUID, in TermInput, now time.Time) (*AdminSubscription, error) {
	defer orgchange.Changed(orgID)
	if in.TermPeriods < 1 || in.TermPeriods > MaxTermPeriods {
		return nil, fmt.Errorf("%w: termPeriods must be between 1 and %d", service.ErrValidation, MaxTermPeriods)
	}
	if in.ThenPlan != nil && *in.ThenPlan == FreePlan {
		in.ThenPlan = nil
	}
	err := withTx(ctx, func(tx pgx.Tx) error {
		sub, err := liveForTerm(ctx, tx, orgID)
		if err != nil {
			return err
		}
		billed := sub.PeriodsBilled
		if in.PeriodsBilled != nil {
			billed = *in.PeriodsBilled
		}
		if billed < 1 || billed > in.TermPeriods {
			return fmt.Errorf("%w: the current period is payment %d; the term must have at least that many payments (or set periodsBilled)", service.ErrValidation, billed)
		}
		if sub.PendingPeriod != nil && *sub.PendingPeriod != sub.Period {
			return fmt.Errorf("%w: a change of the billing period is scheduled; a fixed term keeps one period (cancel the scheduled change first)", service.ErrConflict)
		}
		if in.ThenPlan != nil {
			if !isFreePlan(ctx, tx, orgID, *in.ThenPlan, sub.Currency, sub.Period, now) {
				return fmt.Errorf("%w: the plan after the term must be a free plan (a paid follow-up needs the customer's own checkout)", service.ErrValidation)
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE subscription SET term_periods = $2, periods_billed = $3, term_then_plan = $4, updated_at = now() WHERE id = $1",
			sub.ID, in.TermPeriods, billed, in.ThenPlan); err != nil {
			return fmt.Errorf("failed to set the term: %w", err)
		}
		after, err := loadSubscription(ctx, tx, orgID, false)
		if err != nil {
			return err
		}
		action := "subscription.term_changed"
		if sub.TermPeriods == nil {
			action = "subscription.term_set"
		}
		return audit.Record(ctx, tx, audit.Entry{
			Action: action, OrgID: &orgID, ObjectType: "subscription", ObjectID: sub.ID.String(), Changes: termChanges(sub, after),
		})
	})
	if err != nil {
		return nil, err
	}
	return AdminGetSubscription(ctx, orgID)
}

// RemoveTerm makes a fixed-term subscription open-ended again: it renews until cancelled.
func RemoveTerm(ctx context.Context, orgID uuid.UUID) (*AdminSubscription, error) {
	defer orgchange.Changed(orgID)
	err := withTx(ctx, func(tx pgx.Tx) error {
		sub, err := liveForTerm(ctx, tx, orgID)
		if err != nil {
			return err
		}
		if sub.TermPeriods == nil {
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE subscription SET term_periods = NULL, term_then_plan = NULL, updated_at = now() WHERE id = $1", sub.ID); err != nil {
			return fmt.Errorf("failed to remove the term: %w", err)
		}
		after := *sub
		after.TermPeriods, after.TermThenPlan, after.TermEndsAt = nil, nil, nil
		return audit.Record(ctx, tx, audit.Entry{
			Action: "subscription.term_removed", OrgID: &orgID, ObjectType: "subscription", ObjectID: sub.ID.String(), Changes: termChanges(sub, &after),
		})
	})
	if err != nil {
		return nil, err
	}
	return AdminGetSubscription(ctx, orgID)
}

// endTerm ends a subscription whose fixed term is over, moving the organization to the follow-up plan.
// The follow-up must still be free; if it has become paid since, the organization goes to Free instead
// (no one agreed to pay for it). A customer's cancellation wins over the follow-up plan: Free.
func endTerm(ctx context.Context, tx pgx.Tx, sub *Subscription, now time.Time) error {
	plan := FreePlan
	if sub.TermThenPlan != nil && !sub.CancelAtEnd {
		if isFreePlan(ctx, tx, sub.OrgID, *sub.TermThenPlan, sub.Currency, sub.Period, now) {
			plan = *sub.TermThenPlan
		} else {
			slog.Warn("billing: the plan after a fixed term is no longer free; moving to Free", "org", sub.OrgID, "plan", *sub.TermThenPlan)
		}
	}
	if err := endWith(ctx, tx, sub, plan, "fixed term ended"); err != nil && !errors.Is(err, service.ErrNotFound) {
		return err
	}
	return audit.Record(ctx, tx, audit.Entry{
		Action: "subscription.term_ended", OrgID: &sub.OrgID, ObjectType: "subscription", ObjectID: sub.ID.String(),
		Actor:   &audit.Actor{Kind: audit.ActorSystem, System: renewalComponent},
		Changes: audit.Fields(map[string]any{"termPeriods": *sub.TermPeriods, "periodsBilled": sub.PeriodsBilled, "plan": plan}),
	})
}
