package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/linkpassword"
	"github.com/lnk.by/shared/service/preview"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// visitResult is one request to the public redirect, without following redirects.
type visitResult struct {
	status   int
	location string
	body     string
	cookies  []*http.Cookie
}

// visit GETs (password == nil) or POSTs the password form to /go/<key>, sending the given cookies.
func visit(t *testing.T, key string, password *string, ua string, cookies ...*http.Cookie) visitResult {
	t.Helper()
	var req *http.Request
	var err error
	if password == nil {
		req, err = http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
	} else {
		form := url.Values{"password": {*password}}
		req, err = http.NewRequest(http.MethodPost, srv.URL+"/go/"+key, strings.NewReader(form.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	require.NoError(t, err)
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return visitResult{status: resp.StatusCode, location: resp.Header.Get("Location"), body: string(body), cookies: resp.Cookies()}
}

func pw(s string) *string { return &s }

// totalClicks reads a link's total click counter.
func totalClicks(t *testing.T, key string) int {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	var n int
	require.NoError(t, conn.QueryRow(context.Background(), "SELECT COALESCE((SELECT total FROM total_count WHERE key = $1), 0)", key).Scan(&n))
	return n
}

func TestLinkPasswordFlow(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "link_preview", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@pw.test")
		org := createOrg(t, alice, "PwCorp")

		// the free plan has no password-protected links; ownerless (guest) links can't have one either
		status, _ := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://secret.example/doc", "password": "letmein"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, "/shorturls", "", "", map[string]any{"target": "https://secret.example/doc", "password": "letmein"})
		assert.Equal(t, http.StatusForbidden, status)

		setPlan(t, org, 1)

		// too short a password is a validation error
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://secret.example/doc", "password": "abc"})
		assert.Equal(t, http.StatusBadRequest, status)

		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://secret.example/doc", "password": "letmein"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		assert.Equal(t, true, su["hasPassword"])
		assert.NotContains(t, su, "password", "the password is never echoed")
		assert.NotContains(t, su, "passwordHash")

		status, got := do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, got["hasPassword"])
		_, list := doListOrg(t, http.MethodGet, "/shorturls", alice, org)
		require.Len(t, list, 1)
		assert.Equal(t, true, list[0]["hasPassword"])

		// a visitor gets the form; no click is counted for showing it
		r := visit(t, key, nil, "Mozilla/5.0")
		assert.Equal(t, http.StatusOK, r.status)
		assert.Contains(t, r.body, `name="password"`)
		assert.NotContains(t, r.body, "secret.example")
		assert.Equal(t, 0, totalClicks(t, key))

		// a crawler gets a neutral card — no target, no preview — and nothing is counted
		r = visit(t, key, nil, "WhatsApp/2.23.20.0 A")
		assert.Equal(t, http.StatusOK, r.status)
		assert.Contains(t, r.body, "Protected link")
		assert.NotContains(t, r.body, "secret.example")
		assert.Equal(t, 0, totalClicks(t, key))
		// ...and no target preview can be cached for a protected link
		require.NoError(t, preview.Store(context.Background(), key, preview.Meta{Title: "Secret doc", Image: "https://secret.example/x.png"}))
		_, cached := preview.Load(context.Background(), key)
		assert.False(t, cached)

		// wrong password → the form again with an error, still nothing counted
		r = visit(t, key, pw("nope"), "Mozilla/5.0")
		assert.Equal(t, http.StatusForbidden, r.status)
		assert.Contains(t, r.body, "Wrong password")
		assert.Empty(t, r.cookies)
		assert.Equal(t, 0, totalClicks(t, key))

		// right password → 303 to the target with the unlock cookie; the click is counted now
		r = visit(t, key, pw("letmein"), "Mozilla/5.0")
		require.Equal(t, http.StatusSeeOther, r.status)
		assert.Equal(t, "https://secret.example/doc", r.location)
		require.Len(t, r.cookies, 1)
		unlock := r.cookies[0]
		assert.Equal(t, linkpassword.CookieName(key), unlock.Name)
		assert.True(t, unlock.HttpOnly)
		assert.Equal(t, http.SameSiteLaxMode, unlock.SameSite)
		assert.False(t, unlock.Secure, "plain-HTTP test server")
		assert.Equal(t, 1, totalClicks(t, key))

		// with the cookie the link redirects straight away (and counts)
		r = visit(t, key, nil, "Mozilla/5.0", unlock)
		assert.Equal(t, http.StatusFound, r.status)
		assert.Equal(t, "https://secret.example/doc", r.location)
		assert.Equal(t, 2, totalClicks(t, key))

		// an edit that doesn't touch the password keeps it (and reports it)
		status, upd := do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://secret.example/doc2"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, upd["hasPassword"])
		r = visit(t, key, nil, "Mozilla/5.0", unlock)
		assert.Equal(t, "https://secret.example/doc2", r.location, "same password version: the cookie still works")

		// changing the password invalidates the cookie
		status, upd = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://secret.example/doc2", "password": "new-secret"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, upd["hasPassword"])
		assert.NotContains(t, upd, "password")
		r = visit(t, key, nil, "Mozilla/5.0", unlock)
		assert.Equal(t, http.StatusOK, r.status)
		assert.Contains(t, r.body, `name="password"`)
		assert.Equal(t, http.StatusForbidden, visit(t, key, pw("letmein"), "Mozilla/5.0").status)
		assert.Equal(t, http.StatusSeeOther, visit(t, key, pw("new-secret"), "Mozilla/5.0").status)

		// removing the password: plain redirect again; the form POST is no longer accepted
		status, upd = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://secret.example/doc2", "clearPassword": true})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, upd["hasPassword"])
		r = visit(t, key, nil, "Mozilla/5.0")
		assert.Equal(t, http.StatusFound, r.status)
		assert.Equal(t, http.StatusMethodNotAllowed, visit(t, key, pw("new-secret"), "Mozilla/5.0").status)

		// setting a password on an existing link (update) is plan-gated too
		setPlan(t, org, 0)
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://secret.example/doc2", "password": "letmein"})
		assert.Equal(t, http.StatusForbidden, status)
	})
}

// An expired or exhausted protected link answers like any other (404 / 429), never with a form.
func TestLinkPasswordChecksValidityAndLimitsFirst(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@pwv.test")
		org := createOrg(t, alice, "PwvCorp")
		setPlan(t, org, 1)

		now := time.Now().UTC()
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{
			"target": "https://expired.example", "password": "letmein",
			"validFrom": now.Add(-2 * time.Hour).Format(time.RFC3339), "validUntil": now.Add(-time.Hour).Format(time.RFC3339),
		})
		require.Equal(t, http.StatusCreated, status)
		r := visit(t, su["key"].(string), nil, "Mozilla/5.0")
		assert.Equal(t, http.StatusNotFound, r.status)
		assert.NotContains(t, r.body, `name="password"`)

		status, su = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://limited.example", "password": "letmein", "totalLimit": 1})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		require.Equal(t, http.StatusSeeOther, visit(t, key, pw("letmein"), "Mozilla/5.0").status) // uses the only click
		r = visit(t, key, nil, "Mozilla/5.0")
		assert.Equal(t, http.StatusTooManyRequests, r.status)
		assert.NotContains(t, r.body, `name="password"`)
	})
}

func TestLinkPasswordRateLimit(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@pwrl.test")
		org := createOrg(t, alice, "PwrlCorp")
		setPlan(t, org, 1)
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://rl.example", "password": "letmein"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		for i := 0; i < 10; i++ {
			require.Equal(t, http.StatusForbidden, visit(t, key, pw("guess"), "Mozilla/5.0").status, "attempt %d", i+1)
		}
		r := visit(t, key, pw("letmein"), "Mozilla/5.0")
		assert.Equal(t, http.StatusTooManyRequests, r.status, "throttled even with the right password")
		assert.Contains(t, r.body, "Too many attempts")
		assert.Equal(t, 0, totalClicks(t, key))
	})
}

// A protected link with an interstitial page: the page's onward target lookup needs the unlock token
// the redirect hands to the page, so the key alone doesn't reveal the target.
func TestLinkPasswordLandingPageTarget(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	tables := []string{"customer", "organization", "membership", "platform_role", "landingpage", "shorturl", "link_preview", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@pwlp.test")
		org := createOrg(t, alice, "PwlpCorp")
		setPlan(t, org, 1)
		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Promo", "template": "landing", "configuration": map[string]any{"headline": "Hi"}})
		require.Equal(t, http.StatusCreated, status)
		pageID := page["id"].(string)
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://onward.example", "landingPageId": pageID, "password": "letmein"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		status, _ = do(t, http.MethodGet, "/shorturls/"+key+"/target", "", "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodGet, "/shorturls/"+key+"/target?u=forged", "", "", nil)
		assert.Equal(t, http.StatusForbidden, status)

		r := visit(t, key, pw("letmein"), "Mozilla/5.0")
		require.Equal(t, http.StatusSeeOther, r.status)
		loc, err := url.Parse(r.location)
		require.NoError(t, err)
		assert.Equal(t, "/landingpages/pages/"+pageID+".html", loc.Path)
		assert.Equal(t, key, loc.Query().Get("s"))
		u := loc.Query().Get("u")
		require.NotEmpty(t, u)

		status, tgt := do(t, http.MethodGet, "/shorturls/"+key+"/target?u="+url.QueryEscape(u), "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "https://onward.example", tgt["target"])
	})
}

// A router can't hand out a protected link's target: a branch pointing at a password-protected link
// sends the visitor to that link itself, whose own password page then applies (an unprotected entry
// link must not be a way around the password).
func TestLinkPasswordNotBypassedByRouter(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "link_preview", "router", "router_branch", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@pwr.test")
		org := createOrg(t, alice, "RouteCorp")
		setPlan(t, org, 1)
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://secret.example/doc", "password": "letmein"})
		require.Equal(t, http.StatusCreated, status)
		protected := su["key"].(string)
		status, su = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/entry"})
		require.Equal(t, http.StatusCreated, status)
		entry := su["key"].(string)
		status, r := do(t, http.MethodPost, "/routers", alice, org, map[string]any{
			"name": "To the protected one", "mode": "auto", "defaultTargetKey": protected,
			"branches": []map[string]any{{"label": "all", "targetKey": protected}},
		})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodPut, "/shorturls/"+entry+"/router", alice, org, map[string]any{"routerId": r["id"]})
		require.Equal(t, http.StatusOK, status)

		res := visit(t, entry, nil, "Mozilla/5.0")
		assert.NotContains(t, res.location, "secret.example")
		assert.Equal(t, "/go/"+protected, res.location)
		// following it lands on the protected link's password form
		res = visit(t, protected, nil, "Mozilla/5.0")
		assert.Equal(t, http.StatusOK, res.status)
		assert.Contains(t, res.body, `name="password"`)
	})
}

// Behind a TLS-terminating proxy (X-Forwarded-Proto: https) the unlock cookie is Secure and the
// crawler card's og:url is the https URL.
func TestLinkPasswordForwardedHTTPS(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "link_preview", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@pw-https.test")
		org := createOrg(t, alice, "PwHTTPS")
		setPlan(t, org, 1)
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://secret.example/doc", "password": "letmein"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		send := func(req *http.Request) *http.Response {
			req.Header.Set("X-Forwarded-Proto", "https")
			noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			return resp
		}

		req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
		require.NoError(t, err)
		req.Header.Set("User-Agent", "WhatsApp/2.23.20.0 A")
		resp := send(req)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Contains(t, string(body), "https://"+req.Host+"/go/"+key, "og:url uses the forwarded scheme")

		form := url.Values{"password": {"letmein"}}
		req, err = http.NewRequest(http.MethodPost, srv.URL+"/go/"+key, strings.NewReader(form.Encode()))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp = send(req)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusSeeOther, resp.StatusCode)
		require.Len(t, resp.Cookies(), 1)
		assert.True(t, resp.Cookies()[0].Secure, "HTTPS via the proxy: the unlock cookie is Secure")
	})
}

// UTM passthrough and the password gate together: the form posts back to the clicked URL (no action
// attribute), so the click's utm_* survive the unlock and are forwarded to the target.
func TestLinkPasswordKeepsUTMThroughUnlock(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@pwutm.test")
		org := createOrg(t, alice, "PwUtmCorp")
		setPlan(t, org, 1)
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://utm.example/p", "password": "letmein", "utmPassthrough": "on"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		clicked := key + "?utm_source=newsletter&utm_medium=email"

		r := visit(t, clicked, nil, "Mozilla/5.0")
		require.Equal(t, http.StatusOK, r.status)
		assert.Contains(t, r.body, `name="password"`)
		assert.NotContains(t, r.body, "utm.example", "the target is not revealed before the unlock")

		r = visit(t, clicked, pw("letmein"), "Mozilla/5.0")
		require.Equal(t, http.StatusSeeOther, r.status)
		assert.Equal(t, "https://utm.example/p?utm_medium=email&utm_source=newsletter", r.location)

		// the unlocked visitor's next click forwards its tags too
		r = visit(t, key+"?utm_source=x", nil, "Mozilla/5.0", r.cookies...)
		require.Equal(t, http.StatusFound, r.status)
		assert.Equal(t, "https://utm.example/p?utm_source=x", r.location)
	})
}

// A protected link with a custom password page: the gate renders the page (with its state) at the
// link's own address; the page must be a Password page of the link's org; deleting it falls back to
// the built-in form.
func TestLinkPasswordCustomPage(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	tables := []string{"customer", "organization", "membership", "platform_role", "landingpage", "shorturl", "link_preview", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@pwpage.test")
		org := createOrg(t, alice, "PwPageCorp")
		setPlan(t, org, 1)
		bob := login(t, "bob@pwpage.test")
		bobOrg := createOrg(t, bob, "OtherCorp")

		newPage := func(user, org, template string, cfg map[string]any) string {
			status, page := do(t, http.MethodPost, "/landingpages", user, org, map[string]any{"name": "P", "template": template, "configuration": cfg})
			require.Equal(t, http.StatusCreated, status)
			return page["id"].(string)
		}
		pageID := newPage(alice, org, "password", map[string]any{"headline": "ACME vault", "logo": "/landingpages/images/x/logo.png"})
		landingID := newPage(alice, org, "landing", map[string]any{"headline": "Promo"})
		foreignID := newPage(bob, bobOrg, "password", map[string]any{"headline": "Bob's"})

		link := map[string]any{"target": "https://vault.example/doc", "password": "letmein", "utmPassthrough": "on"}
		with := func(id any) map[string]any {
			m := map[string]any{"passwordPageId": id}
			for k, v := range link {
				m[k] = v
			}
			return m
		}
		// another org's page, or a page of another type, is rejected
		status, _ := do(t, http.MethodPost, "/shorturls", alice, org, with(foreignID))
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, with(landingID))
		assert.Equal(t, http.StatusBadRequest, status)

		status, su := do(t, http.MethodPost, "/shorturls", alice, org, with(pageID))
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		assert.Equal(t, pageID, su["passwordPageId"])
		_, got := do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		assert.Equal(t, pageID, got["passwordPageId"])

		// the visitor gets the custom page; it never contains the target
		clicked := key + "?utm_source=mail"
		r := visit(t, clicked, nil, "Mozilla/5.0")
		require.Equal(t, http.StatusOK, r.status)
		assert.Contains(t, r.body, "ACME vault")
		assert.Contains(t, r.body, `name="password"`)
		assert.NotContains(t, r.body, "action=", "posts back to the same address, query string included")
		assert.NotContains(t, r.body, "vault.example")

		r = visit(t, clicked, pw("wrong"), "Mozilla/5.0")
		assert.Equal(t, http.StatusForbidden, r.status)
		assert.Contains(t, r.body, "ACME vault")
		assert.Contains(t, r.body, "Wrong password")
		assert.NotContains(t, r.body, "vault.example")

		// a crawler gets the page's heading and logo on the neutral card, never the target
		r = visit(t, key, nil, "WhatsApp/2.23.20.0 A")
		assert.Equal(t, http.StatusOK, r.status)
		assert.Contains(t, r.body, `content="ACME vault"`)
		assert.Contains(t, r.body, "/landingpages/images/x/logo.png")
		assert.NotContains(t, r.body, "vault.example")
		assert.NotContains(t, r.body, `name="password"`)

		// the utm_* of the click survive the POST
		r = visit(t, clicked, pw("letmein"), "Mozilla/5.0")
		require.Equal(t, http.StatusSeeOther, r.status)
		assert.Equal(t, "https://vault.example/doc?utm_source=mail", r.location)

		// an edit without the field keeps it; null clears it; another org's page is rejected
		status, upd := do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://vault.example/doc"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, pageID, upd["passwordPageId"])
		_, got = do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		assert.Equal(t, pageID, got["passwordPageId"])
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://vault.example/doc", "passwordPageId": foreignID})
		assert.Equal(t, http.StatusBadRequest, status)
		status, upd = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://vault.example/doc", "passwordPageId": nil})
		require.Equal(t, http.StatusOK, status)
		assert.Nil(t, upd["passwordPageId"])
		assert.Contains(t, visit(t, key, nil, "Mozilla/5.0").body, "Password required", "back to the built-in form")
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://vault.example/doc", "passwordPageId": pageID})
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, visit(t, key, nil, "Mozilla/5.0").body, "ACME vault")

		// a password page can't be a link's landing page
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://x.example", "landingPageId": pageID})
		assert.Equal(t, http.StatusBadRequest, status)

		// deleting the page detaches it (ON DELETE SET NULL): the built-in form again
		status, _ = do(t, http.MethodDelete, "/landingpages/"+pageID, alice, org, nil)
		require.Equal(t, http.StatusNoContent, status)
		_, got = do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		assert.Nil(t, got["passwordPageId"])
		r = visit(t, key, nil, "Mozilla/5.0")
		assert.Equal(t, http.StatusOK, r.status)
		assert.Contains(t, r.body, "Password required")
		assert.NotContains(t, r.body, "ACME vault")
	})
}

// passwordRememberSeconds: set on create, kept when omitted on update, reset by null, validated, and it
// drives the unlock cookie (0 = ask every time, a shorter choice applies at once).
func TestLinkPasswordRemember(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "link_preview", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@remember.test")
		org := createOrg(t, alice, "RememberCorp")
		setPlan(t, org, 1)

		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://secret.example/r", "password": "letmein", "passwordRememberSeconds": 3600})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		assert.Equal(t, float64(3600), su["passwordRememberSeconds"])

		// the unlock cookie lasts the link's hour
		r := visit(t, key, pw("letmein"), "Mozilla/5.0")
		require.Equal(t, http.StatusSeeOther, r.status)
		require.Len(t, r.cookies, 1)
		hourCookie := r.cookies[0]
		assert.Equal(t, 3600, hourCookie.MaxAge)

		// put sends the link as read, with the given fields changed; a nil value removes the field
		put := func(fields map[string]any) (int, map[string]any) {
			t.Helper()
			status, cur := do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
			require.Equal(t, http.StatusOK, status)
			for k, v := range fields {
				if v == nil {
					delete(cur, k)
				} else {
					cur[k] = v
				}
			}
			return do(t, http.MethodPut, "/shorturls/"+key, alice, org, cur)
		}
		// omitted on update = unchanged
		status, got := put(map[string]any{"passwordRememberSeconds": nil})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(3600), got["passwordRememberSeconds"])

		// out of range → 400, nothing changes
		for _, bad := range []any{-1, 31536001, 1.5, "1h"} {
			status, _ = put(map[string]any{"passwordRememberSeconds": bad})
			assert.Equal(t, http.StatusBadRequest, status, "%v", bad)
		}

		// 0 = ask every time: the earlier cookie stops working at once, and unlocking sets none
		status, got = put(map[string]any{"passwordRememberSeconds": 0})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), got["passwordRememberSeconds"])
		assert.Equal(t, http.StatusOK, visit(t, key, nil, "Mozilla/5.0", hourCookie).status, "the form again")
		r = visit(t, key, pw("letmein"), "Mozilla/5.0")
		require.Equal(t, http.StatusSeeOther, r.status)
		assert.Equal(t, "https://secret.example/r", r.location)
		assert.Empty(t, r.cookies)

		// null = the platform default again (12 hours)
		status, cur := do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		cur["passwordRememberSeconds"] = nil // present and null
		status, got = do(t, http.MethodPut, "/shorturls/"+key, alice, org, cur)
		require.Equal(t, http.StatusOK, status)
		assert.Nil(t, got["passwordRememberSeconds"])
		r = visit(t, key, pw("letmein"), "Mozilla/5.0")
		require.Len(t, r.cookies, 1)
		assert.Equal(t, int((12 * time.Hour).Seconds()), r.cookies[0].MaxAge)

		// /config tells the web app the default
		status, cfg := do(t, http.MethodGet, "/config", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(12*3600), cfg["linkPasswordRememberSeconds"])
	})
}
