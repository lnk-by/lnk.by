package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// The referral link: only while the program is on; its bonus organization must be one the caller
// administers; rotating it issues a new code and a new short link.
func TestReferralLinkManagement(t *testing.T) {
	testdb.WithTables(t, referralTables, func() {
		// a public app URL: the test server's 127.0.0.1 is a raw-IP target, which link screening flags
		t.Setenv("APP_BASE_URL", "https://app.example.com")
		root := login(t, "root@test.io")
		alice := login(t, "alice@reflink.test")
		orgA := createOrg(t, alice, "RefLinkA")
		carol := login(t, "carol@reflink.test")
		orgC := createOrg(t, carol, "RefLinkC")

		// switched off: every customer-side action is refused
		status, _ := do(t, http.MethodPut, "/admin/referral-bonus", root, "", map[string]any{"config": referralConfig(nil), "settings": map[string]any{"enabled": false}})
		require.Equal(t, http.StatusOK, status)
		for _, r := range []struct{ method, path string }{
			{http.MethodGet, "/me/referral-link"},
			{http.MethodPut, "/me/referral-link"},
			{http.MethodPost, "/me/referral-link/rotate"},
			{http.MethodPost, "/referrals"},
			{http.MethodPost, "/referrals/claim"},
		} {
			status, _ := do(t, r.method, r.path, alice, orgA, map[string]any{})
			assert.Equal(t, http.StatusForbidden, status, r.method+" "+r.path)
			status, _ = do(t, r.method, r.path, "", "", map[string]any{})
			assert.Equal(t, http.StatusUnauthorized, status, "anonymous "+r.method+" "+r.path)
		}

		defer enableReferrals(t, root, nil)()

		status, link := do(t, http.MethodGet, "/me/referral-link", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status)
		code := link["code"].(string)
		assert.Contains(t, link["url"], "/join?ref="+code)

		// choosing the bonus organization
		status, _ = do(t, http.MethodPut, "/me/referral-link", alice, orgA, map[string]any{})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, "/me/referral-link", alice, orgA, "x")
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, "/me/referral-link", alice, orgA, map[string]any{"bonusOrgId": orgC})
		assert.Equal(t, http.StatusForbidden, status, "alice doesn't administer RefLinkC")
		status, link = do(t, http.MethodPut, "/me/referral-link", alice, orgA, map[string]any{"bonusOrgId": orgA})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, orgA, link["bonusOrgId"])
		assert.Equal(t, code, link["code"], "the code is kept")
		require.NotEmpty(t, link["shortKey"], "a short link is made in the bonus org")
		firstKey := link["shortKey"].(string)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM shorturl WHERE key = $1 AND organization_id = $2", firstKey, orgA))

		// rotating issues a new code and a new short link
		status, rotated := do(t, http.MethodPost, "/me/referral-link/rotate", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status)
		assert.NotEqual(t, code, rotated["code"])
		require.NotEmpty(t, rotated["shortKey"])
		assert.NotEqual(t, firstKey, rotated["shortKey"])
		assert.Contains(t, rotated["shortUrl"], rotated["shortKey"].(string))

		// the old code no longer claims anything
		bob := login(t, "bob@reflink.test")
		status, claimed := do(t, http.MethodPost, "/referrals/claim", bob, "", map[string]string{"ref": code})
		require.Equal(t, http.StatusOK, status, "an unknown code is not an error, just no referral")
		assert.Nil(t, claimed["referral"])
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM referral"))
		status, _ = do(t, http.MethodPost, "/referrals/claim", bob, "", "x")
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

// Referral listing/withdrawal scoping and the superadmin referral tools' input validation.
func TestReferralGuards(t *testing.T) {
	testdb.WithTables(t, referralTables, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@refguard.test")
		orgA := createOrg(t, alice, "RefGuardA")
		carol := login(t, "carol@refguard.test")
		orgC := createOrg(t, carol, "RefGuardC")
		unknown := "00000000-0000-0000-0000-00000000abcd"

		// terms: members of the asked org only; a malformed orgId is a 400
		status, _ := do(t, http.MethodGet, "/referral-bonus", "", "", nil)
		assert.Equal(t, http.StatusUnauthorized, status)
		status, _ = do(t, http.MethodGet, "/referral-bonus?orgId=nope", alice, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/referral-bonus?orgId="+orgC, alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodGet, "/referral-bonus?orgId="+orgA, alice, "", nil)
		assert.Equal(t, http.StatusOK, status)

		// the list: malformed org → 400; someone else's org → just the caller's own (none)
		status, _ = doListOrg(t, http.MethodGet, "/referrals", "", orgA)
		assert.Equal(t, http.StatusUnauthorized, status)
		status, _ = doListOrg(t, http.MethodGet, "/referrals?orgId=nope", alice, "")
		assert.Equal(t, http.StatusBadRequest, status)
		status, list := doListOrg(t, http.MethodGet, "/referrals?orgId="+orgC, alice, "")
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, list)

		// withdrawal is by the referrer only, of an existing invitation
		status, _ = do(t, http.MethodDelete, "/referrals/nope", alice, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodDelete, "/referrals/"+unknown, "", "", nil)
		assert.Equal(t, http.StatusUnauthorized, status)
		status, _ = do(t, http.MethodDelete, "/referrals/"+unknown, alice, "", nil)
		assert.Equal(t, http.StatusNotFound, status)

		// superadmin tools
		for _, r := range []struct{ method, path string }{
			{http.MethodGet, "/admin/referrals/" + unknown},
			{http.MethodPost, "/admin/referrals/" + unknown + "/approve"},
			{http.MethodPost, "/admin/referrals/run"},
			{http.MethodGet, "/organizations/" + orgA + "/grants"},
			{http.MethodPost, "/organizations/" + orgA + "/grants"},
			{http.MethodDelete, "/organizations/" + orgA + "/grants/" + unknown},
		} {
			status, _ := do(t, r.method, r.path, alice, orgA, map[string]any{})
			assert.Equal(t, http.StatusForbidden, status, r.method+" "+r.path)
		}
		status, _ = do(t, http.MethodGet, "/admin/referrals/"+unknown, root, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodGet, "/admin/referrals/nope", root, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPost, "/admin/referrals/"+unknown+"/approve", root, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodGet, "/admin/referrals?org=nope", root, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, page := do(t, http.MethodGet, "/admin/referrals?org="+orgA+"&limit=5&offset=0", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), page["total"])
		status, ran := do(t, http.MethodPost, "/admin/referrals/run", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), ran["changed"], "nothing is due")
		status, _ = do(t, http.MethodPost, "/organizations/"+orgA+"/grants", root, "", "x")
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodDelete, "/organizations/nope/grants/"+unknown, root, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodDelete, "/organizations/"+orgA+"/grants/nope", root, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
	})
}
