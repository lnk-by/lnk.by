package cardcom

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/payment"
)

// Error and edge cases of the adapter, against httptest servers only.

// rawServer answers every call with the given status and raw body.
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
	var out errorInfo

	p := newProvider(t, rawServer(t, http.StatusOK, `<html>maintenance</html>`), nil)
	err := p.post(ctx, "/x", map[string]any{}, &out)
	assert.ErrorIs(t, err, errAmbiguous, "an unreadable 200: the outcome is unknown")
	assert.ErrorContains(t, err, "unreadable answer")

	p = newProvider(t, rawServer(t, http.StatusBadRequest, `{"ResponseCode":5034,"Description":"invalid terminal"}`), nil)
	err = p.post(ctx, "/x", map[string]any{}, &out)
	assert.False(t, errors.Is(err, errAmbiguous), "a 4xx is a clear refusal")
	assert.ErrorContains(t, err, "refused (HTTP 400, code 5034): invalid terminal")

	p = newProvider(t, rawServer(t, http.StatusServiceUnavailable, ``), nil)
	assert.ErrorIs(t, p.post(ctx, "/x", map[string]any{}, &out), errAmbiguous)

	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	p = newProvider(t, srv, nil)
	err = p.post(ctx, "/x", map[string]any{}, &out)
	assert.ErrorIs(t, err, errAmbiguous, "unreachable")
	assert.NotContains(t, err.Error(), "pw-x", "no credentials in the error")
}

func TestChargeAmbiguousWithoutLookupAnswer(t *testing.T) {
	// the charge call fails ambiguously and the lookup can't find it either: an error, so billing retries
	p := newProvider(t, rawServer(t, http.StatusBadGateway, ``), nil)
	_, err := p.Charge(context.Background(), payment.ChargeRequest{PaymentID: pid, ProviderRef: Ref{Token: "tok", Exp: "0329"}.String(),
		Amount: payment.Money{AmountMinor: 100, Currency: "ILS"}, IdempotencyKey: "k"})
	assert.ErrorIs(t, err, errAmbiguous)

	// a clear refusal is returned as is (no lookup)
	p = newProvider(t, rawServer(t, http.StatusForbidden, `{"ResponseCode":1,"Description":"no"}`), nil)
	_, err = p.Charge(context.Background(), payment.ChargeRequest{PaymentID: pid, ProviderRef: Ref{Token: "tok", Exp: "0329"}.String(),
		Amount: payment.Money{AmountMinor: 100, Currency: "ILS"}, IdempotencyKey: "k"})
	require.Error(t, err)
	assert.False(t, errors.Is(err, errAmbiguous))

	_, err = p.Charge(context.Background(), payment.ChargeRequest{ProviderRef: "%zz", Amount: payment.Money{AmountMinor: 100, Currency: "ILS"}, IdempotencyKey: "k"})
	assert.ErrorContains(t, err, "unreadable provider reference")
}

func TestParseWebhookEdges(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	var answer map[string]any
	f.on("/api/v11/LowProfile/GetLpResult", func(map[string]any) (int, any) { return 200, answer })

	answer = lpResult(0, pid.String(), 0)
	answer["LowProfileId"] = "lp-other"
	_, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`))
	assert.ErrorContains(t, err, "another deal")

	answer = lpResult(0, pid.String(), 0)
	delete(answer, "TranzactionInfo")
	_, err = p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`))
	assert.ErrorContains(t, err, "has no transaction")

	// the transaction id only on the deal, and the token only on the transaction
	answer = lpResult(0, pid.String(), 0)
	delete(answer, "TokenInfo")
	answer["TranzactionInfo"] = map[string]any{"ResponseCode": 0, "Token": "tok-tx", "CardMonth": 12, "CardYear": 2030}
	ev, err := p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`))
	require.NoError(t, err)
	ref, err := ParseRef(ev.ProviderRef)
	require.NoError(t, err)
	assert.Equal(t, Ref{Token: "tok-tx", Exp: "1230", Tran: 777}, ref)
	assert.Equal(t, Ref{Tran: 777}.String(), ev.PaymentRef, "the payment keeps only its deal, not the card token")

	// a declined deal without a description still says why
	answer = lpResult(5100, pid.String(), 0)
	answer["Description"] = ""
	ev, err = p.ParseWebhook(webhook(`{"LowProfileId":"lp-1"}`))
	require.NoError(t, err)
	assert.Equal(t, "Cardcom: declined (code 5100)", ev.Message)
}

func TestRefundEdges(t *testing.T) {
	f, srv := newFake(t)
	p := newProvider(t, srv, nil)
	req := payment.RefundRequest{RefundID: uuid.Must(uuid.NewV4()), PaymentRef: Ref{Tran: 777}.String(), Amount: payment.Money{AmountMinor: 100, Currency: "ILS"}, IdempotencyKey: "k"}

	r := req
	r.IdempotencyKey = ""
	_, err := p.Refund(context.Background(), r)
	assert.ErrorContains(t, err, "idempotency key")
	r = req
	r.PaymentRef = "%zz"
	_, err = p.Refund(context.Background(), r)
	assert.ErrorContains(t, err, "unreadable provider reference")
	r = req
	r.PaymentRef = "x=notanumber"
	_, err = p.Refund(context.Background(), r)
	assert.ErrorContains(t, err, "unreadable transaction id")
	assert.Equal(t, 0, f.count("/api/v11/Transactions/RefundByTransactionId"))

	// Cardcom unreachable: an error, never a second refund attempt
	_, err = p.Refund(context.Background(), req)
	require.Error(t, err)
	assert.Equal(t, 1, f.count("/api/v11/Transactions/RefundByTransactionId"))

	// a long idempotency key is hashed to a stable, short external id
	f.on("/api/v11/Transactions/RefundByTransactionId", func(map[string]any) (int, any) {
		return 200, map[string]any{"ResponseCode": 0, "NewTranzactionId": 9}
	})
	r = req
	r.IdempotencyKey = strings.Repeat("k", 80)
	_, err = p.Refund(context.Background(), r)
	require.NoError(t, err)
	ext := f.last("/api/v11/Transactions/RefundByTransactionId")["ExternalRefundDealId"].(string)
	assert.Len(t, ext, 41)
	assert.Equal(t, uniqTranID(r.IdempotencyKey), ext)
}

func TestCheckoutLanguageAndDocumentName(t *testing.T) {
	f, srv := newFake(t)
	f.on("/api/v11/LowProfile/Create", func(map[string]any) (int, any) {
		return 200, map[string]any{"ResponseCode": 0, "LowProfileId": "lp", "Url": "https://pay.test"}
	})
	p := newProvider(t, srv, func(c *Config) { c.Language = "ru"; c.Documents = true })
	req := payment.CheckoutRequest{PaymentID: pid, Amount: payment.Money{AmountMinor: 100, Currency: "ILS"}, Country: "IL",
		SuccessURL: "https://app.test/ok", CancelURL: "https://app.test/c"}
	_, err := p.StartCheckout(context.Background(), req)
	require.NoError(t, err)
	b := f.last("/api/v11/LowProfile/Create")
	assert.Equal(t, "ru", b["Language"], "CARDCOM_LANGUAGE wins over the country")
	doc := b["Document"].(map[string]any)
	assert.Equal(t, "Customer", doc["Name"], "no email: a generic name")
	assert.Equal(t, false, doc["IsSendByEmail"])

	req.SuccessURL = ""
	_, err = p.StartCheckout(context.Background(), req)
	assert.ErrorContains(t, err, "success and cancel URLs")

	f.on("/api/v11/LowProfile/Create", func(map[string]any) (int, any) { return 500, map[string]any{} })
	req.SuccessURL = "https://app.test/ok"
	_, err = p.StartCheckout(context.Background(), req)
	assert.ErrorIs(t, err, errAmbiguous)
}
