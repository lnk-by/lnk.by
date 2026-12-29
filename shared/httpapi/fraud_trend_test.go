package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// The fraud trend (docs/FRAUD_EVENTS.md) is superadmin-only; a refused flagged URL shows up as today's event
// in the requested time zone, split by detector on request.
func TestFraudTrend(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "blocked_attempt", "blocked_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@fraud.test")
		org := createOrg(t, alice, "FraudCo")
		status, _ := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://g00gle.com/login"})
		require.Equal(t, http.StatusUnprocessableEntity, status)

		status, _ = doList(t, http.MethodGet, "/admin/fraud-trend", alice)
		assert.Equal(t, http.StatusForbidden, status)

		root := login(t, "root@test.io")
		status, days := doList(t, http.MethodGet, "/admin/fraud-trend?days=2&tz=Asia/Tokyo&by=detector", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, days, 2)
		assert.Equal(t, float64(0), days[0]["count"])
		assert.Equal(t, float64(1), days[1]["count"])
		assert.Equal(t, map[string]any{"heuristic": float64(1)}, days[1]["by"])

		status, days = doList(t, http.MethodGet, "/admin/fraud-trend", root)
		require.Equal(t, http.StatusOK, status)
		assert.Len(t, days, 30) // the default window, no breakdown
		assert.NotContains(t, days[29], "by")

		status, _ = doList(t, http.MethodGet, "/admin/fraud-trend?tz=Mars/Olympus", root)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = doList(t, http.MethodGet, "/admin/fraud-trend?by=org", root)
		assert.Equal(t, http.StatusBadRequest, status)
	})
}
