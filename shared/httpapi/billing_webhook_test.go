package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service/billing"
	testdb "github.com/lnk.by/shared/test/db"
)

// scripted is a test provider whose webhook does what the request's X-Script header says, and whose
// checkout records what it was asked (otherwise it is the fake provider under another name).
type scripted struct {
	payment.Fake
	mu   *sync.Mutex
	reqs *[]payment.CheckoutRequest
}

const scriptedName = "scripted"

func (scripted) Name() string { return scriptedName }

func (s scripted) StartCheckout(ctx context.Context, req payment.CheckoutRequest) (payment.Checkout, error) {
	s.mu.Lock()
	*s.reqs = append(*s.reqs, req)
	s.mu.Unlock()
	return s.Fake.StartCheckout(ctx, req)
}

func (scripted) ClientConfig() map[string]string { return map[string]string{"token": "public-token"} }

// ParseWebhook: "ignored" → payment.ErrIgnored, "forged" → a verification error, "pay:<id>" / "fail:<id>"
// → that payment's checkout succeeded / failed.
func (scripted) ParseWebhook(r *http.Request) (payment.Event, error) {
	script := r.Header.Get("X-Script")
	switch {
	case script == "ignored":
		return payment.Event{}, fmt.Errorf("%w: not ours", payment.ErrIgnored)
	case strings.HasPrefix(script, "pay:"):
		return payment.Event{Type: payment.CheckoutSucceeded, PaymentID: uuid.FromStringOrNil(script[4:]), ProviderRef: "cust_1", PaymentRef: "txn_1"}, nil
	case strings.HasPrefix(script, "fail:"):
		return payment.Event{Type: payment.CheckoutFailed, PaymentID: uuid.FromStringOrNil(script[5:]), Message: "declined"}, nil
	}
	return payment.Event{}, errors.New("scripted: invalid signature")
}

func webhook(t *testing.T, provider, script string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/billing/webhook/"+provider, strings.NewReader(`{}`))
	require.NoError(t, err)
	req.Header.Set("X-Script", script)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// The webhook route's answers (docs/BILLING.md): 200 applied or ignored, 400 failed verification, 404 an
// unknown provider or payment (the provider retries), 5xx when the server can't handle it now.
func TestProviderWebhookAnswers(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "platform_setting", "subscription", "payment", "billing_fake_decline", "audit_log"}
	testdb.WithTables(t, tables, func() {
		saved, err := billing.Registry()
		require.NoError(t, err)
		defer billing.UseRegistry(saved)
		var mu sync.Mutex
		var reqs []payment.CheckoutRequest
		// (described first: the registry keeps a provider's description from when it was added)
		payment.Describe(scriptedName, payment.Info{DisplayName: "Scripted", Methods: []string{"Card"}})
		billing.UseRegistry(saved.With(scripted{mu: &mu, reqs: &reqs}, false))

		alice := login(t, "alice@webhooks.test")
		root := login(t, "root@test.io")
		org := createOrg(t, alice, "HookCorp")

		// offer the scripted provider in Germany
		status, _ := do(t, http.MethodPut, "/billing/provider-rules", root, "", map[string]any{
			"rules": []any{map[string]any{"country": "DE", "providers": []string{scriptedName, "fake"}}}, "default": []string{"fake"}})
		require.Equal(t, http.StatusOK, status)

		status, opts := do(t, http.MethodGet, "/billing/payment-options?country=de", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		options := opts["options"].([]any)
		require.Len(t, options, 2)
		assert.Equal(t, map[string]any{"name": scriptedName, "displayName": "Scripted", "methods": []any{"Card"}, "test": true}, options[0])

		status, co := do(t, http.MethodPost, "/billing/checkout", alice, org, map[string]any{"plan": 1, "currency": "USD", "period": "month", "billingCountry": "DE", "provider": scriptedName})
		require.Equal(t, http.StatusOK, status, "%v", co)
		pid := co["paymentId"].(string)
		mu.Lock()
		require.Len(t, reqs, 1)
		assert.Equal(t, srv.URL+"/billing/webhook/"+scriptedName, reqs[0].WebhookURL, "no API_BASE_URL: the origin the request reached")
		assert.Equal(t, "DE", reqs[0].Country)
		mu.Unlock()

		status, body := webhook(t, scriptedName, "ignored")
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, body["ignored"])

		status, _ = webhook(t, scriptedName, "forged")
		assert.Equal(t, http.StatusBadRequest, status, "failed verification: not retried as is")

		status, _ = webhook(t, "SCRIPTED", "pay:"+uuid.Must(uuid.NewV4()).String())
		assert.Equal(t, http.StatusNotFound, status, "a payment not found (yet): the provider retries; the name is case-insensitive")

		status, _ = webhook(t, "nosuch", "pay:"+pid)
		assert.Equal(t, http.StatusNotFound, status, "an unknown provider")

		status, body = webhook(t, scriptedName, "pay:"+pid)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"ok": true}, body)
		status, sub := do(t, http.MethodGet, "/billing/subscription", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "active", sub["status"])
		assert.Equal(t, map[string]any{"name": scriptedName, "displayName": "Scripted", "test": true}, sub["provider"], "the subscription's own provider")

		// a redelivery, and a contradicting late result, change nothing
		status, _ = webhook(t, scriptedName, "pay:"+pid)
		assert.Equal(t, http.StatusOK, status)
		status, _ = webhook(t, scriptedName, "fail:"+pid)
		assert.Equal(t, http.StatusOK, status)
		_, sub = do(t, http.MethodGet, "/billing/subscription", alice, org, nil)
		assert.Equal(t, "active", sub["status"])

		// the superadmin's view of the organization names the subscription's provider too
		status, adm := do(t, http.MethodGet, "/admin/organizations/"+org+"/subscription", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, scriptedName, adm["provider"].(map[string]any)["name"])

		// a provider's public browser settings need no session
		status, cfg := do(t, http.MethodGet, "/billing/providers/scripted/client-config", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"token": "public-token"}, cfg)
		status, _ = do(t, http.MethodGet, "/billing/providers/nosuch/client-config", "", "", nil)
		assert.Equal(t, http.StatusNotFound, status)

		// the providers can't be built (a misconfiguration): 5xx, so the provider retries later
		billing.UseRegistry(nil)
		t.Setenv("PAYMENT_PROVIDER", "nosuch")
		status, _ = webhook(t, scriptedName, "ignored")
		assert.Equal(t, http.StatusInternalServerError, status)
		billing.UseRegistry(saved)
	})
}

// The provider rules API: superadmins only, a body that is not the rules is refused; the payment options
// pre-fill the billing country from the browser's language when nothing better is known.
func TestProviderRulesAPIGuards(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "platform_setting", "audit_log"}
	testdb.WithTables(t, tables, func() {
		bob := login(t, "bob@rules.test")
		root := login(t, "root@test.io")
		org := createOrg(t, bob, "RulesCorp")

		status, _ := do(t, http.MethodGet, "/billing/provider-rules", "", "", nil)
		assert.Equal(t, http.StatusUnauthorized, status)
		status, _ = do(t, http.MethodPut, "/billing/provider-rules", bob, "", map[string]any{"rules": []any{}, "default": []string{"fake"}})
		assert.Equal(t, http.StatusForbidden, status)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM platform_setting WHERE key = 'billing.provider_rules'"), "nothing stored")

		req, err := http.NewRequest(http.MethodPut, srv.URL+"/billing/provider-rules", strings.NewReader(`{"rules": "IL"}`))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+root)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "not the rules' shape")

		status, _ = do(t, http.MethodPut, "/billing/provider-rules", root, "", map[string]any{
			"rules": []any{map[string]any{"country": "IL", "providers": []string{"fake"}}, map[string]any{"country": "il", "providers": []string{"fake"}}}, "default": []string{}})
		assert.Equal(t, http.StatusBadRequest, status, "one rule per country")

		// payment options: the country from Accept-Language (no geo header, no expected country here)
		req, err = http.NewRequest(http.MethodGet, srv.URL+"/billing/payment-options", nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+bob)
		req.Header.Set("X-Org-Id", org)
		req.Header.Set("Accept-Language", "he")
		resp, err = http.DefaultClient.Do(req)
		require.NoError(t, err)
		var opts map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&opts))
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "IL", opts["country"])
		assert.Len(t, opts["options"], 1)

		// an invalid country in the query is ignored (pre-filled instead); no hint at all: no options yet
		req.Header.Set("Accept-Language", "en")
		req.URL.RawQuery = "country=Israel"
		resp, err = http.DefaultClient.Do(req)
		require.NoError(t, err)
		opts = nil
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&opts))
		_ = resp.Body.Close()
		assert.Equal(t, "", opts["country"])
		assert.Equal(t, []any{}, opts["options"])

		status, _ = do(t, http.MethodGet, "/billing/payment-options?country=IL", bob, "", nil)
		assert.NotEqual(t, http.StatusOK, status, "an organization is required")
	})
}
