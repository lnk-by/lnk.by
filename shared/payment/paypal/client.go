package paypal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lnk.by/shared/payment"
)

// maxResponse bounds what we read from PayPal.
const maxResponse = 1 << 20

// accessToken returns a cached OAuth2 client-credentials token, fetching a new one shortly before the
// old one expires. https://developer.paypal.com/api/rest/authentication/
func (p *Provider) accessToken(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.token != "" && time.Now().Before(p.tokenExp) {
		return p.token, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.APIBase+"/v1/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(p.cfg.ClientID, p.cfg.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := p.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("paypal: token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return "", fmt.Errorf("paypal: token request failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// never echo the body: it may describe the credentials
		return "", fmt.Errorf("paypal: token request refused (HTTP %d); check PAYPAL_CLIENT_ID / PAYPAL_CLIENT_SECRET / PAYPAL_ENVIRONMENT", resp.StatusCode)
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &t); err != nil || t.AccessToken == "" {
		return "", errors.New("paypal: token response without access_token")
	}
	ttl := time.Duration(t.ExpiresIn) * time.Second
	if ttl > 2*time.Minute {
		ttl -= time.Minute // renew a little early
	}
	p.token, p.tokenExp = t.AccessToken, time.Now().Add(ttl)
	return p.token, nil
}

func (p *Provider) dropToken(tok string) {
	p.mu.Lock()
	if p.token == tok {
		p.token = ""
	}
	p.mu.Unlock()
}

// do calls a PayPal REST endpoint with a JSON body (nil for none) and decodes a 2xx answer into out.
// requestID, when not empty, is sent as PayPal-Request-Id: PayPal answers a repeated request with the
// same id with the first result instead of acting twice.
// https://developer.paypal.com/api/rest/reference/idempotency/
// A 401 (expired token) is retried once with a new token; the same request id keeps that safe.
func (p *Provider) do(ctx context.Context, method, path, requestID string, body, out any) error {
	var payload []byte
	if b, ok := body.(rawBody); ok {
		payload = b
	} else if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	for attempt := 0; ; attempt++ {
		tok, err := p.accessToken(ctx)
		if err != nil {
			return err
		}
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, p.cfg.APIBase+path, rd)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		// the full resource (payment_source, captures) rather than the minimal one
		req.Header.Set("Prefer", "return=representation")
		if requestID != "" {
			req.Header.Set("PayPal-Request-Id", requestID)
		}
		resp, err := p.cfg.HTTPClient.Do(req)
		if err != nil {
			return err
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			p.dropToken(tok)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			ae := &apiError{HTTPStatus: resp.StatusCode}
			_ = json.Unmarshal(raw, ae)
			return ae
		}
		if out == nil || len(raw) == 0 {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("paypal: unexpected response: %w", err)
		}
		return nil
	}
}

// rawBody is a request body sent exactly as given (do doesn't re-encode it).
type rawBody []byte

// apiError is PayPal's error body. https://developer.paypal.com/api/rest/responses/
type apiError struct {
	HTTPStatus int    `json:"-"`
	Name       string `json:"name"`
	Message    string `json:"message"`
	DebugID    string `json:"debug_id"`
	Details    []struct {
		Issue       string `json:"issue"`
		Description string `json:"description"`
	} `json:"details"`
}

func (e *apiError) Error() string {
	s := fmt.Sprintf("PayPal HTTP %d", e.HTTPStatus)
	if e.Name != "" {
		s += " " + e.Name
	}
	if i := e.issue(); i != "" {
		s += " (" + i + ")"
	}
	if e.DebugID != "" {
		s += " debug_id=" + e.DebugID
	}
	return s
}

func (e *apiError) issue() string {
	if len(e.Details) > 0 {
		return e.Details[0].Issue
	}
	return ""
}

func (e *apiError) has(issue string) bool {
	for _, d := range e.Details {
		if d.Issue == issue {
			return true
		}
	}
	return false
}

// business reports a refusal of this payment (declined, cancelled agreement, invalid amount) as
// opposed to an outage or our own bug (auth, 5xx): HTTP 422 UNPROCESSABLE_ENTITY, or 400 with an issue.
func (e *apiError) business() bool {
	return e.HTTPStatus == http.StatusUnprocessableEntity || (e.HTTPStatus == http.StatusBadRequest && e.issue() != "")
}

// declineMessages are safe, short explanations of PayPal issues seen when charging a saved account.
// Issue names: https://developer.paypal.com/docs/api/orders/v2/#errors
var declineMessages = map[string]string{
	"INSTRUMENT_DECLINED":              "PayPal declined the payment method",
	"PAYER_ACTION_REQUIRED":            "PayPal needs the customer to approve the payment again",
	"PAYER_CANNOT_PAY":                 "the PayPal account cannot pay",
	"TRANSACTION_REFUSED":              "PayPal refused the payment",
	"AGREEMENT_ALREADY_CANCELLED":      "the customer cancelled the saved PayPal agreement",
	"PAYEE_ACCOUNT_RESTRICTED":         "the merchant PayPal account is restricted",
	"CURRENCY_NOT_SUPPORTED_FOR_PAYEE": "the merchant PayPal account does not accept this currency",
	"DUPLICATE_INVOICE_ID":             "PayPal already has a payment for this invoice",
	"CAPTURE_FULLY_REFUNDED":           "the payment is already fully refunded",
	"REFUND_AMOUNT_EXCEEDED":           "the refund is larger than what is left of the payment",
	"REFUND_TIME_LIMIT_EXCEEDED":       "the payment is too old to refund through PayPal",
}

// safeMessage is shown to admins: the issue code and a short explanation, never PayPal's free text.
func (e *apiError) safeMessage() string {
	i := e.issue()
	if m, ok := declineMessages[i]; ok {
		return m + " (" + i + ")"
	}
	if i != "" {
		return "PayPal refused the payment (" + i + ")"
	}
	return fmt.Sprintf("PayPal refused the payment (HTTP %d)", e.HTTPStatus)
}

// --- request and response shapes (orders v2 / payments v2 schemas) ---

type amount struct {
	CurrencyCode string `json:"currency_code"`
	Value        string `json:"value"`
}

type purchaseUnit struct {
	Amount      amount `json:"amount"`
	CustomID    string `json:"custom_id,omitempty"`
	InvoiceID   string `json:"invoice_id,omitempty"`
	Description string `json:"description,omitempty"`
}

type orderRequest struct {
	Intent        string         `json:"intent"`
	PurchaseUnits []purchaseUnit `json:"purchase_units"`
	PaymentSource *paymentSource `json:"payment_source,omitempty"`
}

type paymentSource struct {
	PayPal *paypalSource `json:"paypal,omitempty"`
}

type paypalSource struct {
	VaultID           string             `json:"vault_id,omitempty"`
	Attributes        *paypalAttributes  `json:"attributes,omitempty"`
	ExperienceContext *experienceContext `json:"experience_context,omitempty"`
	StoredCredential  *storedCredential  `json:"stored_credential,omitempty"`
}

type paypalAttributes struct {
	Vault *vaultInstruction `json:"vault,omitempty"`
}

type vaultInstruction struct {
	StoreInVault string `json:"store_in_vault,omitempty"`
	UsageType    string `json:"usage_type,omitempty"`
	CustomerType string `json:"customer_type,omitempty"`
	UsagePattern string `json:"usage_pattern,omitempty"`
	Description  string `json:"description,omitempty"`
}

type experienceContext struct {
	BrandName               string `json:"brand_name,omitempty"`
	UserAction              string `json:"user_action,omitempty"`
	ShippingPreference      string `json:"shipping_preference,omitempty"`
	PaymentMethodPreference string `json:"payment_method_preference,omitempty"`
	ReturnURL               string `json:"return_url,omitempty"`
	CancelURL               string `json:"cancel_url,omitempty"`
}

type storedCredential struct {
	PaymentInitiator string `json:"payment_initiator"`
	Usage            string `json:"usage,omitempty"`
	UsagePattern     string `json:"usage_pattern,omitempty"`
}

type link struct {
	Href string `json:"href"`
	Rel  string `json:"rel"`
}

type capture struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	CustomID      string `json:"custom_id"`
	StatusDetails struct {
		Reason string `json:"reason"`
	} `json:"status_details"`
	SupplementaryData struct {
		RelatedIDs struct {
			OrderID string `json:"order_id"`
		} `json:"related_ids"`
	} `json:"supplementary_data"`
}

// failureMessage is a safe reason for a capture that did not succeed.
func (c *capture) failureMessage() string {
	if captureStatus(c.Status) != payment.StatusFailed {
		return ""
	}
	if c.StatusDetails.Reason != "" {
		return fmt.Sprintf("PayPal %s the payment (%s)", strings.ToLower(c.Status), c.StatusDetails.Reason)
	}
	return fmt.Sprintf("PayPal %s the payment", strings.ToLower(c.Status))
}

type order struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	Links         []link `json:"links"`
	PaymentSource struct {
		PayPal struct {
			Attributes struct {
				Vault struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				} `json:"vault"`
			} `json:"attributes"`
		} `json:"paypal"`
	} `json:"payment_source"`
	PurchaseUnits []struct {
		CustomID string `json:"custom_id"`
		Payments struct {
			Captures []capture `json:"captures"`
		} `json:"payments"`
	} `json:"purchase_units"`
}

func (o *order) link(rel string) string {
	for _, l := range o.Links {
		if l.Rel == rel {
			return l.Href
		}
	}
	return ""
}

// capture is the order's (single) capture, nil before one exists.
func (o *order) capture() *capture {
	for i := range o.PurchaseUnits {
		if cs := o.PurchaseUnits[i].Payments.Captures; len(cs) > 0 {
			return &cs[len(cs)-1]
		}
	}
	return nil
}

func (o *order) customID() string {
	if len(o.PurchaseUnits) > 0 {
		return o.PurchaseUnits[0].CustomID
	}
	return ""
}

// vaultID is the saved PayPal account, when PayPal vaulted it (status VAULTED).
// https://developer.paypal.com/docs/checkout/save-payment-methods/during-purchase/orders-api/paypal/
func (o *order) vaultID() string {
	v := o.PaymentSource.PayPal.Attributes.Vault
	if v.Status != "" && v.Status != "VAULTED" {
		// TODO(sandbox): check whether APPROVED (vaulting still in progress) can come with an id that later works
		return ""
	}
	return v.ID
}

type refundRequest struct {
	Amount   amount `json:"amount"`
	CustomID string `json:"custom_id,omitempty"`
}

type refund struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	CustomID string `json:"custom_id"`
}
