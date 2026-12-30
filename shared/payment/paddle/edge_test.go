package paddle

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/payment"
)

// Error and edge cases of the adapter; like the other tests, against an httptest server only.

func TestNewConfig(t *testing.T) {
	_, err := New(Config{APIKey: "k", WebhookSecret: "s"})
	assert.ErrorContains(t, err, "all required")

	p, err := New(Config{APIKey: "k", WebhookSecret: "s", ClientToken: "live_x"})
	require.NoError(t, err)
	assert.Equal(t, productionAPI, p.base, "not sandbox: the production API")
	assert.False(t, p.Test())
	assert.Equal(t, "account_setting", p.taxMode)
	assert.Equal(t, "standard", p.taxCategory)

	for _, mode := range []string{"account_setting", "external", "internal"} {
		p, err := New(Config{APIKey: "k", WebhookSecret: "s", ClientToken: "t", TaxMode: mode, APIBase: "https://stub.example/"})
		require.NoError(t, err, mode)
		assert.Equal(t, mode, p.taxMode)
		assert.Equal(t, "https://stub.example", p.base, "trailing slash trimmed")
	}
}

func TestFromEnvTokenEnvironmentMismatch(t *testing.T) {
	for _, k := range []string{"PADDLE_API_BASE", "PADDLE_TAX_MODE", "PADDLE_TAX_CATEGORY"} {
		t.Setenv(k, "")
	}
	t.Setenv("PADDLE_API_KEY", "pdl_live_apikey_x")
	t.Setenv("PADDLE_WEBHOOK_SECRET", "s")
	t.Setenv("PADDLE_CLIENT_TOKEN", "test_x")
	t.Setenv("PADDLE_ENVIRONMENT", "production")
	_, err := FromEnv()
	assert.ErrorContains(t, err, "PADDLE_CLIENT_TOKEN does not belong")

	t.Setenv("PADDLE_ENVIRONMENT", "sandbox")
	_, err = FromEnv()
	assert.ErrorContains(t, err, "PADDLE_API_KEY does not belong", "a live key in the sandbox")

	t.Setenv("PADDLE_API_KEY", "pdl_live_apikey_x")
	t.Setenv("PADDLE_CLIENT_TOKEN", "live_x")
	t.Setenv("PADDLE_ENVIRONMENT", "live")
	p, err := FromEnv()
	require.NoError(t, err)
	assert.False(t, p.Test(), "live is a synonym of production")
}

func TestStartCheckoutErrors(t *testing.T) {
	f, p := newFake(t)
	req := payment.CheckoutRequest{PaymentID: uuid.Must(uuid.NewV4()), OrgID: uuid.Must(uuid.NewV4()),
		Amount: payment.Money{AmountMinor: 900, Currency: "EUR"}, Description: "P", Period: "month"}

	_, err := p.StartCheckout(context.Background(), req)
	assert.ErrorContains(t, err, "AppBaseURL")
	assert.Empty(t, f.calls, "refused before calling Paddle")

	req.AppBaseURL = "https://app.example"
	f.on("POST /transactions", 201, `{"data":{"id":"txn_02","checkout":null}}`)
	_, err = p.StartCheckout(context.Background(), req)
	assert.ErrorContains(t, err, "default payment link")

	f.on("POST /transactions", 400, `{"error":{"type":"request_error","code":"bad_request","detail":"currency"}}`)
	_, err = p.StartCheckout(context.Background(), req)
	var ae *apiError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, 400, ae.Status)
	assert.Equal(t, "bad_request", ae.Code)
	assert.Equal(t, "paddle: 400 bad_request: currency", err.Error())

	f.on("POST /transactions", 502, `<html>bad gateway</html>`)
	_, err = p.StartCheckout(context.Background(), req)
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, http.StatusText(http.StatusBadGateway), ae.Code, "an answer that is not Paddle's error: the HTTP status")

	f.on("POST /transactions", 201, `not json`)
	_, err = p.StartCheckout(context.Background(), req)
	assert.ErrorContains(t, err, "decoding the response")

	// a short description is padded (Paddle requires 2+ characters) and a long name is cut at 50
	f.on("POST /transactions", 201, `{"data":{"id":"txn_03","checkout":{"url":"https://app.example/x?_ptxn=txn_03"}}}`)
	req.Description = strings.Repeat("n", 60)
	_, err = p.StartCheckout(context.Background(), req)
	require.NoError(t, err)
	it := f.calls[len(f.calls)-1].Body["items"].([]any)[0].(map[string]any)["price"].(map[string]any)
	assert.Len(t, it["name"], 50)
	assert.Equal(t, map[string]any{"interval": "month", "frequency": float64(1)}, it["billing_cycle"])
}

func TestCallTransportError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close() // nothing listens there any more
	p, err := New(Config{APIKey: "k", WebhookSecret: "s", ClientToken: "t", APIBase: base, HTTPClient: &http.Client{Timeout: time.Second}})
	require.NoError(t, err)
	_, err = p.StartCheckout(context.Background(), payment.CheckoutRequest{AppBaseURL: "https://app.example", Amount: payment.Money{AmountMinor: 1, Currency: "USD"}})
	assert.ErrorContains(t, err, "paddle: POST /transactions")
}

func TestChargeWithoutIdempotencyKey(t *testing.T) {
	f, p := newFake(t)
	_, err := p.Charge(context.Background(), payment.ChargeRequest{ProviderRef: "sub_1"})
	assert.ErrorContains(t, err, "idempotency key")
	assert.Empty(t, f.calls)
}

func TestRefundErrors(t *testing.T) {
	f, p := newFake(t)
	base := payment.RefundRequest{PaymentID: uuid.Must(uuid.NewV4()), RefundID: uuid.Must(uuid.NewV4()), PaymentRef: "txn_01",
		Amount: payment.Money{AmountMinor: 500, Currency: "USD"}, IdempotencyKey: "k"}

	req := base
	req.IdempotencyKey = ""
	_, err := p.Refund(context.Background(), req)
	assert.ErrorContains(t, err, "idempotency key")
	req = base
	req.Amount.AmountMinor = 0
	_, err = p.Refund(context.Background(), req)
	assert.ErrorContains(t, err, "must be positive")
	assert.Empty(t, f.calls, "validation before any call")

	// listing the existing adjustments fails
	f.on("GET /adjustments", 500, `{"error":{"code":"internal_error","detail":"x"}}`)
	_, err = p.Refund(context.Background(), base)
	assert.ErrorContains(t, err, "internal_error")

	// the transaction can't be read, or has no items
	f.on("GET /adjustments", 200, `{"data":[]}`)
	_, err = p.Refund(context.Background(), base)
	assert.ErrorContains(t, err, "not_found", "no such transaction")
	f.on("GET /transactions/txn_01", 200, `{"data":{"id":"txn_01","details":{"line_items":[]}}}`)
	_, err = p.Refund(context.Background(), base)
	assert.ErrorContains(t, err, "no line items")

	// a rejected adjustment of the same refund doesn't count: a new one is made; creating it fails
	f.on("GET /adjustments", 200, fmt.Sprintf(`{"data":[{"id":"adj_old","action":"refund","status":"rejected","reason":"x %s"}]}`, refundTag(base.RefundID.String())))
	f.on("GET /transactions/txn_01", 200, `{"data":{"id":"txn_01","details":{"line_items":[{"id":"txnitm_01","totals":{"subtotal":"1000"}}]}}}`)
	f.on("POST /adjustments", 409, `{"error":{"code":"transaction_adjustment_exceeds_total","detail":"too much"}}`)
	_, err = p.Refund(context.Background(), base)
	assert.ErrorContains(t, err, "transaction_adjustment_exceeds_total")
	post := f.calls[len(f.calls)-1]
	assert.Equal(t, "refund "+refundTag(base.RefundID.String()), post.Body["reason"], "no reason given: \"refund\"")
	assert.Equal(t, "internal", post.Body["tax_mode"], "a partial refund with the account's tax setting: internal")
}

func TestRefundPartialExternalTax(t *testing.T) {
	f, p := newFake(t)
	p.taxMode = "external"
	f.on("GET /adjustments", 200, `{"data":[]}`)
	// two items: even the whole first item's amount is a partial refund
	f.on("GET /transactions/txn_01", 200, `{"data":{"details":{"line_items":[{"id":"a","totals":{"subtotal":"1000"}},{"id":"b","totals":{"subtotal":"5"}}]}}}`)
	f.on("POST /adjustments", 201, `{"data":{"id":"adj_02"}}`)
	ref, err := p.Refund(context.Background(), payment.RefundRequest{RefundID: uuid.Must(uuid.NewV4()), PaymentRef: "txn_01",
		Amount: payment.Money{AmountMinor: 1000, Currency: "USD"}, IdempotencyKey: "k", Reason: "  "})
	require.NoError(t, err)
	assert.Equal(t, "adj_02", ref)
	post := f.calls[len(f.calls)-1]
	assert.Equal(t, "partial", post.Body["type"])
	assert.Equal(t, "external", post.Body["tax_mode"])
}

func TestWebhookMalformed(t *testing.T) {
	_, p := newFake(t)
	p.now = func() time.Time { return now }

	_, err := hook(t, p, "", `{not json`)
	assert.ErrorContains(t, err, "decoding the webhook")
	assert.False(t, errors.Is(err, payment.ErrIgnored), "a broken body is not an ignorable event")

	for _, typ := range []string{"transaction.completed", "subscription.created", "adjustment.updated"} {
		_, err = hook(t, p, "", fmt.Sprintf(`{"event_type":%q,"data":"a string"}`, typ))
		assert.ErrorContains(t, err, "paddle: decoding", typ)
		assert.False(t, errors.Is(err, payment.ErrIgnored), typ)
	}

	_, err = hook(t, p, "", `{"event_type":"subscription.created","data":{"id":"sub_1","custom_data":{"lnk_payment_id":"not-a-uuid","lnk_kind":"checkout"}}}`)
	assert.ErrorIs(t, err, payment.ErrIgnored)
	_, err = hook(t, p, "", fmt.Sprintf(`{"event_type":"subscription.created","data":{"id":"sub_1","custom_data":{"lnk_payment_id":%q,"lnk_kind":"charge"}}}`, uuid.Must(uuid.NewV4())))
	assert.ErrorIs(t, err, payment.ErrIgnored, "only a checkout's subscription")

	_, err = hook(t, p, "", `{"event_type":"adjustment.updated","data":{"id":"adj_1","action":"credit","status":"rejected","reason":"x"}}`)
	assert.ErrorIs(t, err, payment.ErrIgnored, "not a refund")
	_, err = hook(t, p, "", `{"event_type":"adjustment.updated","data":{"id":"adj_1","action":"refund","status":"rejected","reason":"no tag"}}`)
	assert.ErrorIs(t, err, payment.ErrIgnored, "a refund made in Paddle, not by lnk.by")
	ev, err := hook(t, p, "", fmt.Sprintf(`{"event_type":"adjustment.updated","data":{"id":"adj_1","action":"refund","status":"reversed","reason":"%s"}}`, refundTag(uuid.Must(uuid.NewV4()).String())))
	require.NoError(t, err)
	assert.Equal(t, payment.RefundFailed, ev.Type)
	assert.Equal(t, "Paddle reversed the refund", ev.Message)

	// a one-time transaction (not a subscription's) named by its own custom data
	pid := uuid.Must(uuid.NewV4())
	ev, err = hook(t, p, "", fmt.Sprintf(`{"event_type":"transaction.payment_failed","data":{"id":"txn_5","origin":"api","custom_data":{"lnk_payment_id":%q,"lnk_kind":"charge"},"items":[]}}`, pid))
	require.NoError(t, err)
	assert.Equal(t, payment.Event{Type: payment.PaymentFailed, PaymentID: pid, ProviderRef: "txn_5", Message: "payment failed"}, ev, "no error code: a plain message")
}
