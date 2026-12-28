package httpapi_test

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// Drill-down filters, breakdown over time, live view and link decay (docs/ANALYTICS.md, "More analytics").
func TestStatsMore(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@more.test")
		org := createOrg(t, alice, "MoreCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		click := func(q, referer, ua string) {
			t.Helper()
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key+q, nil)
			require.NoError(t, err)
			req.Header.Set("Referer", referer)
			req.Header.Set("User-Agent", ua)
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
		}
		iphone := "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
		chrome := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
		click("", "https://t.co/abc", iphone)
		click("", "https://t.co/abc", iphone)
		click("?utm_source=news", "", chrome)

		get := func(path, token, orgID string) (int, map[string]any) {
			t.Helper()
			return do(t, http.MethodGet, path, token, orgID, nil)
		}
		f := func(pairs ...string) string {
			v := url.Values{}
			for _, p := range pairs {
				v.Add("filter", p)
			}
			return v.Encode()
		}

		// plan level 1 (free): no filters (403), no live view or decay (403); an unknown dimension is still a 400
		status, _ = get("/stats/summary?"+f("device:mobile"), alice, org)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = get("/stats/summary?"+f("password:x"), alice, org)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = get("/stats/live", alice, org)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = get("/stats/decay", alice, org)
		assert.Equal(t, http.StatusForbidden, status)

		// level 2: decay, still no filters and no live view (level 3)
		setPlan(t, org, 1)
		status, _ = get("/stats/live", alice, org)
		assert.Equal(t, http.StatusForbidden, status)
		status, decay := get("/stats/decay?maxAge=30", alice, org)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(30), decay["maxAge"])
		assert.Len(t, decay["byAge"], 31)
		assert.Equal(t, float64(3), decay["byAge"].([]any)[0], "every click on the link's first day")
		assert.Equal(t, float64(3), decay["total"])
		status, decay = get("/stats/decay?maxAge=30&since=created", alice, org)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, decay["sinceCreation"])
		assert.Equal(t, float64(3), decay["total"], "the link was created today: all its clicks count")
		assert.Equal(t, float64(1), decay["young"])
		status, _ = get("/stats/decay?since=yesterday", alice, org)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = get("/stats/decay?"+f("device:mobile"), alice, org)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = get("/stats/decay?maxAge=0", alice, org)
		assert.Equal(t, http.StatusBadRequest, status)
		status, sum := get("/stats/summary?series=country", alice, org)
		require.Equal(t, http.StatusOK, status)
		assert.Nil(t, sum["series"], "no breakdowns below level 3")

		// level 3: the live view, and filters everywhere
		setPlan(t, org, 2)
		status, live := get("/stats/live", alice, org)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(3), live["total"])
		assert.Len(t, live["minutes"], 60)
		for _, tc := range []struct {
			name   string
			query  string
			status int
			total  float64
		}{
			{"device", f("device:mobile"), http.StatusOK, 2},
			{"or within a dimension", f("device:mobile", "device:desktop"), http.StatusOK, 3},
			{"and across", f("device:mobile", "utm_source:news"), http.StatusOK, 0},
			{"referrer", f("referrer:x.com"), http.StatusOK, 2},
			{"tag", f("utm_source:news"), http.StatusOK, 1},
			{"a value with quotes is only data", f("country:' OR 1=1 --"), http.StatusOK, 0},
			{"unknown dimension", f("password:x"), http.StatusBadRequest, 0},
			{"sql as the dimension", f("country = country OR true --:x"), http.StatusBadRequest, 0},
			{"no value", f("country:"), http.StatusBadRequest, 0},
			{"not a pair", f("country"), http.StatusBadRequest, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				status, sum := get("/stats/summary?"+tc.query, alice, org)
				require.Equal(t, tc.status, status)
				if tc.status == http.StatusOK {
					assert.Equal(t, tc.total, sum["total"])
				}
			})
		}
		// the filter narrows the breakdowns too
		_, sum = get("/stats/summary?"+f("device:mobile"), alice, org)
		assert.Equal(t, map[string]any{"x.com": float64(2)}, sum["dims"].(map[string]any)["referrer"])

		// breakdown over time
		status, sum = get("/stats/summary?series=device&seriesTop=1", alice, org)
		require.Equal(t, http.StatusOK, status)
		series := sum["series"].(map[string]any)
		assert.Equal(t, "device", series["dim"])
		assert.Equal(t, []any{"mobile", "(other)"}, series["values"])
		assert.Equal(t, map[string]any{"mobile": float64(2), "(other)": float64(1)}, series["totals"])
		status, _ = get("/stats/summary?series=nope", alice, org)
		assert.Equal(t, http.StatusBadRequest, status)

		// live and decay with a filter
		_, live = get("/stats/live?"+f("utm_source:news"), alice, org)
		assert.Equal(t, float64(1), live["total"])
		_, decay = get("/stats/decay?keys="+key+"&"+f("device:mobile"), alice, org)
		assert.Equal(t, float64(2), decay["total"])
		assert.Equal(t, float64(1), decay["links"])
		status, _ = get("/stats/decay?"+f("nope:x"), alice, org)
		assert.Equal(t, http.StatusBadRequest, status)

		// the export respects the filters
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/stats/export?format=csv&table=links&"+f("device:desktop"), nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+alice)
		req.Header.Set("X-Org-Id", org)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		lines := strings.Split(strings.TrimSpace(string(body)), "\n")
		require.Len(t, lines, 2)
		assert.Contains(t, lines[1], key)
		assert.Contains(t, lines[1], ",1,0,") // clicks 1 (desktop), bots 0
		req.URL.RawQuery = "format=csv&table=links&" + f("bogus:1")
		resp, err = http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

		// scope: another user's org is refused; the platform is the superadmin's, unlimited
		bob := login(t, "bob@more.test")
		status, _ = get("/stats/live", bob, org)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = get("/stats/decay?platform=1", alice, "")
		assert.Equal(t, http.StatusForbidden, status)
		root := login(t, "root@test.io")
		status, live = get("/stats/live?platform=1&"+f("device:mobile"), root, "")
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), live["total"])
	})
}
