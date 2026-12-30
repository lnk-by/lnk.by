package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/clickid"
	testdb "github.com/lnk.by/shared/test/db"
)

// rawDo sends body as is (malformed JSON included) and returns the status and the decoded answer.
func rawDo(t *testing.T, method, path, token, org, origin, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if org != "" {
		req.Header.Set("X-Org-Id", org)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func TestConversionSettingsAndKeyErrors(t *testing.T) {
	testdb.WithTables(t, conversionTables, func() {
		alice := login(t, "alice@convedge.test")
		org := createOrg(t, alice, "EdgeCorp")
		settings := "/organizations/" + org + "/conversion-settings"
		keys := "/organizations/" + org + "/conversion-keys"

		status, _ := do(t, http.MethodGet, "/organizations/not-a-uuid/conversion-settings", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)

		// without the plan the model and window may still be set while tracking stays off
		status, s := do(t, http.MethodPut, settings, alice, org, map[string]any{"enabled": false, "model": "first", "windowDays": 7})
		require.Equal(t, http.StatusOK, status, s)
		assert.Equal(t, "first", s["model"])
		assert.Equal(t, false, s["available"])
		status, _ = do(t, http.MethodGet, "/stats/conversions/export", alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status, "no export without the plan")

		setPlan(t, org, 1)
		for name, body := range map[string]string{
			"malformed JSON":   `{"enabled": tru`,
			"window too small": `{"enabled": true, "model": "last", "windowDays": 0}`,
			"window too large": `{"enabled": true, "model": "last", "windowDays": 366}`,
			"unknown model":    `{"enabled": true, "model": "linear", "windowDays": 30}`,
		} {
			status, b := rawDo(t, http.MethodPut, settings, alice, org, "", body)
			assert.Equal(t, http.StatusBadRequest, status, "%s: %v", name, b)
		}
		status, s = do(t, http.MethodGet, settings, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(7), s["windowDays"], "a refused update changes nothing")

		// a member reads the settings but can't change them or see the keys
		bob := joinOrg(t, alice, org, "bob@convedge.test", "member")
		status, _ = do(t, http.MethodGet, settings, bob, org, nil)
		assert.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPut, settings, bob, org, map[string]any{"enabled": true, "model": "last", "windowDays": 90})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, keys, bob, org, map[string]any{"allowedOrigins": []string{"https://shop.test"}})
		assert.Equal(t, http.StatusForbidden, status)

		// keys: malformed bodies and ids, unknown keys
		status, _ = rawDo(t, http.MethodPost, keys, alice, org, "", `{"allowedOrigins": "https://shop.test"}`)
		assert.Equal(t, http.StatusBadRequest, status, "origins must be a list")
		status, k := do(t, http.MethodPost, keys, alice, org, map[string]any{"name": "Shop", "allowedOrigins": []string{"https://shop.test"}})
		require.Equal(t, http.StatusCreated, status)
		kid := k["id"].(string)
		unknown := "00000000-0000-4000-8000-000000000001"
		status, _ = do(t, http.MethodPut, keys+"/not-a-uuid", alice, org, map[string]any{"allowedOrigins": []string{"https://shop.test"}})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = rawDo(t, http.MethodPut, keys+"/"+kid, alice, org, "", `{"name": 1}`)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, keys+"/"+unknown, alice, org, map[string]any{"allowedOrigins": []string{"https://shop.test"}})
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, keys+"/"+unknown+"/rotate", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodDelete, keys+"/"+unknown, alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// another organization's admin can't touch the key
		carol := login(t, "carol@convedge.test")
		other := createOrg(t, carol, "OtherCorp")
		status, _ = do(t, http.MethodDelete, keys+"/"+kid, carol, other, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, "/organizations/"+other+"/conversion-keys/"+kid, carol, other, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// after a downgrade: keys can be listed, edited and revoked, but not rotated or created
		setPlan(t, org, 0)
		status, _ = do(t, http.MethodPost, keys+"/"+kid+"/rotate", alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, keys, alice, org, map[string]any{"allowedOrigins": []string{"https://shop.test"}})
		assert.Equal(t, http.StatusForbidden, status)
		status, list := doList(t, http.MethodGet, keys, alice)
		assert.Equal(t, http.StatusOK, status)
		assert.Len(t, list, 1)
		status, _ = do(t, http.MethodPut, keys+"/"+kid, alice, org, map[string]any{"name": "Old shop", "allowedOrigins": []string{"https://shop.test"}})
		assert.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodDelete, keys+"/"+kid, alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodPut, settings, alice, org, map[string]any{"enabled": true, "model": "last", "windowDays": 90})
		assert.Equal(t, http.StatusForbidden, status)
	})
}

func TestTrackBodyErrors(t *testing.T) {
	testdb.WithTables(t, conversionTables, func() {
		alice := login(t, "alice@trackedge.test")
		org := createOrg(t, alice, "TrackEdgeCorp")
		setPlan(t, org, 1)

		big := `{"customerId": "` + strings.Repeat("x", 5000) + `"}`
		status, body := rawDo(t, http.MethodPost, "/track/lead", alice, org, "", big)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status, body)
		status, body = rawDo(t, http.MethodPost, "/track/lead", alice, org, "", `{"customerId": "a"} {"customerId": "b"}`)
		assert.Equal(t, http.StatusBadRequest, status, body)
		assert.Contains(t, body["error"], "after the JSON object")
		status, body = rawDo(t, http.MethodPost, "/track/sale", alice, org, "", `[1, 2]`)
		assert.Equal(t, http.StatusBadRequest, status, body)
		status, _ = rawDo(t, http.MethodPost, "/track/refund", alice, org, "", ``)
		assert.Equal(t, http.StatusBadRequest, status, "an empty body")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM conversion_event"))
	})
}

// The browser endpoint answers its own errors (with its CORS headers, not the API's "*"): bad bodies, the
// plan's quota, a stale click id (stored unattributed, not an error).
func TestBrowserTrackErrors(t *testing.T) {
	testdb.WithTables(t, conversionTables, func() {
		alice := login(t, "alice@browseredge.test")
		org := createOrg(t, alice, "BrowserEdgeCorp")
		setPlan(t, org, 1)
		status, k := do(t, http.MethodPost, "/organizations/"+org+"/conversion-keys", alice, org, map[string]any{"allowedOrigins": []string{"https://shop.test"}})
		require.Equal(t, http.StatusCreated, status)
		path := "/track/browser/" + k["key"].(string)
		const shop = "https://shop.test"

		status, body := rawDo(t, http.MethodPost, path, "", "", shop, `{"customerId": "c", "amount": "10"}`)
		assert.Equal(t, http.StatusBadRequest, status, body)
		status, _ = rawDo(t, http.MethodPost, path, "", "", shop, `{"customerId": "`+strings.Repeat("x", 5000)+`"}`)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status)
		status, body = rawDo(t, http.MethodPost, path, "", "", shop, `{"customerId": "c", "amount": 10, "currency": "dollars"}`)
		assert.Equal(t, http.StatusBadRequest, status, body)
		assert.Contains(t, body["error"], "currency")

		// a click id of no click of this organization: stored, unattributed
		stale := clickid.Format(clickid.New(clickid.Epoch.AddDate(1, 0, 0)))
		status, body = rawDo(t, http.MethodPost, path, "", "", shop, `{"eventName": "signup", "clickId": "`+stale+`"}`)
		require.Equal(t, http.StatusCreated, status, body)
		assert.Equal(t, false, body["attributed"])
		status, body = rawDo(t, http.MethodPost, path, "", "", shop, `{"eventName": "signup", "clickId": "`+stale+`"}`)
		assert.Equal(t, http.StatusOK, status, "a repeat is a duplicate")
		assert.Equal(t, true, body["duplicate"])

		// over the quota: 403 from the browser endpoint too
		testdb.ScanInt(t, "UPDATE conversion_usage SET conversions = 1000 WHERE organization_id = $1 RETURNING conversions", org)
		req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(`{"customerId": "late"}`))
		require.NoError(t, err)
		req.Header.Set("Origin", shop)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
		assert.Equal(t, shop, resp.Header.Get("Access-Control-Allow-Origin"), "the shop's page can read why")
		var refused map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&refused))
		assert.Contains(t, refused["error"], "quota")
	})
}
