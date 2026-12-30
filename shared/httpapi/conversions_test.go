package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/service/clickid"
	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
)

var conversionTables = []string{"customer", "organization", "membership", "platform_role", "shorturl", "qr_code", "click_event", "api_token",
	"landingpage", "conversion_event", "conversion_customer", "conversion_usage", "conversion_key", "entitlement_grant", "link_preview"}

// clickThrough requests /go/<key> as ua (a browser by default) and returns the Location.
func clickThrough(t *testing.T, key, ua string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
	require.NoError(t, err)
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	return resp.Header.Get("Location")
}

// cidOf returns the lnk_cid of a Location ("" when there is none).
func cidOf(t *testing.T, location string) string {
	t.Helper()
	u, err := neturl.Parse(location)
	require.NoError(t, err)
	return u.Query().Get(clickid.Param)
}

func TestConversionTrackingRedirect(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)
	testdb.WithTables(t, conversionTables, func() {
		alice := login(t, "alice@conv.test")
		org := createOrg(t, alice, "ConvCorp")

		// the free plan: no conversion tracking
		status, s := do(t, http.MethodGet, "/organizations/"+org+"/conversion-settings", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, s["available"])
		assert.Equal(t, false, s["enabled"])
		assert.Equal(t, "last", s["model"])
		assert.Equal(t, float64(90), s["windowDays"])
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/conversion-settings", alice, org, map[string]any{"enabled": true, "windowDays": 90})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.example/p", "conversionTracking": "on"})
		assert.Equal(t, http.StatusForbidden, status)

		setPlan(t, org, 1)
		status, inh := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.example/p?a=1"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "inherit", inh["conversionTracking"])
		key := inh["key"].(string)
		assert.Equal(t, "https://shop.example/p?a=1", clickThrough(t, key, ""), "the org default starts off")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE click_id IS NOT NULL"))

		// the org default on: an inheriting link gets a click id, and the click row stores the same id
		status, s = do(t, http.MethodPut, "/organizations/"+org+"/conversion-settings", alice, org, map[string]any{"enabled": true, "model": "first", "windowDays": 30})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, s["available"])
		assert.Equal(t, float64(1000), s["limit"])
		loc := clickThrough(t, key, "")
		assert.True(t, strings.HasPrefix(loc, "https://shop.example/p?a=1&lnk_cid="), loc)
		id, ok := clickid.Parse(cidOf(t, loc))
		require.True(t, ok)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE click_id = $1 AND key = $2", id, key))
		assert.NotEqual(t, cidOf(t, loc), cidOf(t, clickThrough(t, key, "")), "every click gets its own id")

		// a bot gets none (its click is still recorded, as a bot)
		bot := clickThrough(t, key, "Googlebot/2.1 (+http://www.google.com/bot.html)")
		assert.Equal(t, "https://shop.example/p?a=1", bot)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE bot AND click_id IS NULL"))

		// a link set to off doesn't, whatever the default
		status, off := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.example/off", "conversionTracking": "off"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "https://shop.example/off", clickThrough(t, off["key"].(string), ""))

		// a signed target is left alone, and the click stores no id
		signed := "https://b.s3.amazonaws.com/f.pdf?X-Amz-Expires=60&X-Amz-Signature=abc"
		status, sig := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": signed})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, signed, clickThrough(t, sig["key"].(string), ""))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND click_id IS NOT NULL", sig["key"]))

		// a landing-page link: not yet (its onward button doesn't carry the id)
		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Promo", "template": "splash", "configuration": map[string]any{"headline": "Hi"}})
		require.Equal(t, http.StatusCreated, status)
		status, lp := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.example/x", "landingPageId": page["id"], "conversionTracking": "on"})
		require.Equal(t, http.StatusCreated, status)
		assert.Empty(t, cidOf(t, clickThrough(t, lp["key"].(string), "")))

		// the org default off again: a link turned on keeps tracking; an update without the field keeps it
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/conversion-settings", alice, org, map[string]any{"enabled": false, "windowDays": 30})
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, cidOf(t, clickThrough(t, key, "")))
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://shop.example/p?a=1", "conversionTracking": "on"})
		require.Equal(t, http.StatusOK, status)
		status, upd := do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://shop.example/p?a=2"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "on", upd["conversionTracking"])
		assert.NotEmpty(t, cidOf(t, clickThrough(t, key, "")))

		// invalid values
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.example/y", "conversionTracking": "maybe"})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/conversion-settings", alice, org, map[string]any{"windowDays": 400})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/conversion-settings", alice, org, map[string]any{"windowDays": 30, "model": "linear"})
		assert.Equal(t, http.StatusBadRequest, status)

		// a member may read the settings, only an admin change them
		setPlan(t, org, 3)
		bob := joinOrg(t, alice, org, "bob@conv.test", "member")
		status, _ = do(t, http.MethodGet, "/organizations/"+org+"/conversion-settings", bob, org, nil)
		assert.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/conversion-settings", bob, org, map[string]any{"windowDays": 10})
		assert.Equal(t, http.StatusForbidden, status)
	})
}

func TestTrackAPI(t *testing.T) {
	testdb.WithTables(t, conversionTables, func() {
		alice := login(t, "alice@track.test")
		org := createOrg(t, alice, "TrackCorp")
		setPlan(t, org, 1)
		status, created := do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "backend"})
		require.Equal(t, http.StatusCreated, status)
		tok := created["token"].(string)
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.example/", "conversionTracking": "on"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		cid := cidOf(t, clickThrough(t, key, ""))
		require.NotEmpty(t, cid)

		// no credentials / no organization
		status, _ = do(t, http.MethodPost, "/track/lead", "", "", map[string]any{"clickId": cid, "customerId": "u1"})
		assert.Equal(t, http.StatusUnauthorized, status)
		status, _ = do(t, http.MethodPost, "/track/lead", "lnk_nope", "", map[string]any{"clickId": cid, "customerId": "u1"})
		assert.Equal(t, http.StatusUnauthorized, status)

		// a lead with the API token (no X-Org-Id needed)
		status, lead := do(t, http.MethodPost, "/track/lead", tok, "", map[string]any{"clickId": cid, "customerId": "u1", "eventName": "signup"})
		require.Equal(t, http.StatusCreated, status, lead)
		assert.Equal(t, true, lead["attributed"])
		assert.Equal(t, key, lead["key"])
		assert.Equal(t, true, lead["verified"])
		status, again := do(t, http.MethodPost, "/track/lead", tok, "", map[string]any{"clickId": cid, "customerId": "u1", "eventName": "signup"})
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, again["duplicate"])

		// a sale for the customer without a click id, then a refund
		status, sale := do(t, http.MethodPost, "/track/sale", tok, "", map[string]any{"customerId": "u1", "amount": 1999, "currency": "EUR", "invoiceId": "inv-7"})
		require.Equal(t, http.StatusCreated, status, sale)
		assert.Equal(t, key, sale["key"])
		status, refund := do(t, http.MethodPost, "/track/refund", tok, "", map[string]any{"invoiceId": "inv-7", "amount": 999})
		require.Equal(t, http.StatusCreated, status, refund)
		assert.Equal(t, "refund", refund["type"])

		// clear 4xx errors
		for name, tc := range map[string]struct {
			path string
			body any
			want int
		}{
			"unknown field":      {"/track/lead", map[string]any{"click_id": cid, "customerId": "u2"}, http.StatusBadRequest},
			"malformed click id": {"/track/lead", map[string]any{"clickId": "%%%", "customerId": "u2"}, http.StatusBadRequest},
			"unknown click":      {"/track/lead", map[string]any{"clickId": clickid.Format(clickid.New(clickid.Epoch.AddDate(1, 0, 0))), "customerId": "u2"}, http.StatusNotFound},
			"no amount":          {"/track/sale", map[string]any{"currency": "USD", "invoiceId": "x"}, http.StatusBadRequest},
			"negative amount":    {"/track/sale", map[string]any{"amount": -5, "currency": "USD", "invoiceId": "x"}, http.StatusBadRequest},
			"bad currency":       {"/track/sale", map[string]any{"amount": 5, "currency": "dollars", "invoiceId": "x"}, http.StatusBadRequest},
			"amount as string":   {"/track/sale", map[string]any{"amount": "5", "currency": "USD", "invoiceId": "x"}, http.StatusBadRequest},
			"refund unknown":     {"/track/refund", map[string]any{"invoiceId": "nope"}, http.StatusNotFound},
			"refund too much":    {"/track/refund", map[string]any{"invoiceId": "inv-7", "refundId": "r2", "amount": 5000}, http.StatusBadRequest},
		} {
			status, body := do(t, http.MethodPost, tc.path, tok, "", tc.body)
			assert.Equal(t, tc.want, status, "%s: %v", name, body)
			assert.NotEmpty(t, body["error"], name)
		}

		// a signed-in member may call it too (with the organization header)
		status, _ = do(t, http.MethodPost, "/track/lead", alice, org, map[string]any{"customerId": "u9"})
		assert.Equal(t, http.StatusCreated, status)

		// over the monthly quota: refused like other plan quotas
		testdb.ScanInt(t, "UPDATE conversion_usage SET conversions = 1000 WHERE organization_id = $1 RETURNING conversions", org)
		status, body := do(t, http.MethodPost, "/track/sale", tok, "", map[string]any{"amount": 1, "currency": "USD", "invoiceId": "over"})
		assert.Equal(t, http.StatusForbidden, status)
		assert.Contains(t, body["error"], "quota")

		// the usage meter shows it
		status, usage := do(t, http.MethodGet, "/organizations/"+org+"/usage", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		meter := usage["meters"].(map[string]any)["conversionsMonthly"].(map[string]any)
		assert.Equal(t, float64(1000), meter["used"])
		assert.Equal(t, float64(1000), meter["limit"])
	})
}

// browserReq sends a request to the browser endpoint with an Origin.
func browserReq(t *testing.T, method, key, origin string, body any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, srv.URL+"/track/browser/"+key, r)
	require.NoError(t, err)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if method == http.MethodOptions {
		req.Header.Set("Access-Control-Request-Method", "POST")
		req.Header.Set("Access-Control-Request-Headers", "content-type")
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func decode(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return m
}

func TestBrowserTrackEndpoint(t *testing.T) {
	testdb.WithTables(t, conversionTables, func() {
		alice := login(t, "alice@browser.test")
		org := createOrg(t, alice, "BrowserCorp")

		// keys need the plan
		status, _ := do(t, http.MethodPost, "/organizations/"+org+"/conversion-keys", alice, org, map[string]any{"allowedOrigins": []string{"https://shop.test"}})
		assert.Equal(t, http.StatusForbidden, status)
		setPlan(t, org, 1)
		status, _ = do(t, http.MethodPost, "/organizations/"+org+"/conversion-keys", alice, org, map[string]any{"allowedOrigins": []string{"shop.test"}})
		assert.Equal(t, http.StatusBadRequest, status)
		status, k := do(t, http.MethodPost, "/organizations/"+org+"/conversion-keys", alice, org, map[string]any{"name": "Shop", "allowedOrigins": []string{"https://shop.test"}})
		require.Equal(t, http.StatusCreated, status)
		pk := k["key"].(string)
		assert.True(t, strings.HasPrefix(pk, "lnkpk_"))

		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.test/", "conversionTracking": "on"})
		require.Equal(t, http.StatusCreated, status)
		cid := cidOf(t, clickThrough(t, su["key"].(string), ""))

		// preflight: only the key's origins
		resp := browserReq(t, http.MethodOptions, pk, "https://shop.test", nil)
		assert.Equal(t, http.StatusNoContent, resp.StatusCode)
		assert.Equal(t, "https://shop.test", resp.Header.Get("Access-Control-Allow-Origin"))
		assert.Contains(t, resp.Header.Get("Access-Control-Allow-Methods"), "POST")
		assert.Contains(t, strings.ToLower(resp.Header.Get("Access-Control-Allow-Headers")), "content-type")
		resp = browserReq(t, http.MethodOptions, pk, "https://evil.test", nil)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
		assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))
		resp = browserReq(t, http.MethodOptions, "lnkpk_unknownunknownunknown00", "https://shop.test", nil)
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		// other preflights still get the generic answer
		req, _ := http.NewRequest(http.MethodOptions, srv.URL+"/shorturls", nil)
		other, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = other.Body.Close()
		assert.Equal(t, "*", other.Header.Get("Access-Control-Allow-Origin"))

		// a lead and a sale from the shop's pages: stored unverified
		resp = browserReq(t, http.MethodPost, pk, "https://shop.test", map[string]any{"eventName": "signup", "clickId": cid, "customerId": "c1"})
		require.Equal(t, http.StatusCreated, resp.StatusCode)
		assert.Equal(t, "https://shop.test", resp.Header.Get("Access-Control-Allow-Origin"))
		body := decode(t, resp)
		assert.Equal(t, false, body["verified"])
		assert.Equal(t, true, body["attributed"])
		resp = browserReq(t, http.MethodPost, pk, "https://shop.test", map[string]any{"eventName": "purchase", "customerId": "c1", "amount": 1000, "currency": "usd", "invoiceId": "b-1"})
		require.Equal(t, http.StatusCreated, resp.StatusCode)
		assert.Equal(t, "sale", decode(t, resp)["type"])
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM conversion_event WHERE source = 'browser' AND NOT verified"))

		// refused: another origin, no origin, a bad body, a refund
		assert.Equal(t, http.StatusForbidden, browserReq(t, http.MethodPost, pk, "https://evil.test", map[string]any{"customerId": "c2"}).StatusCode)
		assert.Equal(t, http.StatusForbidden, browserReq(t, http.MethodPost, pk, "", map[string]any{"customerId": "c2"}).StatusCode)
		assert.Equal(t, http.StatusBadRequest, browserReq(t, http.MethodPost, pk, "https://shop.test", map[string]any{"customerId": "c2", "x": 1}).StatusCode)
		assert.Equal(t, http.StatusBadRequest, browserReq(t, http.MethodPost, pk, "https://shop.test", map[string]any{"type": "refund", "invoiceId": "b-1"}).StatusCode)
		assert.Equal(t, http.StatusBadRequest, browserReq(t, http.MethodPost, pk, "https://shop.test", map[string]any{"eventName": "x"}).StatusCode, "nothing to attribute")

		// rate limit per key and IP
		restore := httpapi.SetBrowserTrackLimits(2)
		defer restore()
		for i := range 2 {
			resp = browserReq(t, http.MethodPost, pk, "https://shop.test", map[string]any{"customerId": "rl", "eventName": "e" + string(rune('a'+i))})
			assert.Less(t, resp.StatusCode, 300)
		}
		resp = browserReq(t, http.MethodPost, pk, "https://shop.test", map[string]any{"customerId": "rl", "eventName": "ez"})
		assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
		assert.NotEmpty(t, resp.Header.Get("Retry-After"))
		restore()

		// rotate and revoke from the settings API
		status, rotated := do(t, http.MethodPost, "/organizations/"+org+"/conversion-keys/"+k["id"].(string)+"/rotate", alice, org, nil)
		require.Equal(t, http.StatusCreated, status)
		assert.NotEqual(t, pk, rotated["key"])
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/conversion-keys/"+rotated["id"].(string), alice, org, map[string]any{"name": "Shop 2", "allowedOrigins": []string{"https://www.shop.test"}})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, http.StatusForbidden, browserReq(t, http.MethodOptions, rotated["key"].(string), "https://shop.test", nil).StatusCode)
		assert.Equal(t, http.StatusNoContent, browserReq(t, http.MethodOptions, rotated["key"].(string), "https://www.shop.test", nil).StatusCode)
		status, _ = do(t, http.MethodDelete, "/organizations/"+org+"/conversion-keys/"+rotated["id"].(string), alice, org, nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, http.StatusUnauthorized, browserReq(t, http.MethodOptions, rotated["key"].(string), "https://www.shop.test", nil).StatusCode)
		status, list := doList(t, http.MethodGet, "/organizations/"+org+"/conversion-keys", alice)
		assert.Equal(t, http.StatusOK, status)
		_ = list

		// a member can't manage keys
		setPlan(t, org, 3)
		bob := joinOrg(t, alice, org, "bob@browser.test", "member")
		status, _ = do(t, http.MethodGet, "/organizations/"+org+"/conversion-keys", bob, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
	})
}

func TestLnkbyScriptServed(t *testing.T) {
	resp, err := http.Get(srv.URL + "/lnkby.js")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "javascript")
	assert.Contains(t, resp.Header.Get("Cache-Control"), "max-age")
	b, _ := io.ReadAll(resp.Body)
	assert.Contains(t, string(b), "lnk_cid")
	assert.Contains(t, string(b), "/track/browser/")
}

func TestConversionReportEndpoint(t *testing.T) {
	testdb.WithTables(t, conversionTables, func() {
		alice := login(t, "alice@report.test")
		org := createOrg(t, alice, "ReportCorp")
		status, _ := do(t, http.MethodGet, "/stats/conversions", alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status, "not on the free plan")

		setPlan(t, org, 1)
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.example/", "conversionTracking": "on"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		cid := cidOf(t, clickThrough(t, key, ""))
		clickThrough(t, key, "")
		status, _ = do(t, http.MethodPost, "/track/sale", alice, org, map[string]any{"clickId": cid, "amount": 2500, "currency": "USD", "invoiceId": "r-1"})
		require.Equal(t, http.StatusCreated, status)

		status, r := do(t, http.MethodGet, "/stats/conversions?keys="+key, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), r["clicks"])
		assert.Equal(t, float64(1), r["sales"])
		assert.Equal(t, float64(2500), r["revenue"].(map[string]any)["USD"])
		links := r["breakdowns"].(map[string]any)["link"].([]any)
		require.Len(t, links, 1)

		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/stats/conversions/export", nil)
		req.Header.Set("Authorization", "Bearer "+alice)
		req.Header.Set("X-Org-Id", org)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, resp.Header.Get("Content-Disposition"), "lnkby-conversions_")
		csvBody, _ := io.ReadAll(resp.Body)
		lines := strings.Split(strings.TrimSpace(string(csvBody)), "\n")
		require.Len(t, lines, 2)
		assert.Contains(t, lines[1], ",sale,sale,"+key+",")
		assert.Contains(t, lines[1], ",2500,USD,r-1,server,true,")
	})
}
