package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

var requestTables = []string{"request_comment", "request", "entitlement_grant", "blocked_attempt", "customer", "organization", "membership", "platform_role"}

// TestRequestsAPI: a member asks for more, the admin sees it in "To decide" and forwards it, a superadmin
// applies a comp; strangers get 404; inbox items link to the request.
func TestRequestsAPI(t *testing.T) {
	testdb.WithTables(t, requestTables, func() {
		admin := login(t, "admin@req.test")
		org := createOrg(t, admin, "Req")
		openSeats(t, admin, org)
		member := joinOrg(t, admin, org, "member@req.test", "member")
		setPlan(t, org, 0) // back to free: campaigns are limited
		stranger := login(t, "stranger@req.test")
		strangerOrg := createOrg(t, stranger, "Elsewhere")
		root := login(t, "root@test.io")

		status, body := do(t, http.MethodPost, "/requests", member, org, map[string]any{
			"type": "more_capacity", "payload": map[string]any{"meter": "maxCampaigns", "amount": 50, "reason": "Spring"}})
		require.Equal(t, http.StatusCreated, status, body)
		id := body["id"].(string)
		assert.Equal(t, "pending", body["status"])

		status, body = do(t, http.MethodPost, "/requests", member, org, map[string]any{
			"type": "more_capacity", "payload": map[string]any{"meter": "maxCampaigns", "amount": 5}})
		assert.Equal(t, http.StatusConflict, status, body)
		status, _ = do(t, http.MethodPost, "/requests", member, org, map[string]any{"type": "nope", "payload": map[string]any{}})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPost, "/requests", "", org, map[string]any{"type": "more_capacity"})
		assert.Equal(t, http.StatusUnauthorized, status)

		status, sum := do(t, http.MethodGet, "/requests/summary", admin, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 1, sum["toDecide"])
		status, page := do(t, http.MethodGet, "/requests?box=decide&status=pending", admin, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 1, page["total"])
		status, page = do(t, http.MethodGet, "/requests?box=mine", member, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 1, page["total"])

		// the admin's inbox links to the request
		status, inbox := do(t, http.MethodGet, "/inbox", admin, org, nil)
		require.Equal(t, http.StatusOK, status)
		items := inbox["items"].([]any)
		require.NotEmpty(t, items)
		first := items[0].(map[string]any)
		assert.Equal(t, "request.created", first["source"])
		assert.Equal(t, "/requests/"+id, first["link"])

		// strangers: 404 everywhere
		for _, path := range []string{"/requests/" + id} {
			status, _ = do(t, http.MethodGet, path, stranger, strangerOrg, nil)
			assert.Equal(t, http.StatusNotFound, status)
		}
		status, _ = do(t, http.MethodPost, "/requests/"+id+"/comments", stranger, strangerOrg, map[string]string{"body": "hi"})
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/requests/"+id+"/approve", stranger, strangerOrg, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/requests/"+id+"/approve", member, org, nil)
		assert.Equal(t, http.StatusForbidden, status, "not one's own")

		status, th := do(t, http.MethodPost, "/requests/"+id+"/comments", admin, org, map[string]string{"body": "Asking lnk.by"})
		require.Equal(t, http.StatusCreated, status, th)
		assert.Len(t, th["thread"], 1)

		status, th = do(t, http.MethodPost, "/requests/"+id+"/approve", admin, org, map[string]any{"comment": "Forwarding"})
		require.Equal(t, http.StatusOK, status, th)
		assert.Equal(t, "approved", th["status"])
		child := th["forwardedTo"].(string)
		require.NotEmpty(t, child)

		status, th = do(t, http.MethodGet, "/requests/"+child, root, "", nil)
		require.Equal(t, http.StatusOK, status, th)
		assert.Equal(t, "custom_plan", th["type"])
		assert.Equal(t, true, th["canDecide"])
		status, th = do(t, http.MethodPost, "/requests/"+child+"/approve", root, "", map[string]any{
			"comment": "On us", "grants": []map[string]any{{"feature": "maxCampaigns", "delta": 50}}})
		require.Equal(t, http.StatusOK, status, th)
		assert.Equal(t, "approved", th["status"])
		status, usage := do(t, http.MethodGet, "/organizations/"+org+"/usage", member, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 50, usage["meters"].(map[string]any)["maxCampaigns"].(map[string]any)["bonus"])

		status, sum = do(t, http.MethodGet, "/requests/summary", admin, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 0, sum["toDecide"])
	})
}

// TestBlockedAccountAppeal: a blocked account is refused everywhere but the requests routes, where it can
// appeal; the superadmin's approval reactivates it.
func TestBlockedAccountAppeal(t *testing.T) {
	testdb.WithTables(t, requestTables, func() {
		user := login(t, "blocked@req.test")
		org := createOrg(t, user, "Blocked")
		root := login(t, "root@test.io")
		uid := selfID(t, user)
		sqlExec(t, `UPDATE customer SET status = 'blocked', status_note = 'auto-blocked: 5 flagged URL submissions' WHERE id = $1`, uid)

		status, _ := do(t, http.MethodGet, "/inbox", user, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, body := do(t, http.MethodPost, "/requests", user, org, map[string]any{
			"type": "more_capacity", "payload": map[string]any{"meter": "maxCampaigns", "amount": 1}})
		assert.Equal(t, http.StatusForbidden, status, body)
		status, body = do(t, http.MethodPost, "/requests", user, org, map[string]any{
			"type": "blocked_appeal", "payload": map[string]any{"kind": "account", "explanation": "Those were my test URLs"}})
		require.Equal(t, http.StatusCreated, status, body)
		id := body["id"].(string)
		status, page := do(t, http.MethodGet, "/requests", user, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 1, page["total"])

		status, th := do(t, http.MethodPost, "/requests/"+id+"/approve", root, "", nil)
		require.Equal(t, http.StatusOK, status, th)
		status, _ = do(t, http.MethodGet, "/inbox", user, org, nil)
		assert.Equal(t, http.StatusOK, status, "active again")

		// a cancelled account gets no such exception
		sqlExec(t, `UPDATE customer SET status = 'cancelled' WHERE id = $1`, uid)
		status, _ = do(t, http.MethodGet, "/requests", user, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
	})
}
