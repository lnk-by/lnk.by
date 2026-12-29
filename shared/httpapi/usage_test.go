package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
)

var usageTables = []string{"customer", "organization", "membership", "platform_role", "platform_setting", "sealed_context",
	"shorturl", "campaign", "entitlement_grant", "upload"}

func meterOf(t *testing.T, u map[string]any, field string) map[string]any {
	t.Helper()
	meters, ok := u["meters"].(map[string]any)
	require.True(t, ok, u)
	m, ok := meters[field].(map[string]any)
	require.True(t, ok, field)
	return m
}

func TestOrgUsage(t *testing.T) {
	testdb.WithTables(t, usageTables, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@usage.test")
		org := createOrg(t, alice, "Usage Co")

		status, camp := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Launch"})
		require.Equal(t, http.StatusCreated, status, camp)
		for _, target := range []string{"http://example.com/a", "http://example.com/b"} {
			status, _ := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": target, "campaignId": camp["id"]})
			require.Equal(t, http.StatusCreated, status)
		}
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "http://example.com/c"})
		require.Equal(t, http.StatusCreated, status)
		// one pending invitation counts as a seat (Free: 2 seats)
		status, _ = do(t, http.MethodPost, "/invitations", alice, org, map[string]string{"email": "bob@usage.test", "role": "member"})
		require.Equal(t, http.StatusCreated, status)
		// a superadmin comp: +10 links
		status, g := do(t, http.MethodPost, "/organizations/"+org+"/grants", root, "", map[string]any{"feature": "max_short_urls", "delta": 10})
		require.Equal(t, http.StatusCreated, status, g)
		ctx := context.Background()
		conn, err := shareddb.Get(ctx)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "INSERT INTO upload (store_key, organization_id, bytes, kind) VALUES ('k1', $1, $2, 'image')", org, 3*1024*1024+1)
		conn.Release()
		require.NoError(t, err)

		status, u := do(t, http.MethodGet, "/organizations/"+org+"/usage", alice, org, nil)
		require.Equal(t, http.StatusOK, status, u)
		assert.Equal(t, true, u["isAdmin"])
		assert.Equal(t, float64(0), u["nudgeThresholdPct"], "default: always show the buttons")
		assert.Nil(t, u["campaign"])
		links := meterOf(t, u, "maxShortURLs")
		assert.Equal(t, map[string]any{"used": float64(3), "plan": float64(25), "bonus": float64(10), "limit": float64(35)}, links)
		assert.Equal(t, float64(1), meterOf(t, u, "maxCampaigns")["used"])
		assert.Equal(t, float64(1), meterOf(t, u, "maxCampaigns")["limit"])
		assert.Equal(t, float64(2), meterOf(t, u, "maxSeats")["used"], "admin + pending invitation")
		storage := meterOf(t, u, "storageMb")
		assert.Equal(t, float64(4), storage["used"], "MB, rounded up")
		assert.Equal(t, float64(3*1024*1024+1), storage["usedBytes"])
		for _, f := range []string{"maxLandingPages", "maxRouters", "maxApiTokens", "maxNotificationSubscriptions", "maxBrandProtections"} {
			assert.Equal(t, float64(0), meterOf(t, u, f)["used"], f)
		}

		// links in this campaign
		status, u = do(t, http.MethodGet, "/organizations/"+org+"/usage?campaign="+camp["id"].(string), alice, org, nil)
		require.Equal(t, http.StatusOK, status, u)
		c := u["campaign"].(map[string]any)
		assert.Equal(t, float64(2), c["used"])
		assert.Equal(t, float64(5), c["limit"])
		status, _ = do(t, http.MethodGet, "/organizations/"+org+"/usage?campaign=not-a-uuid", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)

		// unlimited on the top plan: -1, no bonus part
		setPlan(t, org, 3)
		_, u = do(t, http.MethodGet, "/organizations/"+org+"/usage", alice, org, nil)
		assert.Equal(t, map[string]any{"used": float64(3), "plan": float64(-1), "bonus": float64(0), "limit": float64(-1)}, meterOf(t, u, "maxShortURLs"))
		setPlan(t, org, 0)

		// a plain member reads it but isn't an admin; an outsider can't; a superadmin can
		testdb.WithTable(t, "sealed_context", func() {}) // drop the pending invitation: its seat is needed
		bob := joinOrg(t, alice, org, "bob@usage.test", "member")
		status, u = do(t, http.MethodGet, "/organizations/"+org+"/usage", bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, u["isAdmin"])
		carol := login(t, "carol@usage.test")
		carolOrg := createOrg(t, carol, "Carol Co")
		status, _ = do(t, http.MethodGet, "/organizations/"+org+"/usage", carol, carolOrg, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, u = do(t, http.MethodGet, "/organizations/"+org+"/usage", root, "", nil)
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, u["isAdmin"], "a superadmin who isn't a member counts as an admin")
		// another organization's campaign is not found
		status, cc := do(t, http.MethodPost, "/campaigns", carol, carolOrg, map[string]string{"name": "Other"})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodGet, "/organizations/"+org+"/usage?campaign="+cc["id"].(string), alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// the threshold is a superadmin setting, 0..100
		status, _ = do(t, http.MethodPut, "/settings/usage.nudge_threshold_pct", root, "", map[string]any{"value": "80"})
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPut, "/settings/usage.nudge_threshold_pct", root, "", map[string]any{"value": "120"})
		assert.Equal(t, http.StatusBadRequest, status)
		_, u = do(t, http.MethodGet, "/organizations/"+org+"/usage", alice, org, nil)
		assert.Equal(t, float64(80), u["nudgeThresholdPct"])
	})
}
