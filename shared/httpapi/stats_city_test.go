package httpapi_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// City statistics (docs/ANALYTICS.md, "Cities"): cities come from the edge headers here (no GeoIP database in
// tests), are collected for every plan and shown only with the plan's cityStats switch (Pro and up).
func TestStatsCities(t *testing.T) {
	t.Setenv("GEO_COUNTRY_HEADER", "CloudFront-Viewer-Country")
	t.Setenv("GEO_REGION_HEADER", "CloudFront-Viewer-Country-Region-Name")
	t.Setenv("GEO_CITY_HEADER", "CloudFront-Viewer-City")
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@cities.test")
		org := createOrg(t, alice, "CityCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		click := func(country, region, city string) {
			t.Helper()
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
			require.NoError(t, err)
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
			req.Header.Set("CloudFront-Viewer-Country", country)
			req.Header.Set("CloudFront-Viewer-Country-Region-Name", region)
			req.Header.Set("CloudFront-Viewer-City", city)
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
		}
		click("IL", "Tel Aviv District", "Tel%20Aviv")
		click("IL", "Tel Aviv District", "Tel Aviv")
		click("IL", "Haifa District", "Haifa")
		click("DE", "", "")

		get := func(path string) (int, map[string]any) {
			t.Helper()
			return do(t, http.MethodGet, path, alice, org, nil)
		}
		cityFilter := "filter=" + url.QueryEscape("city:IL|Haifa District|Haifa")

		// Starter (statsLevel 3 is Pro; Starter has 2): no cities, and asking for them is a 403
		setPlan(t, org, 1)
		status, sum := get("/stats/summary")
		require.Equal(t, http.StatusOK, status)
		if dims, ok := sum["dims"].(map[string]any); ok {
			assert.NotContains(t, dims, "city")
		}
		status, _ = get("/stats/summary?series=city")
		assert.Equal(t, http.StatusForbidden, status)
		status, perLink := get("/shorturls/" + key + "/stats")
		require.Equal(t, http.StatusOK, status)
		assert.NotContains(t, perLink, "byCity")
		status, geo := get("/stats/geo")
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, geo, "city")
		assert.NotContains(t, geo, "path", "the file path is for a superadmin")

		// Pro: the Cities breakdown, the city filter and series, the per-link byCity
		setPlan(t, org, 2)
		status, sum = get("/stats/summary")
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"IL|Tel Aviv District|Tel Aviv": float64(2), "IL|Haifa District|Haifa": float64(1)},
			sum["dims"].(map[string]any)["city"])
		status, sum = get("/stats/summary?" + cityFilter)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), sum["total"])
		status, sum = get("/stats/summary?series=city")
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "IL|Tel Aviv District|Tel Aviv", sum["series"].(map[string]any)["values"].([]any)[0])
		status, perLink = get("/shorturls/" + key + "/stats")
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), perLink["byCity"].(map[string]any)["IL|Haifa District|Haifa"])

		// back on Free: a city filter is refused before anything else that level allows
		setPlan(t, org, 0)
		status, _ = get("/stats/export?table=breakdowns&" + cityFilter)
		assert.Equal(t, http.StatusForbidden, status)
	})
}
