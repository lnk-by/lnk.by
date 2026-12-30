package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// An org admin lists and revokes the org's outstanding invitations; members and other orgs' admins can't.
func TestInvitationListAndCancel(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@invlist.test")
		org := createOrg(t, alice, "InvListCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@invlist.test", "member")
		carol := login(t, "carol@invlist.test")
		other := createOrg(t, carol, "Elsewhere")

		status, inv := do(t, http.MethodPost, "/invitations", alice, org, map[string]string{"email": "dan@invlist.test", "role": "admin"})
		require.Equal(t, http.StatusCreated, status)
		token := inv["token"].(string)

		status, pending := doListOrg(t, http.MethodGet, "/invitations", alice, org)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, pending, 1, "bob's accepted invite is no longer pending")
		assert.Equal(t, "dan@invlist.test", pending[0]["email"])
		assert.Equal(t, "admin", pending[0]["role"])
		assert.Equal(t, "alice@invlist.test", pending[0]["invitedBy"])
		assert.Equal(t, token, pending[0]["token"])

		status, _ = doListOrg(t, http.MethodGet, "/invitations", bob, org)
		assert.Equal(t, http.StatusForbidden, status, "members can't see invitations")
		status, _ = doListOrg(t, http.MethodGet, "/invitations", alice, "")
		assert.Equal(t, http.StatusForbidden, status, "an active org is required")
		status, theirs := doListOrg(t, http.MethodGet, "/invitations", carol, other)
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, theirs)

		status, _ = do(t, http.MethodDelete, "/invitations/"+token, bob, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, "/invitations/"+token, carol, other, nil)
		assert.Equal(t, http.StatusNotFound, status, "scoped to the admin's own org")

		status, _ = do(t, http.MethodDelete, "/invitations/"+token, alice, org, nil)
		require.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodDelete, "/invitations/"+token, alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
		_, pending = doListOrg(t, http.MethodGet, "/invitations", alice, org)
		assert.Empty(t, pending)

		// a revoked invitation can't be accepted
		dan := login(t, "dan@invlist.test")
		status, _ = do(t, http.MethodPost, "/invitations/accept", dan, "", map[string]string{"token": token})
		assert.NotEqual(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/invitations/accept", dan, "", map[string]string{})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/organizations/"+org, dan, "", nil)
		assert.Equal(t, http.StatusNotFound, status, "dan never joined")
	})
}

// Superadmin invitations for an email with no account yet: list, public describe, email-bound
// acceptance that grants the role, and revocation.
func TestSuperadminInviteLifecycle(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context"}
	testdb.WithTables(t, tables, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@sainv.test")

		status, _ := do(t, http.MethodPost, "/superadmin-invites", root, "", map[string]string{"email": "   "})
		assert.Equal(t, http.StatusBadRequest, status)

		status, res := do(t, http.MethodPost, "/superadmin-invites", root, "", map[string]string{"email": "newbie@sainv.test"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "invited", res["status"])
		token := res["token"].(string)
		require.NotEmpty(t, token)
		status, res = do(t, http.MethodPost, "/superadmin-invites", root, "", map[string]string{"email": "root@test.io"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "already", res["status"])
		assert.Nil(t, res["token"])
		status, spare := do(t, http.MethodPost, "/superadmin-invites", root, "", map[string]string{"email": "spare@sainv.test"})
		require.Equal(t, http.StatusOK, status)
		spareToken := spare["token"].(string)

		// listing and revoking are superadmin-only
		status, _ = doList(t, http.MethodGet, "/superadmin-invites", alice)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, "/superadmin-invites/"+spareToken, alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, list := doList(t, http.MethodGet, "/superadmin-invites", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, list, 2)
		emails := []any{list[0]["email"], list[1]["email"]}
		assert.ElementsMatch(t, []any{"newbie@sainv.test", "spare@sainv.test"}, emails)
		assert.Equal(t, "root@test.io", list[0]["invitedBy"])

		// the accept page is public
		status, desc := do(t, http.MethodGet, "/superadmin-invites/"+token, "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "newbie@sainv.test", desc["email"])
		assert.Equal(t, false, desc["expired"])
		status, _ = do(t, http.MethodGet, "/superadmin-invites/no-such-token", "", "", nil)
		assert.Equal(t, http.StatusNotFound, status)

		// acceptance: authenticated, with a token, by the invited email only
		status, _ = do(t, http.MethodPost, "/superadmin-invites/accept", "", "", map[string]string{"token": token})
		assert.Equal(t, http.StatusUnauthorized, status)
		status, _ = do(t, http.MethodPost, "/superadmin-invites/accept", alice, "", map[string]string{})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPost, "/superadmin-invites/accept", alice, "", map[string]string{"token": token})
		assert.Equal(t, http.StatusBadRequest, status, "bound to another email")
		status, _ = doList(t, http.MethodGet, "/superadmins", alice)
		assert.Equal(t, http.StatusForbidden, status, "alice was not elevated")

		newbie := login(t, "newbie@sainv.test")
		status, ok := do(t, http.MethodPost, "/superadmin-invites/accept", newbie, "", map[string]string{"token": token})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, ok["ok"])
		status, admins := doList(t, http.MethodGet, "/superadmins", newbie)
		require.Equal(t, http.StatusOK, status, "newbie is now a superadmin")
		assert.Len(t, admins, 2)
		status, _ = do(t, http.MethodPost, "/superadmin-invites/accept", newbie, "", map[string]string{"token": token})
		assert.Equal(t, http.StatusConflict, status, "single use")

		// revocation
		status, _ = do(t, http.MethodDelete, "/superadmin-invites/"+spareToken, root, "", nil)
		require.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodDelete, "/superadmin-invites/"+spareToken, root, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
		_, list = doList(t, http.MethodGet, "/superadmin-invites", root)
		assert.Empty(t, list)
	})
}

// Moving an org's content (the "preserve it instead of deleting" escape hatch): the caller must
// administer both the source and the destination; a new destination counts against the org-creation limit.
func TestMoveOrgContent(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "campaign"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@move.test")
		src := createOrg(t, alice, "Source")
		openSeats(t, alice, src)
		bob := joinOrg(t, alice, src, "bob@move.test", "member")
		carol := login(t, "carol@move.test")
		dst := createOrg(t, carol, "Destination")
		openSeats(t, carol, dst)
		dave := login(t, "dave@move.test")
		foreign := createOrg(t, dave, "Foreign")
		_ = joinOrg(t, carol, dst, "alice@move.test", "admin")
		_ = joinOrg(t, dave, foreign, "alice@move.test", "member")
		root := login(t, "root@test.io")

		for _, name := range []string{"One", "Two"} {
			status, _ := do(t, http.MethodPost, "/campaigns", alice, src, map[string]string{"name": name})
			require.Equal(t, http.StatusCreated, status)
		}
		path := "/organizations/" + src + "/move-content"

		cases := []struct {
			name   string
			token  string
			body   any
			status int
		}{
			{"member of the source", bob, map[string]string{"targetOrgId": dst}, http.StatusForbidden},
			{"admin of the target only", carol, map[string]string{"targetOrgId": dst}, http.StatusForbidden},
			{"malformed body", alice, "x", http.StatusBadRequest},
			{"no destination", alice, map[string]string{}, http.StatusBadRequest},
			{"bad target id", alice, map[string]string{"targetOrgId": "nope"}, http.StatusBadRequest},
			{"same org", alice, map[string]string{"targetOrgId": src}, http.StatusBadRequest},
			{"target alice only belongs to", alice, map[string]string{"targetOrgId": foreign}, http.StatusForbidden},
			{"new org over the free limit", alice, map[string]string{"newOrgName": "Fresh"}, http.StatusForbidden},
		}
		for _, tc := range cases {
			status, _ := do(t, http.MethodPost, path, tc.token, "", tc.body)
			assert.Equal(t, tc.status, status, tc.name)
		}
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM campaign WHERE organization_id = $1", src), "nothing moved yet")
		status, _ := do(t, http.MethodPost, "/organizations/not-a-uuid/move-content", alice, "", map[string]string{"targetOrgId": dst})
		assert.Equal(t, http.StatusBadRequest, status)

		// into an org alice also administers
		status, res := do(t, http.MethodPost, path, alice, "", map[string]string{"targetOrgId": dst})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, dst, res["targetOrgId"])
		assert.Equal(t, float64(2), res["moved"].(map[string]any)["campaigns"])
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM campaign WHERE organization_id = $1", src))
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM campaign WHERE organization_id = $1", dst))

		// a superadmin may move into a brand-new org regardless of limits; it is created with the caller as owner
		status, res = do(t, http.MethodPost, "/organizations/"+dst+"/move-content", root, "", map[string]string{"newOrgName": "  Rescue  "})
		require.Equal(t, http.StatusOK, status)
		newOrg := res["targetOrgId"].(string)
		assert.Equal(t, float64(2), res["moved"].(map[string]any)["campaigns"])
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM campaign WHERE organization_id = $1", newOrg))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM organization WHERE id = $1 AND name = 'Rescue'", newOrg))
	})
}

// Customers are platform-admin tooling to create; a user may delete only their own account.
func TestCustomerCreateAndDelete(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@custdel.test")

		status, made := do(t, http.MethodPost, "/customers", root, "", map[string]string{"email": "made@custdel.test", "name": "Made", "status": "active"})
		require.Equal(t, http.StatusCreated, status)
		madeID := made["id"].(string)
		assert.Equal(t, "made@custdel.test", made["email"])
		status, _ = do(t, http.MethodPost, "/customers", root, "", "x")
		assert.Equal(t, http.StatusBadRequest, status)

		// alice can't delete someone else (self-scoped → not found); a superadmin can
		status, _ = do(t, http.MethodDelete, "/customers/"+madeID, alice, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM customer WHERE id = $1", madeID))
		status, _ = do(t, http.MethodDelete, "/customers/"+madeID, root, "", nil)
		assert.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM customer WHERE id = $1", madeID))

		status, _ = do(t, http.MethodDelete, "/customers/"+madeID, "", "", nil)
		assert.Equal(t, http.StatusUnauthorized, status)
	})
}
