package cardcom

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/payment"
)

// fakeCardcom emulates the v11 endpoints the adapter uses. Handlers get the decoded JSON body.
type fakeCardcom struct {
	t        *testing.T
	mu       sync.Mutex
	calls    map[string][]map[string]any
	handlers map[string]func(body map[string]any) (int, any)
}

func newFake(t *testing.T) (*fakeCardcom, *httptest.Server) {
	f := &fakeCardcom{t: t, calls: map[string][]map[string]any{}, handlers: map[string]func(map[string]any) (int, any){}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method %s, want POST", r.Method)
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("%s: body is not JSON: %v", r.URL.Path, err)
		}
		f.mu.Lock()
		f.calls[r.URL.Path] = append(f.calls[r.URL.Path], body)
		h := f.handlers[r.URL.Path]
		f.mu.Unlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		status, out := h(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeCardcom) on(path string, h func(map[string]any) (int, any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[path] = h
}

func (f *fakeCardcom) last(path string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls[path]
	if len(c) == 0 {
		f.t.Fatalf("%s was not called", path)
	}
	return c[len(c)-1]
}

func (f *fakeCardcom) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls[path])
}

func newProvider(t *testing.T, srv *httptest.Server, mod func(*Config)) *Provider {
	cfg := Config{Terminal: 12345, APIName: "api-name-x", APIPassword: "pw-x", WebhookURL: "https://api.example.test/billing/webhook/cardcom", APIBase: srv.URL}
	if mod != nil {
		mod(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var pid = uuid.Must(uuid.FromString("6f1c1d3a-7c1e-4a51-9a5e-1f2b3c4d5e6f"))

func TestStartCheckout(t *testing.T) {
	f, srv := newFake(t)
	f.on("/api/v11/LowProfile/Create", func(map[string]any) (int, any) {
		return 200, map[string]any{"ResponseCode": 0, "LowProfileId": "lp-1", "Url": "https://secure.cardcom.solutions/External/LowProfile.aspx?x=1"}
	})
	p := newProvider(t, srv, nil)
	co, err := p.StartCheckout(context.Background(), payment.CheckoutRequest{
		PaymentID: pid, Amount: payment.Money{AmountMinor: 4990, Currency: "ILS"}, Description: "Pro, monthly",
		Email: "a@b.test", Country: "IL", SuccessURL: "https://app.test/ok", CancelURL: "https://app.test/cancel",
	})
	if err != nil {
		t.Fatal(err)
	}
	if co.URL != "https://secure.cardcom.solutions/External/LowProfile.aspx?x=1" || co.ProviderRef != "lp-1" {
		t.Fatalf("checkout = %+v", co)
	}
	b := f.last("/api/v11/LowProfile/Create")
	want := map[string]any{
		"TerminalNumber": float64(12345), "ApiName": "api-name-x", "Operation": "ChargeAndCreateToken",
		"ReturnValue": pid.String(), "Amount": 49.9, "ISOCoinId": float64(1), "Language": "he",
		"SuccessRedirectUrl": "https://app.test/ok", "FailedRedirectUrl": "https://app.test/cancel",
		"WebHookUrl": "https://api.example.test/billing/webhook/cardcom", "ProductName": "Pro, monthly",
	}
	for k, v := range want {
		if b[k] != v {
			t.Errorf("%s = %v, want %v", k, b[k], v)
		}
	}
	if _, ok := b["Document"]; ok {
		t.Error("no Document without CARDCOM_DOCUMENTS")
	}
	if _, ok := b["ApiPassword"]; ok {
		t.Error("the API password must not be sent to create a page")
	}
}

func TestStartCheckoutDocumentsAndErrors(t *testing.T) {
	f, srv := newFake(t)
	f.on("/api/v11/LowProfile/Create", func(map[string]any) (int, any) {
		return 200, map[string]any{"ResponseCode": 0, "LowProfileId": "lp-2", "Url": "https://pay.test/2"}
	})
	p := newProvider(t, srv, func(c *Config) { c.Documents = true })
	req := payment.CheckoutRequest{PaymentID: pid, Amount: payment.Money{AmountMinor: 1000, Currency: "usd"}, Description: "Pro",
		Email: "a@b.test", Country: "US", SuccessURL: "https://app.test/ok", CancelURL: "https://app.test/c"}
	if _, err := p.StartCheckout(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	b := f.last("/api/v11/LowProfile/Create")
	if b["ISOCoinId"] != float64(2) || b["Language"] != "en" || b["Amount"] != float64(10) {
		t.Errorf("body = %v", b)
	}
	doc, _ := b["Document"].(map[string]any)
	if doc == nil || doc["Email"] != "a@b.test" || doc["IsSendByEmail"] != true {
		t.Fatalf("Document = %v", b["Document"])
	}

	req.Amount.Currency = "GBP"
	if _, err := p.StartCheckout(context.Background(), req); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Errorf("GBP: err = %v", err)
	}
	req.Amount.Currency = "EUR"
	f.on("/api/v11/LowProfile/Create", func(map[string]any) (int, any) {
		return 200, map[string]any{"ResponseCode": 5033, "Description": "bad terminal"}
	})
	if _, err := p.StartCheckout(context.Background(), req); err == nil || !strings.Contains(err.Error(), "bad terminal") {
		t.Errorf("refused: err = %v", err)
	}
	if b := f.last("/api/v11/LowProfile/Create"); b["ISOCoinId"] != float64(978) {
		t.Errorf("EUR ISOCoinId = %v", b["ISOCoinId"])
	}
}

func lpResult(code int, returnValue string, txCode int) map[string]any {
	return map[string]any{
		"ResponseCode": code, "Description": "desc", "TerminalNumber": 12345, "LowProfileId": "lp-1",
		"ReturnValue": returnValue, "Operation": "ChargeAndCreateToken", "TranzactionId": 777,
		"TokenInfo":       map[string]any{"Token": "tok-abc", "CardMonth": 3, "CardYear": 2029},
		"TranzactionInfo": map[string]any{"ResponseCode": txCode, "Description": "tx desc 4580123412341234", "TranzactionId": 777},
	}
}

func webhook(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/billing/webhook/cardcom", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestParseWebhook(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	var answer map[string]any
	f.on("/api/v11/LowProfile/GetLpResult", func(b map[string]any) (int, any) {
		if b["LowProfileId"] != "lp-1" || b["TerminalNumber"] != float64(12345) || b["ApiName"] != "api-name-x" {
			t.Errorf("GetLpResult body = %v", b)
		}
		return 200, answer
	})

	t.Run("success", func(t *testing.T) {
		answer = lpResult(0, pid.String(), 0)
		// the webhook body claims a failure: only Cardcom's answer counts
		ev, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1","ResponseCode":99,"ReturnValue":"` + pid.String() + `"}`))
		if err != nil {
			t.Fatal(err)
		}
		if ev.Type != payment.CheckoutSucceeded || ev.PaymentID != pid {
			t.Fatalf("event = %+v", ev)
		}
		ref, err := ParseRef(ev.ProviderRef)
		if err != nil || ref.Token != "tok-abc" || ref.Exp != "0329" || ref.Tran != 777 {
			t.Fatalf("ref = %+v (%v) from %q", ref, err, ev.ProviderRef)
		}
	})
	t.Run("form body", func(t *testing.T) {
		answer = lpResult(0, pid.String(), 0)
		r := httptest.NewRequest(http.MethodPost, "/billing/webhook/cardcom?lowprofilecode=lp-1", strings.NewReader(""))
		if ev, err := p.ParseWebhook(r); err != nil || ev.Type != payment.CheckoutSucceeded {
			t.Fatalf("event = %+v, err = %v", ev, err)
		}
	})
	t.Run("declined transaction", func(t *testing.T) {
		answer = lpResult(0, pid.String(), 51)
		ev, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`))
		if err != nil {
			t.Fatal(err)
		}
		if ev.Type != payment.CheckoutFailed || ev.PaymentID != pid || strings.Contains(ev.Message, "4580123412341234") {
			t.Fatalf("event = %+v", ev)
		}
	})
	t.Run("failed deal", func(t *testing.T) {
		answer = lpResult(5100, pid.String(), 0)
		if ev, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`)); err != nil || ev.Type != payment.CheckoutFailed {
			t.Fatalf("event = %+v, err = %v", ev, err)
		}
	})
	t.Run("still open", func(t *testing.T) {
		answer = lpResult(5118, pid.String(), 0)
		if _, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`)); !errors.Is(err, ErrIgnored) {
			t.Fatalf("err = %v, want ErrIgnored", err)
		}
	})
	t.Run("mismatched payment id", func(t *testing.T) {
		answer = lpResult(0, pid.String(), 0)
		other := uuid.Must(uuid.NewV4())
		if _, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1","ReturnValue":"` + other.String() + `"}`)); err == nil {
			t.Fatal("a webhook contradicting Cardcom's answer must be refused")
		}
	})
	t.Run("not our payment", func(t *testing.T) {
		answer = lpResult(0, "order-17", 0)
		if _, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`)); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("other terminal", func(t *testing.T) {
		answer = lpResult(0, pid.String(), 0)
		answer["TerminalNumber"] = 999
		if _, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`)); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("unknown deal", func(t *testing.T) {
		answer = map[string]any{"ResponseCode": 5101, "Description": "low profile not found"}
		if _, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`)); err == nil {
			t.Fatal("an unverified webhook must be an error")
		}
	})
	t.Run("no token", func(t *testing.T) {
		answer = lpResult(0, pid.String(), 0)
		delete(answer, "TokenInfo")
		if _, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`)); err == nil {
			t.Fatal("a charge without a token must not be reported as a success")
		}
	})
	t.Run("verification unreachable", func(t *testing.T) {
		f.on("/api/v11/LowProfile/GetLpResult", func(map[string]any) (int, any) { return 502, map[string]any{} })
		if _, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`)); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("no id", func(t *testing.T) {
		if _, err := p.ParseWebhook(webhook(`{}`)); err == nil {
			t.Fatal("want an error")
		}
	})
}

func TestCharge(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	saved := Ref{Token: "tok-abc", Exp: "0329", Tran: 777}.String()
	req := payment.ChargeRequest{PaymentID: pid, ProviderRef: saved, Amount: payment.Money{AmountMinor: 4990, Currency: "ILS"},
		Description: "Pro, monthly", IdempotencyKey: "sub-1:2027-01-01:0"}

	f.on("/api/v11/Transactions/Transaction", func(map[string]any) (int, any) {
		return 200, map[string]any{"ResponseCode": 0, "TranzactionId": 901}
	})
	r, err := p.Charge(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != payment.StatusSucceeded || r.ProviderRef != "x=901" {
		t.Fatalf("result = %+v", r)
	}
	b := f.last("/api/v11/Transactions/Transaction")
	want := map[string]any{"Token": "tok-abc", "CardExpirationMMYY": "0329", "Amount": 49.9, "ISOCoinId": float64(1),
		"ExternalUniqTranId": "sub-1:2027-01-01:0", "ExternalUniqUniqTranIdResponse": true, "TerminalNumber": float64(12345)}
	for k, v := range want {
		if b[k] != v {
			t.Errorf("%s = %v, want %v", k, b[k], v)
		}
	}

	t.Run("declined", func(t *testing.T) {
		f.on("/api/v11/Transactions/Transaction", func(map[string]any) (int, any) {
			return 200, map[string]any{"ResponseCode": 51, "Description": "סירוב", "TranzactionId": 902}
		})
		r, err := p.Charge(context.Background(), req)
		if err != nil || r.Status != payment.StatusFailed || !strings.Contains(r.Message, "סירוב") {
			t.Fatalf("result = %+v, err = %v", r, err)
		}
	})
	t.Run("network error resolved by lookup", func(t *testing.T) {
		f.on("/api/v11/Transactions/Transaction", func(map[string]any) (int, any) { return 503, map[string]any{} })
		f.on("/api/v11/Transactions/GetTransactionByExternalUniqTran", func(b map[string]any) (int, any) {
			if b["ExternalUniqTranId"] != "sub-1:2027-01-01:0" {
				t.Errorf("lookup body = %v", b)
			}
			return 200, map[string]any{"ResponseCode": 0, "TranzactionId": 903}
		})
		r, err := p.Charge(context.Background(), req)
		if err != nil || r.Status != payment.StatusSucceeded || r.ProviderRef != "x=903" {
			t.Fatalf("result = %+v, err = %v", r, err)
		}
	})
	t.Run("network error, nothing found", func(t *testing.T) {
		f.on("/api/v11/Transactions/GetTransactionByExternalUniqTran", func(map[string]any) (int, any) {
			return 200, map[string]any{"ResponseCode": 5400, "Description": "not found"}
		})
		if _, err := p.Charge(context.Background(), req); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("duplicate code", func(t *testing.T) {
		f.on("/api/v11/Transactions/Transaction", func(map[string]any) (int, any) {
			return 200, map[string]any{"ResponseCode": 608, "Description": "duplicate"}
		})
		f.on("/api/v11/Transactions/GetTransactionByExternalUniqTran", func(map[string]any) (int, any) {
			return 200, map[string]any{"ResponseCode": 0, "TranzactionId": 904}
		})
		if r, err := p.Charge(context.Background(), req); err != nil || r.Status != payment.StatusSucceeded || r.ProviderRef != "x=904" {
			t.Fatalf("result = %+v, err = %v", r, err)
		}
	})
	t.Run("long idempotency key is hashed stably", func(t *testing.T) {
		f.on("/api/v11/Transactions/Transaction", func(map[string]any) (int, any) {
			return 200, map[string]any{"ResponseCode": 0, "TranzactionId": 905}
		})
		long := req
		long.IdempotencyKey = strings.Repeat("k", 80)
		for range 2 {
			if _, err := p.Charge(context.Background(), long); err != nil {
				t.Fatal(err)
			}
		}
		id := f.last("/api/v11/Transactions/Transaction")["ExternalUniqTranId"].(string)
		if len(id) > 50 || id != uniqTranID(long.IdempotencyKey) {
			t.Errorf("ExternalUniqTranId = %q", id)
		}
	})
	t.Run("validation", func(t *testing.T) {
		bad := req
		bad.IdempotencyKey = ""
		if _, err := p.Charge(context.Background(), bad); err == nil {
			t.Error("no key: want an error")
		}
		bad = req
		bad.ProviderRef = "x=1"
		if _, err := p.Charge(context.Background(), bad); err == nil {
			t.Error("no token: want an error")
		}
		bad = req
		bad.Amount.Currency = "JPY"
		if _, err := p.Charge(context.Background(), bad); err == nil {
			t.Error("JPY: want an error")
		}
	})
}

func TestRefund(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	f.on("/api/v11/Transactions/RefundByTransactionId", func(map[string]any) (int, any) {
		return 200, map[string]any{"ResponseCode": 0, "NewTranzactionId": 1001}
	})
	req := payment.RefundRequest{PaymentID: pid, RefundID: uuid.Must(uuid.NewV4()), PaymentRef: Ref{Token: "tok", Exp: "0329", Tran: 777}.String(),
		Amount: payment.Money{AmountMinor: 1250, Currency: "ILS"}, IdempotencyKey: "refund:abc"}
	ref, err := p.Refund(context.Background(), req)
	if err != nil || ref != "x=1001" {
		t.Fatalf("ref = %q, err = %v", ref, err)
	}
	b := f.last("/api/v11/Transactions/RefundByTransactionId")
	want := map[string]any{"ApiName": "api-name-x", "ApiPassword": "pw-x", "TransactionId": float64(777), "PartialSum": 12.5,
		"AllowMultipleRefunds": true, "ExternalRefundDealId": "refund:abc"}
	for k, v := range want {
		if b[k] != v {
			t.Errorf("%s = %v, want %v", k, b[k], v)
		}
	}

	f.on("/api/v11/Transactions/RefundByTransactionId", func(map[string]any) (int, any) {
		return 200, map[string]any{"ResponseCode": 5555, "Description": "already refunded"}
	})
	if _, err := p.Refund(context.Background(), req); err == nil || !strings.Contains(err.Error(), "already refunded") {
		t.Errorf("refused: err = %v", err)
	}
	if n := f.count("/api/v11/Transactions/RefundByTransactionId"); n != 2 {
		t.Errorf("refund calls = %d, a refund is never retried", n)
	}

	noPw := newProvider(t, srv, func(c *Config) { c.APIPassword = "" })
	if _, err := noPw.Refund(context.Background(), req); err == nil || !strings.Contains(err.Error(), "CARDCOM_API_PASSWORD") {
		t.Errorf("no password: err = %v", err)
	}
	bad := req
	bad.PaymentRef = "t=tok&e=0329"
	if _, err := p.Refund(context.Background(), bad); err == nil {
		t.Error("no transaction id: want an error")
	}
	bad = req
	bad.Amount.AmountMinor = 0
	if _, err := p.Refund(context.Background(), bad); err == nil {
		t.Error("zero amount: want an error")
	}
}

func TestFactory(t *testing.T) {
	for _, k := range []string{"CARDCOM_TERMINAL", "CARDCOM_API_NAME", "CARDCOM_API_PASSWORD", "CARDCOM_WEBHOOK_URL", "CARDCOM_API_BASE", "CARDCOM_DOCUMENTS", "CARDCOM_TEST", "CARDCOM_LANGUAGE"} {
		t.Setenv(k, "")
	}
	t.Setenv("PAYMENT_PROVIDER", "cardcom")
	t.Setenv("BILLING_LIVE", "")
	if _, err := payment.FromEnv(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
	t.Setenv("CARDCOM_TERMINAL", "abc")
	if _, err := FromEnv(); err == nil || errors.Is(err, ErrNotConfigured) {
		t.Fatalf("bad terminal is a misconfiguration: err = %v", err)
	}
	t.Setenv("CARDCOM_TERMINAL", "1000")
	if _, err := FromEnv(); err == nil || errors.Is(err, ErrNotConfigured) {
		t.Fatalf("partly configured (no API name) is a misconfiguration: err = %v", err)
	}

	t.Setenv("CARDCOM_TERMINAL", "1000")
	t.Setenv("CARDCOM_API_NAME", "n")
	t.Setenv("CARDCOM_WEBHOOK_URL", "https://api.example.test/billing/webhook/cardcom")
	p, err := payment.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != Name || !p.Test() {
		t.Errorf("name %q, test %v: the public test terminal is a test provider", p.Name(), p.Test())
	}
	t.Setenv("BILLING_LIVE", "true")
	if _, err := payment.FromEnv(); err == nil {
		t.Error("the test terminal must refuse to start when BILLING_LIVE=true")
	}

	t.Setenv("BILLING_LIVE", "")
	t.Setenv("CARDCOM_TERMINAL", "12345")
	if p, err := FromEnv(); err != nil || p.Test() {
		t.Errorf("real terminal: test = %v, err = %v", p != nil && p.Test(), err)
	}
	t.Setenv("CARDCOM_TEST", "true")
	if p, err := FromEnv(); err != nil || !p.Test() {
		t.Errorf("CARDCOM_TEST: err = %v", err)
	}
}

func TestRefRoundTrip(t *testing.T) {
	in := Ref{Token: "a&b=c d", Exp: "1231", Tran: 42}
	out, err := ParseRef(in.String())
	if err != nil || out != in {
		t.Fatalf("%+v → %q → %+v (%v)", in, in.String(), out, err)
	}
	if _, err := ParseRef("x=notanumber"); err == nil {
		t.Error("want an error")
	}
	if got := mmyy(3, 2029); got != "0329" {
		t.Errorf("mmyy = %q", got)
	}
	if got := mmyy(12, 29); got != "1229" {
		t.Errorf("mmyy two-digit year = %q", got)
	}
	if got := safe("card 4580 1234 1234 1234 refused"); strings.Contains(got, "1234") {
		t.Errorf("safe = %q", got)
	}
}

// Without CARDCOM_WEBHOOK_URL the page reports to the URL billing computed; with neither, no page.
func TestStartCheckoutWebhookURLFromBilling(t *testing.T) {
	f, srv := newFake(t)
	f.on("/api/v11/LowProfile/Create", func(map[string]any) (int, any) {
		return 200, map[string]any{"ResponseCode": 0, "LowProfileId": "lp-1", "Url": "https://secure.cardcom.solutions/x"}
	})
	p := newProvider(t, srv, func(c *Config) { c.WebhookURL = "" })
	req := payment.CheckoutRequest{
		PaymentID: pid, Amount: payment.Money{AmountMinor: 4990, Currency: "ILS"}, Description: "Pro, monthly",
		SuccessURL: "https://app.test/ok", CancelURL: "https://app.test/cancel",
		WebhookURL: "https://api.billing.test/billing/webhook/cardcom",
	}
	if _, err := p.StartCheckout(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := f.last("/api/v11/LowProfile/Create")["WebHookUrl"]; got != req.WebhookURL {
		t.Errorf("WebHookUrl = %v, want billing's %s", got, req.WebhookURL)
	}
	req.WebhookURL = ""
	if _, err := p.StartCheckout(context.Background(), req); err == nil {
		t.Error("a page without any webhook URL must be refused")
	}
}
