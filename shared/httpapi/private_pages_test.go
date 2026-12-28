package httpapi_test

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// getPage GETs a path on the test server without following redirects.
func getPage(t *testing.T, path string, cookies ...*http.Cookie) (status int, location, body string, h http.Header) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	require.NoError(t, err)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location"), string(b), resp.Header
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A landing page behind a password lives in private storage and is served by the app at /p only after
// the link's unlock; a link without a password sharing it reaches it through /p without one; removing
// the password moves it back to public storage (docs/LINK_PASSWORD.md, "Landing pages behind a password").
func TestPrivateLandingPages(t *testing.T) {
	dir := t.TempDir()
	prev := landingpage.SetStore(landingpage.NewFileStore(dir))
	defer landingpage.SetStore(prev)
	public := func(file string) string { return filepath.Join(dir, "landingpages", "pages", file) }
	private := func(file string) string { return filepath.Join(dir, "landingpages", "private", file) }

	tables := []string{"customer", "organization", "membership", "platform_role", "landingpage", "shorturl", "link_preview", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@privpages.test")
		org := createOrg(t, alice, "PrivPagesCorp")
		setPlan(t, org, 1)
		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Vault", "template": "landing",
			"configuration": map[string]any{"headline": "Secret promo", "languages": []any{"en", "he"}}})
		require.Equal(t, http.StatusCreated, status)
		pageID := page["id"].(string)
		file, heFile := pageID+".html", pageID+".he.html"
		require.True(t, exists(public(file)), "a new page is public")
		require.True(t, exists(public(heFile)))
		assert.Equal(t, false, page["private"])

		// a protected link pointing at it takes it out of public storage, every language
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://onward.example", "landingPageId": pageID, "password": "letmein"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		assert.False(t, exists(public(file)), "no public copy of a page behind a password")
		assert.False(t, exists(public(heFile)))
		assert.True(t, exists(private(file)))
		assert.True(t, exists(private(heFile)))

		// the owners get a view URL with a token
		status, got := do(t, http.MethodGet, "/landingpages/"+pageID, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, got["private"])
		ownerURL := got["url"].(string)
		require.True(t, strings.HasPrefix(ownerURL, "/p/-/"+file+"?t="), ownerURL)
		st, _, body, h := getPage(t, ownerURL)
		assert.Equal(t, http.StatusOK, st)
		assert.Contains(t, body, "Secret promo")
		assert.Equal(t, "private, no-store", h.Get("Cache-Control"))
		st, _, _, _ = getPage(t, ownerURL+"x") // tampered token
		assert.Equal(t, http.StatusForbidden, st)

		// a visitor without the unlock goes back to the password form
		st, loc, _, _ := getPage(t, "/p/"+key+"/"+file)
		assert.Equal(t, http.StatusFound, st)
		assert.Equal(t, "/go/"+key, loc)
		st, _, _, _ = getPage(t, "/p/"+key+"/"+file+"?u=forged")
		assert.Equal(t, http.StatusFound, st)

		// unlocking sends the visitor to /p, which then serves the page (cookie, or the fresh URL token)
		r := visit(t, key, pw("letmein"), "Mozilla/5.0")
		require.Equal(t, http.StatusSeeOther, r.status)
		dest, err := url.Parse(r.location)
		require.NoError(t, err)
		assert.Equal(t, "/p/"+key+"/"+file, dest.Path)
		require.NotEmpty(t, r.cookies)
		st, _, body, h = getPage(t, "/p/"+key+"/"+file, r.cookies...)
		assert.Equal(t, http.StatusOK, st)
		assert.Contains(t, body, "Secret promo")
		assert.Equal(t, "no-referrer", h.Get("Referrer-Policy"))
		st, _, _, _ = getPage(t, "/p/"+key+"/"+heFile, r.cookies...) // the language bar's relative link
		assert.Equal(t, http.StatusOK, st)
		st, _, _, _ = getPage(t, r.location) // no cookie: the token in the address
		assert.Equal(t, http.StatusOK, st)

		// only this link's page, only page files
		status, other := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Other", "template": "landing", "configuration": map[string]any{"headline": "Other"}})
		require.Equal(t, http.StatusCreated, status)
		st, _, _, _ = getPage(t, "/p/"+key+"/"+other["id"].(string)+".html", r.cookies...)
		assert.Equal(t, http.StatusNotFound, st)
		st, _, _, _ = getPage(t, "/p/"+key+"/secrets.html", r.cookies...)
		assert.Equal(t, http.StatusNotFound, st)

		// saving the page while it is private keeps it private
		status, _ = do(t, http.MethodPut, "/landingpages/"+pageID, alice, org, map[string]any{"name": "Vault", "template": "landing",
			"configuration": map[string]any{"headline": "Secret promo 2", "languages": []any{"en", "he"}}})
		require.Equal(t, http.StatusOK, status)
		assert.False(t, exists(public(file)))
		_, _, body, _ = getPage(t, "/p/"+key+"/"+file, r.cookies...)
		assert.Contains(t, body, "Secret promo 2")

		// a link without a password sharing the page reaches it through /p, without a password
		status, su2 := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://onward.example", "landingPageId": pageID})
		require.Equal(t, http.StatusCreated, status)
		key2 := su2["key"].(string)
		r2 := visit(t, key2, nil, "Mozilla/5.0")
		require.Equal(t, http.StatusFound, r2.status)
		dest, err = url.Parse(r2.location)
		require.NoError(t, err)
		assert.Equal(t, "/p/"+key2+"/"+file, dest.Path)
		st, _, _, _ = getPage(t, r2.location)
		assert.Equal(t, http.StatusOK, st)
		assert.False(t, exists(public(file)), "still private: a protected link points at it")

		// removing the password moves the page back to public storage
		status, _ = do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]any{"status": "active", "target": "https://onward.example", "landingPageId": pageID, "clearPassword": true})
		require.Equal(t, http.StatusOK, status)
		assert.True(t, exists(public(file)))
		assert.True(t, exists(public(heFile)))
		assert.False(t, exists(private(file)))
		r2 = visit(t, key2, nil, "Mozilla/5.0")
		assert.Equal(t, "/landingpages/pages/"+file, strings.SplitN(r2.location, "?", 2)[0])

		// a protected link created on an existing page moves it at once
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://onward.example", "landingPageId": other["id"], "password": "letmein"})
		require.Equal(t, http.StatusCreated, status)
		otherFile := other["id"].(string) + ".html"
		require.True(t, exists(private(otherFile)))
	})
}
