package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestLinkHealthRoutes(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "platform_setting", "shorturl", "campaign", "click_event",
		"health_target", "health_host_sub", "health_gift", "link_failover", "entitlement_grant"}
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		exec := func(sql string, args ...any) {
			t.Helper()
			conn, err := db.Get(ctx)
			require.NoError(t, err)
			defer conn.Release()
			_, err = conn.Exec(ctx, sql, args...)
			require.NoError(t, err)
		}
		alice := login(t, "alice@health.test")
		org := createOrg(t, alice, "HealthCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.example.com/sale"})
		require.Equal(t, http.StatusCreated, status, su)
		key := su["key"].(string)

		// Free: no monitoring
		status, body := do(t, http.MethodPost, "/monitoring/hosts", alice, org, map[string]any{"host": "shop.example.com"})
		assert.Equal(t, http.StatusForbidden, status, body)
		status, page := do(t, http.MethodGet, "/monitoring/hosts", alice, org, nil)
		require.Equal(t, http.StatusOK, status, page)
		assert.Equal(t, float64(0), page["quota"].(map[string]any)["limit"])
		hosts := page["hosts"].([]any)
		require.Len(t, hosts, 1, "the hosts its links use, not monitored")
		assert.Equal(t, "", hosts[0].(map[string]any)["coverage"])

		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/plan", login(t, "root@test.io"), "", map[string]int{"plan": 1})
		require.Equal(t, http.StatusOK, status)
		status, cov := do(t, http.MethodGet, "/monitoring/coverage?target=https://shop.example.com/x", alice, org, nil)
		require.Equal(t, http.StatusOK, status, cov)
		assert.Equal(t, "shop.example.com", cov["host"])
		assert.Equal(t, true, cov["entitled"], cov)
		assert.Equal(t, "", cov["coverage"])

		status, page = do(t, http.MethodPost, "/monitoring/hosts", alice, org, map[string]any{"host": "shop.example.com"})
		require.Equal(t, http.StatusCreated, status, page)
		assert.Equal(t, float64(1), page["quota"].(map[string]any)["used"])
		assert.Equal(t, "own", page["hosts"].([]any)[0].(map[string]any)["coverage"])

		status, lh := do(t, http.MethodPut, "/shorturls/"+key+"/health", alice, org, map[string]any{"backups": []string{"https://backup.example.org/sale"}, "unavailablePage": true})
		require.Equal(t, http.StatusOK, status, lh)
		assert.Equal(t, []any{"https://backup.example.org/sale"}, lh["settings"].(map[string]any)["backups"])
		assert.Equal(t, true, lh["status"].(map[string]any)["monitored"])
		status, lh = do(t, http.MethodGet, "/shorturls/"+key+"/health", alice, org, nil)
		require.Equal(t, http.StatusOK, status, lh)
		status, _ = do(t, http.MethodGet, "/shorturls/nope/health", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		status, badges := do(t, http.MethodGet, "/link-health", alice, org, nil)
		require.Equal(t, http.StatusOK, status, badges)
		assert.NotNil(t, badges["links"])

		// the redirect follows the failover column of its one lookup
		r := unavailableVisit(t, key, browserAccept, "")
		assert.Equal(t, http.StatusFound, r.status)
		assert.Equal(t, "https://shop.example.com/sale", r.header.Get("Location"))
		exec("UPDATE shorturl SET failover = 'https://backup.example.org/sale' WHERE key = $1", key)
		r = unavailableVisit(t, key, browserAccept, "")
		assert.Equal(t, http.StatusFound, r.status)
		assert.Equal(t, "https://backup.example.org/sale", r.header.Get("Location"))
		exec("UPDATE shorturl SET failover = '' WHERE key = $1", key)
		r = unavailableVisit(t, key, browserAccept, "he")
		assertVisitorPage(t, r, http.StatusServiceUnavailable, "הדף אינו זמין כרגע")
		assert.Equal(t, "300", r.header.Get("Retry-After"))
		r = unavailableVisit(t, key, "", "")
		assert.Equal(t, http.StatusServiceUnavailable, r.status)
		assert.Contains(t, r.body, "temporarily unavailable")

		// the admin stops monitoring (a member who didn't add it can't: linkhealth tests)
		status, _ = do(t, http.MethodDelete, "/monitoring/hosts/shop.example.com", alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodDelete, "/monitoring/hosts/shop.example.com", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// usage meter
		status, u := do(t, http.MethodGet, "/organizations/"+org+"/usage", alice, org, nil)
		require.Equal(t, http.StatusOK, status, u)
		assert.Equal(t, float64(3), meterOf(t, u, "maxMonitoredHosts")["limit"])
	})
}
