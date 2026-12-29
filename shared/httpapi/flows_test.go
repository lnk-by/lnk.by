package httpapi_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/routing"
	testdb "github.com/lnk.by/shared/test/db"
)

// Flows on the click log (docs/FLOWS.md), end to end: router hops and page exits recorded by the redirect
// and the beacon, and the flow report.

const flowBrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

var flowTestTables = []string{"customer", "organization", "membership", "platform_role", "shorturl", "link_preview", "router", "router_branch",
	"landingpage", "click_event", "exit_event"}

// flowVisit opens a short link path (e.g. "abc?from=…") without following the redirect, as a browser with
// an optional lnk_v cookie. Returns the Location.
func flowVisit(t *testing.T, path, cookie string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+path, nil)
	require.NoError(t, err)
	req.Header.Set("User-Agent", flowBrowserUA)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: routing.VisitorCookie, Value: cookie})
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	return resp.Header.Get("Location")
}

func flowOf(t *testing.T, token, org, kind, id string) map[string]any {
	t.Helper()
	status, r := do(t, http.MethodGet, "/stats/flows/"+kind+"/"+id, token, org, nil)
	require.Equal(t, http.StatusOK, status, r)
	return r
}

func exitClicks(r map[string]any) map[string]int {
	out := map[string]int{}
	for _, e := range r["exits"].([]any) {
		m := e.(map[string]any)
		out[m["id"].(string)] = int(m["clicks"].(float64))
	}
	return out
}

// TestRouterSplitFlow: every visit of a split router is recorded as the entry click and a click of the
// picked link (from the router), and the report puts the branches against the entries.
func TestRouterSplitFlow(t *testing.T) {
	testdb.WithTables(t, flowTestTables, func() {
		alice := login(t, "alice@splitflow.test")
		org := createOrg(t, alice, "SplitFlowCorp")
		setPlan(t, org, 1)
		mk := func(body map[string]any) string {
			status, su := do(t, http.MethodPost, "/shorturls", alice, org, body)
			require.Equal(t, http.StatusCreated, status)
			return su["key"].(string)
		}
		a, b, entry := mk(map[string]any{"target": "https://a.example/"}), mk(map[string]any{"target": "https://b.example/"}), mk(map[string]any{"target": "https://entry.example/"})
		secret := mk(map[string]any{"target": "https://secret.example/", "password": "letmein"})

		status, _ := do(t, http.MethodPost, "/routers", alice, org, map[string]any{"name": "Bad", "mode": "auto",
			"branches": []map[string]any{{"label": "A", "targetKey": a, "conditionCel": `rnd < "half"`}}})
		require.Equal(t, http.StatusBadRequest, status, "a mistyped split condition is rejected on save")
		status, r := do(t, http.MethodPost, "/routers", alice, org, map[string]any{"name": "Split", "mode": "auto",
			"branches": []map[string]any{
				{"label": "A", "targetKey": a, "conditionCel": "rnd < 0.4"},
				{"label": "B", "targetKey": b, "conditionCel": "rnd < 0.8"},
				{"label": "Secret", "targetKey": secret, "conditionCel": "rnd < 0.9"},
			}})
		require.Equal(t, http.StatusCreated, status)
		rid := r["id"].(string)
		status, _ = do(t, http.MethodPut, "/shorturls/"+entry+"/router", alice, org, map[string]any{"routerId": rid})
		require.Equal(t, http.StatusOK, status)

		const n = 60
		seen := map[string]int{}
		for i := 0; i < n; i++ {
			seen[flowVisit(t, entry, "")]++
		}
		protected, rest := seen["/go/"+secret], seen["https://entry.example/"]
		assert.Equal(t, n, seen["https://a.example/"]+seen["https://b.example/"]+protected+rest)
		assert.Greater(t, seen["https://a.example/"], 10)
		assert.Greater(t, seen["https://b.example/"], 10)

		// each hop is a click of the picked link; a protected one is not (its click comes when it opens)
		assert.Equal(t, n, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND to_router = $2::uuid", entry, rid))
		assert.Equal(t, seen["https://a.example/"], testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND from_router = $2::uuid", a, rid))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1", secret))

		rep := flowOf(t, alice, org, "router", rid)
		assert.Equal(t, "Split", rep["name"])
		assert.Equal(t, float64(n), rep["entries"])
		assert.Equal(t, float64(n-rest), rep["exited"])
		assert.Equal(t, float64(rest), rep["noExit"], "no rule matched: the link's own target")
		assert.Equal(t, map[string]int{a: seen["https://a.example/"], b: seen["https://b.example/"], secret: protected}, exitClicks(rep))

		// CSV
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/stats/flows/router/"+rid+"?format=csv", nil)
		req.Header.Set("Authorization", "Bearer "+alice)
		req.Header.Set("X-Org-Id", org)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.True(t, strings.HasPrefix(string(body), "date,exit_kind,exit,label,clicks\n"))

		// another org can't read it; a bad kind, keys or a page's campaign scope is refused (a router's is fine)
		bob := login(t, "bob@splitflow.test")
		bobOrg := createOrg(t, bob, "BobSplitFlow")
		status, _ = do(t, http.MethodGet, "/stats/flows/router/"+rid, bob, bobOrg, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodGet, "/stats/flows/campaign/"+rid, alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/stats/flows/router/"+rid+"?campaign=none", alice, org, nil)
		assert.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodGet, "/stats/flows/router/"+rid+"?keys=abc", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/stats/flows/page/00000000-0000-4000-8000-000000000001?campaign=none", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/stats/flows/router/not-a-uuid", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

// TestPageExitFlow: a page's short-link exits tagged ?from=p.<page> are exits of that page (own org only;
// the tag is never forwarded), its other exits arrive by beacon (bots ignored, rate-limited), and the
// report puts them against the page's entries.
func TestPageExitFlow(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	testdb.WithTables(t, flowTestTables, func() {
		alice := login(t, "alice@exitflow.test")
		org := createOrg(t, alice, "ExitFlowCorp")
		mk := func(token, org, target string) string {
			status, su := do(t, http.MethodPost, "/shorturls", token, org, map[string]string{"target": target})
			require.Equal(t, http.StatusCreated, status)
			return su["key"].(string)
		}
		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Card", "template": "links", "configuration": map[string]any{"name": "Me"}})
		require.Equal(t, http.StatusCreated, status)
		pid := page["id"].(string)
		opener, exit := mk(alice, org, "https://unused.example/"), mk(alice, org, "https://shop.example/item")
		status, _ = do(t, http.MethodPut, "/shorturls/"+opener+"/landingpage", alice, org, map[string]any{"landingPageId": pid})
		require.Equal(t, http.StatusOK, status)

		bob := login(t, "bob@exitflow.test")
		bobOrg := createOrg(t, bob, "BobExitFlow")
		status, bobPage := do(t, http.MethodPost, "/landingpages", bob, bobOrg, map[string]any{"name": "Bob", "template": "links", "configuration": map[string]any{"name": "Bob"}})
		require.Equal(t, http.StatusCreated, status)

		// 3 visitors open the page
		for i := 0; i < 3; i++ {
			assert.Contains(t, flowVisit(t, opener, ""), pid)
		}
		assert.Equal(t, 3, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND to_page = $2::uuid", opener, pid))
		// one clicks the short-link exit: the tag is consumed, not forwarded
		assert.Equal(t, "https://shop.example/item", flowVisit(t, exit+"?from=p."+pid, ""))
		// another org's page (and junk) can't claim alice's link
		assert.Equal(t, "https://shop.example/item", flowVisit(t, exit+"?from=p."+bobPage["id"].(string), ""))
		flowVisit(t, exit+"?from=nonsense", "")
		assert.Equal(t, 3, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1", exit), "every click still counts")

		beacon := func(pageID, ua, body string) {
			t.Helper()
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/landingpages/"+pageID+"/exit", strings.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
			req.Header.Set("User-Agent", ua)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
		}
		call := `{"href":"tel:+15551234567","label":"Call"}`
		beacon(pid, flowBrowserUA, call)
		beacon(pid, "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)", call) // a bot: ignored
		beacon(pid, flowBrowserUA, `{"href":"javascript:alert(1)"}`)                                  // not an exit
		beacon(pid, flowBrowserUA, `not json`)
		beacon(pid, flowBrowserUA, `{"href":"tel:1","label":"`+strings.Repeat("x", 5000)+`"}`) // too big
		beacon("00000000-0000-0000-0000-000000000001", flowBrowserUA, call)                   // no such page
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM exit_event WHERE src_id = $1::uuid AND org_id = $2::uuid", pid, org))

		rep := flowOf(t, alice, org, "page", pid)
		assert.Equal(t, float64(3), rep["entries"])
		assert.Equal(t, float64(2), rep["exited"])
		assert.Equal(t, float64(1), rep["noExit"])
		assert.Equal(t, map[string]int{exit: 1, "tel:+15551234567": 1}, exitClicks(rep))
		// bob's page got nothing from alice's link
		assert.Empty(t, exitClicks(flowOf(t, bob, bobOrg, "page", bobPage["id"].(string))))

		// rate limit: a flood from one address stops counting (30 a minute; 5 used above, the bot was dropped before the limiter)
		for i := 0; i < 40; i++ {
			beacon(pid, flowBrowserUA, call)
		}
		assert.Equal(t, 30-5+1, exitClicks(flowOf(t, alice, org, "page", pid))["tel:+15551234567"])

		// deleting the page deletes its exit rows
		status, _ = do(t, http.MethodDelete, "/landingpages/"+pid, alice, org, nil)
		require.Less(t, status, 300)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM exit_event WHERE src_id = $1::uuid", pid))
	})
}

// TestPageButtonsTagged: a link hub's router buttons carry the page's exit tag.
func TestPageButtonsTagged(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)
	testdb.WithTables(t, flowTestTables, func() {
		alice := login(t, "alice@tagflow.test")
		org := createOrg(t, alice, "TagFlowCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://one.example"})
		require.Equal(t, http.StatusCreated, status)
		status, r := do(t, http.MethodPost, "/routers", alice, org, map[string]any{"name": "Hub", "mode": "pick",
			"branches": []map[string]any{{"label": "One", "targetKey": su["key"]}}})
		require.Equal(t, http.StatusCreated, status)
		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Hub", "template": "linkhub", "configuration": map[string]any{"name": "Me"}})
		require.Equal(t, http.StatusCreated, status)
		pid := page["id"].(string)
		status, _ = do(t, http.MethodPut, "/landingpages/"+pid+"/router", alice, org, map[string]any{"routerId": r["id"]})
		require.Equal(t, http.StatusOK, status)
		buttons := pageButtonsUA(t, pid, flowBrowserUA)
		require.Len(t, buttons, 1)
		assert.True(t, strings.HasSuffix(buttons[0]["href"].(string), "/"+su["key"].(string)+"?from=p."+pid), buttons[0]["href"])
	})
}

// TestRouterTargetsOwnOrgOnly: a router may only send visitors to active links of its own organization (a
// routed visit is a click of the picked link), and the report still counts the exits of a router saved
// before that rule, whose branch points at a guest link (no organization).
func TestRouterTargetsOwnOrgOnly(t *testing.T) {
	testdb.WithTables(t, flowTestTables, func() {
		alice := login(t, "alice@routerorg.test")
		org := createOrg(t, alice, "RouterOrgCorp")
		setPlan(t, org, 1)
		bob := login(t, "bob@routerorg.test")
		bobOrg := createOrg(t, bob, "BobRouterOrg")
		mk := func(token, o string, body map[string]any) string {
			status, su := do(t, http.MethodPost, "/shorturls", token, o, body)
			require.Equal(t, http.StatusCreated, status)
			return su["key"].(string)
		}
		own, entry := mk(alice, org, map[string]any{"target": "https://own.example/"}), mk(alice, org, map[string]any{"target": "https://entry.example/"})
		bobs := mk(bob, bobOrg, map[string]any{"target": "https://bob.example/"})
		guest := mk("", "", map[string]any{"target": "https://guest.example/"})

		// a member of the org: refused (the API's org-scoped key check answers 404)
		for _, k := range []string{bobs, guest, "nosuchkey"} {
			status, r := do(t, http.MethodPost, "/routers", alice, org, map[string]any{"name": "R", "mode": "auto",
				"branches": []map[string]any{{"label": "X", "targetKey": k, "conditionCel": "rnd < 0.5"}}})
			assert.Contains(t, []int{http.StatusBadRequest, http.StatusNotFound}, status, "branch to %s: %v", k, r)
		}
		// a superadmin isn't limited to one org by the API, so the router's own org decides (400)
		root := login(t, "root@test.io")
		rootOrg := createOrg(t, root, "RootRouterOrg")
		setPlan(t, rootOrg, 1)
		for _, k := range []string{bobs, guest, own} { // (a key that doesn't exist is a 404 from the API check)
			status, r := do(t, http.MethodPost, "/routers", root, rootOrg, map[string]any{"name": "R", "mode": "auto",
				"branches": []map[string]any{{"label": "X", "targetKey": k, "conditionCel": "rnd < 0.5"}}})
			assert.Equal(t, http.StatusBadRequest, status, "branch to %s: %v", k, r)
			status, _ = do(t, http.MethodPost, "/routers", root, rootOrg, map[string]any{"name": "R", "mode": "auto", "defaultTargetKey": k})
			assert.Equal(t, http.StatusBadRequest, status, "default %s", k)
		}
		rootOwn := mk(root, rootOrg, map[string]any{"target": "https://rootown.example/"})
		status, _ := do(t, http.MethodPost, "/routers", root, rootOrg, map[string]any{"name": "R", "mode": "auto", "defaultTargetKey": rootOwn})
		assert.Equal(t, http.StatusCreated, status, "its own org's link is fine")
		status, r := do(t, http.MethodPost, "/routers", alice, org, map[string]any{"name": "R", "mode": "auto",
			"branches": []map[string]any{{"label": "Own", "targetKey": own, "conditionCel": "rnd < 2"}}})
		require.Equal(t, http.StatusCreated, status, r)
		rid := r["id"].(string)
		status, _ = do(t, http.MethodPut, "/routers/"+rid, root, rootOrg, map[string]any{"name": "R", "mode": "auto",
			"branches": []map[string]any{{"label": "Guest", "targetKey": guest, "conditionCel": "rnd < 2"}}})
		assert.Equal(t, http.StatusBadRequest, status, "an update by a superadmin is checked against the router's org too")

		// a router saved before the rule: point its branch at the guest link directly
		testdb.ScanInt(t, "WITH u AS (UPDATE router_branch SET target_key = $1 WHERE router_id = $2::uuid RETURNING 1) SELECT count(*) FROM u", guest, rid)
		status, _ = do(t, http.MethodPut, "/shorturls/"+entry+"/router", alice, org, map[string]any{"routerId": rid})
		require.Equal(t, http.StatusOK, status)
		for i := 0; i < 3; i++ {
			assert.Equal(t, "https://guest.example/", flowVisit(t, entry, ""))
		}
		rep := flowOf(t, alice, org, "router", rid)
		assert.Equal(t, float64(3), rep["entries"])
		assert.Equal(t, float64(3), rep["exited"])
		assert.Equal(t, float64(0), rep["noExit"])
		assert.Equal(t, map[string]int{guest: 3}, exitClicks(rep))
	})
}
