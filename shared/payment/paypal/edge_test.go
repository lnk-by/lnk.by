package paypal

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/payment"
)

// Error and edge cases against a scripted stub: each "METHOD path" answers what the test sets. The
// token endpoint answers tokenStatus/tokenBody. Never the real PayPal.

type stubPayPal struct {
	mu          sync.Mutex
	tokenStatus int
	tokenBody   string
	answers     map[string]func() (int, string)
	calls       []string
}

func newStub(t *testing.T) (*stubPayPal, *Provider) {
	s := &stubPayPal{tokenStatus: http.StatusOK, tokenBody: `{"access_token":"tok","expires_in":3600}`, answers: map[string]func() (int, string){}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.URL.Path == "/v1/oauth2/token" {
			w.WriteHeader(s.tokenStatus)
			_, _ = w.Write([]byte(s.tokenBody))
			return
		}
		key := r.Method + " " + r.URL.Path
		s.calls = append(s.calls, key)
		a, ok := s.answers[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		code, body := a()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	p, err := New(Config{ClientID: "id", ClientSecret: "secret", WebhookID: "WH", Sandbox: true, APIBase: srv.URL})
	require.NoError(t, err)
	return s, p
}

func (s *stubPayPal) on(key string, code int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[key] = func() (int, string) { return code, body }
}

var verified = `{"verification_status":"SUCCESS"}`

func signedRequest(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/billing/webhook/paypal", strings.NewReader(body))
	r.Header.Set("PAYPAL-AUTH-ALGO", "SHA256withRSA")
	r.Header.Set("PAYPAL-CERT-URL", "https://stub.example/cert")
	r.Header.Set("PAYPAL-TRANSMISSION-ID", "tx")
	r.Header.Set("PAYPAL-TRANSMISSION-SIG", "sig")
	r.Header.Set("PAYPAL-TRANSMISSION-TIME", "2026-12-29T10:00:00Z")
	return r
}

func TestTokenFailures(t *testing.T) {
	ctx := context.Background()
	s, p := newStub(t)
	s.tokenStatus, s.tokenBody = http.StatusUnauthorized, `{"error":"invalid_client","error_description":"secret detail"}`
	_, err := p.accessToken(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 401")
	assert.NotContains(t, err.Error(), "secret detail", "PayPal's answer is never echoed")

	s.tokenStatus, s.tokenBody = http.StatusOK, `{"expires_in":10}`
	_, err = p.accessToken(ctx)
	assert.ErrorContains(t, err, "without access_token")
	s.tokenBody = `garbage`
	_, err = p.accessToken(ctx)
	assert.ErrorContains(t, err, "without access_token")

	// a short-lived token is not renewed early (its whole lifetime is used)
	s.tokenBody = `{"access_token":"short","expires_in":60}`
	tok, err := p.accessToken(ctx)
	require.NoError(t, err)
	assert.Equal(t, "short", tok)
	assert.WithinDuration(t, time.Now().Add(time.Minute), p.tokenExp, 5*time.Second)

	// the token endpoint unreachable
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close()
	p2, err := New(Config{ClientID: "id", ClientSecret: "secret", WebhookID: "WH", Sandbox: true, APIBase: base, HTTPClient: &http.Client{Timeout: time.Second}})
	require.NoError(t, err)
	_, err = p2.accessToken(ctx)
	assert.ErrorContains(t, err, "token request failed")
	// and so every API call fails with it
	_, err = p2.Refund(ctx, payment.RefundRequest{PaymentRef: "CAP", IdempotencyKey: "k", Amount: payment.Money{AmountMinor: 100, Currency: "USD"}})
	assert.ErrorContains(t, err, "token request failed")
}

func TestStartCheckoutErrors(t *testing.T) {
	ctx := context.Background()
	s, p := newStub(t)
	req := payment.CheckoutRequest{PaymentID: uuid.Must(uuid.NewV4()), Amount: payment.Money{AmountMinor: 1000, Currency: "USD"}}

	_, err := p.StartCheckout(ctx, req)
	assert.ErrorContains(t, err, "success and cancel URLs")
	req.SuccessURL, req.CancelURL = "https://app.example/ok", "https://app.example/no"

	s.on("POST /v2/checkout/orders", 500, `{"name":"INTERNAL_SERVER_ERROR","debug_id":"d1"}`)
	_, err = p.StartCheckout(ctx, req)
	assert.ErrorContains(t, err, "failed to create the order")
	var ae *apiError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, "PayPal HTTP 500 INTERNAL_SERVER_ERROR debug_id=d1", ae.Error())

	s.on("POST /v2/checkout/orders", 200, `{"id":"O1","status":"CREATED","links":[{"rel":"self","href":"https://x"}]}`)
	_, err = p.StartCheckout(ctx, req)
	assert.ErrorContains(t, err, "no approval link (status CREATED)")

	s.on("POST /v2/checkout/orders", 200, `{"id":"O1","status":"CREATED","links":[{"rel":"approve","href":"https://paypal.example/approve?token=O1"}]}`)
	co, err := p.StartCheckout(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, payment.Checkout{URL: "https://paypal.example/approve?token=O1", ProviderRef: "O1"}, co, "the older approve link")

	s.on("POST /v2/checkout/orders", 200, `not json`)
	_, err = p.StartCheckout(ctx, req)
	assert.ErrorContains(t, err, "unexpected response")

	req.Amount.Currency = "XXX"
	_, err = p.StartCheckout(ctx, req)
	assert.Error(t, err, "an unsupported currency is refused before calling PayPal")
}

func TestChargeErrors(t *testing.T) {
	ctx := context.Background()
	s, p := newStub(t)
	req := payment.ChargeRequest{PaymentID: uuid.Must(uuid.NewV4()), ProviderRef: "V1", IdempotencyKey: "k", Amount: payment.Money{AmountMinor: 1000, Currency: "USD"}}

	// an outage (not a business refusal) is an error to retry, not a failed payment
	s.on("POST /v2/checkout/orders", 503, ``)
	_, err := p.Charge(ctx, req)
	assert.ErrorContains(t, err, "charge failed")

	// a 400 with an issue is a business refusal; an unknown issue still gets a safe message
	s.on("POST /v2/checkout/orders", 400, `{"name":"INVALID_REQUEST","message":"free text","details":[{"issue":"SOMETHING_NEW"}]}`)
	res, err := p.Charge(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, payment.StatusFailed, res.Status)
	assert.Equal(t, "PayPal refused the payment (SOMETHING_NEW)", res.Message)

	s.on("POST /v2/checkout/orders", 422, `{}`)
	res, err = p.Charge(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "PayPal refused the payment (HTTP 422)", res.Message, "no issue: the HTTP status")

	// a declined capture with a reason
	s.on("POST /v2/checkout/orders", 201, `{"id":"O2","status":"COMPLETED","purchase_units":[{"payments":{"captures":[{"id":"C2","status":"DECLINED","status_details":{"reason":"RISK"}}]}}]}`)
	res, err = p.Charge(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, payment.Result{Status: payment.StatusFailed, ProviderRef: "C2", Message: "PayPal declined the payment (RISK)"}, res)

	req.Amount.AmountMinor = -1
	_, err = p.Charge(ctx, req)
	assert.Error(t, err, "a negative amount")
}

func TestRefundErrors(t *testing.T) {
	ctx := context.Background()
	s, p := newStub(t)
	req := payment.RefundRequest{RefundID: uuid.Must(uuid.NewV4()), PaymentRef: "CAP1", IdempotencyKey: "k", Amount: payment.Money{AmountMinor: 500, Currency: "USD"}}

	r := req
	r.Amount.AmountMinor = 0
	_, err := p.Refund(ctx, r)
	assert.ErrorContains(t, err, "must be positive")
	r = req
	r.Amount.Currency = "XXX"
	_, err = p.Refund(ctx, r)
	assert.Error(t, err)
	assert.Empty(t, s.calls)

	s.on("POST /v2/payments/captures/CAP1/refund", 500, `{"name":"INTERNAL_SERVER_ERROR"}`)
	_, err = p.Refund(ctx, req)
	assert.ErrorContains(t, err, "paypal: refund failed")

	s.on("POST /v2/payments/captures/CAP1/refund", 422, `{"details":[{"issue":"REFUND_TIME_LIMIT_EXCEEDED"}]}`)
	_, err = p.Refund(ctx, req)
	assert.EqualError(t, err, "refund declined: the payment is too old to refund through PayPal (REFUND_TIME_LIMIT_EXCEEDED)")

	s.on("POST /v2/payments/captures/CAP1/refund", 201, `{"id":"R1","status":"PENDING"}`)
	id, err := p.Refund(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "R1", id, "a pending refund is accepted")

	s.on("POST /v2/payments/captures/CAP1/refund", 201, `{"id":"R2","status":"FAILED"}`)
	_, err = p.Refund(ctx, req)
	assert.ErrorContains(t, err, "R2 is FAILED")
}

func TestWebhookTransportAndShape(t *testing.T) {
	s, p := newStub(t)

	big := `{"event_type":"X","pad":"` + strings.Repeat("a", maxWebhookBody) + `"}`
	_, err := p.ParseWebhook(signedRequest(big))
	assert.ErrorContains(t, err, "too large")

	_, err = p.ParseWebhook(signedRequest(`{"id":"WH-1"}`))
	assert.ErrorContains(t, err, "not a PayPal notification", "no event type")

	// verification itself fails (PayPal down): an error, so PayPal redelivers
	s.on("POST /v1/notifications/verify-webhook-signature", 500, ``)
	_, err = p.ParseWebhook(signedRequest(`{"id":"WH-1","event_type":"PAYMENT.CAPTURE.COMPLETED","resource":{}}`))
	assert.ErrorContains(t, err, "failed to verify")

	s.on("POST /v1/notifications/verify-webhook-signature", 200, verified)
	for body, want := range map[string]string{
		`{"id":"W","event_type":"CHECKOUT.ORDER.APPROVED","resource":{"status":"APPROVED"}}`:                                      "without an order",
		`{"id":"W","event_type":"PAYMENT.CAPTURE.COMPLETED","resource":{"status":"X"}}`:                                           "without a capture",
		`{"id":"W","event_type":"PAYMENT.CAPTURE.DENIED","resource":"nope"}`:                                                      "without a capture",
		`{"id":"W","event_type":"PAYMENT.CAPTURE.REFUNDED","resource":"nope"}`:                                                    "without a refund",
		`{"id":"W","event_type":"PAYMENT.CAPTURE.COMPLETED","resource":{"id":"C","custom_id":"co:` + checkoutPID.String() + `"}}`: "without its order id",
	} {
		_, err := p.ParseWebhook(signedRequest(body))
		assert.ErrorContains(t, err, want, body)
		assert.False(t, errors.Is(err, payment.ErrIgnored), body)
	}

	// a checkout capture whose order can't be read: an error (PayPal redelivers)
	_, err = p.ParseWebhook(signedRequest(`{"id":"W","event_type":"PAYMENT.CAPTURE.COMPLETED","resource":{"id":"C","custom_id":"co:` + checkoutPID.String() +
		`","supplementary_data":{"related_ids":{"order_id":"O9"}}}}`))
	assert.ErrorContains(t, err, "failed to read order O9")

	// a declined capture without status: still a failure message
	ev, err := p.ParseWebhook(signedRequest(`{"id":"W","event_type":"PAYMENT.CAPTURE.DECLINED","resource":{"id":"C","custom_id":"ch:` + chargePID.String() + `"}}`))
	require.NoError(t, err)
	assert.Equal(t, payment.Event{Type: payment.PaymentFailed, PaymentID: chargePID, ProviderRef: "C", Message: "PayPal declined the payment"}, ev)

	// an id that is not a uuid, or the nil uuid, is not ours
	for _, cid := range []string{"ch:nope", "ch:" + uuid.Nil.String(), "other"} {
		_, err := p.ParseWebhook(signedRequest(`{"id":"W","event_type":"PAYMENT.CAPTURE.COMPLETED","resource":{"id":"C","custom_id":"` + cid + `"}}`))
		assert.ErrorIs(t, err, payment.ErrIgnored, cid)
	}
}

func TestCaptureCheckoutEdges(t *testing.T) {
	s, p := newStub(t)
	s.on("POST /v1/notifications/verify-webhook-signature", 200, verified)
	approved := `{"id":"W","event_type":"CHECKOUT.ORDER.APPROVED","resource":{"id":"O1","purchase_units":[{"custom_id":"co:` + checkoutPID.String() + `"}]}}`

	// captured, but the answer has no capture
	s.on("POST /v2/checkout/orders/O1/capture", 201, `{"id":"O1","status":"APPROVED"}`)
	_, err := p.ParseWebhook(signedRequest(approved))
	assert.ErrorContains(t, err, "has no capture (status APPROVED)")

	// a capture that failed outright
	s.on("POST /v2/checkout/orders/O1/capture", 201, `{"id":"O1","status":"COMPLETED","purchase_units":[{"payments":{"captures":[{"id":"C1","status":"FAILED"}]}}]}`)
	ev, err := p.ParseWebhook(signedRequest(approved))
	require.NoError(t, err)
	assert.Equal(t, payment.Event{Type: payment.CheckoutFailed, PaymentID: checkoutPID, ProviderRef: "C1", Message: "PayPal failed the payment"}, ev)

	// the vault isn't ready: the subscription gets no saved account (renewals then fail visibly)
	s.on("POST /v2/checkout/orders/O1/capture", 201, `{"id":"O1","status":"COMPLETED","payment_source":{"paypal":{"attributes":{"vault":{"id":"V9","status":"APPROVED"}}}},
		"purchase_units":[{"payments":{"captures":[{"id":"C1","status":"COMPLETED"}]}}]}`)
	ev, err = p.ParseWebhook(signedRequest(approved))
	require.NoError(t, err)
	assert.Equal(t, payment.Event{Type: payment.CheckoutSucceeded, PaymentID: checkoutPID, ProviderRef: "", PaymentRef: "C1"}, ev)

	// an order without purchase units isn't ours
	_, err = p.ParseWebhook(signedRequest(`{"id":"W","event_type":"CHECKOUT.ORDER.APPROVED","resource":{"id":"O1"}}`))
	assert.ErrorIs(t, err, payment.ErrIgnored)
}

func TestFromEnvNotConfigured(t *testing.T) {
	for _, k := range []string{"PAYPAL_CLIENT_ID", "PAYPAL_CLIENT_SECRET", "PAYPAL_WEBHOOK_ID", "PAYPAL_ENVIRONMENT", "PAYPAL_API_BASE", "PAYPAL_BRAND_NAME"} {
		t.Setenv(k, "")
	}
	_, err := FromEnv()
	assert.ErrorIs(t, err, payment.ErrNotConfigured)
}

func TestTruncateRunes(t *testing.T) {
	assert.Equal(t, "שלו", truncate("שלום", 3), "cut by runes, not bytes")
	assert.Equal(t, "ab", truncate("ab", 3))
	assert.True(t, bytes.Equal([]byte(truncate("", 1)), []byte("")))
}
