package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
)

// The resource lists (campaigns, short URLs, landing pages, routers) are the active organization's, a
// superadmin's too, like the meters and the inbox; ?scope=all widens a superadmin's to every organization
// and is refused to anyone else. /stats/totals for the Links page matches: the active org, or platform=1.
func TestListScope(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	tables := append([]string{"campaign"}, flowTestTables...)
	testdb.WithTables(t, tables, func() {
		type fixture struct{ org, link, campaign, page, router string }
		seed := func(email, name string) (string, fixture) {
			t.Helper()
			token := login(t, email)
			f := fixture{org: createOrg(t, token, name)}
			setPlan(t, f.org, 1)
			status, su := do(t, http.MethodPost, "/shorturls", token, f.org, map[string]string{"target": "https://example.com/" + name})
			require.Equal(t, http.StatusCreated, status)
			f.link = su["key"].(string)
			status, camp := do(t, http.MethodPost, "/campaigns", token, f.org, map[string]string{"name": name})
			require.Equal(t, http.StatusCreated, status)
			f.campaign = camp["id"].(string)
			status, page := do(t, http.MethodPost, "/landingpages", token, f.org, map[string]any{"name": name, "template": "links", "configuration": map[string]any{"name": name}})
			require.Equal(t, http.StatusCreated, status)
			f.page = page["id"].(string)
			status, r := do(t, http.MethodPost, "/routers", token, f.org, map[string]any{"name": name, "mode": "pick",
				"branches": []map[string]any{{"label": "One", "targetKey": f.link}}})
			require.Equal(t, http.StatusCreated, status)
			f.router = r["id"].(string)
			return token, f
		}
		alice, a := seed("alice@listscope.test", "AliceScope")
		_, b := seed("bob@listscope.test", "BobScope")
		root := login(t, "root@test.io")

		ids := func(path, token, org string) []string {
			t.Helper()
			status, list := doListOrg(t, http.MethodGet, path, token, org)
			require.Equal(t, http.StatusOK, status, path)
			field := "id"
			if strings.HasPrefix(path, "/shorturls") { // a link is identified by its key
				field = "key"
			}
			out := []string{}
			for _, x := range list {
				out = append(out, x[field].(string))
			}
			return out
		}
		lists := []struct {
			path string
			id   func(fixture) string
		}{
			{"/campaigns", func(f fixture) string { return f.campaign }},
			{"/shorturls", func(f fixture) string { return f.link }},
			{"/landingpages", func(f fixture) string { return f.page }},
			{"/routers", func(f fixture) string { return f.router }},
		}
		for _, l := range lists {
			// a member: their org's only, and scope=all is refused (not silently narrowed)
			assert.Equal(t, []string{l.id(a)}, ids(l.path, alice, a.org), l.path)
			status, _ := doListOrg(t, http.MethodGet, l.path+"?scope=all", alice, a.org)
			assert.Equal(t, http.StatusForbidden, status, l.path)
			status, _ = doListOrg(t, http.MethodGet, l.path+"?scope=mine", alice, a.org)
			assert.Equal(t, http.StatusBadRequest, status, l.path)

			// a superadmin: the active org's by default, every org's with scope=all or without an org
			assert.Equal(t, []string{l.id(b)}, ids(l.path, root, b.org), l.path)
			assert.ElementsMatch(t, []string{l.id(a), l.id(b)}, ids(l.path+"?scope=all", root, b.org), l.path)
			assert.ElementsMatch(t, []string{l.id(a), l.id(b)}, ids(l.path, root, ""), l.path)
		}

		// a superadmin still acts on another org's items by id
		status, _ := do(t, http.MethodGet, "/campaigns/"+a.campaign, root, b.org, nil)
		assert.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodGet, "/shorturls/"+a.link, root, b.org, nil)
		assert.Equal(t, http.StatusOK, status)

		// the Links page's totals cover the same links as its list
		totals := func(path string) map[string]any {
			t.Helper()
			status, body := do(t, http.MethodGet, path, root, b.org, nil)
			require.Equal(t, http.StatusOK, status, path)
			return body["totals"].(map[string]any)
		}
		keysOf := func(m map[string]any) []string {
			out := []string{}
			for k := range m {
				out = append(out, k)
			}
			return out
		}
		assert.ElementsMatch(t, ids("/shorturls", root, b.org), keysOf(totals("/stats/totals")))
		assert.ElementsMatch(t, ids("/shorturls?scope=all", root, b.org), keysOf(totals("/stats/totals?platform=1")))
	})
}
