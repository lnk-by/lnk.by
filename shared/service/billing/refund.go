package billing

// Refunds (docs/BILLING.md, "Refunds"): a superadmin returns all or part of a succeeded payment, and may
// end the organization's subscription at the same time. Callers gate it to superadmins.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/orgchange"
	"github.com/lnk.by/shared/service/referral"
)

// MaxRefundReason bounds the reason text (characters); MaxRefundKey bounds a client's idempotency key.
const (
	MaxRefundReason = 1000
	MaxRefundKey    = 64
)

// refundable reports whether a payment of this kind and status can be refunded (what is left of it).
func refundable(kind, status string) bool {
	return status == "succeeded" && (kind == KindInitial || kind == KindRenewal || kind == KindProration)
}

// RefundInput is a superadmin's refund of (part of) a payment.
type RefundInput struct {
	PaymentID   uuid.UUID
	AmountMinor *int64 // nil: everything still refundable
	Reason      string // required
	Cancel      bool   // also end the organization's subscription now
	// Key makes the request idempotent: the same key for the same payment returns the first refund
	// instead of refunding again (a double click, a retried request). Empty: no protection.
	Key string
	By  uuid.UUID
}

// RefundResult is the refund row, the refunded payment with its new totals, and the organization's
// subscription afterwards. Replayed: the key matched an earlier refund; nothing new happened.
type RefundResult struct {
	Refund       AdminPayment       `json:"refund"`
	Payment      AdminPayment       `json:"payment"`
	Subscription *AdminSubscription `json:"subscription"`
	Canceled     bool               `json:"canceled"`
	Replayed     bool               `json:"replayed"`
}

// ErrRefundFailed: the provider refused the refund (the refund row is kept as failed).
var ErrRefundFailed = errors.New("refund failed")

// Refund returns money of a succeeded first payment, renewal or upgrade through the provider it was paid
// with. The refund is a payment row of kind refund with a negative amount, linked by refund_of. With
// Cancel the organization's subscription ends now (as when its last renewal fails: status canceled, the
// organization back on the Free plan). The refunded payment is locked while the amount is checked, so
// concurrent refunds can't exceed it.
func Refund(ctx context.Context, in RefundInput) (RefundResult, error) {
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return RefundResult{}, fmt.Errorf("%w: a reason is required", service.ErrValidation)
	}
	if utf8.RuneCountInString(reason) > MaxRefundReason {
		return RefundResult{}, fmt.Errorf("%w: the reason is limited to %d characters", service.ErrValidation, MaxRefundReason)
	}
	key := strings.TrimSpace(in.Key)
	if len(key) > MaxRefundKey {
		return RefundResult{}, fmt.Errorf("%w: the idempotency key is limited to %d characters", service.ErrValidation, MaxRefundKey)
	}
	if key == "" {
		key = uuid.Must(uuid.NewV4()).String()
	}
	idemKey := "refund:" + in.PaymentID.String() + ":" + key
	var by *uuid.UUID
	if in.By != uuid.Nil {
		by = &in.By
	}

	var (
		orig     *Payment
		origRef  string
		refundID uuid.UUID
		amount   int64
		replayed bool
	)
	defer func() {
		if orig != nil { // the refund's referral bonus and a cancelled subscription change the limits
			orgchange.Changed(orig.OrgID)
		}
	}()
	err := withTx(ctx, func(tx pgx.Tx) error {
		var err error
		orig, err = scanPayment(tx.QueryRow(ctx, "SELECT "+paymentCols+" FROM payment WHERE id = $1 FOR UPDATE", in.PaymentID))
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: payment %v", service.ErrNotFound, in.PaymentID)
		}
		if err != nil {
			return err
		}
		// a repeated request: answer with the first refund
		err = tx.QueryRow(ctx, "SELECT id FROM payment WHERE idempotency_key = $1", idemKey).Scan(&refundID)
		if err == nil {
			replayed = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("failed to look up the refund: %w", err)
		}
		if !refundable(orig.Kind, orig.Status) {
			if orig.Status != "succeeded" {
				return fmt.Errorf("%w: only a succeeded payment can be refunded (this one is %s)", service.ErrValidation, orig.Status)
			}
			return fmt.Errorf("%w: a %s can't be refunded", service.ErrValidation, orig.Kind)
		}
		var held int64
		if err := tx.QueryRow(ctx, "SELECT COALESCE(-sum(amount_minor), 0) FROM payment WHERE refund_of = $1 AND status IN ('succeeded', 'pending')",
			orig.ID).Scan(&held); err != nil {
			return fmt.Errorf("failed to sum the refunds: %w", err)
		}
		left := orig.AmountMinor - held
		if left <= 0 {
			return fmt.Errorf("%w: this payment is already fully refunded", service.ErrValidation)
		}
		amount = left
		if in.AmountMinor != nil {
			amount = *in.AmountMinor
		}
		if amount <= 0 {
			return fmt.Errorf("%w: the refund amount must be positive", service.ErrValidation)
		}
		if amount > left {
			return fmt.Errorf("%w: at most %s can be refunded", service.ErrValidation, payment.Money{AmountMinor: left, Currency: orig.Currency}.Format())
		}
		if in.Cancel {
			sub, err := loadSubscription(ctx, tx, orig.OrgID, false)
			if err != nil {
				return err
			}
			if !sub.Live() {
				return fmt.Errorf("%w: the organization has no subscription to cancel", service.ErrValidation)
			}
		}
		if err := tx.QueryRow(ctx, "SELECT COALESCE(provider_ref, '') FROM payment WHERE id = $1", orig.ID).Scan(&origRef); err != nil {
			return err
		}
		refundID, err = uuid.NewV4()
		if err != nil {
			return err
		}
		raw, err := json.Marshal(orig.Quote)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO payment (id, org_id, subscription, kind, amount_minor, currency, quote, status, provider,
				idempotency_key, created_by, refund_of, reason)
			VALUES ($1, $2, $3, 'refund', $4, $5, $6, 'pending', $7, $8, $9, $10, $11)`,
			refundID, orig.OrgID, orig.Subscription, -amount, orig.Currency, raw, orig.Provider, idemKey, by, orig.ID, reason); err != nil {
			return fmt.Errorf("failed to record the refund: %w", err)
		}
		return nil
	})
	if err != nil {
		return RefundResult{}, err
	}
	if replayed {
		res, err := refundResult(ctx, refundID, in.PaymentID)
		res.Replayed = true
		return res, err
	}

	defer referral.FlushNotices(ctx)
	// the money moves outside the transaction; the pending row holds the amount meanwhile
	ref, perr := refundThrough(ctx, orig, payment.RefundRequest{
		PaymentID: orig.ID, RefundID: refundID, OrgID: orig.OrgID, PaymentRef: origRef, Reason: reason,
		Amount: payment.Money{AmountMinor: amount, Currency: orig.Currency}, IdempotencyKey: idemKey,
	})

	canceled := false
	err = withTx(ctx, func(tx pgx.Tx) error {
		entry := audit.Entry{
			Action: "billing.payment_refunded", OrgID: &orig.OrgID, ObjectType: "payment", ObjectID: orig.ID.String(),
			Changes: audit.Fields(map[string]any{
				"refund": refundID.String(), "amountMinor": amount, "currency": orig.Currency,
				"amount": payment.Money{AmountMinor: amount, Currency: orig.Currency}.Decimal(), "reason": reason, "cancel": in.Cancel,
			}),
		}
		if perr != nil {
			if err := finishPayment(ctx, tx, refundID, "failed", "", perr.Error()); err != nil {
				return err
			}
			entry.Result = audit.ResultFailure
			entry.Changes["error"] = audit.Change{After: perr.Error()}
			return audit.Record(ctx, tx, entry)
		}
		if err := finishPayment(ctx, tx, refundID, "succeeded", ref, ""); err != nil {
			return err
		}
		// the Referral bonus follows what is left of the payment (docs/REFERRALS.md, "Refunds")
		if err := referral.OnRefundedTx(ctx, tx, orig.OrgID, orig.ID, time.Now()); err != nil {
			return err
		}
		if in.Cancel {
			sub, err := loadSubscription(ctx, tx, orig.OrgID, true)
			if err != nil {
				return err
			}
			if sub.Live() {
				if err := end(ctx, tx, sub, FreePlan); err != nil {
					return err
				}
				canceled = true
			}
		}
		entry.Changes["canceled"] = audit.Change{After: canceled}
		return audit.Record(ctx, tx, entry)
	})
	if err != nil {
		return RefundResult{}, err
	}
	if perr != nil {
		return RefundResult{}, fmt.Errorf("%w: %s", ErrRefundFailed, perr.Error())
	}
	if canceled {
		syncProviderSchedule(ctx, orig.OrgID) // ended now: a provider with its own schedule cancels too
	}
	res, err := refundResult(ctx, refundID, orig.ID)
	res.Canceled = canceled
	return res, err
}

// refundFailed applies a provider's late report that an accepted refund failed (payment.RefundFailed): the
// refund row becomes failed with the provider's message, so the payment is refundable again by that
// amount, the Referral bonus follows what is left of the payment again, and it is audited as
// billing.refund_failed. A subscription ended with the refund ("refund and cancel") stays ended: a
// superadmin decides whether to restore it. Idempotent: a refund that is not succeeded is left alone.
func refundFailed(ctx context.Context, tx pgx.Tx, p *Payment, ev payment.Event, now time.Time) error {
	if p.Kind != KindRefund {
		return fmt.Errorf("%w: payment %v is not a refund", service.ErrValidation, p.ID)
	}
	if p.Status != "succeeded" {
		return nil
	}
	msg := ev.Message
	if msg == "" {
		msg = "the payment provider reported that this refund failed"
	}
	if err := finishPayment(ctx, tx, p.ID, "failed", ev.PaymentRef, msg); err != nil {
		return err
	}
	var of *uuid.UUID
	if err := tx.QueryRow(ctx, "SELECT refund_of FROM payment WHERE id = $1", p.ID).Scan(&of); err != nil {
		return fmt.Errorf("failed to read the refunded payment: %w", err)
	}
	if of != nil {
		if err := referral.OnRefundedTx(ctx, tx, p.OrgID, *of, now); err != nil {
			return err
		}
	}
	slog.Warn("billing: a refund failed at the payment provider", "refund", p.ID, "org", p.OrgID, "message", msg)
	return audit.Record(ctx, tx, audit.Entry{
		Action: "billing.refund_failed", OrgID: &p.OrgID, ObjectType: "payment", ObjectID: p.ID.String(),
		Actor: &audit.Actor{Kind: audit.ActorSystem, System: "billing"}, Result: audit.ResultFailure,
		Changes: audit.Fields(map[string]any{"amountMinor": -p.AmountMinor, "currency": p.Currency, "message": msg}),
	})
}

// refundThrough asks the provider the payment was made with to refund.
func refundThrough(ctx context.Context, orig *Payment, req payment.RefundRequest) (string, error) {
	prov, err := providerFor(orig.Provider)
	if err != nil {
		return "", err
	}
	return prov.Refund(ctx, req)
}

func refundResult(ctx context.Context, refundID, paymentID uuid.UUID) (RefundResult, error) {
	var res RefundResult
	var err error
	if res.Refund, err = AdminGetPayment(ctx, refundID); err != nil {
		return res, err
	}
	if res.Payment, err = AdminGetPayment(ctx, paymentID); err != nil {
		return res, err
	}
	res.Subscription, err = AdminGetSubscription(ctx, res.Payment.Org.ID)
	return res, err
}

// OrgPayment is a payment in an organization's own history: refunds name the payment they refund, and
// a refunded payment says how much of it was returned.
type OrgPayment struct {
	Payment
	RefundOf      *uuid.UUID `json:"refundOf"`
	RefundedMinor int64      `json:"refundedMinor"`
}

// ListOrgPayments is ListPayments with the refund links and totals.
func ListOrgPayments(ctx context.Context, orgID uuid.UUID) ([]OrgPayment, error) {
	list, err := ListPayments(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make([]OrgPayment, len(list))
	byID := make(map[uuid.UUID]int, len(list))
	for i, p := range list {
		out[i] = OrgPayment{Payment: p}
		byID[p.ID] = i
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	err = func() error {
		rows, err := conn.Query(ctx, "SELECT id, refund_of, amount_minor, status FROM payment WHERE org_id = $1 AND refund_of IS NOT NULL", orgID)
		if err != nil {
			return fmt.Errorf("failed to list refunds: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, of uuid.UUID
			var amount int64
			var status string
			if err := rows.Scan(&id, &of, &amount, &status); err != nil {
				return err
			}
			if i, ok := byID[id]; ok {
				out[i].RefundOf = &of
			}
			if i, ok := byID[of]; ok && status == "succeeded" {
				out[i].RefundedMinor -= amount
			}
		}
		return rows.Err()
	}()
	return out, err
}
