package referral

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
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
)

// Billing hooks. Billing calls these inside its own transactions, so a bonus changes atomically with the
// payment or the subscription change that causes it. Billing never reads bonuses (entitlement.For and the
// catalog don't include grants).

// Paid describes a succeeded payment that (re)prices an organization's subscription.
type Paid struct {
	OrgID       uuid.UUID
	PaymentID   *uuid.UUID // nil for a renewal fully covered by a discount (nothing charged)
	AmountMinor int64      // the subscription's price per period after it (the locked quote's amount)
	Currency    string
	Yearly      bool
}

// liveStatuses are referrals that hold (or wait for) a bonus.
var liveStatuses = []string{StatusOnHold, StatusActive, StatusWaiting}

// OnPaidTx runs after a subscription payment succeeded (first payment, upgrade, renewal): it recomputes
// the bonus of referrals this organization pays for, resumes paused ones whose invitee pays again, and
// qualifies signed-up invitees who admin the organization (only while referral.enabled).
func OnPaidTx(ctx context.Context, tx pgx.Tx, p Paid, now time.Time) error {
	c, err := loadConfig(ctx, tx)
	if err != nil {
		return err
	}
	s := GetSettings(ctx)
	monthly := MonthlyEquivalent(p.AmountMinor, p.Yearly)

	// 1. follow the invitee's payment: recompute live referrals paid by this organization
	rows, err := tx.Query(ctx, "SELECT id FROM referral WHERE paying_org_id = $1 AND status = ANY($2) FOR UPDATE", p.OrgID, liveStatuses)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		r, err := loadReferral(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE referral SET currency = $2, counted_minor = $3, updated_at = now() WHERE id = $1", r.ID, p.Currency, monthly); err != nil {
			return err
		}
		if r.Status == StatusActive {
			if err := applyDeltas(ctx, tx, r, c, c.Deltas(p.Currency, monthly), "referral.recomputed"); err != nil {
				return err
			}
		}
	}

	// 2. resume paused referrals whose invitee admins this organization and pays again
	rows, err = tx.Query(ctx, `SELECT r.id FROM referral r JOIN membership m ON m.customer_id = r.invitee_id AND m.organization_id = $1 AND m.role = 'admin'
		WHERE r.status = 'suspended' AND r.suspended_at > $2 AND r.bonus_org_id IS NOT NULL AND r.bonus_org_id <> $1 FOR UPDATE OF r`,
		p.OrgID, now.Add(-s.ResumeWindow))
	if err != nil {
		return err
	}
	if ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
		return err
	}
	for _, id := range ids {
		r, err := loadReferral(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE referral SET paying_org_id = $2, currency = $3, counted_minor = $4, suspended_at = NULL, updated_at = now() WHERE id = $1",
			r.ID, p.OrgID, p.Currency, monthly); err != nil {
			return err
		}
		r.PayingOrgID = &p.OrgID
		if err := record(ctx, tx, r, "referral.resumed", systemActor, nil); err != nil {
			return err
		}
		if err := activate(ctx, tx, r, c, now); err != nil {
			return err
		}
	}

	// 3. qualify signed-up invitees who admin the paying organization
	if !s.Enabled || p.PaymentID == nil {
		return nil
	}
	rows, err = tx.Query(ctx, `SELECT r.id FROM referral r JOIN membership m ON m.customer_id = r.invitee_id AND m.organization_id = $1 AND m.role = 'admin'
		WHERE r.status = 'signed_up' AND r.bonus_org_id IS NOT NULL AND r.bonus_org_id <> $1
		  AND NOT EXISTS (SELECT 1 FROM membership x WHERE x.organization_id = $1 AND x.customer_id = r.referrer_id)
		  AND NOT EXISTS (SELECT 1 FROM referral y WHERE y.paying_org_id = $1 AND y.status = ANY($2))
		ORDER BY r.signed_up_at LIMIT 1 FOR UPDATE OF r`, p.OrgID, liveStatuses)
	if err != nil {
		return err
	}
	if ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
		return err
	}
	for _, id := range ids {
		r, err := loadReferral(ctx, tx, id, true)
		if err != nil {
			return err
		}
		min, ok := s.MinPayment[p.Currency]
		switch {
		case !ok || !c.Earns(p.Currency):
			if err := setStatus(ctx, tx, r, StatusSignedUp, strp(ReasonCurrency), "", ""); err != nil {
				return err
			}
			continue
		case monthly < min:
			if err := setStatus(ctx, tx, r, StatusSignedUp, strp(ReasonBelowMinimum), "", ""); err != nil {
				return err
			}
			continue
		}
		var reason *string
		var thisMonth int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM referral WHERE bonus_org_id = $1 AND qualified_at >= date_trunc('month', $2::timestamptz)",
			*r.BonusOrgID, now).Scan(&thisMonth); err != nil {
			return err
		}
		if thisMonth >= s.MaxPerMonth {
			reason = strp(ReasonReview)
		}
		hold := now.AddDate(0, 0, c.HoldDays)
		if err := setStatus(ctx, tx, r, StatusOnHold, reason, "on_hold",
			"paying_org_id = $5, first_payment_id = $6, currency = $7, counted_minor = $8, qualified_at = $9, hold_until = $10",
			p.OrgID, *p.PaymentID, p.Currency, monthly, now, hold); err != nil {
			return err
		}
		changes := map[string]any{"payingOrg": p.OrgID.String(), "holdUntil": hold.UTC().Format(time.RFC3339), "monthlyMinor": monthly, "currency": p.Currency}
		if reason != nil {
			changes["review"] = true
		}
		if err := record(ctx, tx, r, "referral.qualified", systemActor, changes); err != nil {
			return err
		}
	}
	return nil
}

// OnSubscriptionEndedTx runs when an organization's paid subscription ends (canceled at the end of the
// period, failed payments, a move to a free plan, the organization deleted). A referral it paid for moves
// to another live subscription of an organization the invitee admins, if there is one; otherwise an
// active bonus is paused (and its slot freed), a hold ends without a bonus.
func OnSubscriptionEndedTx(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, now time.Time) error {
	c, err := loadConfig(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, "SELECT id FROM referral WHERE paying_org_id = $1 AND status = ANY($2) FOR UPDATE", orgID, liveStatuses)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		r, err := loadReferral(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if moved, err := moveToOtherSubscription(ctx, tx, r, orgID, c); err != nil || moved {
			if err != nil {
				return err
			}
			continue
		}
		switch r.Status {
		case StatusOnHold:
			if err := setStatus(ctx, tx, r, StatusNotEligible, strp(ReasonStoppedPaying), "not_eligible", "ended_at = $5", now); err != nil {
				return err
			}
			if err := record(ctx, tx, r, "referral.not_eligible", systemActor, map[string]any{"reason": ReasonStoppedPaying}); err != nil {
				return err
			}
		default:
			if err := suspend(ctx, tx, r, c, StatusSuspended, nil, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// fundingPaymentSQL picks an organization's latest succeeded subscription payment (first payment, renewal
// or upgrade): the payment the bonus of a referral it pays for currently follows.
const fundingPaymentSQL = `SELECT id FROM payment WHERE org_id = $1 AND status = 'succeeded' AND kind IN ('initial', 'renewal', 'proration')
	ORDER BY created_at DESC, id DESC LIMIT 1`

// OnRefundedTx runs when a refund of an organization's payment succeeded (billing, in the transaction that
// marks the refund succeeded). It only matters when the refunded payment is the one the bonus currently
// follows — the paying organization's latest succeeded subscription payment; a refund of an earlier
// period's payment changes nothing (a later payment funds the bonus). The bonus then follows what is
// left of that payment (its price less its succeeded refunds):
//   - nothing left, or less than referral.min_payment (monthly equivalent): a held referral doesn't
//     qualify (not_eligible: refunded); an active or waiting one is revoked (refunded);
//   - otherwise the bonus is recomputed from what is left (a held / waiting referral is activated with it).
//
// It reads the refund totals from the database rather than the refund's amount, so running it again for
// the same refund changes nothing.
func OnRefundedTx(ctx context.Context, tx pgx.Tx, orgID, paymentID uuid.UUID, now time.Time) error {
	var latest uuid.UUID
	err := tx.QueryRow(ctx, fundingPaymentSQL, orgID).Scan(&latest)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if latest != paymentID {
		return nil
	}
	rows, err := tx.Query(ctx, "SELECT id FROM referral WHERE paying_org_id = $1 AND status = ANY($2) FOR UPDATE", orgID, liveStatuses)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(ids) == 0 {
		return err
	}
	var raw []byte
	var refunded int64
	if err := tx.QueryRow(ctx, `SELECT quote, (SELECT COALESCE(-sum(amount_minor), 0) FROM payment WHERE refund_of = p.id AND status = 'succeeded')
		FROM payment p WHERE id = $1`, paymentID).Scan(&raw, &refunded); err != nil {
		return fmt.Errorf("failed to read the refunded payment: %w", err)
	}
	q, err := parseQuote(raw)
	if err != nil {
		return err
	}
	monthly := MonthlyEquivalent(max(q.AmountMinor-refunded, 0), q.Period == "year")
	minPay, hasMin := GetSettings(ctx).MinPayment[q.Currency]
	gone := monthly <= 0 || (hasMin && monthly < minPay)
	c, err := loadConfig(ctx, tx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		r, err := loadReferral(ctx, tx, id, true)
		if err != nil {
			return err
		}
		switch {
		case gone && r.Status == StatusOnHold:
			if err := setStatus(ctx, tx, r, StatusNotEligible, strp(ReasonRefunded), "not_eligible", "ended_at = $5", now); err != nil {
				return err
			}
			if err := record(ctx, tx, r, "referral.not_eligible", systemActor, map[string]any{"reason": ReasonRefunded, "payment": paymentID.String()}); err != nil {
				return err
			}
		case gone:
			if err := suspend(ctx, tx, r, c, StatusRevoked, strp(ReasonRefunded), now); err != nil {
				return err
			}
		default:
			if _, err := tx.Exec(ctx, "UPDATE referral SET currency = $2, counted_minor = $3, updated_at = now() WHERE id = $1", r.ID, q.Currency, monthly); err != nil {
				return err
			}
			if r.Status == StatusActive {
				if err := applyDeltas(ctx, tx, r, c, c.Deltas(q.Currency, monthly), "referral.recomputed"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// countedMonthly is the monthly equivalent the bonus of a referral paid by org counts, from its live
// subscription price q less the succeeded refunds of its latest subscription payment (see OnRefundedTx).
func countedMonthly(ctx context.Context, tx pgx.Tx, org uuid.UUID, q quote) (int64, error) {
	var refunded int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(-sum(amount_minor), 0) FROM payment WHERE refund_of = (`+fundingPaymentSQL+`) AND status = 'succeeded'`,
		org).Scan(&refunded)
	if err != nil {
		return 0, fmt.Errorf("failed to sum the refunds: %w", err)
	}
	return MonthlyEquivalent(max(q.AmountMinor-refunded, 0), q.Period == "year"), nil
}

// moveToOtherSubscription keeps a referral alive on another live subscription of an organization the
// invitee admins (not the bonus organization), recomputing its bonus from that price.
func moveToOtherSubscription(ctx context.Context, tx pgx.Tx, r *Referral, ending uuid.UUID, c Config) (bool, error) {
	if r.InviteeID == nil || r.BonusOrgID == nil {
		return false, nil
	}
	var org uuid.UUID
	var quote []byte
	err := tx.QueryRow(ctx, `SELECT s.org_id, s.quote FROM subscription s
		JOIN membership m ON m.organization_id = s.org_id AND m.customer_id = $1 AND m.role = 'admin'
		WHERE s.status IN ('active', 'past_due') AND s.org_id <> $2 AND s.org_id <> $3
		  AND NOT EXISTS (SELECT 1 FROM referral y WHERE y.paying_org_id = s.org_id AND y.status = ANY($4) AND y.id <> $5)
		ORDER BY s.created_at LIMIT 1`, *r.InviteeID, ending, *r.BonusOrgID, liveStatuses, r.ID).Scan(&org, &quote)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	q, err := parseQuote(quote)
	if err != nil {
		return false, err
	}
	monthly, err := countedMonthly(ctx, tx, org, q)
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, "UPDATE referral SET paying_org_id = $2, currency = $3, counted_minor = $4, updated_at = now() WHERE id = $1",
		r.ID, org, q.Currency, monthly); err != nil {
		return false, err
	}
	r.PayingOrgID = &org
	if r.Status == StatusActive {
		if err := applyDeltas(ctx, tx, r, c, c.Deltas(q.Currency, monthly), "referral.recomputed"); err != nil {
			return false, err
		}
	}
	return true, nil
}

// quote is the part of billing's locked quote the bonus needs.
type quote struct {
	Currency    string `json:"currency"`
	Period      string `json:"period"`
	AmountMinor int64  `json:"amountMinor"`
}

func parseQuote(raw []byte) (quote, error) {
	var q quote
	if err := json.Unmarshal(raw, &q); err != nil {
		return quote{}, fmt.Errorf("failed to read the subscription quote: %w", err)
	}
	return q, nil
}

// payingQuote returns the live subscription price of the referral's paying organization (ok=false when
// that organization no longer has a live subscription).
func payingQuote(ctx context.Context, q querier, r *Referral) (quote, bool, error) {
	if r.PayingOrgID == nil {
		return quote{}, false, nil
	}
	var raw []byte
	err := q.QueryRow(ctx, "SELECT quote FROM subscription WHERE org_id = $1 AND status IN ('active', 'past_due')", *r.PayingOrgID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return quote{}, false, nil
	}
	if err != nil {
		return quote{}, false, err
	}
	qq, err := parseQuote(raw)
	return qq, err == nil, err
}

// OnOrgDeletedTx runs inside an organization's cascade delete: referrals earning for it end (their grants
// go with the organization); referrals it paid for are treated as if its subscription ended.
func OnOrgDeletedTx(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE referral SET status = 'ended', reason = 'org_deleted', ended_at = $2, updated_at = now()
		WHERE bonus_org_id = $1 AND status IN ('invited', 'signed_up', 'on_hold', 'active', 'waiting', 'suspended')`, orgID, now); err != nil {
		return fmt.Errorf("failed to end referrals of the organization: %w", err)
	}
	return OnSubscriptionEndedTx(ctx, tx, orgID, now)
}

// OnInviteeBlockedTx revokes the referral of an invitee who was blocked or deleted.
func OnInviteeBlockedTx(ctx context.Context, tx pgx.Tx, invitee uuid.UUID, now time.Time) error {
	var id uuid.UUID
	err := tx.QueryRow(ctx, "SELECT id FROM referral WHERE invitee_id = $1 AND status IN ('signed_up', 'on_hold', 'active', 'waiting', 'suspended') FOR UPDATE", invitee).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	c, err := loadConfig(ctx, tx)
	if err != nil {
		return err
	}
	r, err := loadReferral(ctx, tx, id, true)
	if err != nil {
		return err
	}
	return suspend(ctx, tx, r, c, StatusRevoked, strp(ReasonInviteeBlocked), now)
}

// --- activation, suspension, grants ----------------------------------------------------------------------

// activate gives a qualified referral its bonus if its bonus organization has a free slot, else it waits.
// The bonus is computed from the paying organization's current subscription price.
func activate(ctx context.Context, tx pgx.Tx, r *Referral, c Config, now time.Time) error {
	if r.BonusOrgID == nil {
		return setStatus(ctx, tx, r, StatusEnded, strp(ReasonOrgDeleted), "", "ended_at = $5", now)
	}
	// serialize slot counting per bonus organization
	if _, err := tx.Exec(ctx, "SELECT 1 FROM organization WHERE id = $1 FOR UPDATE", *r.BonusOrgID); err != nil {
		return err
	}
	// a confirmed paying friend from now on (active or waiting): it counts in the contest period of this
	// moment, with the bonus organization's country as of now (docs/REFERRAL_CONTESTS.md, "What counts")
	if _, err := tx.Exec(ctx, `UPDATE referral SET confirmed_at = COALESCE(confirmed_at, $2),
		confirmed_country = COALESCE(confirmed_country, (SELECT expected_country FROM organization WHERE id = $3)) WHERE id = $1`, r.ID, now, *r.BonusOrgID); err != nil {
		return err
	}
	var active int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM referral WHERE bonus_org_id = $1 AND status = 'active' AND id <> $2", *r.BonusOrgID, r.ID).Scan(&active); err != nil {
		return err
	}
	if active >= c.MaxReferrals {
		if r.Status == StatusWaiting {
			return nil
		}
		if err := setStatus(ctx, tx, r, StatusWaiting, nil, "waiting", ""); err != nil {
			return err
		}
		return record(ctx, tx, r, "referral.waiting", systemActor, nil)
	}
	q, live, err := payingQuote(ctx, tx, r)
	if err != nil {
		return err
	}
	deltas := map[string]int{}
	if live {
		monthly, err := countedMonthly(ctx, tx, *r.PayingOrgID, q)
		if err != nil {
			return err
		}
		deltas = c.Deltas(q.Currency, monthly)
		if _, err := tx.Exec(ctx, "UPDATE referral SET currency = $2, counted_minor = $3 WHERE id = $1", r.ID, q.Currency, monthly); err != nil {
			return err
		}
	}
	if err := setStatus(ctx, tx, r, StatusActive, nil, "active", "activated_at = COALESCE(activated_at, $5), suspended_at = NULL", now); err != nil {
		return err
	}
	return applyDeltas(ctx, tx, r, c, deltas, "referral.activated")
}

// applyDeltas makes the referral's grants equal deltas (active), ending features that came to 0, records
// the change under action, and re-syncs the organization-wide grants that depend on it (milestones,
// per-referral steps, the step bonus).
func applyDeltas(ctx context.Context, tx pgx.Tx, r *Referral, c Config, deltas map[string]int, action string) error {
	if r.BonusOrgID == nil {
		return nil
	}
	before := map[string]int{}
	rows, err := tx.Query(ctx, "SELECT feature, delta FROM entitlement_grant WHERE source_kind = 'referral' AND source_id = $1 AND status = 'active'", r.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var f string
		var d int
		if err := rows.Scan(&f, &d); err != nil {
			rows.Close()
			return err
		}
		before[f] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, f := range RateFeatures {
		d := deltas[f]
		if d > 0 {
			id, err := uuid.NewV4()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO entitlement_grant (id, org_id, feature, delta, source_kind, source_id, status)
				VALUES ($1, $2, $3, $4, 'referral', $5, 'active')
				ON CONFLICT (source_id, feature) WHERE source_kind = 'referral'
				DO UPDATE SET delta = EXCLUDED.delta, org_id = EXCLUDED.org_id, status = 'active', updated_at = now()`,
				id, *r.BonusOrgID, f, d, r.ID); err != nil {
				return fmt.Errorf("failed to grant the bonus: %w", err)
			}
		} else if _, err := tx.Exec(ctx, "UPDATE entitlement_grant SET status = 'ended', updated_at = now() WHERE source_kind = 'referral' AND source_id = $1 AND feature = $2 AND status <> 'ended'", r.ID, f); err != nil {
			return err
		}
	}
	if action != "referral.recomputed" || !equalDeltas(before, deltas) {
		if err := record(ctx, tx, r, action, systemActor, map[string]any{"before": before, "after": deltas}); err != nil {
			return err
		}
	}
	return syncOrgBonus(ctx, tx, *r.BonusOrgID, c)
}

func equalDeltas(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// suspend takes a referral's bonus away: status suspended (grants suspended, may resume) or revoked /
// ended (grants revoked / ended). A freed slot goes to the oldest waiting referral.
func suspend(ctx context.Context, tx pgx.Tx, r *Referral, c Config, status string, reason *string, now time.Time) error {
	wasActive := r.Status == StatusActive
	grant := map[string]string{StatusSuspended: "suspended", StatusRevoked: "revoked", StatusEnded: "ended"}[status]
	if grant == "" {
		return fmt.Errorf("can't take a bonus away to status %q", status)
	}
	if _, err := tx.Exec(ctx, "UPDATE entitlement_grant SET status = $2, updated_at = now() WHERE source_kind = 'referral' AND source_id = $1 AND status <> 'ended'", r.ID, grant); err != nil {
		return err
	}
	extra := "ended_at = $5"
	if status == StatusSuspended {
		extra = "suspended_at = $5"
	}
	notice := map[string]string{StatusSuspended: "suspended", StatusRevoked: "revoked", StatusEnded: "ended"}[status]
	if err := setStatus(ctx, tx, r, status, reason, notice, extra, now); err != nil {
		return err
	}
	changes := map[string]any{}
	if reason != nil {
		changes["reason"] = *reason
	}
	if err := record(ctx, tx, r, "referral."+status, systemActor, changes); err != nil {
		return err
	}
	if status == StatusRevoked {
		if err := contestOnRevokedTx(ctx, tx, r, now); err != nil {
			return err
		}
	}
	if r.BonusOrgID == nil || !wasActive {
		return nil
	}
	if err := syncOrgBonus(ctx, tx, *r.BonusOrgID, c); err != nil {
		return err
	}
	return fillSlots(ctx, tx, *r.BonusOrgID, c, now)
}

// fillSlots activates waiting referrals of an organization, oldest qualified first, while slots are free.
func fillSlots(ctx context.Context, tx pgx.Tx, org uuid.UUID, c Config, now time.Time) error {
	rows, err := tx.Query(ctx, "SELECT id FROM referral WHERE bonus_org_id = $1 AND status = 'waiting' ORDER BY qualified_at, created_at FOR UPDATE", org)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		r, err := loadReferral(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if err := activate(ctx, tx, r, c, now); err != nil {
			return err
		}
		if r.Status == StatusWaiting {
			return nil // no more slots
		}
	}
	return nil
}

// syncOrgBonus re-syncs the organization-wide grants that follow the count of active referrals (and, for
// the step bonus, the sum of their rate-based grants): milestones, per-referral steps and the step bonus.
// Every path that changes either — activation, recompute, suspension, revocation, refund — ends here.
func syncOrgBonus(ctx context.Context, tx pgx.Tx, org uuid.UUID, c Config) error {
	var active int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM referral WHERE bonus_org_id = $1 AND status = 'active'", org).Scan(&active); err != nil {
		return err
	}
	if err := syncMilestones(ctx, tx, org, c, active); err != nil {
		return err
	}
	steps := map[string]int{}
	for _, f := range RateFeatures {
		if n := c.StepUnits(f, active); n > 0 {
			steps[f] = n
		}
	}
	if err := syncOrgDeltas(ctx, tx, org, "referral_step", steps, active); err != nil {
		return err
	}
	boost := map[string]int{}
	if pct := c.StepBonus.BoostPercent(active); pct > 0 {
		rows, err := tx.Query(ctx, "SELECT feature, SUM(delta) FROM entitlement_grant WHERE org_id = $1 AND source_kind = 'referral' AND status = 'active' GROUP BY feature", org)
		if err != nil {
			return err
		}
		for rows.Next() {
			var f string
			var sum int64
			if err := rows.Scan(&f, &sum); err != nil {
				rows.Close()
				return err
			}
			if n := sum * int64(pct) / 100; n > 0 {
				boost[f] = int(n)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if err := syncOrgDeltas(ctx, tx, org, "referral_boost", boost, active); err != nil {
		return err
	}
	return syncContestGrants(ctx, tx, org, c, time.Now())
}

// syncOrgDeltas makes an organization's grants of kind (one row per feature) equal deltas: rows of features
// not in deltas end. Changes are audited as referral.step_changed / referral.step_bonus_changed.
func syncOrgDeltas(ctx context.Context, tx pgx.Tx, org uuid.UUID, kind string, deltas map[string]int, active int) error {
	before := map[string]int{}
	rows, err := tx.Query(ctx, "SELECT feature, delta FROM entitlement_grant WHERE org_id = $1 AND source_kind = $2 AND status = 'active'", org, kind)
	if err != nil {
		return err
	}
	for rows.Next() {
		var f string
		var d int
		if err := rows.Scan(&f, &d); err != nil {
			rows.Close()
			return err
		}
		before[f] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if equalDeltas(before, deltas) {
		return nil
	}
	for _, f := range RateFeatures {
		if d := deltas[f]; d > 0 {
			id, err := uuid.NewV4()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO entitlement_grant (id, org_id, feature, delta, source_kind, status)
				VALUES ($1, $2, $3, $4, $5, 'active')
				ON CONFLICT (org_id, feature, source_kind) WHERE source_kind IN ('referral_step', 'referral_boost')
				DO UPDATE SET delta = EXCLUDED.delta, status = 'active', updated_at = now()`, id, org, f, d, kind); err != nil {
				return fmt.Errorf("failed to grant the bonus: %w", err)
			}
		} else if before[f] > 0 {
			if _, err := tx.Exec(ctx, "UPDATE entitlement_grant SET status = 'ended', updated_at = now() WHERE org_id = $1 AND feature = $2 AND source_kind = $3 AND status = 'active'", org, f, kind); err != nil {
				return err
			}
		}
	}
	action := map[string]string{"referral_step": "referral.step_changed", "referral_boost": "referral.step_bonus_changed"}[kind]
	return audit.Record(ctx, tx, audit.Entry{Action: action, OrgID: &org, ObjectType: "entitlement_grant", ObjectID: kind, Actor: systemActor,
		Changes: audit.Fields(map[string]any{"before": before, "after": deltas, "activeReferrals": active})})
}

// syncMilestones grants (or ends) the milestone flags of an organization by its active referral count.
func syncMilestones(ctx context.Context, tx pgx.Tx, org uuid.UUID, c Config, active int) error {
	for _, f := range MilestoneFeatures {
		at := c.Milestones[f]
		if at > 0 && active >= at {
			id, err := uuid.NewV4()
			if err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `INSERT INTO entitlement_grant (id, org_id, feature, flag, source_kind, status)
				VALUES ($1, $2, $3, true, 'referral_milestone', 'active')
				ON CONFLICT (org_id, feature) WHERE source_kind = 'referral_milestone'
				DO UPDATE SET status = 'active', updated_at = now() WHERE entitlement_grant.status <> 'active'`, id, org, f)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				if err := audit.Record(ctx, tx, audit.Entry{Action: "referral.milestone_granted", OrgID: &org, ObjectType: "entitlement_grant", ObjectID: f, Actor: systemActor,
					Changes: audit.Fields(map[string]any{"feature": f, "activeReferrals": active})}); err != nil {
					return err
				}
			}
			continue
		}
		tag, err := tx.Exec(ctx, "UPDATE entitlement_grant SET status = 'ended', updated_at = now() WHERE org_id = $1 AND feature = $2 AND source_kind = 'referral_milestone' AND status = 'active'", org, f)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			if err := audit.Record(ctx, tx, audit.Entry{Action: "referral.milestone_ended", OrgID: &org, ObjectType: "entitlement_grant", ObjectID: f, Actor: systemActor,
				Changes: audit.Fields(map[string]any{"feature": f, "activeReferrals": active})}); err != nil {
				return err
			}
		}
	}
	return nil
}

// --- the periodic job ----------------------------------------------------------------------------------

// RunDue does the time-driven steps: holds that ended (→ active, waiting or not eligible), waiting
// referrals with a free slot, paused referrals past the resume window (→ ended), expired invitations, and
// emails queued for referrers. Billing's renewal loop calls it (the server; see docs/REFERRALS.md, "Where
// it runs"). Each referral is handled in its own transaction. Returns how many changed.
func RunDue(ctx context.Context, now time.Time) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	s := GetSettings(ctx)
	n := 0
	step := func(pick string, args []any, act func(tx pgx.Tx, r *Referral, c Config) error) error {
		done := []uuid.UUID{}
		for {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			tx, err := conn.Begin(ctx)
			if err != nil {
				return err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, pick+" AND NOT (id = ANY($1)) LIMIT 1 FOR UPDATE SKIP LOCKED", append([]any{done}, args...)...).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				_ = tx.Rollback(ctx)
				return nil
			}
			if err != nil {
				_ = tx.Rollback(ctx)
				return err
			}
			done = append(done, id)
			err = func() error {
				c, err := loadConfig(ctx, tx)
				if err != nil {
					return err
				}
				r, err := loadReferral(ctx, tx, id, true)
				if err != nil {
					return err
				}
				return act(tx, r, c)
			}()
			if err != nil {
				_ = tx.Rollback(ctx)
				slog.Warn("referral job failed", "referral", id, "error", err)
				continue
			}
			if err := tx.Commit(ctx); err != nil {
				slog.Warn("referral job commit failed", "referral", id, "error", err)
				continue
			}
			n++
		}
	}
	defer conn.Release()

	// 1. holds that ended (a referral waiting for review stays on hold)
	if s.Enabled {
		if err := step("SELECT id FROM referral WHERE status = 'on_hold' AND hold_until <= $2 AND reason IS DISTINCT FROM 'review'", []any{now},
			func(tx pgx.Tx, r *Referral, c Config) error { return releaseHold(ctx, tx, r, c, now) }); err != nil {
			return n, err
		}
		// 2. waiting referrals (a slot may have freed, or the cap was raised)
		if err := step("SELECT id FROM referral WHERE status = 'waiting'", nil,
			func(tx pgx.Tx, r *Referral, c Config) error { return activate(ctx, tx, r, c, now) }); err != nil {
			return n, err
		}
	}
	// 3. paused past the resume window
	if err := step("SELECT id FROM referral WHERE status = 'suspended' AND suspended_at <= $2", []any{now.Add(-s.ResumeWindow)},
		func(tx pgx.Tx, r *Referral, c Config) error { return suspend(ctx, tx, r, c, StatusEnded, nil, now) }); err != nil {
		return n, err
	}
	// 4. invitations that expired
	if _, err := conn.Exec(ctx, `UPDATE referral r SET status = 'expired', ended_at = $1, updated_at = now()
		WHERE r.status = 'invited' AND NOT EXISTS (SELECT 1 FROM sealed_context sc WHERE sc.token = r.token AND sc.valid_until > $1 AND sc.used_count < sc.max_uses)`, now); err != nil {
		return n, err
	}
	// 5. expired superadmin grants (resolution already ignores them; this keeps the list honest)
	if _, err := conn.Exec(ctx, "UPDATE entitlement_grant SET status = 'ended', updated_at = now() WHERE status = 'active' AND valid_until IS NOT NULL AND valid_until <= $1", now); err != nil {
		return n, err
	}
	// 6. contests: close ended periods, re-sync prizes, notices (docs/REFERRAL_CONTESTS.md, "Jobs")
	runContests(ctx, now)
	FlushNotices(ctx)
	return n, nil
}

// releaseHold ends a hold: the paying organization must still have a live subscription and the
// qualifying payment must still stand.
func releaseHold(ctx context.Context, tx pgx.Tx, r *Referral, c Config, now time.Time) error {
	_, live, err := payingQuote(ctx, tx, r)
	if err != nil {
		return err
	}
	var paid bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM payment WHERE id = (SELECT first_payment_id FROM referral WHERE id = $1) AND status = 'succeeded')", r.ID).Scan(&paid); err != nil {
		return err
	}
	if !live || !paid {
		reason := ReasonStoppedPaying
		if !paid {
			reason = ReasonRefunded
		}
		if err := setStatus(ctx, tx, r, StatusNotEligible, &reason, "not_eligible", "ended_at = $5", now); err != nil {
			return err
		}
		return record(ctx, tx, r, "referral.not_eligible", systemActor, map[string]any{"reason": reason})
	}
	return activate(ctx, tx, r, c, now)
}

// --- superadmin ------------------------------------------------------------------------------------------

// Approve clears the review flag of a held referral; if its hold already ended it is released now.
func Approve(ctx context.Context, id uuid.UUID, now time.Time) (*Referral, error) {
	err := withTx(ctx, func(tx pgx.Tx) error {
		r, err := loadReferral(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if r.Status != StatusOnHold || r.Reason == nil || *r.Reason != ReasonReview {
			return fmt.Errorf("%w: only a referral waiting for review can be approved", service.ErrConflict)
		}
		if err := setStatus(ctx, tx, r, StatusOnHold, nil, "", ""); err != nil {
			return err
		}
		if err := record(ctx, tx, r, "referral.approved", nil, nil); err != nil {
			return err
		}
		if r.HoldUntil != nil && !r.HoldUntil.After(now) {
			c, err := loadConfig(ctx, tx)
			if err != nil {
				return err
			}
			return releaseHold(ctx, tx, r, c, now)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	FlushNotices(ctx)
	return Get(ctx, id)
}

// Revoke removes a referral and its bonus for good (a superadmin's decision).
func Revoke(ctx context.Context, id uuid.UUID, now time.Time) (*Referral, error) {
	err := withTx(ctx, func(tx pgx.Tx) error {
		r, err := loadReferral(ctx, tx, id, true)
		if err != nil {
			return err
		}
		switch r.Status {
		case StatusRevoked, StatusEnded, StatusExpired, StatusCanceled:
			return fmt.Errorf("%w: the referral is already %s", service.ErrConflict, r.Status)
		}
		c, err := loadConfig(ctx, tx)
		if err != nil {
			return err
		}
		if r.Status == StatusInvited {
			if _, err := tx.Exec(ctx, "DELETE FROM sealed_context WHERE token = (SELECT token FROM referral WHERE id = $1)", r.ID); err != nil {
				return err
			}
		}
		return suspend(ctx, tx, r, c, StatusRevoked, strp(ReasonSuperadmin), now)
	})
	if err != nil {
		return nil, err
	}
	FlushNotices(ctx)
	return Get(ctx, id)
}

// ReleaseHoldNow ends a referral's hold now (a development aid for the fake payment provider, so QA
// needn't wait 30 days) and runs the job.
func ReleaseHoldNow(ctx context.Context, id uuid.UUID, now time.Time) (*Referral, error) {
	err := withTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "UPDATE referral SET hold_until = $2, updated_at = now() WHERE id = $1 AND status = 'on_hold'", id, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: the referral is not on hold", service.ErrConflict)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, err := RunDue(ctx, now); err != nil {
		return nil, err
	}
	return Get(ctx, id)
}

func withTx(ctx context.Context, f func(tx pgx.Tx) error) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// OnInviteeBlocked is OnInviteeBlockedTx in its own transaction (customer.SetStatus has none).
func OnInviteeBlocked(ctx context.Context, invitee uuid.UUID, now time.Time) error {
	if err := withTx(ctx, func(tx pgx.Tx) error { return OnInviteeBlockedTx(ctx, tx, invitee, now) }); err != nil {
		return err
	}
	FlushNotices(ctx)
	return nil
}
