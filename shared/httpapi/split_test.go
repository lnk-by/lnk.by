package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/routing"
	testdb "github.com/lnk.by/shared/test/db"
)

// The rnd traffic split through the standalone redirect (docs/FLOWS.md): a visitor of a split router
// gets the lnk_v cookie once and then always lands on the same branch; a router without rnd sets none.
func TestSplitTrafficRedirect(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "link_preview", "router", "router_branch", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@split.test")
		org := createOrg(t, alice, "SplitCorp")
		setPlan(t, org, 1)
		link := func(target string) string {
			status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": target})
			require.Equal(t, http.StatusCreated, status)
			return su["key"].(string)
		}
		a, b := link("https://a.example/"), link("https://b.example/")
		route := func(branches []map[string]any) (entry, routerID string) {
			entry = link("https://entry.example/")
			status, r := do(t, http.MethodPost, "/routers", alice, org, map[string]any{"name": "Split", "mode": "auto", "branches": branches})
			require.Equal(t, http.StatusCreated, status, r)
			status, _ = do(t, http.MethodPut, "/shorturls/"+entry+"/router", alice, org, map[string]any{"routerId": r["id"]})
			require.Equal(t, http.StatusOK, status)
			return entry, r["id"].(string)
		}
		entry, routerID := route([]map[string]any{
			{"label": "A", "targetKey": a, "conditionCel": "rnd < 0.5"},
			{"label": "B", "targetKey": b, "conditionCel": "rnd < 1"},
		})
		want := func(visitor string) string {
			if routing.RndFor(visitor, routerID) < 0.5 {
				return "https://a.example/"
			}
			return "https://b.example/"
		}
		visitorCookie := func(res visitResult) *http.Cookie {
			for _, c := range res.cookies {
				if c.Name == routing.VisitorCookie {
					return c
				}
			}
			return nil
		}

		seen := map[string]int{}
		for i := 0; i < 30; i++ {
			res := visit(t, entry, nil, "Mozilla/5.0")
			ck := visitorCookie(res)
			require.NotNil(t, ck, "a fresh visitor of a split router gets lnk_v")
			require.True(t, routing.ValidVisitorID(ck.Value))
			assert.True(t, ck.HttpOnly)
			assert.Equal(t, http.SameSiteLaxMode, ck.SameSite)
			assert.Equal(t, want(ck.Value), res.location)
			seen[res.location]++

			// the same visitor comes back: same branch, no new cookie
			again := visit(t, entry, nil, "Mozilla/5.0", &http.Cookie{Name: routing.VisitorCookie, Value: ck.Value})
			assert.Equal(t, res.location, again.location)
			assert.Nil(t, visitorCookie(again))
		}
		assert.Len(t, seen, 2, "30 fresh visitors land on both branches")

		// a forged cookie is replaced
		res := visit(t, entry, nil, "Mozilla/5.0", &http.Cookie{Name: routing.VisitorCookie, Value: "nope"})
		require.NotNil(t, visitorCookie(res))

		// no rnd in the router: no cookie
		plain, _ := route([]map[string]any{{"label": "Only", "targetKey": b, "conditionCel": `os == "ios" || true`}})
		res = visit(t, plain, nil, "Mozilla/5.0")
		assert.Equal(t, "https://b.example/", res.location)
		assert.Nil(t, visitorCookie(res))
	})
}
