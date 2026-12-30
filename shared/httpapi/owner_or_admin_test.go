package httpapi_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/notify"
	testdb "github.com/lnk.by/shared/test/db"
)

// Attaching a landing page or a router to a link, and a router to a page: the creator or an org admin
// only, with the attached resource from the same org.
func TestLinkAndPageAttachmentsOwnerOrAdmin(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "shorturl", "click_event",
		"landingpage", "router", "router_branch"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@attach.test")
		org := createOrg(t, alice, "AttachCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@attach.test", "member")
		dave := joinOrg(t, alice, org, "dave@attach.test", "member")
		carol := login(t, "carol@attach.test")
		other := createOrg(t, carol, "OtherCorp")
		openSeats(t, carol, other)

		status, link := do(t, http.MethodPost, "/shorturls", bob, org, map[string]string{"target": "https://example.com/bob"})
		require.Equal(t, http.StatusCreated, status)
		key := link["key"].(string)
		status, page := do(t, http.MethodPost, "/landingpages", bob, org, map[string]any{"name": "BobPage", "template": "landing", "configuration": map[string]any{"headline": "Hi"}})
		require.Equal(t, http.StatusCreated, status)
		pageID := page["id"].(string)
		status, rt := do(t, http.MethodPost, "/routers", bob, org, map[string]any{"name": "Split", "mode": "pick", "defaultTargetKey": key})
		require.Equal(t, http.StatusCreated, status, rt)
		routerID := rt["id"].(string)

		status, otherLink := do(t, http.MethodPost, "/shorturls", carol, other, map[string]string{"target": "https://example.com/carol"})
		require.Equal(t, http.StatusCreated, status)
		status, otherPage := do(t, http.MethodPost, "/landingpages", carol, other, map[string]any{"name": "CarolPage", "template": "landing", "configuration": map[string]any{"headline": "Yo"}})
		require.Equal(t, http.StatusCreated, status)
		status, otherRouter := do(t, http.MethodPost, "/routers", carol, other, map[string]any{"name": "Theirs", "mode": "pick", "defaultTargetKey": otherLink["key"]})
		require.Equal(t, http.StatusCreated, status)

		linkPage := "/shorturls/" + key + "/landingpage"
		linkRouter := "/shorturls/" + key + "/router"
		pageRouter := "/landingpages/" + pageID + "/router"
		runGuardCases(t, []guardCase{
			// dave is a member of the org but not the creator
			{"link page by a non-owner", http.MethodPut, linkPage, dave, org, map[string]any{"landingPageId": pageID}, http.StatusForbidden},
			{"link router by a non-owner", http.MethodPut, linkRouter, dave, org, map[string]any{"routerId": routerID}, http.StatusForbidden},
			{"page router by a non-owner", http.MethodPut, pageRouter, dave, org, map[string]any{"routerId": routerID}, http.StatusForbidden},
			// another org's admin can't even see them
			{"link page from another org", http.MethodPut, linkPage, carol, other, map[string]any{"landingPageId": nil}, http.StatusNotFound},
			{"link router from another org", http.MethodPut, linkRouter, carol, other, map[string]any{"routerId": nil}, http.StatusNotFound},
			{"page router from another org", http.MethodPut, pageRouter, carol, other, map[string]any{"routerId": nil}, http.StatusNotFound},
			// malformed bodies
			{"link page malformed", http.MethodPut, linkPage, bob, org, "x", http.StatusBadRequest},
			{"link router malformed", http.MethodPut, linkRouter, bob, org, "x", http.StatusBadRequest},
			{"page router malformed", http.MethodPut, pageRouter, bob, org, "x", http.StatusBadRequest},
			// attaching a resource of another org
			{"foreign page", http.MethodPut, linkPage, bob, org, map[string]any{"landingPageId": otherPage["id"]}, http.StatusNotFound},
			{"foreign router on a link", http.MethodPut, linkRouter, bob, org, map[string]any{"routerId": otherRouter["id"]}, http.StatusNotFound},
			{"foreign router on a page", http.MethodPut, pageRouter, bob, org, map[string]any{"routerId": otherRouter["id"]}, http.StatusNotFound},
			{"unknown page", http.MethodPut, "/landingpages/" + unknownID + "/router", alice, org, map[string]any{"routerId": nil}, http.StatusNotFound},
		})
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM shorturl WHERE key = $1 AND (landing_page_id IS NOT NULL OR router_id IS NOT NULL)", key))

		// the creator attaches; an admin detaches
		status, _ = do(t, http.MethodPut, linkPage, bob, org, map[string]any{"landingPageId": pageID})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM shorturl WHERE key = $1 AND landing_page_id = $2", key, pageID))
		status, _ = do(t, http.MethodPut, linkPage, alice, org, map[string]any{"landingPageId": nil})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM shorturl WHERE key = $1 AND landing_page_id IS NOT NULL", key))

		status, _ = do(t, http.MethodPut, linkRouter, bob, org, map[string]any{"routerId": routerID})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM shorturl WHERE key = $1 AND router_id = $2", key, routerID))
		status, _ = do(t, http.MethodPut, linkRouter, alice, org, map[string]any{"routerId": nil})
		require.Equal(t, http.StatusOK, status)

		status, _ = do(t, http.MethodPut, pageRouter, bob, org, map[string]any{"routerId": routerID})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM landingpage WHERE id = $1 AND router_id = $2", pageID, routerID))
		status, _ = do(t, http.MethodPut, pageRouter, alice, org, map[string]any{"routerId": nil})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM landingpage WHERE id = $1 AND router_id IS NOT NULL", pageID))
	})
}

// Deleting a form page's submissions: the page's creator or an org admin; by id, by a list of ids, or all.
func TestPageSubmissionsDeleteOwnerOrAdmin(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@subdel.test")
		org := createOrg(t, alice, "SubDel")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@subdel.test", "member")
		dave := joinOrg(t, alice, org, "dave@subdel.test", "member")

		pageID := formPage(t, bob, org, map[string]any{})
		for _, name := range []string{"Ann", "Ben", "Cat", "Dan"} {
			status, _ := submit(t, pageID, url.Values{"name": {name}})
			require.Equal(t, http.StatusOK, status)
		}
		status, list := do(t, http.MethodGet, "/landingpages/"+pageID+"/submissions", dave, org, nil)
		require.Equal(t, http.StatusOK, status, "any member may read")
		subs := list["submissions"].([]any)
		require.Len(t, subs, 4)
		sid := func(i int) string { return subs[i].(map[string]any)["id"].(string) }
		path := "/landingpages/" + pageID + "/submissions"

		runGuardCases(t, []guardCase{
			{"a non-owner member, all", http.MethodDelete, path, dave, org, nil, http.StatusForbidden},
			{"a non-owner member, one", http.MethodDelete, path + "/" + sid(0), dave, org, nil, http.StatusForbidden},
			{"malformed submission id", http.MethodDelete, path + "/nope", bob, org, nil, http.StatusBadRequest},
			{"malformed body", http.MethodDelete, path, bob, org, "x", http.StatusBadRequest},
			{"empty id list", http.MethodDelete, path, bob, org, map[string]any{"ids": []string{}}, http.StatusBadRequest},
		})
		assert.Equal(t, 4, testdb.ScanInt(t, "SELECT count(*) FROM form_submission WHERE landing_page_id = $1", pageID))

		// the creator deletes a chosen two; the admin deletes the rest
		status, del := do(t, http.MethodDelete, path, bob, org, map[string]any{"ids": []string{sid(0), sid(1)}})
		require.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 2, del["deleted"])
		status, del = do(t, http.MethodDelete, path, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 2, del["deleted"])
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM form_submission WHERE landing_page_id = $1", pageID))
	})
}
