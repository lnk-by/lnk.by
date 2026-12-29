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
	"time"

	"github.com/gofrs/uuid"
)

// Provider takes money. Every provider whose configuration is present is built at startup (see
// BuildRegistry); geo rules pick the providers offered at a checkout (rules.go), and a subscription
// remembers the provider it was created with: its renewals, upgrades and refunds go through that one.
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
	// AppBaseURL is the web app's origin (e.g. https://app.lnk.by), for a provider whose checkout runs on
	// a lnk.by page (Paddle's default payment link). Empty when unknown.
	AppBaseURL string
	// WebhookURL is the absolute URL of this provider's webhook (<API base>/billing/webhook/<name>), for a
	// provider that takes the notification URL per payment. Empty when unknown.
	WebhookURL string
	// Language is the customer's UI language (a BCP-47 primary tag such as "en", "he", "ru"), for the
	// provider's page. Empty when unknown.
	Language string
	// Period is the subscription's billing period ("month" | "year"), for a provider that shows the
	// customer the recurring terms. Empty when unknown.
	Period string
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
	// RefundFailed: a refund the provider accepted (Refund returned no error) was later rejected or
	// reversed (e.g. a Paddle refund rejected on review, a PayPal refund that ended FAILED). PaymentID is
	// our refund's id (RefundRequest.RefundID). Billing marks the refund failed.
	RefundFailed EventType = "refund.failed"
)

// Event is a provider's report about one of our payments.
type Event struct {
	Type        EventType
	PaymentID   uuid.UUID // ours
	ProviderRef string    // for checkout.succeeded: the saved customer / payment method, used by Charge later
	Message     string
	// PaymentRef is the provider's reference of this payment when it differs from ProviderRef (a
	// checkout.succeeded whose ProviderRef is the saved subscription / customer, while refunds need the
	// transaction). Empty: the payment's reference is ProviderRef.
	PaymentRef string
}

// ErrNoWebhooks is returned by ParseWebhook of a provider that reports results directly.
var ErrNoWebhooks = errors.New("this payment provider has no webhooks")

// ErrIgnored is returned (possibly wrapped) by ParseWebhook for a genuine, verified call that carries
// nothing for lnk.by (an event type it does not use, or one about a payment it did not start). The webhook
// answers 200 so the provider stops retrying.
var ErrIgnored = errors.New("payment event ignored")

// ErrNotConfigured is returned (possibly wrapped) by a Factory whose configuration is absent: the provider
// is simply not offered. Any other error from a Factory means it is misconfigured (some settings present,
// some wrong or missing) and startup fails.
var ErrNotConfigured = errors.New("payment provider not configured")

// Describer is optionally implemented by a provider to name itself to customers; otherwise the
// registry uses the built-in description of its name (see InfoOf).
type Describer interface {
	DisplayName() string
	// Methods are the payment methods the provider typically offers, e.g. "Card", "PayPal".
	Methods() []string
}

// ScheduleSyncer is optionally implemented by a provider whose saved payment method lives in a
// provider-side subscription with its own billing schedule (Paddle). lnk.by's renewal loop stays the
// source of truth: after a subscription starts, renews, changes period or ends, billing calls
// SyncSchedule with the subscription's provider_ref and its next renewal date (nil = the subscription
// ended), so the provider never bills on its own. Errors are logged, not fatal.
type ScheduleSyncer interface {
	SyncSchedule(ctx context.Context, providerRef string, nextRenewal *time.Time) error
}

// ClientConfigurer is optionally implemented by a provider whose checkout page runs in the browser on a
// lnk.by page and needs public (non-secret) settings, e.g. Paddle's client-side token and environment.
type ClientConfigurer interface {
	ClientConfig() map[string]string
}

// Factory builds a provider from the environment.
type Factory func() (Provider, error)

var (
	mu        sync.RWMutex
	factories = map[string]Factory{}
)

// Register makes a provider known by name (PAYMENT_PROVIDER, the geo rules). Real providers register
// from init; a Factory returns ErrNotConfigured when its configuration is absent.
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
