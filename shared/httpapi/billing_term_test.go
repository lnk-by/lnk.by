package httpapi_test

import (
	"net/http"
	"testing"

	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubscriptionTermAPI(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "subscription", "payment", "billing_fake_decline", "audit_log"}
	testdb.WithTables(t, tables, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@term.test")
		acme := createOrg(t, alice, "Acme Term")
		path := "/admin/organizations/" + acme + "/subscription/term"

		// no subscription yet
		status, _ := do(t, http.MethodPut, path, root, "", map[string]any{"termPeriods": 3})
		assert.Equal(t, http.StatusNotFound, status)

		fakeCheckout(t, alice, acme, 1, "month", true)

		// superadmin only
		status, _ = do(t, http.MethodPut, path, alice, acme, map[string]any{"termPeriods": 3})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, path, alice, acme, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, path, "", "", map[string]any{"termPeriods": 3})
		assert.Equal(t, http.StatusUnauthorized, status)

		status, _ = do(t, http.MethodPut, path, root, "", map[string]any{"termPeriods": 0})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, path, root, "", map[string]any{"termPeriods": 3, "thenPlan": 2})
		assert.Equal(t, http.StatusBadRequest, status, "a paid follow-up plan")

		status, body := do(t, http.MethodPut, path, root, "", map[string]any{"termPeriods": 3})
		require.Equal(t, http.StatusOK, status)
		sub := body["subscription"].(map[string]any)
		assert.Equal(t, float64(3), sub["termPeriods"])
		assert.Equal(t, float64(1), sub["periodsBilled"])
		assert.NotNil(t, sub["termEndsAt"])

		// the org admin sees the term on /billing/subscription
		status, body = do(t, http.MethodGet, "/billing/subscription", alice, acme, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(3), body["subscription"].(map[string]any)["termPeriods"])

		// a renewal counts payment 2
		status, body = do(t, http.MethodPost, "/billing/fake/renew/"+acme, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), body["periodsBilled"])

		status, body = do(t, http.MethodDelete, path, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Nil(t, body["subscription"].(map[string]any)["termPeriods"])
	})
}
