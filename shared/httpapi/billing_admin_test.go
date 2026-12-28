package httpapi_test

import (
	"encoding/csv"
	"io"
	"net/http"
	"strings"
	"testing"

	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// checkout pays (or declines) a plan through the fake provider's checkout page and returns the payment id.
func fakeCheckout(t *testing.T, token, org string, plan int, period string, pay bool) string {
	t.Helper()
	status, co := do(t, http.MethodPost, "/billing/checkout", token, org, map[string]any{"plan": plan, "currency": "USD", "period": period})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "redirect", co["status"])
	pid := co["paymentId"].(string)
	action := "/decline"
	if pay {
		action = "/pay"
	}
	status, _ = do(t, http.MethodPost, "/billing/fake/checkouts/"+pid+action, token, "", nil)
	require.Equal(t, http.StatusOK, status)
	return pid
}

func paymentsOf(t *testing.T, page map[string]any) []map[string]any {
	t.Helper()
	raw, ok := page["payments"].([]any)
	require.True(t, ok, "payments in %v", page)
	out := make([]map[string]any, len(raw))
	for i, p := range raw {
		out[i] = p.(map[string]any)
	}
	return out
}

func getRaw(t *testing.T, path, token string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestBillingManager(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "subscription", "payment", "billing_fake_decline", "audit_log"}
	testdb.WithTables(t, tables, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@manager.test")
		acme := createOrg(t, alice, "Acme Billing")
		carol := login(t, "carol@manager.test")
		zeta := createOrg(t, carol, "Zeta Corp")

		// Acme: Starter monthly (paid), then a renewal by the loop; Zeta: Pro yearly declined, then paid
		fakeCheckout(t, alice, acme, 1, "month", true)
		status, _ := do(t, http.MethodPost, "/billing/fake/renew/"+acme, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		declined := fakeCheckout(t, carol, zeta, 2, "year", false)
		fakeCheckout(t, carol, zeta, 2, "year", true)

		// superadmin only
		for _, path := range []string{"/admin/payments", "/admin/payments.csv", "/admin/organizations/" + acme + "/subscription"} {
			status, _ = do(t, http.MethodGet, path, alice, acme, nil)
			assert.Equal(t, http.StatusForbidden, status, path)
			status, _ = do(t, http.MethodGet, path, "", "", nil)
			assert.Equal(t, http.StatusUnauthorized, status, path)
		}

		status, page := do(t, http.MethodGet, "/admin/payments", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(4), page["total"])
		all := paymentsOf(t, page)
		require.Len(t, all, 4)
		newest := all[0]
		assert.Equal(t, "Zeta Corp", newest["org"].(map[string]any)["name"])
		assert.Equal(t, "succeeded", newest["status"])
		assert.Equal(t, "initial", newest["kind"])
		assert.Equal(t, float64(2), newest["plan"])
		assert.Equal(t, "year", newest["period"])
		assert.Equal(t, "carol@manager.test", newest["user"].(map[string]any)["email"])
		assert.Equal(t, "fake", newest["provider"])
		assert.NotEmpty(t, newest["providerRef"])
		assert.NotNil(t, newest["subscription"])
		// summary: succeeded only, per currency
		summary := page["summary"].([]any)
		require.Len(t, summary, 1)
		usd := summary[0].(map[string]any)
		assert.Equal(t, "USD", usd["currency"])
		assert.Equal(t, float64(3), usd["count"])
		sum := 900 + 900 + newest["amountMinor"].(float64)
		assert.Equal(t, sum, usd["sumMinor"])

		// the renewal has no paying user
		status, page = do(t, http.MethodGet, "/admin/payments?kind=renewal", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		ren := paymentsOf(t, page)
		require.Len(t, ren, 1)
		assert.Nil(t, ren[0]["user"])
		assert.Equal(t, "9.00", ren[0]["amount"])
		assert.Equal(t, "Acme Billing", ren[0]["org"].(map[string]any)["name"])

		// filters
		count := func(query string) int {
			t.Helper()
			status, page := do(t, http.MethodGet, "/admin/payments?"+query, root, "", nil)
			require.Equal(t, http.StatusOK, status, query)
			return int(page["total"].(float64))
		}
		assert.Equal(t, 2, count("org="+acme))
		assert.Equal(t, 2, count("org=zeta"), "name substring, case-insensitive")
		assert.Equal(t, 1, count("user=alice@"))
		assert.Equal(t, 2, count("user=CAROL"))
		assert.Equal(t, 1, count("status=failed"))
		assert.Equal(t, 3, count("kind=initial"))
		assert.Equal(t, 4, count("provider=fake"))
		assert.Equal(t, 0, count("provider=paddle"))
		assert.Equal(t, 4, count("currency=usd"))
		assert.Equal(t, 2, count("plan=1"))
		assert.Equal(t, 2, count("plan=2"))
		assert.Equal(t, 2, count("minAmount=1000"))
		assert.Equal(t, 2, count("maxAmount=900"))
		assert.Equal(t, 0, count("from=2999-01-01"))
		assert.Equal(t, 4, count("to=2999-01-01"))
		assert.Equal(t, 0, count("user=%25"), "LIKE wildcards are literal")
		assert.Equal(t, 1, count("org=zeta&status=failed"))

		// the failure message is listed
		status, page = do(t, http.MethodGet, "/admin/payments?status=failed", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		failed := paymentsOf(t, page)[0]
		assert.Equal(t, declined, failed["id"])
		assert.Equal(t, "declined on the test checkout page", failed["message"])

		// bad filters
		for _, q := range []string{"status=nope", "kind=x", "currency=dollars", "plan=x", "minAmount=1.5", "sort=org", "from=yesterday"} {
			status, _ = do(t, http.MethodGet, "/admin/payments?"+q, root, "", nil)
			assert.Equal(t, http.StatusBadRequest, status, q)
		}

		// sort and paging
		status, page = do(t, http.MethodGet, "/admin/payments?sort=amount&order=asc&limit=2", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		p1 := paymentsOf(t, page)
		require.Len(t, p1, 2)
		assert.Equal(t, float64(4), page["total"])
		assert.Equal(t, float64(900), p1[0]["amountMinor"])
		status, page = do(t, http.MethodGet, "/admin/payments?sort=amount&order=asc&limit=2&offset=2", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		p2 := paymentsOf(t, page)
		require.Len(t, p2, 2)
		assert.Equal(t, newest["amountMinor"], p2[1]["amountMinor"])
		seen := map[any]bool{}
		for _, p := range append(p1, p2...) {
			seen[p["id"]] = true
		}
		assert.Len(t, seen, 4, "pages don't overlap")

		// CSV: the same filter, every row
		status, body, hdr := getRaw(t, "/admin/payments.csv?org=zeta", root)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, hdr.Get("Content-Type"), "text/csv")
		assert.Contains(t, hdr.Get("Content-Disposition"), "attachment")
		recs, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\uFEFF"))).ReadAll()
		require.NoError(t, err)
		require.Len(t, recs, 3)
		assert.Equal(t, "date", recs[0][0])
		assert.Equal(t, "Zeta Corp", recs[1][13])
		assert.Equal(t, "carol@manager.test", recs[1][15])
		assert.Equal(t, "failed", recs[2][5])
		status, _, _ = getRaw(t, "/admin/payments.csv?status=bad", root)
		assert.Equal(t, http.StatusBadRequest, status)

		// the org's subscription, with the provider reference
		status, sub := do(t, http.MethodGet, "/admin/organizations/"+acme+"/subscription", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		s := sub["subscription"].(map[string]any)
		assert.Equal(t, "active", s["status"])
		assert.Equal(t, "Starter", s["planName"])
		assert.Equal(t, "month", s["period"])
		assert.Equal(t, "fake_cust_"+acme, s["providerRef"])
		assert.Equal(t, "9.00", s["amount"])
		assert.Equal(t, false, s["cancelAtEnd"])
		other := login(t, "dave@manager.test")
		daveOrg := createOrg(t, other, "No Sub")
		status, sub = do(t, http.MethodGet, "/admin/organizations/"+daveOrg+"/subscription", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Nil(t, sub["subscription"])
	})
}
