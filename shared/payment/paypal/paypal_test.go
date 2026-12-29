package paypal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/payment"
)

// fakePayPal emulates the PayPal endpoints the provider uses. Never the real PayPal.
type fakePayPal struct {
	t *testing.T

	mu          sync.Mutex
	tokenCalls  int
	requestIDs  map[string]string // path → last PayPal-Request-Id
	bodies      map[string][]byte // path → last request body
	expire      bool              // answer the next API call with 401 once
	orderVault  string            // vault status in captured orders
	captureCode string            // capture call answer: "" ok, "declined", "already", "pending", "500"
	refundState string            // refund status returned
	verifyRaw   []byte            // last webhook_event sent to verify
}

func newFake(t *testing.T) (*fakePayPal, *Provider) {
	f := &fakePayPal{t: t, requestIDs: map[string]string{}, bodies: map[string][]byte{}, orderVault: "VAULTED", refundState: "COMPLETED"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	p, err := New(Config{ClientID: "test-id", ClientSecret: "test-secret", WebhookID: "WH-TEST", Sandbox: true, APIBase: srv.URL})
	require.NoError(t, err)
	return f, p
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func ppError(w http.ResponseWriter, code int, issue string) {
	writeJSON(w, code, map[string]any{"name": "UNPROCESSABLE_ENTITY", "message": "free text that must not leak", "debug_id": "dbg1",
		"details": []map[string]string{{"issue": issue, "description": "x"}}})
}

func capturedOrder(id, captureID, captureStatus, customID, vaultStatus string) map[string]any {
	o := map[string]any{
		"id": id, "status": "COMPLETED",
		"purchase_units": []any{map[string]any{"custom_id": customID, "payments": map[string]any{
			"captures": []any{map[string]any{"id": captureID, "status": captureStatus, "custom_id": customID}}}}},
	}
	if vaultStatus != "" {
		o["payment_source"] = map[string]any{"paypal": map[string]any{"attributes": map[string]any{"vault": map[string]any{"id": "VAULT1", "status": vaultStatus}}}}
	}
	return o
}

func (f *fakePayPal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/v1/oauth2/token" {
		id, secret, ok := r.BasicAuth()
		if !ok || id != "test-id" || secret != "test-secret" || r.FormValue("grant_type") != "client_credentials" && !strings.Contains(string(body), "grant_type=client_credentials") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.tokenCalls++
		writeJSON(w, http.StatusOK, map[string]any{"access_token": fmt.Sprintf("tok%d", f.tokenCalls), "expires_in": 32400})
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer tok") {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.expire {
		f.expire = false
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.requestIDs[r.URL.Path] = r.Header.Get("PayPal-Request-Id")
	f.bodies[r.URL.Path] = body

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v2/checkout/orders":
		var req orderRequest
		require.NoError(f.t, json.Unmarshal(body, &req))
		pu := req.PurchaseUnits[0]
		ps := req.PaymentSource.PayPal
		if ps.VaultID == "" { // checkout
			writeJSON(w, http.StatusOK, map[string]any{"id": "ORDER1", "status": "PAYER_ACTION_REQUIRED", "links": []map[string]string{
				{"rel": "self", "href": "https://api.example/v2/checkout/orders/ORDER1"},
				{"rel": "payer-action", "href": "https://www.sandbox.paypal.com/checkoutnow?token=ORDER1"}}})
			return
		}
		switch ps.VaultID {
		case "V-DECLINED":
			ppError(w, http.StatusUnprocessableEntity, "INSTRUMENT_DECLINED")
		case "V-PENDING":
			writeJSON(w, http.StatusCreated, capturedOrder("ORDER2", "CAP2", "PENDING", pu.CustomID, ""))
		case "V-DENIED":
			writeJSON(w, http.StatusCreated, capturedOrder("ORDER2", "CAP2", "DECLINED", pu.CustomID, ""))
		case "V-ACTION":
			writeJSON(w, http.StatusCreated, map[string]any{"id": "ORDER2", "status": "PAYER_ACTION_REQUIRED"})
		case "V-500":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			writeJSON(w, http.StatusCreated, capturedOrder("ORDER2", "CAP2", "COMPLETED", pu.CustomID, ""))
		}
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/capture"):
		cid := "co:" + checkoutPID.String()
		switch f.captureCode {
		case "declined":
			ppError(w, http.StatusUnprocessableEntity, "INSTRUMENT_DECLINED")
		case "already":
			ppError(w, http.StatusUnprocessableEntity, "ORDER_ALREADY_CAPTURED")
		case "pending":
			writeJSON(w, http.StatusCreated, capturedOrder("ORDER1", "CAP1", "PENDING", cid, ""))
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			writeJSON(w, http.StatusCreated, capturedOrder("ORDER1", "CAP1", "COMPLETED", cid, f.orderVault))
		}
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v2/checkout/orders/"):
		writeJSON(w, http.StatusOK, capturedOrder("ORDER1", "CAP1", "COMPLETED", "co:"+checkoutPID.String(), f.orderVault))
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v2/payments/captures/"):
		if strings.Contains(r.URL.Path, "CAP-FULL") {
			ppError(w, http.StatusUnprocessableEntity, "CAPTURE_FULLY_REFUNDED")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"id": "REF1", "status": f.refundState})
	case r.URL.Path == "/v1/notifications/verify-webhook-signature":
		var req struct {
			TransmissionSig string          `json:"transmission_sig"`
			WebhookID       string          `json:"webhook_id"`
			WebhookEvent    json.RawMessage `json:"webhook_event"`
		}
		require.NoError(f.t, json.Unmarshal(body, &req))
		f.verifyRaw = req.WebhookEvent
		status := "FAILURE"
		if req.TransmissionSig == "good" && req.WebhookID == "WH-TEST" {
			status = "SUCCESS"
		}
		writeJSON(w, http.StatusOK, map[string]string{"verification_status": status})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

var (
	checkoutPID = uuid.Must(uuid.FromString("11111111-1111-1111-1111-111111111111"))
	chargePID   = uuid.Must(uuid.FromString("22222222-2222-2222-2222-222222222222"))
	refundRID   = uuid.Must(uuid.FromString("33333333-3333-3333-3333-333333333333"))
)

func TestAmountOf(t *testing.T) {
	for _, tc := range []struct {
		m       payment.Money
		want    string
		wantErr bool
	}{
		{payment.Money{AmountMinor: 1050, Currency: "USD"}, "10.50", false},
		{payment.Money{AmountMinor: 4900, Currency: "ils"}, "49.00", false},
		{payment.Money{AmountMinor: 5, Currency: "EUR"}, "0.05", false},
		{payment.Money{AmountMinor: 1200, Currency: "JPY"}, "1200", false},
		{payment.Money{AmountMinor: 150000, Currency: "HUF"}, "1500", false},
		{payment.Money{AmountMinor: 150050, Currency: "HUF"}, "", true}, // fractions of a forint
		{payment.Money{AmountMinor: 9900, Currency: "TWD"}, "99", false},
		{payment.Money{AmountMinor: 1000, Currency: "KWD"}, "", true}, // not supported by PayPal
		{payment.Money{AmountMinor: 1000, Currency: "US"}, "", true},
		{payment.Money{AmountMinor: 0, Currency: "USD"}, "", true},
		{payment.Money{AmountMinor: -100, Currency: "USD"}, "", true},
	} {
		t.Run(tc.m.Format(), func(t *testing.T) {
			a, err := amountOf(tc.m)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, a.Value)
			assert.Equal(t, strings.ToUpper(tc.m.Currency), a.CurrencyCode)
		})
	}
	assert.True(t, Supported("ils"))
	assert.False(t, Supported("RUB"))
}

func TestFromEnv(t *testing.T) {
	for _, tc := range []struct {
		name     string
		env      map[string]string
		notConf  bool
		wantErr  bool
		wantTest bool
		wantBase string
	}{
		{name: "nothing", env: map[string]string{}, notConf: true},
		{name: "partly configured", env: map[string]string{"PAYPAL_CLIENT_ID": "a", "PAYPAL_CLIENT_SECRET": "b"}, wantErr: true},
		{name: "default sandbox", env: map[string]string{"PAYPAL_CLIENT_ID": "a", "PAYPAL_CLIENT_SECRET": "b", "PAYPAL_WEBHOOK_ID": "w"}, wantTest: true, wantBase: sandboxBase},
		{name: "live", env: map[string]string{"PAYPAL_CLIENT_ID": "a", "PAYPAL_CLIENT_SECRET": "b", "PAYPAL_WEBHOOK_ID": "w", "PAYPAL_ENVIRONMENT": "live"}, wantBase: liveBase},
		{name: "bad env", env: map[string]string{"PAYPAL_CLIENT_ID": "a", "PAYPAL_CLIENT_SECRET": "b", "PAYPAL_WEBHOOK_ID": "w", "PAYPAL_ENVIRONMENT": "prod-ish"}, wantErr: true},
		{name: "api base", env: map[string]string{"PAYPAL_CLIENT_ID": "a", "PAYPAL_CLIENT_SECRET": "b", "PAYPAL_WEBHOOK_ID": "w", "PAYPAL_API_BASE": "http://127.0.0.1:9/"}, wantTest: true, wantBase: "http://127.0.0.1:9"},
		{name: "bad api base", env: map[string]string{"PAYPAL_CLIENT_ID": "a", "PAYPAL_CLIENT_SECRET": "b", "PAYPAL_WEBHOOK_ID": "w", "PAYPAL_API_BASE": "nope"}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range []string{"PAYPAL_CLIENT_ID", "PAYPAL_CLIENT_SECRET", "PAYPAL_WEBHOOK_ID", "PAYPAL_ENVIRONMENT", "PAYPAL_API_BASE", "PAYPAL_BRAND_NAME"} {
				t.Setenv(k, tc.env[k])
			}
			p, err := FromEnv()
			switch {
			case tc.notConf:
				assert.ErrorIs(t, err, ErrNotConfigured)
			case tc.wantErr:
				assert.Error(t, err)
				assert.NotErrorIs(t, err, ErrNotConfigured)
			default:
				require.NoError(t, err)
				assert.Equal(t, "paypal", p.Name())
				assert.Equal(t, tc.wantTest, p.Test())
				assert.Equal(t, tc.wantBase, p.cfg.APIBase)
			}
		})
	}
}

func TestRegistered(t *testing.T) {
	t.Setenv("PAYMENT_PROVIDER", "paypal")
	t.Setenv("BILLING_LIVE", "")
	for _, k := range []string{"PAYPAL_CLIENT_ID", "PAYPAL_CLIENT_SECRET", "PAYPAL_WEBHOOK_ID"} {
		t.Setenv(k, "")
	}
	_, err := payment.FromEnv()
	assert.ErrorIs(t, err, ErrNotConfigured)
}

func TestStartCheckout(t *testing.T) {
	f, p := newFake(t)
	co, err := p.StartCheckout(context.Background(), payment.CheckoutRequest{
		PaymentID: checkoutPID, Amount: payment.Money{AmountMinor: 4900, Currency: "ILS"}, Description: "Pro, monthly",
		SuccessURL: "https://app.example/plan?paid=1", CancelURL: "https://app.example/plan",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://www.sandbox.paypal.com/checkoutnow?token=ORDER1", co.URL)
	assert.Equal(t, "ORDER1", co.ProviderRef)
	assert.Equal(t, "checkout-"+checkoutPID.String(), f.requestIDs["/v2/checkout/orders"])

	var sent orderRequest
	require.NoError(t, json.Unmarshal(f.bodies["/v2/checkout/orders"], &sent))
	assert.Equal(t, "CAPTURE", sent.Intent)
	assert.Equal(t, amount{CurrencyCode: "ILS", Value: "49.00"}, sent.PurchaseUnits[0].Amount)
	assert.Equal(t, "co:"+checkoutPID.String(), sent.PurchaseUnits[0].CustomID)
	v := sent.PaymentSource.PayPal.Attributes.Vault
	assert.Equal(t, "ON_SUCCESS", v.StoreInVault)
	assert.Equal(t, "MERCHANT", v.UsageType)
	assert.Equal(t, "CONSUMER", v.CustomerType)
	x := sent.PaymentSource.PayPal.ExperienceContext
	assert.Equal(t, "PAY_NOW", x.UserAction)
	assert.Equal(t, "https://app.example/plan?paid=1", x.ReturnURL)
	assert.Equal(t, "https://app.example/plan", x.CancelURL)
	assert.Equal(t, "lnk.by", x.BrandName)

	_, err = p.StartCheckout(context.Background(), payment.CheckoutRequest{PaymentID: checkoutPID, Amount: payment.Money{AmountMinor: 100, Currency: "RUB"}, SuccessURL: "a", CancelURL: "b"})
	assert.ErrorContains(t, err, "does not support")
}

func TestCharge(t *testing.T) {
	for _, tc := range []struct {
		ref     string
		status  payment.Status
		capRef  string
		msg     string
		wantErr bool
	}{
		{ref: "vault:V-OK|capture:CAP1", status: payment.StatusSucceeded, capRef: "CAP2"},
		{ref: "vault:V-PENDING|capture:CAP1", status: payment.StatusPending, capRef: "CAP2"},
		{ref: "vault:V-DENIED", status: payment.StatusFailed, capRef: "CAP2", msg: "declined"},
		{ref: "vault:V-DECLINED|capture:CAP1", status: payment.StatusFailed, msg: "INSTRUMENT_DECLINED"},
		{ref: "vault:V-ACTION|capture:CAP1", status: payment.StatusFailed, msg: "PAYER_ACTION_REQUIRED"},
		{ref: "capture:CAP1", status: payment.StatusFailed, msg: "no saved PayPal account"},
		{ref: "vault:V-500|capture:CAP1", wantErr: true},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			f, p := newFake(t)
			r, err := p.Charge(context.Background(), payment.ChargeRequest{
				PaymentID: chargePID, ProviderRef: tc.ref, Amount: payment.Money{AmountMinor: 4900, Currency: "USD"}, IdempotencyKey: "sub:2027-01-01:0",
			})
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.status, r.Status)
			assert.Equal(t, tc.capRef, r.ProviderRef)
			assert.Contains(t, r.Message, tc.msg)
			assert.NotContains(t, r.Message, "free text")
			if strings.HasPrefix(tc.ref, "vault:") {
				assert.Equal(t, "sub:2027-01-01:0", f.requestIDs["/v2/checkout/orders"])
				var sent orderRequest
				require.NoError(t, json.Unmarshal(f.bodies["/v2/checkout/orders"], &sent))
				assert.Equal(t, "ch:"+chargePID.String(), sent.PurchaseUnits[0].CustomID)
				assert.Equal(t, "MERCHANT", sent.PaymentSource.PayPal.StoredCredential.PaymentInitiator)
				assert.Equal(t, "SUBSEQUENT", sent.PaymentSource.PayPal.StoredCredential.Usage)
				assert.Nil(t, sent.PaymentSource.PayPal.Attributes)
			}
		})
	}
	_, p := newFake(t)
	_, err := p.Charge(context.Background(), payment.ChargeRequest{ProviderRef: "vault:V", Amount: payment.Money{AmountMinor: 1, Currency: "USD"}})
	assert.ErrorContains(t, err, "idempotency key")
}

func TestTokenCachedAndRefreshed(t *testing.T) {
	f, p := newFake(t)
	req := payment.ChargeRequest{PaymentID: chargePID, ProviderRef: "vault:V-OK", Amount: payment.Money{AmountMinor: 100, Currency: "USD"}, IdempotencyKey: "k"}
	for range 3 {
		_, err := p.Charge(context.Background(), req)
		require.NoError(t, err)
	}
	assert.Equal(t, 1, f.tokenCalls)
	f.expire = true
	r, err := p.Charge(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, payment.StatusSucceeded, r.Status)
	assert.Equal(t, 2, f.tokenCalls)
}

func TestRefund(t *testing.T) {
	f, p := newFake(t)
	req := payment.RefundRequest{PaymentID: checkoutPID, RefundID: refundRID, PaymentRef: "vault:VAULT1|capture:CAP1",
		Amount: payment.Money{AmountMinor: 1000, Currency: "ILS"}, Reason: "internal", IdempotencyKey: "refund:x:1"}
	id, err := p.Refund(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "REF1", id)
	path := "/v2/payments/captures/CAP1/refund"
	assert.Equal(t, "refund:x:1", f.requestIDs[path])
	var sent map[string]any
	require.NoError(t, json.Unmarshal(f.bodies[path], &sent))
	assert.Equal(t, map[string]any{"currency_code": "ILS", "value": "10.00"}, sent["amount"])
	assert.Equal(t, "rf:"+refundRID.String(), sent["custom_id"])
	assert.NotContains(t, string(f.bodies[path]), "internal") // the reason stays inside lnk.by

	// a renewal's bare capture id
	req.PaymentRef = "CAP9"
	_, err = p.Refund(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "refund:x:1", f.requestIDs["/v2/payments/captures/CAP9/refund"])

	req.PaymentRef = "CAP-FULL"
	_, err = p.Refund(context.Background(), req)
	assert.ErrorContains(t, err, "CAPTURE_FULLY_REFUNDED")

	f.refundState = "FAILED"
	req.PaymentRef = "CAP1"
	_, err = p.Refund(context.Background(), req)
	assert.ErrorContains(t, err, "FAILED")

	req.PaymentRef = "vault:ONLY"
	_, err = p.Refund(context.Background(), req)
	assert.ErrorContains(t, err, "no PayPal capture id")

	req.IdempotencyKey = ""
	_, err = p.Refund(context.Background(), req)
	assert.ErrorContains(t, err, "idempotency key")
}

func TestRef(t *testing.T) {
	assert.Equal(t, "vault:V|capture:C", ref{Vault: "V", Capture: "C"}.String())
	assert.Equal(t, "capture:C", ref{Capture: "C"}.String())
	assert.Equal(t, ref{Vault: "V", Capture: "C"}, parseRef("vault:V|capture:C"))
	assert.Equal(t, ref{Capture: "C"}, parseRef("capture:C"))
	assert.Equal(t, ref{Vault: "X", Capture: "X"}, parseRef("X"))
}

func webhookRequest(t *testing.T, sig string, event map[string]any) (*http.Request, []byte) {
	raw, err := json.Marshal(event)
	require.NoError(t, err)
	// extra spacing and an HTML character: verification must send PayPal the exact bytes received
	raw = bytes.Replace(raw, []byte(`"id":"WH-`), []byte(`"summary":"a & b",  "id":"WH-`), 1)
	r := httptest.NewRequest(http.MethodPost, "/billing/webhook/paypal", bytes.NewReader(raw))
	if sig != "" {
		r.Header.Set("PAYPAL-AUTH-ALGO", "SHA256withRSA")
		r.Header.Set("PAYPAL-CERT-URL", "https://api.sandbox.paypal.com/v1/notifications/certs/CERT-1")
		r.Header.Set("PAYPAL-TRANSMISSION-ID", "tx-1")
		r.Header.Set("PAYPAL-TRANSMISSION-SIG", sig)
		r.Header.Set("PAYPAL-TRANSMISSION-TIME", "2026-12-29T10:00:00Z")
	}
	return r, raw
}

func captureEvent(typ, customID, status string) map[string]any {
	return map[string]any{"id": "WH-1", "event_type": typ, "resource_type": "capture", "resource": map[string]any{
		"id": "CAP1", "status": status, "custom_id": customID,
		"supplementary_data": map[string]any{"related_ids": map[string]any{"order_id": "ORDER1"}}}}
}

func approvedEvent(customID string) map[string]any {
	return map[string]any{"id": "WH-2", "event_type": "CHECKOUT.ORDER.APPROVED", "resource_type": "checkout-order", "resource": map[string]any{
		"id": "ORDER1", "status": "APPROVED", "purchase_units": []any{map[string]any{"custom_id": customID}}}}
}

func TestWebhookVerification(t *testing.T) {
	f, p := newFake(t)
	ev := captureEvent("PAYMENT.CAPTURE.COMPLETED", "ch:"+chargePID.String(), "COMPLETED")

	r, raw := webhookRequest(t, "good", ev)
	got, err := p.ParseWebhook(r)
	require.NoError(t, err)
	assert.Equal(t, payment.Event{Type: payment.PaymentSucceeded, PaymentID: chargePID, ProviderRef: "CAP1"}, got)
	assert.Equal(t, string(raw), string(f.verifyRaw)) // byte for byte
	body, _ := io.ReadAll(r.Body)
	assert.Equal(t, raw, body, "the body stays readable")

	r, _ = webhookRequest(t, "forged", ev)
	_, err = p.ParseWebhook(r)
	assert.ErrorContains(t, err, "invalid notification signature")

	r, _ = webhookRequest(t, "", ev)
	_, err = p.ParseWebhook(r)
	assert.ErrorContains(t, err, "signature headers")

	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader("not json"))
	_, err = p.ParseWebhook(r)
	assert.Error(t, err)
}

func TestWebhookEvents(t *testing.T) {
	co, ch, rf := "co:"+checkoutPID.String(), "ch:"+chargePID.String(), "rf:"+refundRID.String()
	for _, tc := range []struct {
		name        string
		event       map[string]any
		captureCode string
		vault       string
		want        payment.Event
		ignored     bool
		wantErr     bool
		requestID   string
	}{
		{name: "approved → capture", event: approvedEvent(co), vault: "VAULTED",
			want: payment.Event{Type: payment.CheckoutSucceeded, PaymentID: checkoutPID, ProviderRef: "VAULT1", PaymentRef: "CAP1"}, requestID: "capture-ORDER1"},
		{name: "approved, not vaulted", event: approvedEvent(co), vault: "",
			want: payment.Event{Type: payment.CheckoutSucceeded, PaymentID: checkoutPID, PaymentRef: "CAP1"}},
		{name: "approved, already captured", event: approvedEvent(co), captureCode: "already", vault: "VAULTED",
			want: payment.Event{Type: payment.CheckoutSucceeded, PaymentID: checkoutPID, ProviderRef: "VAULT1", PaymentRef: "CAP1"}},
		{name: "approved, declined", event: approvedEvent(co), captureCode: "declined",
			want: payment.Event{Type: payment.CheckoutFailed, PaymentID: checkoutPID, Message: "PayPal declined the payment method (INSTRUMENT_DECLINED)"}},
		{name: "approved, pending", event: approvedEvent(co), captureCode: "pending", ignored: true},
		{name: "approved, outage", event: approvedEvent(co), captureCode: "500", wantErr: true},
		{name: "approved, not ours", event: approvedEvent("something-else"), ignored: true},
		{name: "checkout capture completed", event: captureEvent("PAYMENT.CAPTURE.COMPLETED", co, "COMPLETED"), vault: "VAULTED",
			want: payment.Event{Type: payment.CheckoutSucceeded, PaymentID: checkoutPID, ProviderRef: "VAULT1", PaymentRef: "CAP1"}},
		{name: "checkout capture declined", event: captureEvent("PAYMENT.CAPTURE.DECLINED", co, "DECLINED"),
			want: payment.Event{Type: payment.CheckoutFailed, PaymentID: checkoutPID, ProviderRef: "CAP1", Message: "PayPal declined the payment"}},
		{name: "charge completed", event: captureEvent("PAYMENT.CAPTURE.COMPLETED", ch, "COMPLETED"),
			want: payment.Event{Type: payment.PaymentSucceeded, PaymentID: chargePID, ProviderRef: "CAP1"}},
		{name: "charge denied", event: captureEvent("PAYMENT.CAPTURE.DENIED", ch, "DECLINED"),
			want: payment.Event{Type: payment.PaymentFailed, PaymentID: chargePID, ProviderRef: "CAP1", Message: "PayPal declined the payment"}},
		{name: "capture pending", event: captureEvent("PAYMENT.CAPTURE.PENDING", ch, "PENDING"), ignored: true},
		{name: "capture not ours", event: captureEvent("PAYMENT.CAPTURE.COMPLETED", "", "COMPLETED"), ignored: true},
		{name: "refunded", event: map[string]any{"id": "WH-3", "event_type": "PAYMENT.CAPTURE.REFUNDED", "resource": map[string]any{"id": "REF1", "status": "COMPLETED", "custom_id": rf}},
			want: payment.Event{Type: payment.RefundSucceeded, PaymentID: refundRID, ProviderRef: "REF1"}},
		{name: "refunded in dashboard", event: map[string]any{"id": "WH-4", "event_type": "PAYMENT.CAPTURE.REFUNDED", "resource": map[string]any{"id": "REF2", "status": "COMPLETED"}}, ignored: true},
		{name: "other type", event: map[string]any{"id": "WH-5", "event_type": "VAULT.PAYMENT-TOKEN.CREATED", "resource": map[string]any{"id": "VAULT1"}}, ignored: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, p := newFake(t)
			f.captureCode, f.orderVault = tc.captureCode, tc.vault
			r, _ := webhookRequest(t, "good", tc.event)
			got, err := p.ParseWebhook(r)
			switch {
			case tc.ignored:
				assert.ErrorIs(t, err, ErrIgnored)
			case tc.wantErr:
				assert.Error(t, err)
				assert.False(t, errors.Is(err, ErrIgnored))
			default:
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			}
			if tc.requestID != "" {
				assert.Equal(t, tc.requestID, f.requestIDs["/v2/checkout/orders/ORDER1/capture"])
			}
		})
	}
}
