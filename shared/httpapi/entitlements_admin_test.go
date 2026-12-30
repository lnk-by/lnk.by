package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

var entitlementTables = []string{"customer", "organization", "membership", "platform_role", "sealed_context"}

// /me/entitlements resolves within the selected org (member override -> org -> plan) or, without one,
// the caller's personal (org-less) entitlements; anonymous callers are rejected.
func TestMyEntitlements(t *testing.T) {
	testdb.WithTables(t, entitlementTables, func() {
		alice := login(t, "alice@myent.test")
		org := createOrg(t, alice, "MyEntCorp")

		status, _ := do(t, http.MethodGet, "/me/entitlements", "", "", nil)
		assert.Equal(t, http.StatusUnauthorized, status)

		status, personal := do(t, http.MethodGet, "/me/entitlements", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), personal["plan"])

		setPlan(t, org, 2)
		status, inOrg := do(t, http.MethodGet, "/me/entitlements", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), inOrg["plan"], "the selected org's plan applies")
		assert.Equal(t, true, inOrg["customKeys"])
	})
}

// A member's override bundle: any member may read effective entitlements, only an org admin may read or
// write the override, and a (non-superadmin) admin can't grant a member more than the org has.
func TestMemberEntitlementOverride(t *testing.T) {
	testdb.WithTables(t, entitlementTables, func() {
		alice := login(t, "alice@memov.test")
		org := createOrg(t, alice, "MemOvCorp")
		bob := joinOrg(t, alice, org, "bob@memov.test", "member")
		bobID := selfID(t, bob)
		outsider := login(t, "eve@memov.test")
		base := "/organizations/" + org + "/members/" + bobID

		// effective entitlements: members (incl. bob himself) may read; outsiders may not
		status, ent := do(t, http.MethodGet, base+"/entitlements", bob, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), ent["plan"])
		orgMaxURLs := ent["maxShortURLs"].(float64)
		require.Positive(t, orgMaxURLs, "the free plan has a finite short-link cap")
		status, _ = do(t, http.MethodGet, base+"/entitlements", outsider, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodGet, "/organizations/"+org+"/members/not-a-uuid/entitlements", alice, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/organizations/not-a-uuid/members/"+bobID+"/entitlements", alice, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)

		// the override bundle is admin-only, both ways
		status, _ = do(t, http.MethodGet, base+"/entitlement-override", bob, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, base+"/entitlement-override", bob, "", map[string]any{"maxShortURLs": 1})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodGet, "/organizations/"+org+"/members/not-a-uuid/entitlement-override", alice, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, "/organizations/not-a-uuid/members/"+bobID+"/entitlement-override", alice, "", map[string]any{})
		assert.Equal(t, http.StatusBadRequest, status)

		status, bundle := do(t, http.MethodGet, base+"/entitlement-override", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.NotEmpty(t, bundle["id"], "a member bundle is provisioned lazily")
		assert.Nil(t, bundle["maxShortURLs"], "nothing overridden yet: inherited")

		// a non-member has no member bundle in this org
		status, _ = do(t, http.MethodGet, "/organizations/"+org+"/members/"+selfID(t, outsider)+"/entitlement-override", alice, "", nil)
		assert.Equal(t, http.StatusNotFound, status)

		// the admin cannot grant above the org's own effective limits
		for name, body := range map[string]map[string]any{
			"numeric above the org":      {"maxShortURLs": int(orgMaxURLs) + 1},
			"unlimited over a finite":    {"maxShortURLs": -1},
			"feature the org lacks":      {"customKeys": true},
			"token lifetime not offered": {"apiTokenTtls": "7h"},
			"faster preview refresh":     {"previewRefreshMinDays": 0},
		} {
			status, res := do(t, http.MethodPut, base+"/entitlement-override", alice, "", body)
			assert.Equal(t, http.StatusForbidden, status, name)
			assert.NotEmpty(t, res["error"], name)
		}
		status, _ = do(t, http.MethodPut, base+"/entitlement-override", alice, "", "not an object")
		assert.Equal(t, http.StatusBadRequest, status)

		// restricting within the org's limits works and is effective for the member
		status, ent = do(t, http.MethodPut, base+"/entitlement-override", alice, "", map[string]any{"maxShortURLs": 3, "customKeys": false})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(3), ent["maxShortURLs"])
		status, ent = do(t, http.MethodGet, "/me/entitlements", bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(3), ent["maxShortURLs"])
		status, bundle = do(t, http.MethodGet, base+"/entitlement-override", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(3), bundle["maxShortURLs"])

		// a superadmin bypasses the cap
		root := login(t, "root@test.io")
		status, ent = do(t, http.MethodPut, base+"/entitlement-override", root, "", map[string]any{"maxShortURLs": int(orgMaxURLs) + 100, "customKeys": true})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, orgMaxURLs+100, ent["maxShortURLs"])
		assert.Equal(t, true, ent["customKeys"])
	})
}

// An organization's own override bundle is a superadmin comp: org admins can't touch it.
func TestOrgEntitlementOverride(t *testing.T) {
	testdb.WithTables(t, entitlementTables, func() {
		alice := login(t, "alice@orgov.test")
		org := createOrg(t, alice, "OrgOvCorp")
		root := login(t, "root@test.io")
		path := "/organizations/" + org + "/entitlement-override"

		status, _ := do(t, http.MethodGet, path, alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, path, alice, org, map[string]any{"customKeys": true})
		assert.Equal(t, http.StatusForbidden, status)

		status, bundle := do(t, http.MethodGet, path, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.NotEmpty(t, bundle["id"])

		status, ent := do(t, http.MethodPut, path, root, "", map[string]any{"customKeys": true, "maxCampaigns": 77})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, ent["customKeys"])
		assert.Equal(t, float64(77), ent["maxCampaigns"])
		assert.Equal(t, float64(0), ent["plan"], "an override grants above the plan without changing it")

		status, ent = do(t, http.MethodGet, "/organizations/"+org+"/entitlements", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(77), ent["maxCampaigns"])

		status, _ = do(t, http.MethodPut, path, root, "", "nope")
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

// Personal (org-less) entitlements and the generic bundle editor are superadmin tooling.
func TestCustomerEntitlementsAndBundles(t *testing.T) {
	testdb.WithTables(t, entitlementTables, func() {
		alice := login(t, "alice@custent.test")
		aliceID := selfID(t, alice)
		root := login(t, "root@test.io")
		base := "/customers/" + aliceID

		// none of the personal endpoints is open to the user themselves
		for _, r := range []struct{ method, path string }{
			{http.MethodGet, base + "/entitlements"},
			{http.MethodGet, base + "/entitlement-override"},
			{http.MethodPut, base + "/entitlement-override"},
			{http.MethodPut, base + "/plan"},
			{http.MethodGet, "/entitlements/root"},
			{http.MethodPut, "/entitlements/root"},
		} {
			status, _ := do(t, r.method, r.path, alice, "", map[string]any{"plan": 3})
			assert.Equal(t, http.StatusForbidden, status, r.method+" "+r.path)
		}
		status, _ := do(t, http.MethodGet, "/customers/not-a-uuid/entitlements", root, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)

		status, ent := do(t, http.MethodGet, base+"/entitlements", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), ent["plan"])

		status, ent = do(t, http.MethodPut, base+"/plan", root, "", map[string]int{"plan": 2})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), ent["plan"])
		status, _ = do(t, http.MethodPut, base+"/plan", root, "", "two")
		assert.Equal(t, http.StatusBadRequest, status)

		status, bundle := do(t, http.MethodGet, base+"/entitlement-override", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		bundleID, _ := bundle["id"].(string)
		require.NotEmpty(t, bundleID)

		status, ent = do(t, http.MethodPut, base+"/entitlement-override", root, "", map[string]any{"maxCampaigns": 42})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(42), ent["maxCampaigns"])
		status, ent = do(t, http.MethodGet, "/me/entitlements", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(42), ent["maxCampaigns"], "the personal override applies without an org")
		status, _ = do(t, http.MethodPut, base+"/entitlement-override", root, "", []int{1})
		assert.Equal(t, http.StatusBadRequest, status)

		// the generic editor, exercised on the user's own bundle so seeded defaults stay untouched
		status, got := do(t, http.MethodGet, "/entitlements/"+bundleID, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(42), got["maxCampaigns"])
		status, got = do(t, http.MethodPut, "/entitlements/"+bundleID, root, "", map[string]any{"maxCampaigns": 7})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(7), got["maxCampaigns"])
		status, _ = do(t, http.MethodPut, "/entitlements/"+bundleID, root, "", "x")
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/entitlements/no-such-bundle", root, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPut, "/entitlements/no-such-bundle", root, "", map[string]any{"maxCampaigns": 1})
		assert.Equal(t, http.StatusNotFound, status)

		// the seeded root bundle is readable
		status, got = do(t, http.MethodGet, "/entitlements/root", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "root", got["id"])
	})
}
