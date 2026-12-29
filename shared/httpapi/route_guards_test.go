package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/httpapi"
	testdb "github.com/lnk.by/shared/test/db"
)

// guardCase is one request and the status the router's guards must answer it with.
type guardCase struct {
	name   string
	method string
	path   string
	token  string
	org    string
	body   any
	status int
}

func runGuardCases(t *testing.T, cases []guardCase) {
	t.Helper()
	for _, tc := range cases {
		status, body := do(t, tc.method, tc.path, tc.token, tc.org, tc.body)
		assert.Equal(t, tc.status, status, "%s: %s %s → %v", tc.name, tc.method, tc.path, body)
	}
}

const unknownID = "00000000-0000-0000-0000-00000000beef"

// Requests (docs/REQUESTS.md): every route needs a signed-in user, a well-formed id and JSON body, and
// an existing thread the caller may see.
func TestRequestRouteGuards(t *testing.T) {
	testdb.WithTables(t, requestTables, func() {
		alice := login(t, "alice@reqguard.test")
		org := createOrg(t, alice, "ReqGuard")
		base := "/requests/" + unknownID

		var cases []guardCase
		for _, r := range []struct{ method, path string }{
			{http.MethodGet, "/requests"}, {http.MethodGet, "/requests/summary"}, {http.MethodPost, "/requests"},
			{http.MethodGet, base}, {http.MethodPost, base + "/comments"}, {http.MethodPost, base + "/withdraw"},
			{http.MethodPost, base + "/approve"}, {http.MethodPost, base + "/reject"},
		} {
			cases = append(cases, guardCase{"anonymous", r.method, r.path, "", "", map[string]any{}, http.StatusUnauthorized})
		}
		for _, r := range []struct{ method, suffix string }{
			{http.MethodGet, ""}, {http.MethodPost, "/comments"}, {http.MethodPost, "/withdraw"}, {http.MethodPost, "/approve"}, {http.MethodPost, "/reject"},
		} {
			cases = append(cases,
				guardCase{"malformed id", r.method, "/requests/nope" + r.suffix, alice, org, map[string]any{}, http.StatusBadRequest},
				guardCase{"unknown request", r.method, base + r.suffix, alice, org, map[string]any{"body": "hi"}, http.StatusNotFound})
		}
		cases = append(cases,
			guardCase{"malformed create body", http.MethodPost, "/requests", alice, org, "x", http.StatusBadRequest},
			guardCase{"malformed comment body", http.MethodPost, base + "/comments", alice, org, "x", http.StatusBadRequest},
			guardCase{"malformed decision body", http.MethodPost, base + "/approve", alice, org, "x", http.StatusBadRequest},
		)
		runGuardCases(t, cases)

		// a decision with no body at all is fine up to the lookup
		status, _ := do(t, http.MethodPost, base+"/reject", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM request"))
	})
}

// Referral contests: an organization's own standing needs membership (and an org); consent needs its admin.
func TestReferralContestGuards(t *testing.T) {
	testdb.WithTables(t, append(referralTables, "referral_contest", "referral_contest_entry"), func() {
		alice := login(t, "alice@contguard.test")
		orgA := createOrg(t, alice, "ContGuardA")
		openSeats(t, alice, orgA)
		bob := joinOrg(t, alice, orgA, "bob@contguard.test", "member")
		carol := login(t, "carol@contguard.test")
		orgC := createOrg(t, carol, "ContGuardC")
		root := login(t, "root@test.io")

		runGuardCases(t, []guardCase{
			{"anonymous standing", http.MethodGet, "/referral-contests/me", "", "", nil, http.StatusUnauthorized},
			{"malformed org", http.MethodGet, "/referral-contests/me?orgId=nope", alice, "", nil, http.StatusBadRequest},
			{"not a member", http.MethodGet, "/referral-contests/me?orgId=" + orgC, alice, "", nil, http.StatusForbidden},
			{"no org at all", http.MethodGet, "/referral-contests/me", alice, "", nil, http.StatusBadRequest},
			{"anonymous consent", http.MethodPut, "/referral-contests/consent", "", "", map[string]any{}, http.StatusUnauthorized},
			{"consent malformed org", http.MethodPut, "/referral-contests/consent?orgId=nope", alice, "", map[string]any{}, http.StatusBadRequest},
			{"consent no org", http.MethodPut, "/referral-contests/consent", alice, "", map[string]any{}, http.StatusBadRequest},
			{"consent by a member", http.MethodPut, "/referral-contests/consent", bob, orgA, map[string]any{}, http.StatusForbidden},
			{"consent malformed body", http.MethodPut, "/referral-contests/consent", alice, orgA, "x", http.StatusBadRequest},
			{"revoke: malformed contest", http.MethodPost, "/admin/referral-contests/nope/entries/" + orgA + "/revoke", root, "", nil, http.StatusBadRequest},
			{"revoke: malformed org", http.MethodPost, "/admin/referral-contests/" + unknownID + "/entries/nope/revoke", root, "", nil, http.StatusBadRequest},
			{"revoke: not superadmin", http.MethodPost, "/admin/referral-contests/" + unknownID + "/entries/" + orgA + "/revoke", alice, "", nil, http.StatusForbidden},
		})

		// a member reads the org's standing
		status, me := do(t, http.MethodGet, "/referral-contests/me", bob, orgA, nil)
		require.Equal(t, http.StatusOK, status)
		assert.NotNil(t, me)
	})
}

// Organization-scoped guards: delete-impact and member management need an admin (or the member
// themselves, to leave) and well-formed ids; the anonymous-flagged count is superadmin-only.
func TestOrgRouteGuards(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "campaign", "blocked_attempt", "blocked_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@orgguard.test")
		org := createOrg(t, alice, "OrgGuard")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@orgguard.test", "member")
		bobID := selfID(t, bob)
		root := login(t, "root@test.io")

		status, _ := do(t, http.MethodPost, "/campaigns", bob, org, map[string]string{"name": "BobCamp"})
		require.Equal(t, http.StatusCreated, status)

		runGuardCases(t, []guardCase{
			{"impact by a member", http.MethodGet, "/organizations/" + org + "/delete-impact", bob, "", nil, http.StatusForbidden},
			{"impact malformed id", http.MethodGet, "/organizations/nope/delete-impact", alice, "", nil, http.StatusBadRequest},
			{"patch malformed org", http.MethodPatch, "/organizations/nope/members/" + bobID, alice, "", map[string]string{"role": "admin"}, http.StatusBadRequest},
			{"patch malformed member", http.MethodPatch, "/organizations/" + org + "/members/nope", alice, "", map[string]string{"role": "admin"}, http.StatusBadRequest},
			{"patch by a member", http.MethodPatch, "/organizations/" + org + "/members/" + bobID, bob, "", map[string]string{"role": "admin"}, http.StatusForbidden},
			{"patch malformed body", http.MethodPatch, "/organizations/" + org + "/members/" + bobID, alice, "", "x", http.StatusBadRequest},
			{"remove malformed org", http.MethodDelete, "/organizations/nope/members/" + bobID, alice, "", nil, http.StatusBadRequest},
			{"remove malformed member", http.MethodDelete, "/organizations/" + org + "/members/nope", alice, "", nil, http.StatusBadRequest},
			{"a member can't remove another", http.MethodDelete, "/organizations/" + org + "/members/" + selfID(t, alice), bob, "", nil, http.StatusForbidden},
			{"anonymous-flagged by a user", http.MethodGet, "/admin/anonymous-flagged", alice, "", nil, http.StatusForbidden},
		})

		status, impact := do(t, http.MethodGet, "/organizations/"+org+"/delete-impact", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "active", impact["status"])
		assert.Len(t, impact["members"], 2)
		assert.Equal(t, float64(1), impact["content"].(map[string]any)["campaigns"])

		// an anonymous flagged submission shows up in the superadmin's count
		status, _ = do(t, http.MethodPost, "/shorturls", "", "", map[string]any{"target": "https://g00gle.com/login"})
		require.Equal(t, http.StatusUnprocessableEntity, status)
		status, flagged := do(t, http.MethodGet, "/admin/anonymous-flagged", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), flagged["count"])

		// a member may leave on their own
		status, _ = do(t, http.MethodDelete, "/organizations/"+org+"/members/"+bobID, bob, "", nil)
		assert.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM membership WHERE organization_id = $1 AND customer_id = $2", org, bobID))
	})
}

// Server-side delivery of invitation emails: org invites by an org admin, superadmin invites by a
// superadmin; refused when the server has no mail transport.
func TestInvitationEmailDelivery(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context"}
	testdb.WithTables(t, tables, func() {
		t.Setenv("MAIL_TRANSPORT", "log")
		httpapi.InitMailerForTest() // resolve the (log) mailer first, so nothing is really sent below

		alice := login(t, "alice@invmail.test")
		org := createOrg(t, alice, "InvMail")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@invmail.test", "member")
		root := login(t, "root@test.io")

		status, inv := do(t, http.MethodPost, "/invitations", alice, org, map[string]string{"email": "dan@invmail.test", "role": "member"})
		require.Equal(t, http.StatusCreated, status)
		token := inv["token"].(string)
		status, sa := do(t, http.MethodPost, "/superadmin-invites", root, "", map[string]string{"email": "ops@invmail.test"})
		require.Equal(t, http.StatusOK, status)
		saToken := sa["token"].(string)

		runGuardCases(t, []guardCase{
			{"org invite by a member", http.MethodPost, "/invitations/" + token + "/send", bob, org, nil, http.StatusForbidden},
			{"org invite without an org", http.MethodPost, "/invitations/" + token + "/send", alice, "", nil, http.StatusForbidden},
			{"org invite anonymously", http.MethodPost, "/invitations/" + token + "/send", "", "", nil, http.StatusUnauthorized},
			{"superadmin invite by a user", http.MethodPost, "/superadmin-invites/" + saToken + "/send", alice, "", nil, http.StatusForbidden},
			// no real transport configured: refused, nothing sent
			{"org invite, no transport", http.MethodPost, "/invitations/" + token + "/send", alice, org, nil, http.StatusBadRequest},
			{"superadmin invite, no transport", http.MethodPost, "/superadmin-invites/" + saToken + "/send", root, "", nil, http.StatusBadRequest},
		})

		// with a transport configured (the mailer is already resolved to the log one)
		t.Setenv("MAIL_TRANSPORT", "smtp")
		t.Setenv("SMTP_HOST", "127.0.0.1")
		status, sent := do(t, http.MethodPost, "/invitations/"+token+"/send", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, sent["sent"])
		assert.Equal(t, "dan@invmail.test", sent["to"])
		status, sent = do(t, http.MethodPost, "/superadmin-invites/"+saToken+"/send", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "ops@invmail.test", sent["to"])

		status, _ = do(t, http.MethodPost, "/invitations/no-such-token/send", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/superadmin-invites/no-such-token/send", root, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
		// an org invite token isn't a superadmin invite
		status, _ = do(t, http.MethodPost, "/superadmin-invites/"+token+"/send", root, "", nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}
