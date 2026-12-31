package httpapi_test

import (
	"net/http"
	"testing"

	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Several payment providers and the geo rules (docs/BILLING.md, "Payment providers"). Only the fake
// provider is configured in tests, so every country falls back to it.
func TestPaymentProvidersAndGeoRules(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "platform_setting", "subscription", "payment", "billing_fake_decline", "audit_log"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@providers.test")
		root := login(t, "root@test.io")
		org := createOrg(t, alice, "ProvCorp")

		// the providers offered for a country: nothing of the IL rule nor the default list is configured
		status, opts := do(t, http.MethodGet, "/billing/payment-options?country=il", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "IL", opts["country"])
		require.Len(t, opts["options"], 1)
		fake := opts["options"].([]any)[0].(map[string]any)
		assert.Equal(t, "fake", fake["name"])
		assert.Equal(t, true, fake["test"])

		// the rules: superadmins only
		status, _ = do(t, http.MethodGet, "/billing/provider-rules", alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, view := do(t, http.MethodGet, "/billing/provider-rules", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, []any{map[string]any{"country": "IL", "providers": []any{"cardcom", "tranzila", "paypal"}}}, view["rules"], "the built-in default")
		assert.Equal(t, []any{"paddle"}, view["default"])
		assert.Equal(t, false, view["live"])
		byName := map[string]map[string]any{}
		for _, p := range view["providers"].([]any) {
			byName[p.(map[string]any)["name"].(string)] = p.(map[string]any)
		}
		assert.Equal(t, true, byName["fake"]["configured"])
		assert.Equal(t, true, byName["fake"]["default"])
		assert.Equal(t, false, byName["paddle"]["configured"])

		status, _ = do(t, http.MethodPut, "/billing/provider-rules", root, "", map[string]any{"rules": []any{map[string]any{"country": "ISR", "providers": []string{"paypal"}}}, "default": []string{}})
		assert.Equal(t, http.StatusBadRequest, status, "not a country code")
		status, _ = do(t, http.MethodPut, "/billing/provider-rules", root, "", map[string]any{"rules": []any{}, "default": []string{"nosuch"}})
		assert.Equal(t, http.StatusBadRequest, status, "unknown provider")
		status, view = do(t, http.MethodPut, "/billing/provider-rules", root, "", map[string]any{
			"rules": []any{map[string]any{"country": "de", "providers": []string{"Paddle", "fake"}}}, "default": []string{"paypal"}})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, []any{map[string]any{"country": "DE", "providers": []any{"paddle", "fake"}}}, view["rules"])
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'billing.provider_rules_changed'"))

		// the rules have their own screen: the generic settings endpoint refuses them and doesn't list them
		status, _ = do(t, http.MethodPut, "/settings/billing.provider_rules", root, "", map[string]any{"value": "{}"})
		assert.Equal(t, http.StatusBadRequest, status)
		status, list := doList(t, http.MethodGet, "/settings", root)
		require.Equal(t, http.StatusOK, status)
		for _, s := range list {
			assert.NotEqual(t, "billing.provider_rules", s["key"])
		}

		// checkout: the provider must be offered for the billing country
		choice := map[string]any{"plan": 1, "currency": "USD", "period": "month", "billingCountry": "DE", "provider": "paddle"}
		status, _ = do(t, http.MethodPost, "/billing/checkout", alice, org, choice)
		assert.Equal(t, http.StatusBadRequest, status, "paddle is not configured")
		choice["billingCountry"] = "XYZ"
		choice["provider"] = ""
		status, _ = do(t, http.MethodPost, "/billing/checkout", alice, org, choice)
		assert.Equal(t, http.StatusBadRequest, status, "not a country")
		choice["billingCountry"], choice["provider"] = "de", "fake"
		status, co := do(t, http.MethodPost, "/billing/checkout", alice, org, choice)
		require.Equal(t, http.StatusOK, status)
		pid := co["paymentId"].(string)
		status, _ = do(t, http.MethodPost, "/billing/fake/checkouts/"+pid+"/pay", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		status, sub := do(t, http.MethodGet, "/billing/subscription", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "DE", sub["subscription"].(map[string]any)["billingCountry"], "kept on the subscription")
		assert.Equal(t, "fake", sub["provider"].(map[string]any)["name"])

		// webhooks: one route per configured provider
		status, _ = do(t, http.MethodPost, "/billing/webhook/paddle", "", "", map[string]any{})
		assert.Equal(t, http.StatusNotFound, status, "not configured")
		status, _ = do(t, http.MethodPost, "/billing/webhook/fake", "", "", map[string]any{})
		assert.Equal(t, http.StatusBadRequest, status, "the fake provider has no webhooks")

		// a provider without browser settings
		status, _ = do(t, http.MethodGet, "/billing/providers/fake/client-config", alice, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}
