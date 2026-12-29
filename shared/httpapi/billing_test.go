package httpapi_test

import (
	"net/http"
	"strconv"
	"testing"

	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingCheckoutWithFakeProvider(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "subscription", "payment", "billing_fake_decline"}
	testdb.WithTables(t, tables, func() {
		// the catalog is open
		status, cat := do(t, http.MethodGet, "/billing/catalog", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "USD", cat["currency"])
		assert.Equal(t, []any{"USD"}, cat["currencies"])
		assert.Equal(t, float64(17), cat["annualDiscountPercent"])
		assert.Equal(t, map[string]any{"name": "fake", "displayName": "Test payments", "test": true}, cat["provider"])
		plans := cat["plans"].([]any)
		require.Len(t, plans, 4)
		starter := plans[1].(map[string]any)
		assert.Equal(t, float64(900), starter["monthlyMinor"])
		assert.Equal(t, float64(8964), starter["annualMinor"])

		alice := login(t, "alice@bill.test")
		org := createOrg(t, alice, "BillCorp")
		bob := joinOrg(t, alice, org, "bob@bill.test", "member")

		// a quote has no side effects
		status, q := do(t, http.MethodPost, "/billing/quote", alice, org, map[string]any{"plan": 2, "currency": "USD", "period": "year"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(28884), q["quote"].(map[string]any)["amountMinor"])
		assert.Equal(t, "new", q["change"].(map[string]any)["kind"])

		// members can't check out
		status, _ = do(t, http.MethodPost, "/billing/checkout", bob, org, map[string]any{"plan": 1, "currency": "USD", "period": "month"})
		assert.Equal(t, http.StatusForbidden, status)

		status, co := do(t, http.MethodPost, "/billing/checkout", alice, org, map[string]any{"plan": 1, "currency": "USD", "period": "month"})
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "redirect", co["status"])
		pid := co["paymentId"].(string)
		assert.Equal(t, "/billing/fake/checkout/"+pid, co["url"])

		// the fake checkout page: only the org's admins see it
		status, _ = do(t, http.MethodGet, "/billing/fake/checkouts/"+pid, bob, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, page := do(t, http.MethodGet, "/billing/fake/checkouts/"+pid, alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(900), page["payment"].(map[string]any)["amountMinor"])

		status, paid := do(t, http.MethodPost, "/billing/fake/checkouts/"+pid+"/pay", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "success", paid["status"])
		status, _ = do(t, http.MethodPost, "/billing/fake/checkouts/"+pid+"/pay", alice, "", nil)
		assert.Equal(t, http.StatusConflict, status, "paid once")

		status, ent := do(t, http.MethodGet, "/organizations/"+org+"/entitlements", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), ent["plan"])

		status, sub := do(t, http.MethodGet, "/billing/subscription", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "active", sub["status"])
		assert.Equal(t, "Starter", sub["planName"])
		require.NotNil(t, sub["subscription"])
		assert.Equal(t, "month", sub["subscription"].(map[string]any)["period"])
		// a member sees the plan, not the price
		status, sub = do(t, http.MethodGet, "/billing/subscription", bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Starter", sub["planName"])
		assert.Nil(t, sub["subscription"])

		// a downgrade is scheduled; cancel; resume
		status, co = do(t, http.MethodPost, "/billing/checkout", alice, org, map[string]any{"plan": 0, "currency": "USD", "period": "month"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "scheduled", co["status"])
		status, s := do(t, http.MethodPost, "/billing/subscription/cancel", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, s["cancelAtEnd"])
		status, s = do(t, http.MethodPost, "/billing/subscription/resume", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, s["cancelAtEnd"])

		status, list := doListOrg(t, http.MethodGet, "/billing/payments", alice, org)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, list, 1)
		assert.Equal(t, "succeeded", list[0]["status"])

		// superadmin dev switches: decline renewals, then make the renewal due now
		root := login(t, "root@test.io")
		status, _ = do(t, http.MethodPut, "/billing/fake/decline/"+org, alice, "", map[string]bool{"decline": true})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, "/billing/fake/decline/"+org, root, "", map[string]bool{"decline": true})
		require.Equal(t, http.StatusOK, status)
		status, s = do(t, http.MethodPost, "/billing/fake/renew/"+org, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "past_due", s["status"])
		status, sub = do(t, http.MethodGet, "/billing/subscription", root, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, sub["fakeDeclines"])

		// the fake provider has no webhooks
		status, _ = do(t, http.MethodPost, "/billing/webhook/fake", "", "", map[string]string{"type": "checkout.succeeded"})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPost, "/billing/webhook/paddle", "", "", nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}

func TestBillingAdminEndpoints(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "platform_setting"}, func() {
		alice := login(t, "alice@billadmin.test")
		root := login(t, "root@test.io")

		status, _ := do(t, http.MethodGet, "/billing/settings", alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, s := do(t, http.MethodGet, "/billing/settings", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(17), s["annualDiscountPercent"])
		assert.Nil(t, s["maxCombinedDiscount"])

		status, s = do(t, http.MethodPut, "/billing/settings", root, "", map[string]any{"annualDiscountPercent": 20, "maxCombinedDiscount": 50, "currencies": []string{"USD"}})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(50), s["maxCombinedDiscount"])
		status, _ = do(t, http.MethodPut, "/billing/settings", root, "", map[string]any{"annualDiscountPercent": 17, "currencies": []string{"USD", "ILS"}})
		assert.Equal(t, http.StatusBadRequest, status, "ILS has no price list")
		status, _ = do(t, http.MethodPut, "/billing/settings", root, "", map[string]any{"annualDiscountPercent": 17, "currencies": []string{"USD"}})
		require.Equal(t, http.StatusOK, status)

		status, prices := doList(t, http.MethodGet, "/billing/plan-prices", root)
		require.Equal(t, http.StatusOK, status)
		assert.Len(t, prices, 4)

		status, _ = do(t, http.MethodPut, "/plans/1/prices", alice, "", []map[string]any{{"currency": "USD", "monthlyMinor": 1000}})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, "/plans/1/prices", root, "", []map[string]any{{"currency": "USD", "monthlyMinor": 900, "annualMinor": 9000}, {"currency": "ILS", "monthlyMinor": 3500}})
		require.Equal(t, http.StatusOK, status)
		status, cat := do(t, http.MethodGet, "/billing/catalog", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(9000), cat["plans"].([]any)[1].(map[string]any)["annualMinor"])
		assert.Equal(t, float64(900), cat["plans"].([]any)[1].(map[string]any)["priceCents"], "the old column mirrors USD")
		status, _ = do(t, http.MethodPut, "/plans/1/prices", root, "", []map[string]any{{"currency": "USD", "monthlyMinor": 900}})
		require.Equal(t, http.StatusOK, status)

		status, features := doList(t, http.MethodGet, "/billing/features", root)
		require.Equal(t, http.StatusOK, status)
		assert.NotEmpty(t, features)
		status, _ = do(t, http.MethodPut, "/billing/features/qr_stats/options", root, "", []map[string]any{{"value": "true", "prices": map[string]int{"USD": 300}}})
		assert.Equal(t, http.StatusBadRequest, status, "the free option is required")
		status, f := do(t, http.MethodPut, "/billing/features/qr_stats/options", root, "", []map[string]any{
			{"value": "false", "prices": map[string]int{"USD": 0}}, {"value": "true", "sort": 1, "prices": map[string]int{"USD": 200}}})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "false", f["freeValue"])

		status, cmp := doList(t, http.MethodGet, "/billing/composition?currency=USD", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, cmp, 4)
		assert.Equal(t, false, cmp[2]["costsMore"])
	})
}

// planIn finds a plan by id in a list of plans decoded from JSON.
func planIn(list []any, id float64) map[string]any {
	for _, p := range list {
		if m := p.(map[string]any); m["plan"] == id {
			return m
		}
	}
	return nil
}

func TestCustomPlans(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "subscription", "payment"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@custom.test")
		orgA := createOrg(t, alice, "ComposeCorp")
		bob := joinOrg(t, alice, orgA, "bob@custom.test", "member")
		carol := login(t, "carol@custom.test")
		orgB := createOrg(t, carol, "OtherCorp")
		root := login(t, "root@test.io")

		status, features := doList(t, http.MethodGet, "/billing/features", alice)
		require.Equal(t, http.StatusOK, status)
		choices := map[string]string{}
		for _, f := range features {
			if opts, _ := f["options"].([]any); len(opts) > 0 {
				choices[f["feature"].(string)] = f["freeValue"].(string)
			}
		}
		choices["max_short_urls"] = "500"
		choices["custom_keys"] = "true"

		// the composer's live price
		status, q := do(t, http.MethodPost, "/billing/quote", alice, orgA, map[string]any{"choices": choices, "currency": "USD", "period": "month"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(500), q["quote"].(map[string]any)["amountMinor"])
		assert.Equal(t, float64(-1), q["quote"].(map[string]any)["plan"])
		assert.NotNil(t, q["cheaper"])

		// only the organization's admins save plans
		status, _ = do(t, http.MethodPost, "/billing/plans", bob, orgA, map[string]any{"choices": choices})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, "/billing/plans", alice, orgA, map[string]any{"choices": map[string]string{"max_short_urls": "500"}})
		assert.Equal(t, http.StatusBadRequest, status, "every feature needs an option")
		status, saved := do(t, http.MethodPost, "/billing/plans", alice, orgA, map[string]any{"name": "Team", "choices": choices})
		require.Equal(t, http.StatusCreated, status)
		plan := saved["plan"].(map[string]any)
		id := plan["plan"].(float64)
		path := "/billing/plans/" + strconv.Itoa(int(id))
		assert.GreaterOrEqual(t, id, float64(1000))
		assert.Equal(t, "owner", plan["audience"])
		assert.Nil(t, plan["ownerOrgId"], "the owner is shown to superadmins only")

		// visibility: the owner org, superadmins; not other organizations or anonymous callers
		_, cat := do(t, http.MethodGet, "/billing/catalog", alice, orgA, nil)
		mine := planIn(cat["plans"].([]any), id)
		require.NotNil(t, mine)
		assert.Equal(t, true, mine["own"])
		assert.Equal(t, true, mine["editable"])
		assert.Equal(t, float64(500), mine["monthlyMinor"])
		assert.Nil(t, mine["ownerOrgId"])
		_, cat = do(t, http.MethodGet, "/billing/catalog", carol, orgB, nil)
		assert.Nil(t, planIn(cat["plans"].([]any), id))
		_, cat = do(t, http.MethodGet, "/billing/catalog", "", "", nil)
		assert.Nil(t, planIn(cat["plans"].([]any), id))
		_, list := doList(t, http.MethodGet, "/plans", carol)
		for _, p := range list {
			assert.NotEqual(t, id, p["plan"])
		}
		_, list = doList(t, http.MethodGet, "/plans", root)
		found := false
		for _, p := range list {
			if p["plan"] == id {
				found = true
				assert.Equal(t, orgA, p["ownerOrgId"])
				assert.Equal(t, "ComposeCorp", p["ownerOrgName"])
			}
		}
		assert.True(t, found)

		// another organization can't read, edit, delete or buy it
		status, _ = do(t, http.MethodGet, path+"/composition", carol, orgB, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPut, path, carol, orgB, map[string]any{"choices": choices})
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodDelete, path, carol, orgB, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/billing/quote", carol, orgB, map[string]any{"plan": id, "currency": "USD", "period": "month"})
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/billing/checkout", carol, orgB, map[string]any{"plan": id, "currency": "USD", "period": "month"})
		assert.Equal(t, http.StatusNotFound, status)

		// the owner edits its draft in place and reads it back for Customize
		choices["max_short_urls"] = "10000"
		status, saved = do(t, http.MethodPut, path, alice, orgA, map[string]any{"name": "Team", "choices": choices})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, saved["versioned"])
		status, comp := do(t, http.MethodGet, path+"/composition", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "10000", comp["choices"].(map[string]any)["max_short_urls"])
		assert.Equal(t, true, comp["editable"])
		status, comp = do(t, http.MethodGet, "/billing/plans/2/composition", "", "", nil)
		require.Equal(t, http.StatusOK, status, "Customize works from any plan for everyone")
		assert.Equal(t, false, comp["editable"])

		// once the organization is on it, an edit is a new plan
		setPlan(t, orgA, int(id))
		status, saved = do(t, http.MethodPut, path, alice, orgA, map[string]any{"name": "Team", "choices": choices})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, true, saved["versioned"])
		assert.Equal(t, id, saved["replaces"])
		status, _ = do(t, http.MethodDelete, path, alice, orgA, nil)
		assert.Equal(t, http.StatusConflict, status, "in use")
		id2 := saved["plan"].(map[string]any)["plan"].(float64)
		status, _ = do(t, http.MethodDelete, "/billing/plans/"+strconv.Itoa(int(id2)), alice, orgA, nil)
		assert.Equal(t, http.StatusNoContent, status, "an unused draft")

		// superadmin: publish it to everyone (the owner isn't revealed); then the owner can't edit it
		access := map[string]any{"name": "Growth", "ownerOrgId": orgA, "audience": "everyone", "editors": "superadmin", "section": "more", "pricing": "composed"}
		status, _ = do(t, http.MethodPut, "/plans/"+strconv.Itoa(int(id))+"/access", alice, "", access)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, "/plans/"+strconv.Itoa(int(id))+"/access", root, "", map[string]any{"audience": "everyone", "editors": "owner", "ownerOrgId": orgA})
		assert.Equal(t, http.StatusBadRequest, status)
		status, pub := do(t, http.MethodPut, "/plans/"+strconv.Itoa(int(id))+"/access", root, "", access)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Growth", pub["name"])
		_, cat = do(t, http.MethodGet, "/billing/catalog", carol, orgB, nil)
		p := planIn(cat["plans"].([]any), id)
		require.NotNil(t, p)
		assert.Equal(t, "more", p["section"])
		assert.Nil(t, p["ownerOrgId"])
		status, _ = do(t, http.MethodPut, path, alice, orgA, map[string]any{"choices": choices})
		assert.Equal(t, http.StatusForbidden, status)

		// a special plan for one organization: created by a superadmin, edited by superadmins only
		status, special := do(t, http.MethodPost, "/plans", root, "", map[string]any{
			"name": "Other special", "priceCents": 1500, "maxShortURLs": 5000, "ownerOrgId": orgB, "audience": "owner", "editors": "superadmin",
		})
		require.Equal(t, http.StatusCreated, status)
		sid := special["plan"].(float64)
		assert.GreaterOrEqual(t, sid, float64(1000))
		_, cat = do(t, http.MethodGet, "/billing/catalog", carol, orgB, nil)
		sp := planIn(cat["plans"].([]any), sid)
		require.NotNil(t, sp)
		assert.Equal(t, float64(1500), sp["monthlyMinor"])
		assert.Equal(t, false, sp["editable"])
		_, cat = do(t, http.MethodGet, "/billing/catalog", alice, orgA, nil)
		assert.Nil(t, planIn(cat["plans"].([]any), sid))

		// hide both again so later tests see the seeded catalog
		for _, pid := range []float64{id, sid} {
			status, _ = do(t, http.MethodPut, "/plans/"+strconv.Itoa(int(pid))+"/access", root, "", map[string]any{"audience": "owner", "editors": "superadmin", "pricing": "fixed"})
			require.Equal(t, http.StatusOK, status)
		}
	})
}
