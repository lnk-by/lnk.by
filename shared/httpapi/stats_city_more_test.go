package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// The cityStats switch is its own entitlement (docs/ANALYTICS.md, "Cities"), not part of statsLevel: a Pro
// org without it (a superadmin override) sees no cities anywhere, a Starter org with it sees only the Cities
// breakdown; the exports follow the same switch.
func TestStatsCitiesSwitch(t *testing.T) {
	t.Setenv("GEO_COUNTRY_HEADER", "CF-IPCountry")
	t.Setenv("GEO_REGION_HEADER", "cf-region")
	t.Setenv("GEO_CITY_HEADER", "cf-ipcity")
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@cityswitch.test")
		root := login(t, "root@test.io")
		org := createOrg(t, alice, "SwitchCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		click := func(h map[string]string) {
			t.Helper()
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
			require.NoError(t, err)
			req.Header.Set("User-Agent", testBrowserUA)
			for k, v := range h {
				req.Header.Set(k, v)
			}
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
		}
		// header names are case-insensitive; the city is URL-decoded and cleaned of the value separator
		click(map[string]string{"cf-ipcountry": "pt", "CF-Region": "Lisbon", "CF-IPCity": "Lisboa"})
		click(map[string]string{"CF-IPCountry": "PT", "cf-region": "Lisbon", "cf-ipcity": "Lis%7Cboa"})
		click(map[string]string{"CF-IPCountry": "PT", "cf-region": "Porto"}) // a region without a city is not kept
		click(map[string]string{"cf-ipcity": "Nowhere"})                     // a city without a country is not kept
		click(map[string]string{"User-Agent": "Googlebot/2.1", "CF-IPCountry": "PT", "cf-ipcity": "Lisboa"})

		lisboa := "PT|Lisbon|Lisboa"
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND city = 'Lisboa' AND NOT bot", key))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND city IS NULL AND region IS NULL AND country = 'PT'", key))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND city IS NULL AND country = 'UNKNOWN'", key))

		get := func(path string) (int, map[string]any) {
			t.Helper()
			return do(t, http.MethodGet, path, alice, org, nil)
		}
		override := func(body map[string]any) {
			t.Helper()
			status, _ := do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", body)
			require.Equal(t, http.StatusOK, status)
		}
		breakdownDims := func() map[string][]string {
			t.Helper()
			status, _, body := raw(t, "/stats/export?format=json&table=breakdowns", alice, org)
			require.Equal(t, http.StatusOK, status, string(body))
			var js struct {
				Breakdowns []map[string]any `json:"breakdowns"`
			}
			require.NoError(t, json.Unmarshal(body, &js), string(body))
			out := map[string][]string{}
			for _, r := range js.Breakdowns {
				out[r["dimension"].(string)] = append(out[r["dimension"].(string)], r["value"].(string))
			}
			return out
		}
		cityFilter := "filter=" + url.QueryEscape("city:"+lisboa)

		// Pro: cities in the summary, the export and the per-link CSV
		setPlan(t, org, 2)
		status, sum := get("/stats/summary")
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{lisboa: float64(2)}, sum["dims"].(map[string]any)["city"], "bots are not counted")
		assert.Equal(t, []string{lisboa}, breakdownDims()["city"])
		status, _, csvBody := raw(t, "/shorturls/"+key+"/stats?format=csv", alice, org)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, string(csvBody), lisboa)
		status, _ = get("/stats/live?" + cityFilter)
		assert.Equal(t, http.StatusOK, status)
		status, _ = get("/stats/decay?" + cityFilter)
		assert.Equal(t, http.StatusOK, status)

		// Pro without cityStats: no cities anywhere, and asking for them is refused
		override(map[string]any{"cityStats": false})
		status, sum = get("/stats/summary")
		require.Equal(t, http.StatusOK, status)
		dims := sum["dims"].(map[string]any)
		assert.NotContains(t, dims, "city")
		assert.Contains(t, dims, "country", "the rest of level 3 stays")
		exported := breakdownDims()
		assert.NotContains(t, exported, "city")
		assert.Contains(t, exported, "country")
		status, perLink := get("/shorturls/" + key + "/stats")
		require.Equal(t, http.StatusOK, status)
		assert.NotContains(t, perLink, "byCity")
		assert.Contains(t, perLink["byCountry"], "PT")
		status, _, csvBody = raw(t, "/shorturls/"+key+"/stats?format=csv", alice, org)
		require.Equal(t, http.StatusOK, status)
		assert.NotContains(t, string(csvBody), "Lisboa")
		for _, path := range []string{"/stats/summary?series=city", "/stats/summary?" + cityFilter, "/stats/live?" + cityFilter,
			"/stats/decay?" + cityFilter, "/stats/export?format=json&" + cityFilter} {
			status, _ = get(path)
			assert.Equal(t, http.StatusForbidden, status, path)
		}
		status, _ = get("/stats/summary?series=country")
		assert.Equal(t, http.StatusOK, status, "other series are fine")

		// Starter with cityStats: the Cities breakdown on its own, without the rest of level 3
		setPlan(t, org, 1)
		override(map[string]any{"cityStats": true})
		status, sum = get("/stats/summary")
		require.Equal(t, http.StatusOK, status)
		dims = sum["dims"].(map[string]any)
		assert.Equal(t, map[string]any{lisboa: float64(2)}, dims["city"])
		assert.NotContains(t, dims, "country")
		assert.NotContains(t, dims, "device")
		status, perLink = get("/shorturls/" + key + "/stats")
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{lisboa: float64(2)}, perLink["byCity"])
		status, _ = get("/stats/summary?series=city")
		assert.Equal(t, http.StatusOK, status, "a series needs level 3: no series, but no refusal either")

		// the superadmin sees every city, whatever the org's plan
		override(map[string]any{})
		setPlan(t, org, 0)
		status, sum = do(t, http.MethodGet, "/stats/summary", root, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{lisboa: float64(2)}, sum["dims"].(map[string]any)["city"])
	})
}

// GET /stats/geo: what the analytics UI needs to explain missing cities; the database's file path is for a
// superadmin only.
func TestStatsGeoEndpoint(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		alice := login(t, "alice@geo.test")
		status, body := do(t, http.MethodGet, "/stats/geo", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		for _, k := range []string{"resolver", "loaded", "hasCities", "city"} {
			assert.Contains(t, body, k)
		}
		assert.Equal(t, false, body["loaded"], "no GeoIP database in the tests")
		assert.NotContains(t, body, "path")

		t.Setenv("GEO_CITY", "off")
		_, body = do(t, http.MethodGet, "/stats/geo", login(t, "root@test.io"), "", nil)
		assert.Equal(t, true, body["cityDisabled"])
	})
}

