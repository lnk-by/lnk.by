package payment

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/gofrs/uuid"
)

// Provider takes money. One provider is active at a time (PAYMENT_PROVIDER); a subscription
// remembers the provider it was created with.
//
// The interface also fits a provider with no card page, such as a manual (bank-transfer) invoice:
// its StartCheckout returns a Checkout without a URL (Message says what happens next), its Charge
// returns StatusPending, and the outcome arrives later as an Event (for an invoice: a superadmin
// marking it paid).
type Provider interface {
	// Name is the stable id stored with subscriptions and payments ("fake", later e.g. "paddle").
	Name() string
	// Test reports a provider that moves no real money; the UI shows a "Test payments" badge.
	Test() bool
	// StartCheckout returns a URL on the provider's page where the customer enters card details
	// and pays the first amount. The result arrives by webhook (an Event).
	StartCheckout(ctx context.Context, req CheckoutRequest) (Checkout, error)
	// Charge charges a saved payment method: renewals and proration. IdempotencyKey is required.
	Charge(ctx context.Context, req ChargeRequest) (Result, error)
	// Refund returns amount (positive, at most what is left of the payment) of a succeeded payment to the
	// customer. paymentRef is the provider's reference of that payment (our payment.provider_ref; may be
	// empty for a provider that keys refunds by our payment id). IdempotencyKey is required: a retry with
	// the same key must not refund twice. Returns the provider's reference of the refund.
	Refund(ctx context.Context, req RefundRequest) (string, error)
	// ParseWebhook verifies the provider's signature and translates the call into an Event.
	ParseWebhook(r *http.Request) (Event, error)
}

// CheckoutRequest is the first payment of a subscription.
type CheckoutRequest struct {
	PaymentID    uuid.UUID // our payment id; comes back in the Event
	OrgID        uuid.UUID
	Amount       Money
	Description  string // e.g. "Pro, monthly"
	Email        string // the customer's email, for the provider's receipt
	Country      string // ISO-3166 alpha-2 when known
	SuccessURL   string
	CancelURL    string
	PricesIncTax bool // the price list already includes VAT (currency_setting.prices_include_tax, later)
}

// Checkout is where the customer goes to pay. URL is empty for a provider without a payment page
// (Message then tells the customer what happens next).
type Checkout struct {
	URL         string `json:"url,omitempty"`
	ProviderRef string `json:"providerRef,omitempty"`
	Message     string `json:"message,omitempty"`
}

// ChargeRequest charges the payment method saved at checkout.
type ChargeRequest struct {
	PaymentID      uuid.UUID
	OrgID          uuid.UUID
	ProviderRef    string // the subscription's provider_ref (customer / payment method)
	Amount         Money
	Description    string
	IdempotencyKey string // required: a retry with the same key must not charge twice
}

// RefundRequest refunds (part of) a succeeded payment.
type RefundRequest struct {
	PaymentID      uuid.UUID // our id of the payment refunded
	RefundID       uuid.UUID // our id of the refund (a payment row of kind refund)
	OrgID          uuid.UUID
	PaymentRef     string // the provider's reference of the payment refunded
	Amount         Money  // positive
	Reason         string
	IdempotencyKey string // required
}

// Status of a charge.
type Status string

const (
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusPending   Status = "pending" // the outcome arrives later as an Event
)

// Result is the immediate outcome of a Charge.
type Result struct {
	Status      Status
	ProviderRef string // the provider's payment id
	Message     string // failure reason, safe to show
}

// EventType names what a provider reports.
type EventType string

const (
	CheckoutSucceeded EventType = "checkout.succeeded"
	CheckoutFailed    EventType = "checkout.failed"
	PaymentSucceeded  EventType = "payment.succeeded"
	PaymentFailed     EventType = "payment.failed"
	RefundSucceeded   EventType = "refund.succeeded"
)

// Event is a provider's report about one of our payments.
type Event struct {
	Type        EventType
	PaymentID   uuid.UUID // ours
	ProviderRef string    // for checkout.succeeded: the saved customer / payment method, used by Charge later
	Message     string
}

// ErrNoWebhooks is returned by ParseWebhook of a provider that reports results directly.
var ErrNoWebhooks = errors.New("this payment provider has no webhooks")

// Factory builds a provider from the environment.
type Factory func() (Provider, error)

var (
	mu        sync.RWMutex
	factories = map[string]Factory{}
)

// Register makes a provider selectable by PAYMENT_PROVIDER=name. Real providers register from init.
func Register(name string, f Factory) {
	mu.Lock()
	defer mu.Unlock()
	factories[strings.ToLower(name)] = f
}

// Live reports BILLING_LIVE=true: a production deployment, where test providers refuse to start.
func Live() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("BILLING_LIVE"))) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}

// FromEnv builds the provider named by PAYMENT_PROVIDER (empty = fake). It fails when the name is
// unknown, or when a test provider is selected on a live deployment (BILLING_LIVE=true), so a missing
// real provider in production is a startup error rather than free plans.
func FromEnv() (Provider, error) {
	name := strings.ToLower(strings.TrimSpace(os.Getenv("PAYMENT_PROVIDER")))
	if name == "" {
		name = FakeName
	}
	mu.RLock()
	f, ok := factories[name]
	known := make([]string, 0, len(factories))
	for k := range factories {
		known = append(known, k)
	}
	mu.RUnlock()
	if !ok {
		sort.Strings(known)
		return nil, fmt.Errorf("unknown PAYMENT_PROVIDER %q (known: %s)", name, strings.Join(known, ", "))
	}
	p, err := f()
	if err != nil {
		return nil, fmt.Errorf("payment provider %q: %w", name, err)
	}
	if p.Test() && Live() {
		return nil, fmt.Errorf("payment provider %q moves no real money and refuses to start when BILLING_LIVE=true; set PAYMENT_PROVIDER to a real provider", name)
	}
	return p, nil
}
