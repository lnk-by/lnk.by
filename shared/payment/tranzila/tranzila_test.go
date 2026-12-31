package tranzila

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/payment"
)

const (
	testAppKey = "app-key-x"
	testSecret = "secret-x"
)

var (
	pid     = uuid.Must(uuid.FromString("6f1c1d3a-7c1e-4a51-9a5e-1f2b3c4d5e6f"))
	fixedAt = time.Date(2027, 1, 15, 10, 0, 0, 0, time.UTC)
)

// fakeTranzila emulates the API endpoints the adapter uses and checks the auth headers on each call.
type fakeTranzila struct {
	t        *testing.T
	mu       sync.Mutex
	calls    map[string][]map[string]any
	handlers map[string]func(body map[string]any) (int, any)
}

func newFake(t *testing.T) (*fakeTranzila, *httptest.Server) {
	f := &fakeTranzila{t: t, calls: map[string][]map[string]any{}, handlers: map[string]func(map[string]any) (int, any){}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r.Header)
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

// checkAuth recomputes the documented token: hex(HMAC-SHA256(key = secret+time+nonce, msg = app key)).
func checkAuth(t *testing.T, h http.Header) {
	t.Helper()
	ts, nonce := h.Get("X-tranzila-api-request-time"), h.Get("X-tranzila-api-nonce")
	if h.Get("X-tranzila-api-app-key") != testAppKey {
		t.Errorf("app key header = %q", h.Get("X-tranzila-api-app-key"))
	}
	if ts != "1800007200" {
		t.Errorf("request time = %q", ts)
	}
	if len(nonce) != 80 {
		t.Errorf("nonce length = %d, want 80 hex characters", len(nonce))
	}
	mac := hmac.New(sha256.New, []byte(testSecret+ts+nonce))
	mac.Write([]byte(testAppKey))
	if got, want := h.Get("X-tranzila-api-access-token"), hex.EncodeToString(mac.Sum(nil)); got != want {
		t.Errorf("access token = %q, want %q", got, want)
	}
	for k, v := range h {
		if strings.Contains(strings.Join(v, ""), testSecret) {
			t.Errorf("header %s carries the secret", k)
		}
	}
}

func (f *fakeTranzila) on(path string, h func(map[string]any) (int, any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[path] = h
}

func (f *fakeTranzila) last(path string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls[path]
	if len(c) == 0 {
		f.t.Fatalf("%s was not called", path)
	}
	return c[len(c)-1]
}

func (f *fakeTranzila) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls[path])
}

func newProvider(t *testing.T, srv *httptest.Server, mod func(*Config)) *Provider {
	cfg := Config{Terminal: "lnkpage", TokenTerminal: "lnktok", AppKey: testAppKey, Secret: testSecret,
		NotifyURL: "https://api.example.test/billing/webhook/tranzila", APIBase: srv.URL, DirectBase: "https://direct.example.test",
		Now: func() time.Time { return fixedAt }}
	if mod != nil {
		mod(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func checkoutReq() payment.CheckoutRequest {
	return payment.CheckoutRequest{PaymentID: pid, Amount: payment.Money{AmountMinor: 4990, Currency: "ILS"}, Description: "Pro, monthly",
		Email: "a@b.test", Country: "IL", SuccessURL: "https://app.test/ok", CancelURL: "https://app.test/cancel"}
}

func TestStartCheckout(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	co, err := p.StartCheckout(context.Background(), checkoutReq())
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(co.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "direct.example.test" || u.Path != "/lnkpage/iframenew.php" {
		t.Fatalf("url = %s", co.URL)
	}
	q := u.Query()
	want := map[string]string{"sum": "49.90", "currency": "1", "tranmode": "AK", "cred_type": "1", "lang": "il",
		"success_url_address": "https://app.test/ok", "fail_url_address": "https://app.test/cancel",
		"notify_url_address": "https://api.example.test/billing/webhook/tranzila", "email": "a@b.test", "pdesc": "Pro, monthly"}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, q.Get(k), v)
		}
	}
	gotPid, m, err := p.parseCheckoutRef(q.Get("DCdisable"))
	if err != nil || gotPid != pid || m.AmountMinor != 4990 || m.Currency != "ILS" {
		t.Errorf("DCdisable %q → %v %+v %v", q.Get("DCdisable"), gotPid, m, err)
	}
	if q.Has("thtk") || f.count("/v2/handshake/create") != 0 {
		t.Error("no handshake unless TRANZILA_HANDSHAKE")
	}
	for _, s := range []string{testSecret, testAppKey} {
		if strings.Contains(co.URL, s) {
			t.Errorf("the page URL carries a credential")
		}
	}

	// currencies
	for cur, code := range map[string]string{"USD": "2", "eur": "978"} {
		req := checkoutReq()
		req.Amount.Currency = cur
		req.Country = "US"
		co, err := p.StartCheckout(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(co.URL)
		if u.Query().Get("currency") != code || u.Query().Has("lang") {
			t.Errorf("%s: %s", cur, co.URL)
		}
	}
	req := checkoutReq()
	req.Amount.Currency = "GBP"
	if _, err := p.StartCheckout(context.Background(), req); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Errorf("GBP: err = %v", err)
	}
}

func TestStartCheckoutHandshake(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, func(c *Config) { c.Handshake = true })
	f.on("/v2/handshake/create", func(map[string]any) (int, any) {
		return 200, map[string]any{"error_code": 0, "message": "Success", "thtk": "thtk-1"}
	})
	co, err := p.StartCheckout(context.Background(), checkoutReq())
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(co.URL)
	if u.Query().Get("thtk") != "thtk-1" {
		t.Errorf("url = %s", co.URL)
	}
	b := f.last("/v2/handshake/create")
	if b["terminal_name"] != "lnkpage" || b["sum"] != 49.9 {
		t.Errorf("handshake body = %v", b)
	}
	f.on("/v2/handshake/create", func(map[string]any) (int, any) {
		return 200, map[string]any{"error_code": 77, "message": "handshake disabled"}
	})
	if _, err := p.StartCheckout(context.Background(), checkoutReq()); err == nil {
		t.Error("a refused handshake must fail the checkout")
	}
}

func notify(form url.Values) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/billing/webhook/tranzila", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestParseWebhook(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	ref := p.checkoutRef(pid, payment.Money{AmountMinor: 4990, Currency: "ILS"})
	var rec map[string]any
	f.on("/v1/transactions", func(b map[string]any) (int, any) {
		if b["terminal_name"] != "lnkpage" || b["transaction_index"] != float64(41044) {
			t.Errorf("lookup body = %v", b)
		}
		if rec == nil {
			return 200, map[string]any{"transactions": []any{}, "rows": 0}
		}
		return 200, map[string]any{"transactions": []any{rec}, "rows": 1}
	})
	good := func() map[string]any {
		return map[string]any{"index": "41044", "amount": "49.90", "currency": "1", "credit_card_token": "tok-abc",
			"expiration_month": "3", "expiration_year": "29", "authorization_number": "0587923",
			"processor_response_code": "000", "txn_type": "debit", "user_defined_20": ref}
	}
	// the notify claims success with another amount: only the looked-up record counts
	claim := url.Values{"index": {"41044"}, "Response": {"000"}, "sum": {"1"}, "DCdisable": {ref}}

	t.Run("success", func(t *testing.T) {
		rec = good()
		ev, err := p.ParseWebhook(notify(claim))
		if err != nil {
			t.Fatal(err)
		}
		if ev.Type != payment.CheckoutSucceeded || ev.PaymentID != pid {
			t.Fatalf("event = %+v", ev)
		}
		r, err := ParseRef(ev.ProviderRef)
		want := Ref{Token: "tok-abc", Exp: "0329", Tran: 41044, Auth: "0587923", Terminal: "lnkpage"}
		if err != nil || r != want {
			t.Fatalf("ref = %+v, want %+v", r, want)
		}
	})
	t.Run("query string notify", func(t *testing.T) {
		rec = good()
		r := httptest.NewRequest(http.MethodGet, "/billing/webhook/tranzila?index=41044", nil)
		if ev, err := p.ParseWebhook(r); err != nil || ev.Type != payment.CheckoutSucceeded {
			t.Fatalf("event = %+v, err = %v", ev, err)
		}
	})
	t.Run("declined attempt", func(t *testing.T) {
		rec = good()
		rec["processor_response_code"] = "004"
		if _, err := p.ParseWebhook(notify(claim)); !errors.Is(err, ErrIgnored) {
			t.Fatalf("err = %v, want ErrIgnored", err)
		}
	})
	t.Run("tampered amount", func(t *testing.T) {
		rec = good()
		rec["amount"] = "1.00"
		if _, err := p.ParseWebhook(notify(claim)); err == nil || !strings.Contains(err.Error(), "refund") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("other currency", func(t *testing.T) {
		rec = good()
		rec["currency"] = "USD"
		if _, err := p.ParseWebhook(notify(claim)); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("mismatched payment id", func(t *testing.T) {
		rec = good()
		other := p.checkoutRef(uuid.Must(uuid.NewV4()), payment.Money{AmountMinor: 4990, Currency: "ILS"})
		c := url.Values{"index": {"41044"}, "DCdisable": {other}}
		if _, err := p.ParseWebhook(notify(c)); err == nil {
			t.Fatal("a notify contradicting the record must be refused")
		}
	})
	t.Run("forged reference", func(t *testing.T) {
		rec = good()
		rec["user_defined_20"] = strings.Replace(ref, ".4990.", ".100.", 1)
		if _, err := p.ParseWebhook(notify(url.Values{"index": {"41044"}})); err == nil || !strings.Contains(err.Error(), "signature") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("not our transaction", func(t *testing.T) {
		rec = good()
		rec["user_defined_20"] = ""
		if _, err := p.ParseWebhook(notify(url.Values{"index": {"41044"}})); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("no token", func(t *testing.T) {
		rec = good()
		rec["credit_card_token"] = ""
		if _, err := p.ParseWebhook(notify(claim)); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("unverified", func(t *testing.T) {
		rec = nil
		if _, err := p.ParseWebhook(notify(claim)); err == nil {
			t.Fatal("a transaction the lookup doesn't return must be an error")
		}
	})
	t.Run("no index", func(t *testing.T) {
		if _, err := p.ParseWebhook(notify(url.Values{"Response": {"000"}})); err == nil {
			t.Fatal("want an error")
		}
	})
}

func TestCharge(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	saved := Ref{Token: "tok-abc", Exp: "0329", Tran: 41044, Auth: "0587923", Terminal: "lnkpage"}.String()
	req := payment.ChargeRequest{PaymentID: pid, ProviderRef: saved, Amount: payment.Money{AmountMinor: 4990, Currency: "ILS"},
		Description: "Pro, monthly", IdempotencyKey: "sub-1:2027-01-01:0"}

	f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
		return 200, map[string]any{"error_code": 0, "message": "success",
			"transaction_result": map[string]any{"processor_response_code": "000", "transaction_id": 5001, "auth_number": "0012345"}}
	})
	r, err := p.Charge(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := ParseRef(r.ProviderRef)
	if r.Status != payment.StatusSucceeded || got != (Ref{Token: "tok-abc", Exp: "0329", Tran: 5001, Auth: "0012345", Terminal: "lnktok"}) {
		t.Fatalf("result = %+v (%+v)", r, got)
	}
	b := f.last("/v1/transaction/credit_card/create")
	want := map[string]any{"terminal_name": "lnktok", "txn_type": "debit", "txn_currency_code": "ILS", "card_number": "tok-abc",
		"expire_month": float64(3), "expire_year": float64(2029)}
	for k, v := range want {
		if b[k] != v {
			t.Errorf("%s = %v, want %v", k, b[k], v)
		}
	}
	items, _ := b["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["unit_price"] != 49.9 || items[0].(map[string]any)["price_type"] != "G" {
		t.Errorf("items = %v", b["items"])
	}
	udfs, _ := b["user_defined_fields"].([]any)
	if len(udfs) != 1 || udfs[0].(map[string]any)["name"] != "DCdisable" || udfs[0].(map[string]any)["value"] != "lnk.c.sub-1:2027-01-01:0" {
		t.Errorf("user_defined_fields = %v", b["user_defined_fields"])
	}
	if _, ok := b["cvv"]; ok {
		t.Error("no CVV on a token charge")
	}

	t.Run("declined", func(t *testing.T) {
		f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
			return 200, map[string]any{"error_code": 0, "message": "card 4580458045804580 declined",
				"transaction_result": map[string]any{"processor_response_code": "004", "transaction_id": 5002}}
		})
		r, err := p.Charge(context.Background(), req)
		if err != nil || r.Status != payment.StatusFailed || !strings.Contains(r.Message, "004") || strings.Contains(r.Message, "4580458045804580") {
			t.Fatalf("result = %+v, err = %v", r, err)
		}
	})
	t.Run("application error", func(t *testing.T) {
		f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
			return 200, map[string]any{"error_code": 20111, "message": "Provided token check failure"}
		})
		r, err := p.Charge(context.Background(), req)
		if err != nil || r.Status != payment.StatusFailed || !strings.Contains(r.Message, "20111") {
			t.Fatalf("result = %+v, err = %v", r, err)
		}
	})
	lookupWith := func(dc string) func(map[string]any) (int, any) {
		return func(b map[string]any) (int, any) {
			if b["terminal_name"] != "lnktok" || b["transaction_start_date"] != "2027-01-14" || b["transaction_end_date"] != "2027-01-16" {
				t.Errorf("search body = %v", b)
			}
			return 200, map[string]any{"transactions": []any{
				map[string]any{"index": "4999", "user_defined_20": "lnk.c.other", "processor_response_code": "000"},
				map[string]any{"index": "5003", "user_defined_20": dc, "processor_response_code": "000", "authorization_number": "0777"},
			}}
		}
	}
	t.Run("network error resolved by search", func(t *testing.T) {
		f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) { return 502, map[string]any{} })
		f.on("/v1/transactions", lookupWith("lnk.c.sub-1:2027-01-01:0"))
		r, err := p.Charge(context.Background(), req)
		got, _ := ParseRef(r.ProviderRef)
		if err != nil || r.Status != payment.StatusSucceeded || got.Tran != 5003 || got.Auth != "0777" || got.Token != "tok-abc" {
			t.Fatalf("result = %+v, err = %v", r, err)
		}
	})
	t.Run("network error, nothing found", func(t *testing.T) {
		f.on("/v1/transactions", lookupWith("lnk.c.someone-else"))
		if _, err := p.Charge(context.Background(), req); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("duplicate answer resolved by search", func(t *testing.T) {
		f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
			return 200, map[string]any{"error_code": 1, "message": "This payment has already been made, please contact the business"}
		})
		f.on("/v1/transactions", lookupWith("lnk.c.sub-1:2027-01-01:0"))
		if r, err := p.Charge(context.Background(), req); err != nil || r.Status != payment.StatusSucceeded {
			t.Fatalf("result = %+v, err = %v", r, err)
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
	f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
		return 200, map[string]any{"error_code": 0, "transaction_result": map[string]any{"processor_response_code": "000", "transaction_id": 6001, "auth_number": 1234}}
	})
	req := payment.RefundRequest{PaymentID: pid, RefundID: uuid.Must(uuid.NewV4()),
		PaymentRef: Ref{Token: "tok-abc", Exp: "0329", Tran: 41044, Auth: "0587923", Terminal: "lnkpage"}.String(),
		Amount:     payment.Money{AmountMinor: 1250, Currency: "ILS"}, IdempotencyKey: "refund:abc"}
	ref, err := p.Refund(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := ParseRef(ref); got.Tran != 6001 || got.Auth != "1234" || got.Token != "" {
		t.Errorf("refund ref = %q", ref)
	}
	b := f.last("/v1/transaction/credit_card/create")
	want := map[string]any{"terminal_name": "lnkpage", "txn_type": "credit", "reference_txn_id": float64(41044),
		"authorization_number": "0587923", "card_number": "tok-abc", "expire_month": float64(3), "expire_year": float64(2029), "txn_currency_code": "ILS"}
	for k, v := range want {
		if b[k] != v {
			t.Errorf("%s = %v, want %v", k, b[k], v)
		}
	}
	if items, _ := b["items"].([]any); len(items) != 1 || items[0].(map[string]any)["unit_price"] != 12.5 {
		t.Errorf("items = %v", b["items"])
	}
	if udfs, _ := b["user_defined_fields"].([]any); len(udfs) != 1 || udfs[0].(map[string]any)["value"] != "lnk.r.refund:abc" {
		t.Errorf("user_defined_fields = %v", b["user_defined_fields"])
	}

	f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
		return 200, map[string]any{"error_code": 23002, "message": "Already Credited this transaction id"}
	})
	if _, err := p.Refund(context.Background(), req); err == nil || !strings.Contains(err.Error(), "Already Credited") {
		t.Errorf("refused: err = %v", err)
	}
	if n := f.count("/v1/transaction/credit_card/create"); n != 2 {
		t.Errorf("calls = %d, a refund is never retried", n)
	}
	bad := req
	bad.PaymentRef = "x=41044"
	if _, err := p.Refund(context.Background(), bad); err == nil {
		t.Error("incomplete reference: want an error")
	}
	bad = req
	bad.IdempotencyKey = ""
	if _, err := p.Refund(context.Background(), bad); err == nil {
		t.Error("no key: want an error")
	}
}

func TestFactory(t *testing.T) {
	for _, k := range []string{"TRANZILA_TERMINAL", "TRANZILA_TOKEN_TERMINAL", "TRANZILA_APP_KEY", "TRANZILA_SECRET", "TRANZILA_NOTIFY_URL",
		"TRANZILA_HANDSHAKE", "TRANZILA_API_BASE", "TRANZILA_DIRECT_BASE", "TRANZILA_TEST", "TRANZILA_LANG"} {
		t.Setenv(k, "")
	}
	t.Setenv("PAYMENT_PROVIDER", "tranzila")
	t.Setenv("BILLING_LIVE", "")
	if _, err := payment.FromEnv(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
	t.Setenv("TRANZILA_TERMINAL", "lnkpage")
	t.Setenv("TRANZILA_APP_KEY", "k")
	t.Setenv("TRANZILA_SECRET", "s")
	p, err := payment.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != Name || p.Test() {
		t.Errorf("name %q, test %v", p.Name(), p.Test())
	}
	if tp := p.(*Provider); tp.cfg.TokenTerminal != "lnkpage" || tp.cfg.APIBase != DefaultAPIBase || tp.cfg.DirectBase != DefaultDirectBase {
		t.Errorf("defaults = %+v", tp.cfg.TokenTerminal)
	}
	t.Setenv("TRANZILA_TEST", "true")
	if p, err := payment.FromEnv(); err != nil || !p.Test() {
		t.Errorf("TRANZILA_TEST: err = %v", err)
	}
	t.Setenv("BILLING_LIVE", "true")
	if _, err := payment.FromEnv(); err == nil {
		t.Error("a test terminal must refuse to start when BILLING_LIVE=true")
	}
	t.Setenv("BILLING_LIVE", "")
	t.Setenv("TRANZILA_TERMINAL", "bad/name")
	if _, err := FromEnv(); err == nil || errors.Is(err, ErrNotConfigured) {
		t.Errorf("bad terminal: err = %v", err)
	}
}

func TestHelpers(t *testing.T) {
	for in, want := range map[string]int64{"10": 1000, "10.5": 1050, "10.50": 1050, "10.500": 1050, "0.01": 1} {
		if got, ok := minor(in, "ILS"); !ok || got != want {
			t.Errorf("minor(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "abc", "-5", "1.005", "1,00"} {
		if _, ok := minor(in, "ILS"); ok {
			t.Errorf("minor(%q) should fail", in)
		}
	}
	if !sameCurrency("1", "ILS") || !sameCurrency("ILS", "ils") || !sameCurrency("978", "EUR") || sameCurrency("2", "ILS") {
		t.Error("sameCurrency")
	}
	in := Ref{Token: "a&b", Exp: "1231", Tran: 9, Auth: "007", Terminal: "t"}
	if out, err := ParseRef(in.String()); err != nil || out != in {
		t.Errorf("ref round trip: %+v %v", out, err)
	}
	if m, y, ok := expiry("0329"); !ok || m != 3 || y != 2029 {
		t.Errorf("expiry = %d %d %v", m, y, ok)
	}
	if _, _, ok := expiry("1329"); ok {
		t.Error("month 13")
	}
	long := dcValue("c", strings.Repeat("k", 300))
	if len(long) > 254 || long != dcValue("c", strings.Repeat("k", 300)) {
		t.Errorf("dcValue long = %q", long)
	}
}

// Without TRANZILA_NOTIFY_URL the page notifies the URL billing computed.
func TestStartCheckoutNotifyURLFromBilling(t *testing.T) {
	_, srv := newFake(t)
	p := newProvider(t, srv, func(c *Config) { c.NotifyURL = "" })
	req := checkoutReq()
	req.WebhookURL = "https://api.billing.test/billing/webhook/tranzila"
	co, err := p.StartCheckout(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(co.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Query().Get("notify_url_address"); got != req.WebhookURL {
		t.Errorf("notify_url_address = %q, want billing's %q", got, req.WebhookURL)
	}
}
