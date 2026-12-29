package httpapi_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// The superadmin organizations screen: list (optionally by status) and block/unblock an org with a
// note. A blocked org locks its members out of org-scoped work and can't be deleted by its own admin.
func TestAdminOrgModeration(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "campaign"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@orgmod.test")
		org := createOrg(t, alice, "ModCorp")
		root := login(t, "root@test.io")

		status, _ := doList(t, http.MethodGet, "/admin/organizations", alice)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/status", alice, "", map[string]string{"status": "blocked"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, "/organizations/not-a-uuid/status", root, "", map[string]string{"status": "blocked"})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/status", root, "", "blocked")
		assert.Equal(t, http.StatusBadRequest, status)

		status, res := do(t, http.MethodPut, "/organizations/"+org+"/status", root, "", map[string]string{"status": "blocked", "note": "  spam wave  "})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "blocked", res["status"])
		assert.Equal(t, "spam wave", res["note"], "the note is trimmed")

		status, blocked := doList(t, http.MethodGet, "/admin/organizations?status=blocked", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, blocked, 1)
		assert.Equal(t, org, blocked[0]["id"])
		assert.Equal(t, "ModCorp", blocked[0]["name"])
		assert.Equal(t, "spam wave", blocked[0]["statusNote"])
		status, active := doList(t, http.MethodGet, "/admin/organizations?status=active", root)
		require.Equal(t, http.StatusOK, status)
		for _, o := range active {
			assert.NotEqual(t, org, o["id"])
		}

		// the blocked org's admin can't work in it, nor delete it to shed the moderation record
		status, _ = do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Nope"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, "/organizations/"+org, alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)

		// unblocking restores it
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/status", root, "", map[string]string{"status": "active"})
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Back"})
		assert.Equal(t, http.StatusCreated, status)
		status, all := doList(t, http.MethodGet, "/admin/organizations", root)
		require.Equal(t, http.StatusOK, status)
		assert.NotEmpty(t, all)
	})
}

// Brand protections: an org admin (on a plan with the feature) requests them, members list them,
// only the owning org's admin may withdraw one, and a superadmin approves or rejects.
func TestProtections(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "protected_entry"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@prot.test")
		org := createOrg(t, alice, "ProtCorp")
		carol := login(t, "carol@prot.test")
		other := createOrg(t, carol, "OtherCorp")
		root := login(t, "root@test.io")

		// the free plan has no brand protection
		status, _ := do(t, http.MethodPost, "/protections", alice, org, map[string]string{"kind": "domain", "value": "protcorp.com"})
		assert.Equal(t, http.StatusForbidden, status)

		openSeats(t, alice, org) // a plan with brand protection
		bob := joinOrg(t, alice, org, "bob@prot.test", "member")

		// requests: admin only, valid kind + value
		status, _ = do(t, http.MethodPost, "/protections", bob, org, map[string]string{"kind": "domain", "value": "protcorp.com"})
		assert.Equal(t, http.StatusForbidden, status, "a plain member can't request")
		status, _ = do(t, http.MethodPost, "/protections", alice, "", map[string]string{"kind": "domain", "value": "protcorp.com"})
		assert.Equal(t, http.StatusForbidden, status, "no active org")
		status, _ = do(t, http.MethodPost, "/protections", alice, org, "domain")
		assert.Equal(t, http.StatusBadRequest, status)
		for _, body := range []map[string]string{
			{"kind": "trademark", "value": "ProtCorp"},
			{"kind": "domain", "value": "   "},
		} {
			status, _ = do(t, http.MethodPost, "/protections", alice, org, body)
			assert.Equal(t, http.StatusBadRequest, status, body)
		}

		status, dom := do(t, http.MethodPost, "/protections", alice, org, map[string]string{"kind": "domain", "value": "https://www.ProtCorp.com/login"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "protcorp.com", dom["value"], "reduced to the registrable domain")
		assert.Equal(t, "pending", dom["status"])
		assert.Equal(t, org, dom["organizationId"])
		status, code := do(t, http.MethodPost, "/protections", alice, org, map[string]string{"kind": "shortcode", "value": "ProtSale"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "protsale", code["value"])
		status, third := do(t, http.MethodPost, "/protections", alice, org, map[string]string{"kind": "shortcode", "value": "protjunk"})
		require.Equal(t, http.StatusCreated, status)

		// any member sees the org's list; another org sees only its own (none)
		status, mine := doListOrg(t, http.MethodGet, "/protections", bob, org)
		require.Equal(t, http.StatusOK, status)
		assert.Len(t, mine, 3)
		status, theirs := doListOrg(t, http.MethodGet, "/protections", carol, other)
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, theirs)
		status, _ = doListOrg(t, http.MethodGet, "/protections", carol, org)
		assert.Equal(t, http.StatusForbidden, status, "not a member")

		// withdrawing: the owning org's admin only
		thirdPath := "/protections/" + third["id"].(string)
		status, _ = do(t, http.MethodDelete, thirdPath, bob, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, thirdPath, carol, other, nil)
		assert.Equal(t, http.StatusNotFound, status, "another org's admin can't reach it")
		status, _ = do(t, http.MethodDelete, "/protections/not-a-uuid", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodDelete, thirdPath, alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodDelete, thirdPath, alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM protected_entry WHERE organization_id = $1", org))

		// review is superadmin-only
		domPath := "/protections/" + dom["id"].(string)
		codePath := "/protections/" + code["id"].(string)
		status, _ = doList(t, http.MethodGet, "/admin/protections", alice)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, domPath+"/approve", alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, codePath+"/reject", alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status)

		status, pending := doList(t, http.MethodGet, "/admin/protections?status=pending", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, pending, 2)
		assert.Equal(t, "ProtCorp", pending[0]["organizationName"])

		status, _ = do(t, http.MethodPost, domPath+"/approve", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, codePath+"/reject", root, "", map[string]string{"note": "too generic"})
		require.Equal(t, http.StatusOK, status)
		// only a pending entry can be reviewed
		status, _ = do(t, http.MethodPost, domPath+"/reject", root, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/protections/not-a-uuid/approve", root, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)

		status, approved := doList(t, http.MethodGet, "/admin/protections?status=approved", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, approved, 1)
		assert.Equal(t, "protcorp.com", approved[0]["value"])
		status, rejected := doList(t, http.MethodGet, "/admin/protections?status=rejected", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, rejected, 1)
		assert.Equal(t, "too generic", rejected[0]["reviewNote"])
		status, all := doList(t, http.MethodGet, "/admin/protections", root)
		require.Equal(t, http.StatusOK, status)
		assert.Len(t, all, 2)

		// a superadmin may withdraw any org's entry
		status, _ = do(t, http.MethodDelete, domPath, root, "", nil)
		assert.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM protected_entry"))
	})
}

// Auto-blocked shorten attempts: a superadmin lists them and overrides a false positive (allow) or
// re-blocks it, with a note; once allowed, the same URL can be shortened.
func TestBlockedAttemptReview(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "click_event", "blocked_attempt", "blocked_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@blk.test")
		org := createOrg(t, alice, "BlkCorp")
		root := login(t, "root@test.io")
		const flagged = "https://g00gle.com/login"

		status, _ := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": flagged})
		require.Equal(t, http.StatusUnprocessableEntity, status)

		status, _ = doList(t, http.MethodGet, "/admin/blocked", alice)
		assert.Equal(t, http.StatusForbidden, status)

		status, list := doList(t, http.MethodGet, "/admin/blocked?status=blocked", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, list, 1)
		attempt := list[0]
		assert.Equal(t, "BlkCorp", attempt["organizationName"])
		assert.Equal(t, "alice@blk.test", attempt["submitterEmail"])
		assert.Equal(t, float64(1), attempt["attempts"])
		id := attempt["id"].(string)

		status, _ = do(t, http.MethodPost, "/admin/blocked/"+id+"/allow", alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, "/admin/blocked/not-a-uuid/allow", root, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPost, "/admin/blocked/00000000-0000-0000-0000-000000000001/allow", root, "", nil)
		assert.Equal(t, http.StatusNotFound, status)

		status, _ = do(t, http.MethodPost, "/admin/blocked/"+id+"/allow", root, "", map[string]string{"note": "their own staging host"})
		require.Equal(t, http.StatusOK, status)
		status, list = doList(t, http.MethodGet, "/admin/blocked?status=allowed", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, list, 1)
		assert.Equal(t, "their own staging host", list[0]["reviewNote"])
		assert.Equal(t, "root@test.io", list[0]["reviewedBy"])

		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": flagged})
		assert.Equal(t, http.StatusCreated, status, "an allowed value is let through")

		// re-block (no body is fine)
		status, _ = do(t, http.MethodPost, "/admin/blocked/"+id+"/block", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		status, list = doList(t, http.MethodGet, "/admin/blocked", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, list, 1)
		assert.Equal(t, "blocked", list[0]["status"])
	})
}

// Plan tiers are superadmin-managed: update a tier's name/limits and delete an unused one.
func TestPlanUpdateDelete(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		alice := login(t, "alice@plans.test")
		root := login(t, "root@test.io")

		status, created := do(t, http.MethodPost, "/plans", root, "", map[string]any{
			"name": "Scratch", "priceCents": 100, "maxShortURLs": 10, "audience": "owner", "editors": "superadmin",
		})
		require.Equal(t, http.StatusCreated, status)
		path := "/plans/" + strconv.Itoa(int(created["plan"].(float64)))

		status, _ = do(t, http.MethodPut, path, alice, "", map[string]any{"name": "Hijack"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, path, alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, "/plans/abc", root, "", map[string]any{"name": "X"})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodDelete, "/plans/abc", root, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, path, root, "", "x")
		assert.Equal(t, http.StatusBadRequest, status)

		status, upd := do(t, http.MethodPut, path, root, "", map[string]any{"name": "Scratch 2", "maxShortURLs": 20})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Scratch 2", upd["name"])
		assert.Equal(t, float64(20), upd["maxShortURLs"])
		assert.Equal(t, created["plan"], upd["plan"], "the URL level is authoritative")

		status, _ = do(t, http.MethodPut, "/plans/987654", root, "", map[string]any{"name": "Ghost"})
		assert.Equal(t, http.StatusNotFound, status)

		status, _ = do(t, http.MethodDelete, path, root, "", nil)
		assert.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodDelete, path, root, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}
