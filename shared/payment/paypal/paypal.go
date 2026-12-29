// Package paypal is the PayPal payment provider: REST Orders v2 with the PayPal Vault.
//
// lnk.by owns subscriptions, prices, renewal dates and proration; this provider only takes money:
//
//   - StartCheckout creates an order (intent CAPTURE) whose PayPal payment source asks PayPal to save the
//     payer's account in the Vault on success (store_in_vault ON_SUCCESS, usage_type MERCHANT), and
//     returns PayPal's approval page as the checkout URL.
//   - After the payer approves, PayPal sends CHECKOUT.ORDER.APPROVED; ParseWebhook captures the order
//     there and reports checkout.succeeded with the saved vault id (used by later Charges).
//   - Charge creates an order paid with the saved vault id as a merchant-initiated payment; PayPal
//     captures it at once (no payer present).
//   - Refund refunds a capture.
//
// Docs: https://developer.paypal.com/docs/checkout/save-payment-methods/during-purchase/orders-api/paypal/
// and https://developer.paypal.com/docs/api/orders/v2/. Setup: docs/payments/PAYPAL.md.
package paypal

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lnk.by/shared/payment"
)

// Name is the provider id (PAYMENT_PROVIDER=paypal; stored with subscriptions and payments).
const Name = "paypal"

const (
	sandboxBase = "https://api-m.sandbox.paypal.com"
	liveBase    = "https://api-m.paypal.com"
)

// ErrNotConfigured is returned by the factory when the PAYPAL_* environment is missing.
var ErrNotConfigured = errors.New("paypal: not configured")

// ErrIgnored is returned by ParseWebhook for a correctly signed notification that carries no billing
// result (a pending capture, an event type we don't use, a refund made outside lnk.by). The HTTP
// handler should answer 2xx to it, or PayPal keeps redelivering the notification.
var ErrIgnored = errors.New("paypal: event ignored")

func init() { payment.Register(Name, func() (payment.Provider, error) { return FromEnv() }) }

// Config is what the provider needs. FromEnv reads it from PAYPAL_* variables.
type Config struct {
	ClientID     string
	ClientSecret string
	WebhookID    string
	Sandbox      bool
	APIBase      string // defaults to the sandbox or live API host
	BrandName    string // shown on PayPal's pages instead of the merchant account's name
	HTTPClient   *http.Client
}

// FromEnv builds the provider from PAYPAL_CLIENT_ID, PAYPAL_CLIENT_SECRET, PAYPAL_WEBHOOK_ID,
// PAYPAL_ENVIRONMENT (sandbox | live; default sandbox), optional PAYPAL_API_BASE and PAYPAL_BRAND_NAME.
// Without the client id, secret or webhook id it returns ErrNotConfigured.
func FromEnv() (*Provider, error) {
	cfg := Config{
		ClientID:     strings.TrimSpace(os.Getenv("PAYPAL_CLIENT_ID")),
		ClientSecret: strings.TrimSpace(os.Getenv("PAYPAL_CLIENT_SECRET")),
		WebhookID:    strings.TrimSpace(os.Getenv("PAYPAL_WEBHOOK_ID")),
		APIBase:      strings.TrimSpace(os.Getenv("PAYPAL_API_BASE")),
		BrandName:    strings.TrimSpace(os.Getenv("PAYPAL_BRAND_NAME")),
	}
	var missing []string
	if cfg.ClientID == "" {
		missing = append(missing, "PAYPAL_CLIENT_ID")
	}
	if cfg.ClientSecret == "" {
		missing = append(missing, "PAYPAL_CLIENT_SECRET")
	}
	if cfg.WebhookID == "" {
		missing = append(missing, "PAYPAL_WEBHOOK_ID")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: set %s", ErrNotConfigured, strings.Join(missing, ", "))
	}
	switch env := strings.ToLower(strings.TrimSpace(os.Getenv("PAYPAL_ENVIRONMENT"))); env {
	case "", "sandbox":
		cfg.Sandbox = true
	case "live", "production":
		cfg.Sandbox = false
	default:
		return nil, fmt.Errorf("paypal: PAYPAL_ENVIRONMENT must be sandbox or live, not %q", env)
	}
	return New(cfg)
}

// New builds the provider from a Config.
func New(cfg Config) (*Provider, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.WebhookID == "" {
		return nil, ErrNotConfigured
	}
	if cfg.APIBase == "" {
		cfg.APIBase = liveBase
		if cfg.Sandbox {
			cfg.APIBase = sandboxBase
		}
	}
	u, err := url.Parse(cfg.APIBase)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("paypal: invalid PAYPAL_API_BASE %q", cfg.APIBase)
	}
	cfg.APIBase = strings.TrimRight(cfg.APIBase, "/")
	if cfg.BrandName == "" {
		cfg.BrandName = "lnk.by"
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Provider{cfg: cfg}, nil
}

// Provider implements payment.Provider for PayPal.
type Provider struct {
	cfg Config

	mu       sync.Mutex
	token    string
	tokenExp time.Time
}

var _ payment.Provider = (*Provider)(nil)

func (*Provider) Name() string { return Name }
func (p *Provider) Test() bool { return p.cfg.Sandbox }

// custom_id prefixes: they tell a checkout capture from a renewal/upgrade capture in webhooks, and carry
// our payment (or refund) id.
const (
	prefixCheckout = "co:"
	prefixCharge   = "ch:"
	prefixRefund   = "rf:"
)

// usagePattern describes lnk.by's billing to PayPal: prepaid, variable amounts (renewals at the current
// price, prorated upgrades) on dates lnk.by decides. Enum: orders v2 schema, vault_paypal_wallet_base.
// TODO(sandbox): confirm with PayPal that UNSCHEDULED_PREPAID (not SUBSCRIPTION_PREPAID) suits the account.
const usagePattern = "UNSCHEDULED_PREPAID"

// StartCheckout creates an order for the first payment and saves the PayPal account on success.
// https://developer.paypal.com/docs/checkout/save-payment-methods/during-purchase/orders-api/paypal/
func (p *Provider) StartCheckout(ctx context.Context, req payment.CheckoutRequest) (payment.Checkout, error) {
	amt, err := amountOf(req.Amount)
	if err != nil {
		return payment.Checkout{}, err
	}
	if req.SuccessURL == "" || req.CancelURL == "" {
		return payment.Checkout{}, errors.New("paypal: success and cancel URLs are required")
	}
	body := orderRequest{
		Intent: "CAPTURE",
		PurchaseUnits: []purchaseUnit{{
			Amount: amt, CustomID: prefixCheckout + req.PaymentID.String(), InvoiceID: req.PaymentID.String(),
			Description: truncate(req.Description, 127),
		}},
		PaymentSource: &paymentSource{PayPal: &paypalSource{
			Attributes: &paypalAttributes{Vault: &vaultInstruction{
				StoreInVault: "ON_SUCCESS", UsageType: "MERCHANT", CustomerType: "CONSUMER",
				UsagePattern: usagePattern, Description: truncate(p.cfg.BrandName+" subscription", 128),
			}},
			ExperienceContext: &experienceContext{
				BrandName: truncate(p.cfg.BrandName, 127), UserAction: "PAY_NOW", ShippingPreference: "NO_SHIPPING",
				// no eCheck: a checkout must settle now, not in days
				PaymentMethodPreference: "IMMEDIATE_PAYMENT_REQUIRED",
				ReturnURL:               req.SuccessURL, CancelURL: req.CancelURL,
			},
		}},
	}
	var o order
	// one order per payment: a retried StartCheckout for the same payment returns the same order
	if err := p.do(ctx, http.MethodPost, "/v2/checkout/orders", "checkout-"+req.PaymentID.String(), body, &o); err != nil {
		return payment.Checkout{}, fmt.Errorf("paypal: failed to create the order: %w", err)
	}
	link := o.link("payer-action")
	if link == "" {
		link = o.link("approve")
	}
	if link == "" {
		return payment.Checkout{}, fmt.Errorf("paypal: order %s has no approval link (status %s)", o.ID, o.Status)
	}
	return payment.Checkout{URL: link, ProviderRef: o.ID}, nil
}

// Charge pays with the PayPal account saved at checkout, as a merchant-initiated payment. The order is
// created and captured in one call (intent CAPTURE with a vault id needs no payer approval).
// https://developer.paypal.com/docs/checkout/save-payment-methods/purchase-later/payment-tokens-api/paypal/
func (p *Provider) Charge(ctx context.Context, req payment.ChargeRequest) (payment.Result, error) {
	if req.IdempotencyKey == "" {
		return payment.Result{}, errors.New("charge: idempotency key is required")
	}
	vaultID := parseRef(req.ProviderRef).Vault
	if vaultID == "" {
		return payment.Result{Status: payment.StatusFailed, Message: "no saved PayPal account for this subscription"}, nil
	}
	amt, err := amountOf(req.Amount)
	if err != nil {
		return payment.Result{}, err
	}
	body := orderRequest{
		Intent: "CAPTURE",
		PurchaseUnits: []purchaseUnit{{
			Amount: amt, CustomID: prefixCharge + req.PaymentID.String(), InvoiceID: req.PaymentID.String(),
			Description: truncate(req.Description, 127),
		}},
		PaymentSource: &paymentSource{PayPal: &paypalSource{
			VaultID: vaultID,
			// orders v2 schema, paypal_wallet_stored_credential
			StoredCredential: &storedCredential{PaymentInitiator: "MERCHANT", Usage: "SUBSEQUENT", UsagePattern: usagePattern},
		}},
	}
	var o order
	err = p.do(ctx, http.MethodPost, "/v2/checkout/orders", req.IdempotencyKey, body, &o)
	var ae *apiError
	if errors.As(err, &ae) && ae.business() {
		return payment.Result{Status: payment.StatusFailed, Message: ae.safeMessage()}, nil
	}
	if err != nil {
		return payment.Result{}, fmt.Errorf("paypal: charge failed: %w", err)
	}
	c := o.capture()
	if c == nil {
		// e.g. PAYER_ACTION_REQUIRED: the saved account can't be charged without the payer
		return payment.Result{Status: payment.StatusFailed, Message: fmt.Sprintf("PayPal did not capture the payment (order status %s)", o.Status)}, nil
	}
	return payment.Result{Status: captureStatus(c.Status), ProviderRef: c.ID, Message: c.failureMessage()}, nil
}

// Refund refunds (part of) a capture. PaymentRef is the payment's provider_ref: a capture id, or the
// composite ref of a checkout payment (see providerRef).
// https://developer.paypal.com/docs/api/payments/v2/#captures_refund
func (p *Provider) Refund(ctx context.Context, req payment.RefundRequest) (string, error) {
	if req.IdempotencyKey == "" {
		return "", errors.New("refund: idempotency key is required")
	}
	if req.Amount.AmountMinor <= 0 {
		return "", errors.New("refund: the amount must be positive")
	}
	captureID := parseRef(req.PaymentRef).Capture
	if captureID == "" {
		return "", errors.New("refund: the payment has no PayPal capture id")
	}
	amt, err := amountOf(req.Amount)
	if err != nil {
		return "", err
	}
	// the reason is internal (not shown to the organization), so no note_to_payer
	body := refundRequest{Amount: amt, CustomID: prefixRefund + req.RefundID.String()}
	var r refund
	err = p.do(ctx, http.MethodPost, "/v2/payments/captures/"+url.PathEscape(captureID)+"/refund", req.IdempotencyKey, body, &r)
	var ae *apiError
	if errors.As(err, &ae) && ae.business() {
		return "", fmt.Errorf("refund declined: %s", ae.safeMessage())
	}
	if err != nil {
		return "", fmt.Errorf("paypal: refund failed: %w", err)
	}
	switch r.Status {
	case "COMPLETED", "PENDING":
		// PENDING (e.g. an eCheck refund still settling) is accepted: PayPal completes or fails it later
		// TODO(sandbox): PAYMENT.REFUND.FAILED for a pending refund is not reported to billing.
		return r.ID, nil
	}
	return "", fmt.Errorf("refund declined: PayPal refund %s is %s", r.ID, r.Status)
}

// ref is what lnk.by stores as provider_ref. A checkout payment needs two PayPal ids: the vault id
// (the subscription's provider_ref, for Charge) and the capture id (the payment's provider_ref, for
// Refund), but billing stores the one Event.ProviderRef in both. So that ref is composite,
// "vault:<id>|capture:<id>" ("capture:<id>" when PayPal saved no account); Charge reads the vault part,
// Refund the capture part. A bare id (a renewal's capture, from Result.ProviderRef) is used as either.
type ref struct{ Vault, Capture string }

func (r ref) String() string {
	switch {
	case r.Vault == "":
		return "capture:" + r.Capture
	case r.Capture == "":
		return "vault:" + r.Vault
	}
	return "vault:" + r.Vault + "|capture:" + r.Capture
}

func parseRef(s string) ref {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, ":") {
		return ref{Vault: s, Capture: s}
	}
	var r ref
	for part := range strings.SplitSeq(s, "|") {
		k, v, _ := strings.Cut(part, ":")
		switch k {
		case "vault":
			r.Vault = v
		case "capture":
			r.Capture = v
		}
	}
	return r
}

func captureStatus(s string) payment.Status {
	switch s {
	case "COMPLETED", "PARTIALLY_REFUNDED", "REFUNDED":
		return payment.StatusSucceeded
	case "PENDING":
		return payment.StatusPending
	}
	return payment.StatusFailed // DECLINED, FAILED, unknown
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
