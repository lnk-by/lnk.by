package payment

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
)

// FakeName is the development provider's id.
const FakeName = "fake"

func init() { Register(FakeName, func() (Provider, error) { return Fake{}, nil }) }

// Fake is the development provider: no network, no real money.
//   - StartCheckout sends the customer to lnk.by's own page /billing/fake/checkout/:paymentId with
//     Pay and Decline buttons; that page reports the result directly (no webhook).
//   - Charge succeeds unless a superadmin switched "decline renewals" on for the organization
//     (table billing_fake_decline), to test retries and the fall back to Free.
//   - Refund succeeds (no money moves) unless the test switch FakeFailRefunds is on.
//
// It refuses to start when BILLING_LIVE=true (see FromEnv).
type Fake struct{}

func (Fake) Name() string { return FakeName }
func (Fake) Test() bool   { return true }

// FakeCheckoutPath is the web app's page for a fake checkout of payment id.
func FakeCheckoutPath(paymentID uuid.UUID) string {
	return "/billing/fake/checkout/" + paymentID.String()
}

func (Fake) StartCheckout(_ context.Context, req CheckoutRequest) (Checkout, error) {
	return Checkout{URL: FakeCheckoutPath(req.PaymentID), ProviderRef: "fake_" + req.PaymentID.String()}, nil
}

func (Fake) Charge(ctx context.Context, req ChargeRequest) (Result, error) {
	if req.IdempotencyKey == "" {
		return Result{}, fmt.Errorf("charge: idempotency key is required")
	}
	decline, err := FakeDeclines(ctx, req.OrgID)
	if err != nil {
		return Result{}, err
	}
	ref := "fake_" + req.PaymentID.String()
	if decline {
		return Result{Status: StatusFailed, ProviderRef: ref, Message: "card declined (test: decline renewals is on)"}, nil
	}
	return Result{Status: StatusSucceeded, ProviderRef: ref}, nil
}

// FakeFailRefunds is a test switch: while on, the fake provider's Refund fails.
var FakeFailRefunds atomic.Bool

// Refund succeeds (no money moves) unless FakeFailRefunds is on.
func (Fake) Refund(_ context.Context, req RefundRequest) (string, error) {
	if req.IdempotencyKey == "" {
		return "", fmt.Errorf("refund: idempotency key is required")
	}
	if req.Amount.AmountMinor <= 0 {
		return "", fmt.Errorf("refund: the amount must be positive")
	}
	if FakeFailRefunds.Load() {
		return "", fmt.Errorf("refund declined (test: refunds fail)")
	}
	return "fake_re_" + req.RefundID.String(), nil
}

func (Fake) ParseWebhook(*http.Request) (Event, error) { return Event{}, ErrNoWebhooks }

// FakeDeclines reports whether the fake provider declines charges for an organization.
func FakeDeclines(ctx context.Context, orgID uuid.UUID) (bool, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var on bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM billing_fake_decline WHERE org_id = $1)", orgID).Scan(&on); err != nil {
		return false, fmt.Errorf("failed to read the fake decline switch: %w", err)
	}
	return on, nil
}

// SetFakeDeclines switches "decline renewals" for an organization (superadmin, development only).
func SetFakeDeclines(ctx context.Context, orgID uuid.UUID, on bool) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	if on {
		_, err = conn.Exec(ctx, "INSERT INTO billing_fake_decline (org_id) VALUES ($1) ON CONFLICT DO NOTHING", orgID)
	} else {
		_, err = conn.Exec(ctx, "DELETE FROM billing_fake_decline WHERE org_id = $1", orgID)
	}
	if err != nil {
		return fmt.Errorf("failed to set the fake decline switch: %w", err)
	}
	return nil
}
