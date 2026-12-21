package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
)

// redirectQuery follows nothing: it returns the Location of /go/<key>?<rawQuery>.
func redirectQuery(t *testing.T, key, rawQuery string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key+"?"+rawQuery, nil)
	require.NoError(t, err)
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	return resp.Header.Get("Location")
}

// TestUTMPassthrough covers the redirect side of docs/UTM.md: the per-link inherit/on/off setting, the
// org default, QR translation, target precedence, and the signed-target skip.
func TestUTMPassthrough(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "qr_code", "total_count",
		"daily_count", "hourly_count", "useragent_count", "country_count", "click_dim_daily", "click_dim_hourly", "bot_hourly_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@utm.test")
		org := createOrg(t, alice, "UTMCorp")

		// the org default starts off
		status, ls := do(t, http.MethodGet, "/organizations/"+org+"/link-settings", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, ls["utmPassthrough"])

		// a new link inherits; with the org default off nothing is forwarded
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/p?a=1"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "inherit", su["utmPassthrough"])
		key := su["key"].(string)
		assert.Equal(t, "https://example.com/p?a=1", redirectQuery(t, key, "utm_source=newsletter"))

		// turned on for the link: utm_* forwarded, ref/via/other params not
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://example.com/p?a=1", "utmPassthrough": "on"})
		require.Equal(t, http.StatusOK, status)
		_, got := do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		assert.Equal(t, "on", got["utmPassthrough"])
		assert.Equal(t, "https://example.com/p?a=1&utm_campaign=spring&utm_source=newsletter",
			redirectQuery(t, key, "utm_source=newsletter&utm_campaign=spring&ref=x&via=y&foo=bar"))

		// an update that omits the field leaves it unchanged
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://example.com/p?a=1&utm_source=site"})
		require.Equal(t, http.StatusOK, status)
		_, got = do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		assert.Equal(t, "on", got["utmPassthrough"])
		// ... and the target's own utm_source wins over the click's
		assert.Equal(t, "https://example.com/p?a=1&utm_source=site&utm_medium=social",
			redirectQuery(t, key, "utm_source=newsletter&utm_medium=social"))

		// QR translation: a registered ref becomes utm_medium=qr + utm_source=<ref>; qr= itself isn't forwarded
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://example.com/p"})
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPut, "/shorturls/"+key+"/qr", alice, org, map[string]string{"fg": "#000000"}) // ref "qr"
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "https://example.com/p?utm_medium=qr&utm_source=qr", redirectQuery(t, key, "qr=qr"))
		assert.Equal(t, "https://example.com/p?utm_medium=qr", redirectQuery(t, key, "qr=unknown"))
		assert.Equal(t, "https://example.com/p?utm_medium=print&utm_source=bus", redirectQuery(t, key, "qr=qr&utm_source=bus&utm_medium=print"))

		// a signed target is never changed
		signed := "https://b.s3.amazonaws.com/f.pdf?X-Amz-Expires=60&X-Amz-Signature=abc"
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": signed})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, signed, redirectQuery(t, key, "utm_source=newsletter"))

		// the org default: inheriting links follow it, a link set to "off" doesn't
		status, off := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/off", "utmPassthrough": "off"})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/link-settings", alice, org, map[string]any{"utmPassthrough": true})
		require.Equal(t, http.StatusOK, status)
		_, ls = do(t, http.MethodGet, "/organizations/"+org+"/link-settings", alice, org, nil)
		assert.Equal(t, true, ls["utmPassthrough"])
		status, inh := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/inh"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "https://example.com/inh?utm_source=newsletter", redirectQuery(t, inh["key"].(string), "utm_source=newsletter"))
		assert.Equal(t, "https://example.com/off", redirectQuery(t, off["key"].(string), "utm_source=newsletter"))

		// an invalid setting is refused
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/x", "utmPassthrough": "yes"})
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

// TestUTMPassthroughLandingPage: the redirect carries utm_* onto an interstitial page, and the page's
// onward-target lookup merges them into the link's target.
func TestUTMPassthroughLandingPage(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	tables := []string{"customer", "organization", "membership", "platform_role", "landingpage", "shorturl", "qr_code", "total_count",
		"daily_count", "hourly_count", "useragent_count", "country_count", "click_dim_daily", "click_dim_hourly", "bot_hourly_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@utmlp.test")
		org := createOrg(t, alice, "UTMLP")
		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Promo", "template": "splash", "configuration": map[string]any{"headline": "Hi"}})
		require.Equal(t, http.StatusCreated, status)
		pageID := page["id"].(string)
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://shop.example/p", "landingPageId": pageID, "utmPassthrough": "on"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		assert.Equal(t, "/landingpages/pages/"+pageID+".html?s="+key+"&utm_medium=qr&utm_source=newsletter",
			redirectQuery(t, key, "utm_source=newsletter&qr=nope"))

		status, onward := do(t, http.MethodGet, "/shorturls/"+key+"/target?utm_source=newsletter&utm_medium=qr&qr=x", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "https://shop.example/p?utm_medium=qr&utm_source=newsletter", onward["target"])

		// off → the onward target is untouched
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://shop.example/p", "landingPageId": pageID, "utmPassthrough": "off"})
		require.Equal(t, http.StatusOK, status)
		_, onward = do(t, http.MethodGet, "/shorturls/"+key+"/target?utm_source=newsletter", "", "", nil)
		assert.Equal(t, "https://shop.example/p", onward["target"])
	})
}

// Org link settings: any member reads them, only an org admin changes them; a non-member can't do either.
func TestUTMLinkSettingsPermissions(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context"}, func() {
		alice := login(t, "alice@utmls.test")
		org := createOrg(t, alice, "UTMLS")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@utmls.test", "member")
		dave := login(t, "dave@utmls.test")
		daveOrg := createOrg(t, dave, "DaveCorp")
		path := "/organizations/" + org + "/link-settings"

		status, ls := do(t, http.MethodGet, path, bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, ls["utmPassthrough"])
		status, _ = do(t, http.MethodPut, path, bob, org, map[string]any{"utmPassthrough": true})
		assert.Equal(t, http.StatusForbidden, status)

		for _, m := range []string{http.MethodGet, http.MethodPut} {
			status, _ = do(t, m, path, dave, daveOrg, map[string]any{"utmPassthrough": true})
			assert.Equalf(t, http.StatusForbidden, status, "%s by a non-member", m)
		}

		// bad input
		status, _ = do(t, http.MethodPut, path, alice, org, map[string]any{"utmPassthrough": "yes"})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/organizations/not-a-uuid/link-settings", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)

		// none of the refused calls changed it
		_, ls = do(t, http.MethodGet, path, alice, org, nil)
		assert.Equal(t, false, ls["utmPassthrough"])
	})
}

// Editing a link's target (e.g. in the UTM builder) screens the new target like a create: a flagged one
// is refused and the old target kept; re-saving an unchanged target isn't re-screened.
func TestUTMUpdateScreensChangedTarget(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "qr_code", "blocked_attempt", "fraud_daily",
		"total_count", "daily_count", "hourly_count", "useragent_count", "country_count", "click_dim_daily", "click_dim_hourly", "bot_hourly_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@utmscr.test")
		org := createOrg(t, alice, "UTMScr")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/p"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://g00gle.com/login?utm_source=x"})
		assert.Equal(t, http.StatusUnprocessableEntity, status)
		_, got := do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		assert.Equal(t, "https://example.com/p", got["target"])
		assert.Equal(t, "https://example.com/p", redirectQuery(t, key, ""))

		// a vetted change goes through, and saving it again unchanged too
		for i := 0; i < 2; i++ {
			status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://example.com/p?utm_source=site"})
			require.Equal(t, http.StatusOK, status)
		}
		_, got = do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		assert.Equal(t, "https://example.com/p?utm_source=site", got["target"])
	})
}
