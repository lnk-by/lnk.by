package paddle

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// All tests talk to an httptest server emulating Paddle's API; nothing reaches paddle.com.

type call struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

// fakePaddle answers by "METHOD path" with a status and a JSON body, and records the calls.
type fakePaddle struct {
	t       *testing.T
	answers map[string]func(call) (int, string)
	calls   []call
}

func newFake(t *testing.T) (*fakePaddle, *Paddle) {
	f := &fakePaddle{t: t, answers: map[string]func(call) (int, string){}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c := call{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &c.Body))
		}
		f.calls = append(f.calls, c)
		a, ok := f.answers[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"type":"request_error","code":"not_found","detail":"no route"}}`))
			return
		}
		status, body := a(c)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	p, err := New(Config{APIKey: "pdl_sdbx_apikey_test", WebhookSecret: "whsec", ClientToken: "test_tok", Sandbox: true, APIBase: srv.URL})
	require.NoError(t, err)
	return f, p
}

func (f *fakePaddle) on(route string, status int, body string) {
	f.answers[route] = func(call) (int, string) { return status, body }
}

func TestFromEnv(t *testing.T) {
	for _, k := range []string{"PADDLE_API_KEY", "PADDLE_WEBHOOK_SECRET", "PADDLE_CLIENT_TOKEN", "PADDLE_ENVIRONMENT", "PADDLE_API_BASE", "PADDLE_TAX_MODE", "PADDLE_TAX_CATEGORY"} {
		t.Setenv(k, "")
	}
	_, err := FromEnv()
	assert.ErrorIs(t, err, payment.ErrNotConfigured, "nothing set: simply not offered")

	t.Setenv("PADDLE_API_KEY", "pdl_sdbx_apikey_x")
	_, err = FromEnv()
	require.Error(t, err)
	assert.NotErrorIs(t, err, payment.ErrNotConfigured, "partly set: misconfigured")

	t.Setenv("PADDLE_WEBHOOK_SECRET", "s")
	t.Setenv("PADDLE_CLIENT_TOKEN", "test_x")
	_, err = FromEnv()
	assert.ErrorContains(t, err, "PADDLE_ENVIRONMENT")

	t.Setenv("PADDLE_ENVIRONMENT", "production")
	_, err = FromEnv()
	assert.ErrorContains(t, err, "does not belong", "a sandbox key in production")

	t.Setenv("PADDLE_ENVIRONMENT", "sandbox")
	p, err := FromEnv()
	require.NoError(t, err)
	assert.True(t, p.Test())
	assert.Equal(t, Name, p.Name())
	assert.Equal(t, map[string]string{"token": "test_x", "environment": "sandbox"}, p.(*Paddle).ClientConfig())
	assert.Equal(t, sandboxAPI, p.(*Paddle).base)

	t.Setenv("PADDLE_TAX_MODE", "bogus")
	_, err = FromEnv()
	assert.ErrorContains(t, err, "PADDLE_TAX_MODE")
}

func TestStartCheckout(t *testing.T) {
	f, p := newFake(t)
	f.answers["POST /transactions"] = func(c call) (int, string) {
		return 201, `{"data":{"id":"txn_01","status":"draft","checkout":{"url":"https://app.example/billing/paddle/checkout?_ptxn=txn_01"}},"meta":{"request_id":"r"}}`
	}
	pid, org := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
	co, err := p.StartCheckout(context.Background(), payment.CheckoutRequest{
		PaymentID: pid, OrgID: org, Amount: payment.Money{AmountMinor: 1900, Currency: "USD"}, Description: "Pro, yearly",
		AppBaseURL: "https://app.example/", Period: "year",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://app.example/billing/paddle/checkout?_ptxn=txn_01", co.URL)
	assert.Equal(t, "txn_01", co.ProviderRef)

	require.Len(t, f.calls, 1)
	c := f.calls[0]
	assert.Equal(t, "Bearer pdl_sdbx_apikey_test", c.Auth)
	assert.Equal(t, "automatic", c.Body["collection_mode"])
	assert.Equal(t, "USD", c.Body["currency_code"])
	assert.Equal(t, map[string]any{"url": "https://app.example/billing/paddle/checkout"}, c.Body["checkout"])
	custom := c.Body["custom_data"].(map[string]any)
	assert.Equal(t, pid.String(), custom[keyPayment])
	assert.Equal(t, kindCheck, custom[keyKind])
	pr := c.Body["items"].([]any)[0].(map[string]any)["price"].(map[string]any)
	assert.Equal(t, map[string]any{"amount": "1900", "currency_code": "USD"}, pr["unit_price"])
	assert.Equal(t, map[string]any{"interval": "year", "frequency": float64(1)}, pr["billing_cycle"])
	assert.Equal(t, "account_setting", pr["tax_mode"])
	assert.Equal(t, pid.String(), pr["custom_data"].(map[string]any)[keyPayment])
	assert.Equal(t, "standard", pr["product"].(map[string]any)["tax_category"])

	// no checkout URL: the default payment link is missing
	f.on("POST /transactions", 201, `{"data":{"id":"txn_02","checkout":null}}`)
	_, err = p.StartCheckout(context.Background(), payment.CheckoutRequest{PaymentID: pid, Amount: payment.Money{AmountMinor: 1, Currency: "USD"}, AppBaseURL: "https://a"})
	assert.ErrorContains(t, err, "default payment link")
}

func TestCharge(t *testing.T) {
	f, p := newFake(t)
	f.on("POST /subscriptions/sub_01/charge", 201, `{"data":{"id":"sub_01","status":"active"}}`)
	pid := uuid.Must(uuid.NewV4())
	req := payment.ChargeRequest{PaymentID: pid, ProviderRef: "sub_01", Amount: payment.Money{AmountMinor: 500, Currency: "EUR"}, Description: "Pro, monthly (renewal)", IdempotencyKey: "k"}
	r, err := p.Charge(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, payment.StatusPending, r.Status, "the result arrives by webhook")
	c := f.calls[0]
	assert.Equal(t, "immediately", c.Body["effective_from"])
	assert.Equal(t, "prevent_change", c.Body["on_payment_failure"])
	pr := c.Body["items"].([]any)[0].(map[string]any)["price"].(map[string]any)
	assert.Nil(t, pr["billing_cycle"], "a one-time price")
	assert.Equal(t, kindCharge, pr["custom_data"].(map[string]any)[keyKind])
	assert.Equal(t, pid.String(), pr["custom_data"].(map[string]any)[keyPayment])

	f.on("POST /subscriptions/sub_01/charge", 400, `{"error":{"type":"request_error","code":"subscription_payment_declined","detail":"insufficient funds"}}`)
	r, err = p.Charge(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, payment.StatusFailed, r.Status)
	assert.Contains(t, r.Message, "insufficient funds")

	f.on("POST /subscriptions/sub_01/charge", 500, `{}`)
	_, err = p.Charge(context.Background(), req)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "pdl_sdbx_apikey_test", "errors never carry the key")

	req.ProviderRef = "fake_x"
	_, err = p.Charge(context.Background(), req)
	assert.ErrorContains(t, err, "not a Paddle subscription")
}

func TestSyncSchedule(t *testing.T) {
	f, p := newFake(t)
	f.on("PATCH /subscriptions/sub_01", 200, `{"data":{}}`)
	f.on("POST /subscriptions/sub_01/cancel", 200, `{"data":{}}`)
	next := time.Date(2027, 2, 1, 10, 0, 0, 0, time.UTC)
	require.NoError(t, p.SyncSchedule(context.Background(), "sub_01", &next))
	assert.Equal(t, "2027-02-22T10:00:00Z", f.calls[0].Body["next_billed_at"], "our renewal + the grace")
	assert.Equal(t, "do_not_bill", f.calls[0].Body["proration_billing_mode"])

	require.NoError(t, p.SyncSchedule(context.Background(), "sub_01", nil))
	assert.Equal(t, "immediately", f.calls[1].Body["effective_from"])

	f.on("POST /subscriptions/sub_01/cancel", 400, `{"error":{"code":"subscription_is_canceled_action_invalid","detail":"x"}}`)
	assert.NoError(t, p.SyncSchedule(context.Background(), "sub_01", nil), "already canceled")
	assert.NoError(t, p.SyncSchedule(context.Background(), "fake_ref", nil), "not a Paddle subscription: nothing to do")
}

func TestRefund(t *testing.T) {
	f, p := newFake(t)
	refundID := uuid.Must(uuid.NewV4())
	f.on("GET /adjustments", 200, `{"data":[]}`)
	f.on("GET /transactions/txn_01", 200, `{"data":{"id":"txn_01","details":{"line_items":[{"id":"txnitm_01","totals":{"subtotal":"1000"}}]}}}`)
	f.on("POST /adjustments", 201, `{"data":{"id":"adj_01","status":"pending_approval"}}`)
	req := payment.RefundRequest{PaymentID: uuid.Must(uuid.NewV4()), RefundID: refundID, PaymentRef: "txn_01", Amount: payment.Money{AmountMinor: 1000, Currency: "USD"}, Reason: "duplicate", IdempotencyKey: "k"}
	ref, err := p.Refund(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "adj_01", ref)
	post := f.calls[2]
	assert.Equal(t, "transaction_id=txn_01&action=refund", f.calls[0].Query)
	assert.Equal(t, "full", post.Body["type"])
	assert.Equal(t, "refund", post.Body["action"])
	assert.Contains(t, post.Body["reason"], refundTag(refundID.String()))

	req.Amount.AmountMinor = 400
	_, err = p.Refund(context.Background(), req)
	require.NoError(t, err)
	post = f.calls[5]
	assert.Equal(t, "partial", post.Body["type"])
	assert.Equal(t, []any{map[string]any{"item_id": "txnitm_01", "type": "partial", "amount": "400"}}, post.Body["items"])

	// a retry finds the adjustment it made
	f.on("GET /adjustments", 200, fmt.Sprintf(`{"data":[{"id":"adj_09","action":"refund","status":"pending_approval","reason":"duplicate %s"}]}`, refundTag(refundID.String())))
	n := len(f.calls)
	ref, err = p.Refund(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "adj_09", ref)
	assert.Len(t, f.calls, n+1, "no second adjustment")

	req.PaymentRef = ""
	_, err = p.Refund(context.Background(), req)
	assert.ErrorContains(t, err, "no Paddle transaction")
}

// --- webhooks ---

var now = time.Unix(1_800_000_000, 0)

func sign(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + ":"))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func hook(t *testing.T, p *Paddle, header string, body string) (payment.Event, error) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/billing/webhook/paddle", strings.NewReader(body))
	if header == "" {
		ts := fmt.Sprint(now.Unix())
		header = "ts=" + ts + ";h1=" + sign("whsec", ts, []byte(body))
	}
	r.Header.Set("Paddle-Signature", header)
	return p.ParseWebhook(r)
}

func TestWebhookSignature(t *testing.T) {
	_, p := newFake(t)
	p.now = func() time.Time { return now }
	body := `{"event_id":"evt_1","event_type":"customer.created","data":{}}`
	ts := fmt.Sprint(now.Unix())

	_, err := hook(t, p, "", body)
	assert.ErrorIs(t, err, payment.ErrIgnored, "verified, but not an event lnk.by uses")

	_, err = hook(t, p, "ts="+ts+";h1="+sign("other", ts, []byte(body)), body)
	assert.ErrorIs(t, err, errSignature)

	_, err = hook(t, p, "ts="+ts+";h1=deadbeef;h1="+sign("whsec", ts, []byte(body)), body)
	assert.ErrorIs(t, err, payment.ErrIgnored, "any h1 may match while a secret rotates")

	old := fmt.Sprint(now.Add(-10 * time.Minute).Unix())
	_, err = hook(t, p, "ts="+old+";h1="+sign("whsec", old, []byte(body)), body)
	assert.ErrorContains(t, err, "stale")

	_, err = hook(t, p, "h1=abc", body)
	assert.ErrorIs(t, err, errSignature)
	_, err = hook(t, p, "ts="+ts+";h1="+sign("whsec", ts, []byte(body)), body+" ")
	assert.ErrorIs(t, err, errSignature, "a body changed after signing")
}

func TestWebhookEvents(t *testing.T) {
	_, p := newFake(t)
	p.now = func() time.Time { return now }
	pid := uuid.Must(uuid.NewV4())
	txn := func(event, origin, kind, sub string) string {
		return fmt.Sprintf(`{"event_id":"evt","event_type":%q,"data":{"id":"txn_9","origin":%q,"subscription_id":%q,
			"custom_data":{"lnk_payment_id":%q,"lnk_kind":%q},
			"items":[{"price":{"custom_data":{"lnk_payment_id":%q,"lnk_kind":%q}}}],
			"payments":[{"error_code":"declined"}]}}`, event, origin, sub, pid, kind, pid, kind)
	}

	ev, err := hook(t, p, "", txn("transaction.completed", "web", kindCheck, "sub_9"))
	require.NoError(t, err)
	assert.Equal(t, payment.Event{Type: payment.CheckoutSucceeded, PaymentID: pid, ProviderRef: "sub_9", PaymentRef: "txn_9"}, ev)

	_, err = hook(t, p, "", txn("transaction.completed", "web", kindCheck, ""))
	assert.ErrorIs(t, err, payment.ErrIgnored, "waits for subscription.created")
	_, err = hook(t, p, "", txn("transaction.payment_failed", "web", kindCheck, ""))
	assert.ErrorIs(t, err, payment.ErrIgnored, "a declined card in the checkout can be retried there")

	ev, err = hook(t, p, "", txn("transaction.completed", "subscription_charge", kindCharge, "sub_9"))
	require.NoError(t, err)
	assert.Equal(t, payment.Event{Type: payment.PaymentSucceeded, PaymentID: pid, ProviderRef: "txn_9"}, ev)

	ev, err = hook(t, p, "", txn("transaction.payment_failed", "subscription_charge", kindCharge, "sub_9"))
	require.NoError(t, err)
	assert.Equal(t, payment.PaymentFailed, ev.Type)
	assert.Equal(t, "payment failed: declined", ev.Message)

	_, err = hook(t, p, "", txn("transaction.completed", "subscription_recurring", kindCheck, "sub_9"))
	assert.ErrorIs(t, err, payment.ErrIgnored, "Paddle's own renewal is not a lnk.by payment")

	ev, err = hook(t, p, "", fmt.Sprintf(`{"event_type":"subscription.created","data":{"id":"sub_9","transaction_id":"txn_9","custom_data":{"lnk_payment_id":%q,"lnk_kind":"checkout"}}}`, pid))
	require.NoError(t, err)
	assert.Equal(t, payment.Event{Type: payment.CheckoutSucceeded, PaymentID: pid, ProviderRef: "sub_9", PaymentRef: "txn_9"}, ev)

	adj := func(status string) string {
		return fmt.Sprintf(`{"event_type":"adjustment.updated","data":{"id":"adj_9","action":"refund","status":%q,"reason":"dup %s"}}`, status, refundTag(pid.String()))
	}
	ev, err = hook(t, p, "", adj("rejected"))
	require.NoError(t, err)
	assert.Equal(t, payment.RefundFailed, ev.Type)
	assert.Equal(t, pid, ev.PaymentID)
	_, err = hook(t, p, "", adj("approved"))
	assert.True(t, errors.Is(err, payment.ErrIgnored))

	_, err = hook(t, p, "", `{"event_type":"transaction.completed","data":{"id":"txn_x","origin":"web","items":[]}}`)
	assert.ErrorIs(t, err, payment.ErrIgnored, "not ours")
}
