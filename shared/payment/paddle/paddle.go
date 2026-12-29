// Package paddle is the Paddle Billing payment provider (https://developer.paddle.com), registered as
// "paddle". Paddle is a merchant of record: it sells to the customer, collects VAT / sales tax and pays
// lnk.by out. See docs/BILLING.md, "Paddle", for the mapping and the setup steps.
//
// The mapping in short — lnk.by's renewal loop stays the source of truth for price and schedule:
//
//   - Checkout: a transaction with one non-catalog recurring item (our quote's amount and period) and our
//     payment id in custom_data, opened by Paddle.js on lnk.by's default-payment-link page
//     (/billing/paddle/checkout?_ptxn=…). Paying it creates a Paddle subscription, which only serves as
//     the saved payment method: its id is our subscription's provider_ref.
//   - Renewals and upgrades: a one-time charge on that Paddle subscription, billed immediately
//     (POST /subscriptions/{id}/charge), with our payment id in the item's custom_data. Charge returns
//     pending; transaction.completed / transaction.payment_failed settle our payment.
//   - Paddle's own renewal is kept out of the way: after every start, renewal and end, billing calls
//     SyncSchedule, which moves the Paddle subscription's next_billed_at past our renewal date plus the
//     retry window (or cancels it when ours ended).
//   - Refunds: a refund adjustment (POST /adjustments) of the payment's transaction.
//   - Webhooks: Paddle-Signature (HMAC-SHA256 of "ts:body") verified, stale timestamps rejected.
//
// Configuration (env, never logged): PADDLE_API_KEY, PADDLE_WEBHOOK_SECRET, PADDLE_CLIENT_TOKEN,
// PADDLE_ENVIRONMENT=sandbox|production (sandbox → Test() is true), optional PADDLE_TAX_MODE,
// PADDLE_TAX_CATEGORY and PADDLE_API_BASE (tests).
package paddle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/lnk.by/shared/payment"
)

// Name is the provider's id.
const Name = "paddle"

// API bases (https://developer.paddle.com/api-reference/about/paddle-api).
const (
	sandboxAPI    = "https://sandbox-api.paddle.com"
	productionAPI = "https://api.paddle.com"
)

// CheckoutPath is the web app's default-payment-link page: it loads Paddle.js, which opens the checkout
// of the transaction in its _ptxn query parameter.
const CheckoutPath = "/billing/paddle/checkout"

// ScheduleGrace is how far past our renewal date the Paddle subscription's own next billing is moved: more
// than the renewal retry window (billing.RetryDays: 1, 3, 7 days), so Paddle never bills by itself while
// lnk.by is still retrying.
const ScheduleGrace = 21 * 24 * time.Hour

// WebhookTolerance is the accepted age of a webhook's signature timestamp. Paddle's SDKs default to five
// seconds (https://developer.paddle.com/webhooks/signature-verification); a few minutes allows for clock
// skew while still rejecting replays of old calls.
const WebhookTolerance = 5 * time.Minute

func init() { payment.Register(Name, FromEnv) }

// Paddle is the provider.
type Paddle struct {
	apiKey        string
	webhookSecret string
	clientToken   string
	sandbox       bool
	base          string
	taxMode       string
	taxCategory   string
	http          *http.Client
	now           func() time.Time
}

// Config builds a provider without the environment (tests).
type Config struct {
	APIKey, WebhookSecret, ClientToken string
	Sandbox                            bool
	APIBase                            string // default: Paddle's sandbox or production API
	TaxMode                            string // account_setting (default) | external | internal
	TaxCategory                        string // default standard
	HTTPClient                         *http.Client
	Now                                func() time.Time
}

// New builds a provider from cfg.
func New(cfg Config) (*Paddle, error) {
	if cfg.APIKey == "" || cfg.WebhookSecret == "" || cfg.ClientToken == "" {
		return nil, errors.New("PADDLE_API_KEY, PADDLE_WEBHOOK_SECRET and PADDLE_CLIENT_TOKEN are all required")
	}
	p := &Paddle{
		apiKey: cfg.APIKey, webhookSecret: cfg.WebhookSecret, clientToken: cfg.ClientToken, sandbox: cfg.Sandbox,
		base: strings.TrimRight(cfg.APIBase, "/"), taxMode: cfg.TaxMode, taxCategory: cfg.TaxCategory,
		http: cfg.HTTPClient, now: cfg.Now,
	}
	if p.base == "" {
		p.base = productionAPI
		if p.sandbox {
			p.base = sandboxAPI
		}
	}
	switch p.taxMode {
	case "":
		p.taxMode = "account_setting"
	case "account_setting", "external", "internal":
	default:
		return nil, fmt.Errorf("PADDLE_TAX_MODE must be account_setting, external or internal")
	}
	if p.taxCategory == "" {
		p.taxCategory = "standard"
	}
	if p.http == nil {
		p.http = &http.Client{Timeout: 20 * time.Second}
	}
	if p.now == nil {
		p.now = time.Now
	}
	return p, nil
}

// FromEnv is the registered factory: payment.ErrNotConfigured when no PADDLE_* credential is set, an error
// when the configuration is incomplete or inconsistent (a sandbox key with PADDLE_ENVIRONMENT=production).
func FromEnv() (payment.Provider, error) {
	key := strings.TrimSpace(os.Getenv("PADDLE_API_KEY"))
	secret := strings.TrimSpace(os.Getenv("PADDLE_WEBHOOK_SECRET"))
	token := strings.TrimSpace(os.Getenv("PADDLE_CLIENT_TOKEN"))
	if key == "" && secret == "" && token == "" {
		return nil, payment.ErrNotConfigured
	}
	var sandbox bool
	switch env := strings.ToLower(strings.TrimSpace(os.Getenv("PADDLE_ENVIRONMENT"))); env {
	case "sandbox":
		sandbox = true
	case "production", "live":
	default:
		return nil, fmt.Errorf("PADDLE_ENVIRONMENT must be sandbox or production (got %q)", env)
	}
	// Paddle's key formats (https://developer.paddle.com/api-reference/about/api-keys): sandbox API keys
	// start pdl_sdbx_, live ones pdl_live_; client-side tokens test_ / live_. Older keys have no prefix.
	if (sandbox && strings.HasPrefix(key, "pdl_live_")) || (!sandbox && strings.HasPrefix(key, "pdl_sdbx_")) {
		return nil, errors.New("PADDLE_API_KEY does not belong to PADDLE_ENVIRONMENT")
	}
	if (sandbox && strings.HasPrefix(token, "live_")) || (!sandbox && strings.HasPrefix(token, "test_")) {
		return nil, errors.New("PADDLE_CLIENT_TOKEN does not belong to PADDLE_ENVIRONMENT")
	}
	return New(Config{
		APIKey: key, WebhookSecret: secret, ClientToken: token, Sandbox: sandbox,
		APIBase:     strings.TrimSpace(os.Getenv("PADDLE_API_BASE")),
		TaxMode:     strings.TrimSpace(os.Getenv("PADDLE_TAX_MODE")),
		TaxCategory: strings.TrimSpace(os.Getenv("PADDLE_TAX_CATEGORY")),
	})
}

func (p *Paddle) Name() string { return Name }

// Test: the sandbox moves no real money.
func (p *Paddle) Test() bool { return p.sandbox }

// ClientConfig is what the checkout page needs for Paddle.js: the client-side token (public by design)
// and the environment.
func (p *Paddle) ClientConfig() map[string]string {
	env := "production"
	if p.sandbox {
		env = "sandbox"
	}
	return map[string]string{"token": p.clientToken, "environment": env}
}

// --- the API ---

// apiError is Paddle's error shape (https://developer.paddle.com/api-reference/about/errors).
type apiError struct {
	Status int
	Type   string `json:"type"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

func (e *apiError) Error() string {
	return fmt.Sprintf("paddle: %d %s: %s", e.Status, e.Code, e.Detail)
}

// call sends a JSON request and decodes the response's data into out (may be nil).
func (p *Paddle) call(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Paddle-Version", "1")
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("paddle: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close() //nolint:errcheck
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("paddle: reading the response: %w", err)
	}
	if resp.StatusCode >= 300 {
		var env struct {
			Error apiError `json:"error"`
		}
		_ = json.Unmarshal(raw, &env)
		env.Error.Status = resp.StatusCode
		if env.Error.Code == "" {
			env.Error.Code = http.StatusText(resp.StatusCode)
		}
		return &env.Error
	}
	if out == nil {
		return nil
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("paddle: decoding the response: %w", err)
	}
	return json.Unmarshal(env.Data, out)
}

// Custom data keys: our ids travel with every Paddle object we create, so webhooks find our payment.
const (
	keyPayment = "lnk_payment_id"
	keyOrg     = "lnk_org_id"
	keyKind    = "lnk_kind" // checkout | charge
	kindCheck  = "checkout"
	kindCharge = "charge"
)

type money struct {
	Amount       string `json:"amount"` // lowest denomination, as a string
	CurrencyCode string `json:"currency_code"`
}

type billingCycle struct {
	Interval  string `json:"interval"`
	Frequency int    `json:"frequency"`
}

type product struct {
	Name        string `json:"name"`
	TaxCategory string `json:"tax_category"`
}

// price is a non-catalog price with a non-catalog product
// (https://developer.paddle.com/build/transactions/bill-create-custom-items-prices-products).
type price struct {
	Description  string            `json:"description"`
	Name         string            `json:"name,omitempty"`
	BillingCycle *billingCycle     `json:"billing_cycle,omitempty"`
	TaxMode      string            `json:"tax_mode"`
	UnitPrice    money             `json:"unit_price"`
	Product      product           `json:"product"`
	CustomData   map[string]string `json:"custom_data,omitempty"`
}

type item struct {
	Quantity int   `json:"quantity"`
	Price    price `json:"price"`
}

func (p *Paddle) price(desc string, amount payment.Money, cycle *billingCycle, custom map[string]string) price {
	name := desc
	if len(name) > 50 {
		name = name[:50]
	}
	if len(desc) < 2 {
		desc = "lnk.by " + desc
	}
	return price{
		Description: desc, Name: name, BillingCycle: cycle, TaxMode: p.taxMode,
		UnitPrice:  money{Amount: fmt.Sprint(amount.AmountMinor), CurrencyCode: amount.Currency},
		Product:    product{Name: "lnk.by " + desc, TaxCategory: p.taxCategory},
		CustomData: custom,
	}
}

// StartCheckout creates a transaction for the first payment, with one non-catalog recurring item, and
// returns its payment link on lnk.by's checkout page.
// https://developer.paddle.com/api-reference/transactions/create-transaction
func (p *Paddle) StartCheckout(ctx context.Context, req payment.CheckoutRequest) (payment.Checkout, error) {
	if req.AppBaseURL == "" {
		return payment.Checkout{}, errors.New("paddle: the web app's address is unknown (AppBaseURL)")
	}
	interval := "month"
	if req.Period == "year" {
		interval = "year"
	}
	custom := map[string]string{keyPayment: req.PaymentID.String(), keyOrg: req.OrgID.String(), keyKind: kindCheck}
	body := map[string]any{
		"items":           []item{{Quantity: 1, Price: p.price(req.Description, req.Amount, &billingCycle{Interval: interval, Frequency: 1}, custom)}},
		"currency_code":   req.Amount.Currency,
		"collection_mode": "automatic",
		"custom_data":     custom,
		// Paddle appends ?_ptxn=<transaction id>; the page must be the default payment link's domain.
		"checkout": map[string]string{"url": strings.TrimRight(req.AppBaseURL, "/") + CheckoutPath},
	}
	var txn struct {
		ID       string `json:"id"`
		Checkout *struct {
			URL string `json:"url"`
		} `json:"checkout"`
	}
	if err := p.call(ctx, http.MethodPost, "/transactions", body, &txn); err != nil {
		return payment.Checkout{}, err
	}
	if txn.Checkout == nil || txn.Checkout.URL == "" {
		return payment.Checkout{}, errors.New("paddle: no checkout URL returned; set the default payment link (Paddle > Checkout > Checkout settings)")
	}
	return payment.Checkout{URL: txn.Checkout.URL, ProviderRef: txn.ID}, nil
}

// Charge bills a one-time charge to the Paddle subscription saved at checkout (req.ProviderRef), now. The
// result arrives as transaction.completed / transaction.payment_failed, so it returns pending; a decline
// Paddle reports at once (subscription_payment_declined) is a failed result.
// https://developer.paddle.com/api-reference/subscriptions/create-one-time-charge
//
// TODO(sandbox): confirm that with on_payment_failure=prevent_change a declined immediate charge answers
// 400 subscription_payment_declined, and whether it leaves the Paddle subscription past_due (then later
// charges and SyncSchedule are refused until it is settled).
func (p *Paddle) Charge(ctx context.Context, req payment.ChargeRequest) (payment.Result, error) {
	if req.IdempotencyKey == "" {
		return payment.Result{}, errors.New("charge: idempotency key is required")
	}
	if !strings.HasPrefix(req.ProviderRef, "sub_") {
		return payment.Result{}, fmt.Errorf("paddle: %q is not a Paddle subscription id", req.ProviderRef)
	}
	custom := map[string]string{keyPayment: req.PaymentID.String(), keyOrg: req.OrgID.String(), keyKind: kindCharge}
	body := map[string]any{
		"effective_from":     "immediately",
		"items":              []item{{Quantity: 1, Price: p.price(req.Description, req.Amount, nil, custom)}},
		"on_payment_failure": "prevent_change",
	}
	err := p.call(ctx, http.MethodPost, "/subscriptions/"+req.ProviderRef+"/charge", body, nil)
	var ae *apiError
	if errors.As(err, &ae) && ae.Code == "subscription_payment_declined" {
		return payment.Result{Status: payment.StatusFailed, Message: "payment declined: " + ae.Detail}, nil
	}
	if err != nil {
		return payment.Result{}, err
	}
	return payment.Result{Status: payment.StatusPending}, nil
}

// SyncSchedule keeps the Paddle subscription from billing on its own: its next billing moves to our next
// renewal plus ScheduleGrace (without billing anything now), or it is canceled when ours ended.
// https://developer.paddle.com/api-reference/subscriptions/update-subscription
// https://developer.paddle.com/api-reference/subscriptions/cancel-subscription
//
// TODO(sandbox): confirm that next_billed_at accepts a date more than one billing cycle ahead (a monthly
// Paddle subscription after an upgrade to annual), and the error code of canceling a canceled subscription.
func (p *Paddle) SyncSchedule(ctx context.Context, ref string, next *time.Time) error {
	if !strings.HasPrefix(ref, "sub_") {
		return nil
	}
	if next == nil {
		err := p.call(ctx, http.MethodPost, "/subscriptions/"+ref+"/cancel", map[string]string{"effective_from": "immediately"}, nil)
		var ae *apiError
		if errors.As(err, &ae) && ae.Status < 500 && strings.Contains(ae.Code, "cancel") {
			return nil // already canceled
		}
		return err
	}
	return p.call(ctx, http.MethodPatch, "/subscriptions/"+ref, map[string]string{
		"next_billed_at":         next.Add(ScheduleGrace).UTC().Format(time.RFC3339),
		"proration_billing_mode": "do_not_bill",
	}, nil)
}

// refundTag marks our refund id in an adjustment's reason: adjustments carry no custom_data, and it makes a
// retried Refund find the adjustment it already created (Paddle has no idempotency keys).
func refundTag(id string) string { return "[lnk.by refund " + id + "]" }

type adjustment struct {
	ID            string `json:"id"`
	Action        string `json:"action"`
	Status        string `json:"status"`
	Reason        string `json:"reason"`
	TransactionID string `json:"transaction_id"`
}

// Refund creates a refund adjustment of the payment's transaction (req.PaymentRef, txn_…): full when the
// amount covers the item's subtotal, else partial. Paddle reviews refunds (pending_approval); a rejection
// arrives as adjustment.updated and becomes payment.RefundFailed.
// https://developer.paddle.com/api-reference/adjustments/create-adjustment
//
// TODO(sandbox): confirm the partial amount's tax treatment with PADDLE_TAX_MODE=account_setting (sent as
// tax_mode internal unless PADDLE_TAX_MODE=external) and the transaction_id filter of GET /adjustments.
func (p *Paddle) Refund(ctx context.Context, req payment.RefundRequest) (string, error) {
	if req.IdempotencyKey == "" {
		return "", errors.New("refund: idempotency key is required")
	}
	if req.Amount.AmountMinor <= 0 {
		return "", errors.New("refund: the amount must be positive")
	}
	if !strings.HasPrefix(req.PaymentRef, "txn_") {
		return "", fmt.Errorf("paddle: payment %v has no Paddle transaction to refund", req.PaymentID)
	}
	tag := refundTag(req.RefundID.String())
	var existing []adjustment
	if err := p.call(ctx, http.MethodGet, "/adjustments?transaction_id="+req.PaymentRef+"&action=refund", nil, &existing); err != nil {
		return "", err
	}
	for _, a := range existing {
		if strings.Contains(a.Reason, tag) && a.Status != "rejected" {
			return a.ID, nil
		}
	}
	var txn struct {
		Details struct {
			LineItems []struct {
				ID     string `json:"id"`
				Totals struct {
					Subtotal string `json:"subtotal"`
				} `json:"totals"`
			} `json:"line_items"`
		} `json:"details"`
	}
	if err := p.call(ctx, http.MethodGet, "/transactions/"+req.PaymentRef, nil, &txn); err != nil {
		return "", err
	}
	if len(txn.Details.LineItems) == 0 {
		return "", fmt.Errorf("paddle: transaction %s has no line items", req.PaymentRef)
	}
	li := txn.Details.LineItems[0]
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "refund"
	}
	body := map[string]any{"action": "refund", "transaction_id": req.PaymentRef, "reason": reason + " " + tag}
	if fmt.Sprint(req.Amount.AmountMinor) == li.Totals.Subtotal && len(txn.Details.LineItems) == 1 {
		body["type"] = "full"
	} else {
		mode := "internal"
		if p.taxMode == "external" {
			mode = "external"
		}
		body["type"] = "partial"
		body["tax_mode"] = mode
		body["items"] = []map[string]string{{"item_id": li.ID, "type": "partial", "amount": fmt.Sprint(req.Amount.AmountMinor)}}
	}
	var adj adjustment
	if err := p.call(ctx, http.MethodPost, "/adjustments", body, &adj); err != nil {
		return "", err
	}
	return adj.ID, nil
}
