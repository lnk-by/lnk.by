package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// An organization's visitor counting period: any member reads it, an org admin or a superadmin sets it;
// unknown periods and periods longer than the plan allows are refused with 400; the platform default
// (System settings) applies when the org has no choice, cut to the plan; a change destroys the open secret.
func TestVisitorSettings(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "platform_setting", "shorturl", "click_event", "visitor_secret"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@vis.test")
		org := createOrg(t, alice, "VisCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@vis.test", "member")
		setPlan(t, org, 1) // Starter: at most a month
		dave := login(t, "dave@vis.test")
		daveOrg := createOrg(t, dave, "DaveCorp")
		root := login(t, "root@test.io")
		path := "/organizations/" + org + "/visitor-settings"

		// a member reads it; before any click there is no open period
		status, vs := do(t, http.MethodGet, path, bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"period": nil, "platformDefault": "month", "planMax": "month", "effective": "month"}, vs)

		// a click opens the month's secret
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com/v"})
		require.Equal(t, http.StatusCreated, status)
		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		click := func() {
			t.Helper()
			resp, err := noFollow.Get(srv.URL + "/go/" + su["key"].(string))
			require.NoError(t, err)
			_ = resp.Body.Close()
		}
		click()
		live := func() int {
			return testdb.ScanInt(t, "SELECT count(*) FROM visitor_secret WHERE org_id = $1 AND secret IS NOT NULL", org)
		}
		require.Equal(t, 1, live())
		status, vs = do(t, http.MethodGet, path, bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.NotEmpty(t, vs["currentFrom"])
		assert.NotEmpty(t, vs["currentTo"])

		// rights: a member can't change it, a non-member can't read or change it
		status, _ = do(t, http.MethodPut, path, bob, org, map[string]any{"period": "week"})
		assert.Equal(t, http.StatusForbidden, status, "a member can't change it")
		for _, m := range []string{http.MethodGet, http.MethodPut} {
			status, _ = do(t, m, path, dave, daveOrg, map[string]any{"period": "week"})
			assert.Equalf(t, http.StatusForbidden, status, "%s by a non-member", m)
		}

		// validation and the plan cap
		for _, bad := range []any{"fortnight", 7, true} {
			status, _ = do(t, http.MethodPut, path, alice, org, map[string]any{"period": bad})
			assert.Equalf(t, http.StatusBadRequest, status, "%v", bad)
		}
		status, _ = do(t, http.MethodPut, path, alice, org, map[string]any{"period": "year"})
		assert.Equal(t, http.StatusBadRequest, status, "longer than the plan allows")
		assert.Equal(t, 1, live(), "a refused change keeps the secret")

		// the same effective period keeps the secret; another one destroys it
		status, vs = do(t, http.MethodPut, path, alice, org, map[string]any{"period": "month"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "month", vs["period"])
		assert.Equal(t, 1, live(), "month → month changes nothing")
		status, vs = do(t, http.MethodPut, path, alice, org, map[string]any{"period": "week"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "week", vs["effective"])
		assert.Nil(t, vs["currentFrom"], "no open period until the next click")
		assert.Equal(t, 0, live(), "the month's secret is destroyed now")
		click()
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM visitor_secret WHERE org_id = $1 AND secret IS NOT NULL AND period = 'week'", org))

		// a superadmin may set it; null returns to the platform default
		status, vs = do(t, http.MethodPut, path, root, "", map[string]any{"period": "day"})
		require.Equal(t, http.StatusOK, status, "a superadmin may set it")
		assert.Equal(t, "day", vs["effective"])
		status, vs = do(t, http.MethodPut, path, alice, org, map[string]any{"period": nil})
		require.Equal(t, http.StatusOK, status)
		assert.Nil(t, vs["period"])
		assert.Equal(t, "month", vs["effective"])

		// the platform default is cut to the plan: a year by default, but Starter allows a month
		status, _ = do(t, http.MethodPut, "/settings/visitors.period", root, "", map[string]any{"value": "year"})
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPut, "/settings/visitors.period", root, "", map[string]any{"value": "fortnight"})
		assert.Equal(t, http.StatusBadRequest, status, "not one of the choices")
		status, vs = do(t, http.MethodGet, path, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "year", vs["platformDefault"])
		assert.Equal(t, "month", vs["effective"])

		// a plan allowing a year (an override) lifts the cap
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxVisitorPeriodDays": 366})
		require.Equal(t, http.StatusOK, status)
		status, vs = do(t, http.MethodGet, path, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "year", vs["planMax"])
		assert.Equal(t, "year", vs["effective"], "the year default now applies")
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxVisitorPeriodDays": 400})
		assert.Equal(t, http.StatusBadRequest, status, "at most 366 days")
	})
}
