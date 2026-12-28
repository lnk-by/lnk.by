package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/payment"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestBillingRefunds(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "subscription", "payment", "billing_fake_decline", "audit_log"}
	testdb.WithTables(t, tables, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@refund.test")
		acme := createOrg(t, alice, "Acme Refunds")

		// Starter monthly (900 USD cents) paid at checkout, then one renewal
		initial := fakeCheckout(t, alice, acme, 1, "month", true)
		status, _ := do(t, http.MethodPost, "/billing/fake/renew/"+acme, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		status, page := do(t, http.MethodGet, "/admin/payments?kind=renewal&org="+acme, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		renewal := paymentsOf(t, page)[0]["id"].(string)

		refund := func(token, id string, body map[string]any) (int, map[string]any) {
			t.Helper()
			return do(t, http.MethodPost, "/admin/payments/"+id+"/refunds", token, "", body)
		}

		// superadmin only
		status, _ = refund(alice, initial, map[string]any{"reason": "x"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = refund("", initial, map[string]any{"reason": "x"})
		assert.Equal(t, http.StatusUnauthorized, status)

		// listed as refundable
		status, page = do(t, http.MethodGet, "/admin/payments?org="+acme, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		for _, p := range paymentsOf(t, page) {
			assert.Equal(t, float64(900), p["refundableMinor"])
			assert.Equal(t, float64(0), p["refundedMinor"])
		}

		// bad requests
		for name, body := range map[string]map[string]any{
			"no reason":    {"amount": 100},
			"blank reason": {"amount": 100, "reason": "  "},
			"zero":         {"amount": 0, "reason": "r"},
			"negative":     {"amount": -5, "reason": "r"},
			"over":         {"amount": 901, "reason": "r"},
		} {
			status, _ = refund(root, renewal, body)
			assert.Equal(t, http.StatusBadRequest, status, name)
		}
		status, _ = refund(root, "00000000-0000-0000-0000-000000000001", map[string]any{"reason": "r"})
		assert.Equal(t, http.StatusNotFound, status)

		// several partial refunds of the renewal, then an over-refund
		status, res := refund(root, renewal, map[string]any{"amount": 300, "reason": "service outage"})
		require.Equal(t, http.StatusOK, status, res)
		r1 := res["refund"].(map[string]any)
		assert.Equal(t, "refund", r1["kind"])
		assert.Equal(t, "succeeded", r1["status"])
		assert.Equal(t, float64(-300), r1["amountMinor"])
		assert.Equal(t, renewal, r1["refundOf"])
		assert.Equal(t, "service outage", r1["reason"])
		assert.Equal(t, "root@test.io", r1["user"].(map[string]any)["email"])
		assert.NotEmpty(t, r1["providerRef"])
		p := res["payment"].(map[string]any)
		assert.Equal(t, float64(300), p["refundedMinor"])
		assert.Equal(t, float64(600), p["refundableMinor"])
		assert.Equal(t, false, res["canceled"])
		assert.Equal(t, "active", res["subscription"].(map[string]any)["status"], "money only: the subscription goes on")

		status, res = refund(root, renewal, map[string]any{"amount": 200, "reason": "goodwill"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(400), res["payment"].(map[string]any)["refundableMinor"])
		status, _ = refund(root, renewal, map[string]any{"amount": 401, "reason": "too much"})
		assert.Equal(t, http.StatusBadRequest, status)

		// a provider failure keeps a failed refund row and holds nothing
		payment.FakeFailRefunds.Store(true)
		status, _ = refund(root, renewal, map[string]any{"amount": 100, "reason": "will fail"})
		payment.FakeFailRefunds.Store(false)
		assert.Equal(t, http.StatusPaymentRequired, status)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM payment WHERE kind = 'refund' AND status = 'failed'"))

		// the rest (amount omitted); afterwards nothing is left
		status, res = refund(root, renewal, map[string]any{"reason": "the rest"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(-400), res["refund"].(map[string]any)["amountMinor"])
		p = res["payment"].(map[string]any)
		assert.Equal(t, float64(900), p["refundedMinor"])
		assert.Equal(t, float64(0), p["refundableMinor"])
		status, _ = refund(root, renewal, map[string]any{"amount": 1, "reason": "more"})
		assert.Equal(t, http.StatusBadRequest, status)

		// a refund itself, and a failed payment, can't be refunded
		status, _ = refund(root, r1["id"].(string), map[string]any{"reason": "r"})
		assert.Equal(t, http.StatusBadRequest, status)

		// the refunds of a payment are listed by refundOf; the summary subtracts them
		status, page = do(t, http.MethodGet, "/admin/payments?refundOf="+renewal, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(4), page["total"], "3 succeeded + 1 failed")
		status, page = do(t, http.MethodGet, "/admin/payments?org="+acme, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		usd := page["summary"].([]any)[0].(map[string]any)
		assert.Equal(t, float64(900), usd["sumMinor"], "900 + 900 - 900")

		// idempotency: the same key refunds once
		key := map[string]any{"amount": 100, "reason": "double click", "idempotencyKey": "k-123"}
		status, a := refund(root, initial, key)
		require.Equal(t, http.StatusOK, status)
		status, b := refund(root, initial, key)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, a["refund"].(map[string]any)["id"], b["refund"].(map[string]any)["id"])
		assert.Equal(t, false, a["replayed"])
		assert.Equal(t, true, b["replayed"])
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM payment WHERE refund_of = $1", initial))

		// refund and cancel: the subscription ends now and the org is back on Free
		status, res = refund(root, initial, map[string]any{"reason": "customer asked", "cancel": true})
		require.Equal(t, http.StatusOK, status, res)
		assert.Equal(t, float64(-800), res["refund"].(map[string]any)["amountMinor"])
		assert.Equal(t, true, res["canceled"])
		assert.Equal(t, "canceled", res["subscription"].(map[string]any)["status"])
		status, st := do(t, http.MethodGet, "/billing/subscription", alice, acme, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), st["plan"], "entitlements follow")
		assert.Equal(t, "canceled", st["status"])

		// the org's own history shows the refunds and refunded amounts
		status, list := doListOrg(t, http.MethodGet, "/billing/payments", alice, acme)
		require.Equal(t, http.StatusOK, status)
		refunds, refundedRenewal := 0, 0.0
		for _, p := range list {
			if p["kind"] == "refund" {
				refunds++
				assert.NotNil(t, p["refundOf"])
				assert.Nil(t, p["reason"], "the reason stays with the superadmins")
			}
			if p["id"] == renewal {
				refundedRenewal = p["refundedMinor"].(float64)
			}
		}
		assert.Equal(t, 6, refunds, "3 renewal + 1 failed + 2 initial")
		assert.Equal(t, float64(900), refundedRenewal)

		// audited
		assert.Equal(t, 6, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'billing.payment_refunded'"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'billing.payment_refunded' AND result = 'failure'"))
	})
}

func TestBillingRefundCancelNeedsLiveSubscription(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "subscription", "payment", "billing_fake_decline", "audit_log"}
	testdb.WithTables(t, tables, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@refund2.test")
		acme := createOrg(t, alice, "Acme Ended")
		pid := fakeCheckout(t, alice, acme, 1, "month", true)
		// the subscription ends (cancel at period end, then the period runs out)
		status, _ := do(t, http.MethodPost, "/billing/subscription/cancel", alice, acme, nil)
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/billing/fake/renew/"+acme, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/admin/payments/"+pid+"/refunds", root, "", map[string]any{"reason": "r", "cancel": true})
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM payment WHERE kind = 'refund'"))
		// without cancel the money still goes back
		status, _ = do(t, http.MethodPost, "/admin/payments/"+pid+"/refunds", root, "", map[string]any{"reason": "r"})
		assert.Equal(t, http.StatusOK, status)
	})
}
