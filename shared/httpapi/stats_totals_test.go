package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// GET /stats/totals: every link of the scope with its lifetime human clicks, as the per-link stats endpoint
// counts them (archived months + kept clicks, bots excluded as in Analytics), narrowed like /stats/summary.
func TestStatsTotals(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "campaign", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@totals.test")
		org := createOrg(t, alice, "TotalsCorp")
		newLink := func() string {
			t.Helper()
			status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com/t"})
			require.Equal(t, http.StatusCreated, status)
			return su["key"].(string)
		}
		busy, archived, idle := newLink(), newLink(), newLink()
		status, camp := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Spring"})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodPost, "/shorturls/campaign", alice, org, map[string]any{"keys": []string{busy}, "campaignId": camp["id"]})
		require.Equal(t, http.StatusOK, status)

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		click := func(key, ua string) {
			t.Helper()
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
			require.NoError(t, err)
			req.Header.Set("User-Agent", ua)
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
		}
		chrome := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
		click(busy, chrome)
		click(busy, chrome)
		click(busy, "Googlebot/2.1") // bots never count in the lifetime total, here and on the link's own stats
		click(archived, chrome)
		// months already dropped by retention live on in archived_clicks, their bots in archived_bot_clicks
		require.Equal(t, 1, testdb.ScanInt(t, `WITH u AS (UPDATE shorturl SET archived_clicks = 45, archived_bot_clicks = 5 WHERE key = $1 RETURNING 1) SELECT count(*) FROM u`, archived))

		totals := func(path, token, orgID string) map[string]any {
			t.Helper()
			status, body := do(t, http.MethodGet, path, token, orgID, nil)
			require.Equal(t, http.StatusOK, status, path)
			return body["totals"].(map[string]any)
		}
		all := totals("/stats/totals", alice, org)
		assert.Equal(t, map[string]any{busy: float64(2), archived: float64(41), idle: float64(0)}, all)

		// the same numbers as the per-link endpoint
		for key, n := range all {
			status, st := do(t, http.MethodGet, "/shorturls/"+key+"/stats", alice, org, nil)
			require.Equal(t, http.StatusOK, status)
			assert.Equal(t, n, st["total"], key)
		}

		// narrowed like /stats/summary
		assert.Equal(t, map[string]any{busy: float64(2)}, totals("/stats/totals?campaign="+camp["id"].(string), alice, org))
		assert.Equal(t, map[string]any{archived: float64(41), idle: float64(0)}, totals("/stats/totals?campaign=none", alice, org))
		assert.Equal(t, map[string]any{idle: float64(0)}, totals("/stats/totals?keys="+idle, alice, org))
		status, _ = do(t, http.MethodGet, "/stats/totals?campaign=nope", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)

		// another org's links never appear; a non-member is refused; the platform is the superadmin's
		dave := login(t, "dave@totals.test")
		daveOrg := createOrg(t, dave, "DaveCorp")
		status, su := do(t, http.MethodPost, "/shorturls", dave, daveOrg, map[string]string{"target": "https://example.com/d"})
		require.Equal(t, http.StatusCreated, status)
		davesKey := su["key"].(string)
		click(davesKey, chrome)
		assert.Equal(t, map[string]any{davesKey: float64(1)}, totals("/stats/totals", dave, daveOrg))
		assert.NotContains(t, totals("/stats/totals?keys="+davesKey, alice, org), davesKey, "keys stay within the org")
		status, _ = do(t, http.MethodGet, "/stats/totals", dave, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodGet, "/stats/totals?platform=1", alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		root := login(t, "root@test.io")
		assert.Len(t, totals("/stats/totals?platform=1", root, ""), 4)

		// today and this hour (UTC, the click-limit windows), humans only, for every link — the clicks above
		// are all from just now
		status, body := do(t, http.MethodGet, "/stats/totals", root, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{busy: float64(2), archived: float64(1), idle: float64(0)}, body["today"])
		assert.Equal(t, map[string]any{busy: float64(2), archived: float64(1), idle: float64(0)}, body["hour"])

		// gated by the plan's statsLevel like Analytics: today needs daily stats (2), this hour hourly (3)
		level := func(n int) map[string]any {
			t.Helper()
			status, _ := do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"statsLevel": n})
			require.Equal(t, http.StatusOK, status)
			status, body := do(t, http.MethodGet, "/stats/totals", alice, org, nil)
			require.Equal(t, http.StatusOK, status)
			return body
		}
		body = level(3)
		assert.Equal(t, body["today"], body["hour"])
		assert.Contains(t, body, "hour")
		body = level(2)
		assert.Equal(t, map[string]any{busy: float64(2), archived: float64(1), idle: float64(0)}, body["today"])
		assert.NotContains(t, body, "hour")
		body = level(1)
		assert.Len(t, body["totals"], 3)
		assert.NotContains(t, body, "today")
		assert.NotContains(t, body, "hour")
		// a plan without stats sees no totals
		body = level(0)
		assert.Empty(t, body["totals"])
		assert.NotContains(t, body, "today")
	})
}
