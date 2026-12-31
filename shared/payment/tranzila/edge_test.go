package tranzila

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/payment"
)

// Error and edge cases of the adapter, against httptest servers only.

func rawServer(t *testing.T, status int, body string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPostAnswers(t *testing.T) {
	ctx := context.Background()
	var out apiError

	p := newProvider(t, rawServer(t, http.StatusOK, `<html/>`), nil)
	err := p.post(ctx, "/x", map[string]any{}, &out)
	assert.ErrorIs(t, err, errAmbiguous)
	assert.ErrorContains(t, err, "unreadable answer")

	p = newProvider(t, rawServer(t, http.StatusUnauthorized, `{"error_code":20001,"message":"auth failed for 4580123412341234"}`), nil)
	err = p.post(ctx, "/x", map[string]any{}, &out)
	assert.False(t, errors.Is(err, errAmbiguous))
	assert.ErrorContains(t, err, "refused (HTTP 401, code 20001)")
	assert.NotContains(t, err.Error(), "4580123412341234", "digit runs are masked")

	p = newProvider(t, rawServer(t, http.StatusInternalServerError, ``), nil)
	assert.ErrorIs(t, p.post(ctx, "/x", map[string]any{}, &out), errAmbiguous)

	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	p = newProvider(t, srv, nil)
	err = p.post(ctx, "/x", map[string]any{}, &out)
	assert.ErrorIs(t, err, errAmbiguous)
	assert.NotContains(t, err.Error(), testSecret)
}

func TestRefsAndCheckoutRefs(t *testing.T) {
	_, err := ParseRef("%zz")
	assert.ErrorContains(t, err, "unreadable provider reference")
	_, err = ParseRef("x=abc")
	assert.ErrorContains(t, err, "unreadable transaction index")
	assert.Equal(t, "", mmyy(0, 2029))
	assert.Equal(t, "", mmyy(13, 2029))
	assert.Equal(t, "0129", mmyy(1, 2029))

	_, srv := newFake(t)
	p := newProvider(t, srv, nil)
	good := p.checkoutRef(pid, payment.Money{AmountMinor: 100, Currency: "ils"})
	id, m, err := p.parseCheckoutRef(good)
	require.NoError(t, err)
	assert.Equal(t, pid, id)
	assert.Equal(t, payment.Money{AmountMinor: 100, Currency: "ILS"}, m)
	parts := strings.Split(good, ".")
	for _, bad := range []string{
		"", "lnk1.x", "lnk2." + strings.Join(parts[1:], "."),
		"lnk1.not-a-uuid." + strings.Join(parts[2:], "."),
		"lnk1." + parts[1] + ".abc." + parts[3] + "." + parts[4],
	} {
		_, _, err := p.parseCheckoutRef(bad)
		assert.ErrorContains(t, err, "not an lnk.by checkout", bad)
	}
	other := newProvider(t, srv, func(c *Config) { c.Secret = "another-secret" })
	_, _, err = other.parseCheckoutRef(good)
	assert.ErrorContains(t, err, "signature", "signed with another secret")
}

func TestParseWebhookUnreadable(t *testing.T) {
	_, srv := newFake(t)
	p := newProvider(t, srv, nil)
	r := httptest.NewRequest(http.MethodPost, "/billing/webhook/tranzila", strings.NewReader("index=%zz"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, err := p.ParseWebhook(r)
	assert.ErrorContains(t, err, "unreadable notify")

	// the lookup itself fails: an error (Tranzila retries the notify)
	p = newProvider(t, rawServer(t, http.StatusBadGateway, ``), nil)
	_, err = p.ParseWebhook(notify(url.Values{"index": {"5"}}))
	require.Error(t, err)
	assert.False(t, errors.Is(err, payment.ErrIgnored))
}

func TestChargeEdges(t *testing.T) {
	ctx := context.Background()
	card := Ref{Token: "tok", Exp: "0329"}.String()
	req := payment.ChargeRequest{PaymentID: pid, ProviderRef: card, IdempotencyKey: "k", Amount: payment.Money{AmountMinor: 100, Currency: "ILS"}}

	_, srv := newFake(t)
	p := newProvider(t, srv, nil)
	r := req
	r.ProviderRef = "%zz"
	_, err := p.Charge(ctx, r)
	assert.ErrorContains(t, err, "unreadable provider reference")
	r = req
	r.ProviderRef = Ref{Token: "tok", Exp: "13"}.String()
	_, err = p.Charge(ctx, r)
	assert.ErrorContains(t, err, "no saved card")
	r = req
	r.Amount.AmountMinor = 0
	_, err = p.Charge(ctx, r)
	assert.Error(t, err)

	// ambiguous and the search finds nothing (the search fails too): an error, billing retries
	p = newProvider(t, rawServer(t, http.StatusServiceUnavailable, ``), nil)
	_, err = p.Charge(ctx, req)
	assert.ErrorIs(t, err, errAmbiguous)

	// a clear refusal: returned as is
	p = newProvider(t, rawServer(t, http.StatusBadRequest, `{"error_code":1,"message":"bad"}`), nil)
	_, err = p.Charge(ctx, req)
	require.Error(t, err)
	assert.False(t, errors.Is(err, errAmbiguous))
}

func TestChargeDeclinedCodes(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	req := payment.ChargeRequest{PaymentID: pid, ProviderRef: Ref{Token: "tok", Exp: "0329"}.String(), IdempotencyKey: "k", Amount: payment.Money{AmountMinor: 100, Currency: "ILS"}}

	f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
		return 200, map[string]any{"error_code": 0, "message": "Success", "transaction_result": map[string]any{"processor_response_code": "033"}}
	})
	res, err := p.Charge(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, payment.Result{Status: payment.StatusFailed, Message: "Tranzila: declined (code 033)"}, res, `"Success" with a decline code is a decline`)

	// a duplicate the search can't find: a failure with Tranzila's message
	f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
		return 200, map[string]any{"error_code": 20999, "message": "This payment has already been made"}
	})
	f.on("/v1/transactions", func(map[string]any) (int, any) { return 200, map[string]any{"transactions": []any{}} })
	res, err = p.Charge(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, payment.StatusFailed, res.Status)
	assert.Contains(t, res.Message, "already been made")
	assert.Equal(t, 1, f.count("/v1/transactions"), "one page searched")
	item := f.last("/v1/transaction/credit_card/create")["items"].([]any)[0].(map[string]any)
	assert.Equal(t, "lnk.by subscription", item["name"], "no description: a generic item name")
}

func TestRefundEdges(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	ref := Ref{Token: "tok", Exp: "0329", Tran: 41044, Auth: "0587923"} // no terminal: the token terminal
	req := payment.RefundRequest{RefundID: uuid.Must(uuid.NewV4()), PaymentRef: ref.String(), IdempotencyKey: "k", Amount: payment.Money{AmountMinor: 100, Currency: "ILS"}}

	r := req
	r.Amount.AmountMinor = -5
	_, err := p.Refund(context.Background(), r)
	assert.Error(t, err)
	r = req
	r.PaymentRef = "%zz"
	_, err = p.Refund(context.Background(), r)
	assert.ErrorContains(t, err, "unreadable provider reference")

	// the call itself fails
	_, err = p.Refund(context.Background(), req)
	require.Error(t, err)
	assert.Equal(t, "lnktok", f.last("/v1/transaction/credit_card/create")["terminal_name"])

	// approved with error code 0 but a decline code
	f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
		return 200, map[string]any{"error_code": 0, "transaction_result": map[string]any{"processor_response_code": "051"}}
	})
	_, err = p.Refund(context.Background(), req)
	assert.ErrorContains(t, err, "refund refused: Tranzila: declined (code 051)")

	// numbers or strings for ids (flex)
	f.on("/v1/transaction/credit_card/create", func(map[string]any) (int, any) {
		return 200, map[string]any{"error_code": 0, "transaction_result": map[string]any{"processor_response_code": "0", "transaction_id": "7001", "auth_number": nil}}
	})
	out, err := p.Refund(context.Background(), req)
	require.NoError(t, err)
	got, err := ParseRef(out)
	require.NoError(t, err)
	assert.Equal(t, Ref{Tran: 7001, Terminal: "lnktok"}, got)
}

func TestCheckoutLangAndHandshakeErrors(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, func(c *Config) { c.Lang = "ru" })
	co, err := p.StartCheckout(context.Background(), checkoutReq())
	require.NoError(t, err)
	u, err := url.Parse(co.URL)
	require.NoError(t, err)
	assert.Equal(t, "ru", u.Query().Get("lang"), "TRANZILA_LANG wins over the country")

	req := checkoutReq()
	req.Country = "US"
	p = newProvider(t, srv, nil)
	co, err = p.StartCheckout(context.Background(), req)
	require.NoError(t, err)
	u, _ = url.Parse(co.URL)
	assert.False(t, u.Query().Has("lang"), "outside Israel: the page's default")

	p = newProvider(t, srv, func(c *Config) { c.Handshake = true })
	_, err = p.StartCheckout(context.Background(), checkoutReq())
	require.Error(t, err, "the handshake endpoint isn't answering")
	f.on("/v2/handshake/create", func(map[string]any) (int, any) { return 200, map[string]any{"error_code": 0, "thtk": ""} })
	_, err = p.StartCheckout(context.Background(), checkoutReq())
	assert.ErrorContains(t, err, "handshake refused")

	req = checkoutReq()
	req.Amount.AmountMinor = 0
	_, err = p.StartCheckout(context.Background(), req)
	assert.Error(t, err)
}
