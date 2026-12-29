package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/notify"
	testdb "github.com/lnk.by/shared/test/db"
)

// TestInboxAPI: the inbox shows the active organization's items the caller may see (admins' items only to
// admins), never another organization's; read state and mutes are per user; announcements are
// superadmin-only and reach everyone.
func TestInboxAPI(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		ctx := context.Background()
		alice := login(t, "alice@inbox.test")
		org := createOrg(t, alice, "Inbox")
		orgID := uuid.FromStringOrNil(org)
		defer func() { _ = notify.DeleteOrg(ctx, orgID) }()
		bob := joinOrg(t, alice, org, "bob@inbox.test", "member")
		carol := login(t, "carol@inbox.test")
		carolOrg := createOrg(t, carol, "Other")
		defer func() { _ = notify.DeleteOrg(ctx, uuid.FromStringOrNil(carolOrg)) }()

		now := time.Now()
		_, err := notify.SyncAlerts(ctx, now, "router.loop", []notify.Alert{{OrgID: orgID, Key: "router.loop", Subject: "r1",
			Severity: notify.SeverityProblem, Audience: notify.AudienceMembers, Title: "Loop", Link: "/?focus=x"}})
		require.NoError(t, err)
		_, err = notify.SyncAlerts(ctx, now, "billing.past_due", []notify.Alert{{OrgID: orgID, Key: "billing.past_due",
			Severity: notify.SeverityProblem, Audience: notify.AudienceAdmins, Title: "Past due", Link: "/plan"}})
		require.NoError(t, err)
		drainNotifications(t)

		titles := func(token, org, query string) []string {
			t.Helper()
			status, page := do(t, http.MethodGet, "/inbox"+query, token, org, nil)
			require.Equal(t, http.StatusOK, status, page)
			out := []string{}
			for _, it := range page["items"].([]any) {
				out = append(out, it.(map[string]any)["title"].(string))
			}
			return out
		}
		unread := func(token, org string) float64 {
			t.Helper()
			status, res := do(t, http.MethodGet, "/inbox/unread-count", token, org, nil)
			require.Equal(t, http.StatusOK, status, res)
			return res["count"].(float64)
		}

		assert.ElementsMatch(t, []string{"Loop", "Past due"}, titles(alice, org, ""))
		assert.ElementsMatch(t, []string{"Loop"}, titles(bob, org, ""), "billing is for admins")
		assert.Empty(t, titles(carol, org, ""), "another organization's header gives nothing")
		assert.Empty(t, titles(carol, carolOrg, ""))
		assert.Len(t, titles(alice, org, "?severity=problem&unread=true&limit=1"), 1, "query parameters apply")
		assert.Empty(t, titles(alice, org, "?severity=info"))
		status, _ := do(t, http.MethodGet, "/inbox?severity=fatal", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/inbox", "", "", nil)
		assert.Equal(t, http.StatusUnauthorized, status)

		// read state is per user; a member can't touch an admins' item
		assert.EqualValues(t, 2, unread(alice, org))
		assert.EqualValues(t, 1, unread(bob, org))
		_, page := do(t, http.MethodGet, "/inbox?severity=problem", alice, org, nil)
		var pastDue string
		for _, it := range page["items"].([]any) {
			if m := it.(map[string]any); m["source"] == "billing.past_due" {
				pastDue = m["id"].(string)
			}
		}
		require.NotEmpty(t, pastDue)
		status, _ = do(t, http.MethodPost, "/inbox/"+pastDue+"/read", bob, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/inbox/"+pastDue+"/read", alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
		assert.EqualValues(t, 1, unread(alice, org))
		status, _ = do(t, http.MethodPost, "/inbox/read-all", bob, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
		assert.EqualValues(t, 0, unread(bob, org))
		assert.EqualValues(t, 1, unread(alice, org), "bob's reads are bob's")

		// mute is personal
		status, _ = do(t, http.MethodPost, "/inbox/mute", alice, org, map[string]string{"key": "router.loop"})
		assert.Equal(t, http.StatusNoContent, status)
		assert.ElementsMatch(t, []string{"Past due"}, titles(alice, org, ""))
		assert.ElementsMatch(t, []string{"Loop"}, titles(bob, org, ""))
		status, mutes := do(t, http.MethodGet, "/inbox/mutes", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, []any{"router.loop"}, mutes["keys"])
		status, _ = do(t, http.MethodPost, "/inbox/unmute", alice, org, map[string]string{"key": "router.loop"})
		assert.Equal(t, http.StatusNoContent, status)
		assert.Len(t, titles(alice, org, ""), 2)
		status, _ = do(t, http.MethodPost, "/inbox/mute", alice, org, map[string]string{"key": "Not a key!"})
		assert.Equal(t, http.StatusBadRequest, status)

		// announcements: superadmins only, to everyone
		status, _ = do(t, http.MethodPost, "/inbox/announcements", alice, org, map[string]string{"title": "Hi"})
		assert.Equal(t, http.StatusForbidden, status)
		root := login(t, "root@test.io")
		status, ann := do(t, http.MethodPost, "/inbox/announcements", root, "", map[string]string{"title": "New: inbox", "body": "Alerts land here.", "link": "/inbox"})
		require.Equal(t, http.StatusCreated, status, ann)
		assert.Equal(t, "everyone", ann["audience"])
		assert.Contains(t, titles(carol, carolOrg, ""), "New: inbox")
		assert.Contains(t, titles(bob, org, ""), "New: inbox")
		status, _ = do(t, http.MethodPost, "/inbox/announcements", root, "", map[string]string{"title": "x", "link": "javascript:alert(1)"})
		assert.Equal(t, http.StatusBadRequest, status)
	})
}
