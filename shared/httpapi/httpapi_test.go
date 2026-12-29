package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/preview"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These exercise the shared router end-to-end through net/http — the exact router both
// the standalone server and the AWS API lambda run. So one suite covers both transports.

var srv *httptest.Server

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()

		_ = os.Setenv("AUTH_MODE", "dev")
		_ = os.Setenv("DEV_AUTH_SECRET", "test-secret")
		_ = os.Setenv("SUPERADMIN_EMAILS", "root@test.io")
		// notification tests deliver to httptest receivers on 127.0.0.1
		_ = os.Setenv("NOTIFY_ALLOW_PRIVATE_TARGETS", "true")

		authn, err := auth.FromEnv(context.Background())
		if err != nil {
			panic(err)
		}
		srv = httptest.NewServer(httpapi.BuildRouter(authn))
		defer srv.Close()
		// Go's client sends "Go-http-client/1.1" when a request has no User-Agent, and that is a bot
		// (botua.IsBot), so clicks the tests make would not count. Give every request a browser UA
		// unless the test set the header itself (an explicit "" keeps it empty, to test that case).
		http.DefaultTransport = browserUA{http.DefaultTransport}

		return m.Run()
	}())
}

// testBrowserUA is the User-Agent test requests carry by default: a desktop Chrome, i.e. a person.
const testBrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// browserUA sets testBrowserUA on requests that carry no User-Agent header at all.
type browserUA struct{ next http.RoundTripper }

func (b browserUA) RoundTrip(r *http.Request) (*http.Response, error) {
	if _, set := r.Header["User-Agent"]; !set {
		r = r.Clone(r.Context())
		r.Header.Set("User-Agent", testBrowserUA)
	}
	return b.next.RoundTrip(r)
}

// do issues a request to the shared router and returns status + decoded JSON body.
func do(t *testing.T, method, path, token, orgID string, body any) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, srv.URL+path, r)
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if orgID != "" {
		req.Header.Set("X-Org-Id", orgID)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	if len(raw) > 0 && raw[0] == '{' {
		_ = json.Unmarshal(raw, &decoded)
	}
	return resp.StatusCode, decoded
}

func login(t *testing.T, email string) string {
	t.Helper()
	status, body := do(t, http.MethodPost, "/dev/login", "", "", map[string]string{"email": email})
	require.Equal(t, http.StatusOK, status)
	return body["accessToken"].(string)
}

// createOrg returns the caller's org id under the given name. Every user now has a default org from
// registration (and a free user can't create a second), so this renames that default org rather
// than creating a new one — tests just need "an org this user admins", and name assertions hold.
func createOrg(t *testing.T, token, name string) string {
	t.Helper()
	_, list := doList(t, http.MethodGet, "/organizations", token)
	require.NotEmpty(t, list)
	id := list[0]["id"].(string)
	status, _ := do(t, http.MethodPut, "/organizations/"+id, token, "", map[string]string{"name": name, "status": "active"})
	require.Equal(t, http.StatusOK, status)
	return id
}

// joinOrg invites email into org with the given role (using the admin token) and accepts it,
// returning the new member's token.
func joinOrg(t *testing.T, adminToken, org, email, role string) string {
	t.Helper()
	status, inv := do(t, http.MethodPost, "/invitations", adminToken, org, map[string]string{"email": email, "role": role})
	require.Equal(t, http.StatusCreated, status)
	token := login(t, email)
	status, _ = do(t, http.MethodPost, "/invitations/accept", token, "", map[string]string{"token": inv["token"].(string)})
	require.Equal(t, http.StatusOK, status)
	return token
}

// openSeats lifts an org onto the top plan (unlimited seats) so authorization fixtures that add
// several members aren't limited by the free-tier seat cap. Used by owner/admin tests.
func openSeats(t *testing.T, _ string, org string) {
	t.Helper()
	setPlan(t, org, 3)
}

// setPlan puts an org on a plan directly, as a superadmin does (customers go through checkout).
func setPlan(t *testing.T, org string, plan int) {
	t.Helper()
	status, _ := do(t, http.MethodPut, "/organizations/"+org+"/plan", login(t, "root@test.io"), "", map[string]int{"plan": plan})
	require.Equal(t, http.StatusOK, status)
}

// selfID returns the caller's own customer id (via /me).
func selfID(t *testing.T, token string) string {
	t.Helper()
	_, me := do(t, http.MethodGet, "/me", token, "", nil)
	return me["userId"].(string)
}

func TestOrgScopingAndGating(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "campaign"}, func() {
		alice := login(t, "alice@acme.test")
		org := createOrg(t, alice, "Acme")

		// no X-Org-Id -> 403
		status, _ := do(t, http.MethodPost, "/campaigns", alice, "", map[string]string{"name": "Launch"})
		assert.Equal(t, http.StatusForbidden, status)

		// with X-Org-Id -> 201, stamped to the org
		status, camp := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Launch"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, org, camp["organizationId"])

		// anonymous -> 401
		status, _ = do(t, http.MethodGet, "/campaigns", "", org, nil)
		assert.Equal(t, http.StatusUnauthorized, status)

		// a different user who is not a member of Acme -> 403
		bob := login(t, "bob@other.test")
		status, _ = do(t, http.MethodGet, "/campaigns", bob, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
	})
}

func TestInvitationFlow(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context", "campaign"}, func() {
		alice := login(t, "alice@inv.test")
		org := createOrg(t, alice, "InvCorp")

		// admin mints an invite
		status, inv := do(t, http.MethodPost, "/invitations", alice, org, map[string]string{"email": "bob@inv.test", "role": "member"})
		require.Equal(t, http.StatusCreated, status)
		token := inv["token"].(string)

		// public display (no auth) shows what is being accepted
		status, disp := do(t, http.MethodGet, "/invitations/"+token, "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "InvCorp", disp["organizationName"])
		assert.Equal(t, "member", disp["role"])

		// a member (non-admin) cannot invite
		bob := login(t, "bob@inv.test")
		status, _ = do(t, http.MethodPost, "/invitations", bob, org, map[string]string{"email": "x@y.z", "role": "member"})
		// bob is not yet a member -> 403 (membership required), still forbidden
		assert.Equal(t, http.StatusForbidden, status)

		// bob accepts -> joins, then can act in the org
		status, acc := do(t, http.MethodPost, "/invitations/accept", bob, "", map[string]string{"token": token})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, org, acc["organizationId"])

		status, _ = do(t, http.MethodPost, "/campaigns", bob, org, map[string]string{"name": "BobCampaign"})
		assert.Equal(t, http.StatusCreated, status)

		// accepting the same token again fails (single-use)
		status, _ = do(t, http.MethodPost, "/invitations/accept", bob, "", map[string]string{"token": token})
		assert.Equal(t, http.StatusConflict, status)
	})
}

func TestSuperadminGrantGating(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context"}, func() {
		alice := login(t, "alice@sa.test")
		login(t, "bob@sa.test") // ensure bob's account exists so add-by-email grants immediately

		// a non-superadmin cannot add a superadmin
		status, _ := do(t, http.MethodPost, "/superadmin-invites", alice, "", map[string]string{"email": "bob@sa.test"})
		assert.Equal(t, http.StatusForbidden, status)

		// the genesis superadmin (root@test.io via SUPERADMIN_EMAILS) can — bob has an account, so
		// add-by-email grants on the spot rather than minting an invite.
		root := login(t, "root@test.io")
		status, res := do(t, http.MethodPost, "/superadmin-invites", root, "", map[string]string{"email": "bob@sa.test"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "granted", res["status"])
	})
}

// A regular member may edit/delete only resources they created; the owner and an org admin may
// act on any resource in the org.
func TestCampaignOwnerOrAdmin(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context", "campaign"}, func() {
		alice := login(t, "alice@own.test") // org creator → admin
		org := createOrg(t, alice, "OwnCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@own.test", "member")
		dave := joinOrg(t, alice, org, "dave@own.test", "member")

		// bob creates a campaign → bob owns it
		status, camp := do(t, http.MethodPost, "/campaigns", bob, org, map[string]string{"name": "BobCamp"})
		require.Equal(t, http.StatusCreated, status)
		id := camp["id"].(string)

		// dave (member, not the owner) can neither edit nor delete it
		status, _ = do(t, http.MethodPut, "/campaigns/"+id, dave, org, map[string]string{"name": "Hijacked", "status": "active"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, "/campaigns/"+id, dave, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// bob (owner) can edit his own
		status, _ = do(t, http.MethodPut, "/campaigns/"+id, bob, org, map[string]string{"name": "BobCamp2", "status": "active"})
		assert.Equal(t, http.StatusOK, status)

		// alice (admin) can delete another member's campaign
		status, _ = do(t, http.MethodDelete, "/campaigns/"+id, alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
	})
}

func TestShortURLOwnerOrAdminDelete(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@su.test")
		org := createOrg(t, alice, "SUCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@su.test", "member")
		dave := joinOrg(t, alice, org, "dave@su.test", "member")

		status, link := do(t, http.MethodPost, "/shorturls", bob, org, map[string]string{"target": "http://example.com/path"})
		require.Equal(t, http.StatusCreated, status)
		key := link["key"].(string)

		// dave (member, not owner) cannot delete bob's link
		status, _ = do(t, http.MethodDelete, "/shorturls/"+key, dave, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// bob (owner) can delete his own
		status, _ = do(t, http.MethodDelete, "/shorturls/"+key, bob, org, nil)
		assert.Equal(t, http.StatusNoContent, status)

		// a fresh link by bob can be deleted by alice (admin)
		status, link2 := do(t, http.MethodPost, "/shorturls", bob, org, map[string]string{"target": "http://example.org/x"})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodDelete, "/shorturls/"+link2["key"].(string), alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
	})
}

// A link's QR design: any org member can read it; only the owner or an org admin can save it.
func TestShortURLQRDesign(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "shorturl", "shorturl_qr", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@qr.test")
		org := createOrg(t, alice, "QRCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@qr.test", "member")
		dave := joinOrg(t, alice, org, "dave@qr.test", "member")

		status, link := do(t, http.MethodPost, "/shorturls", bob, org, map[string]string{"target": "http://example.com/x"})
		require.Equal(t, http.StatusCreated, status)
		key := link["key"].(string)

		// no design yet → empty object
		status, cfg := do(t, http.MethodGet, "/shorturls/"+key+"/qr", bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, cfg)

		// owner saves a design and reads it back
		status, _ = do(t, http.MethodPut, "/shorturls/"+key+"/qr", bob, org, map[string]any{"dotStyle": "rounded", "fg": "#112233"})
		require.Equal(t, http.StatusOK, status)
		status, cfg = do(t, http.MethodGet, "/shorturls/"+key+"/qr", bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "rounded", cfg["dotStyle"])

		// a non-owner member may read but not save
		status, cfg = do(t, http.MethodGet, "/shorturls/"+key+"/qr", dave, org, nil)
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, "rounded", cfg["dotStyle"])
		status, _ = do(t, http.MethodPut, "/shorturls/"+key+"/qr", dave, org, map[string]any{"fg": "#000"})
		assert.Equal(t, http.StatusForbidden, status)

		// an org admin may save
		status, _ = do(t, http.MethodPut, "/shorturls/"+key+"/qr", alice, org, map[string]any{"fg": "#ffffff"})
		assert.Equal(t, http.StatusOK, status)
	})
}

// Neither an org admin nor a superadmin may demote/revoke themselves; they can still act on peers.
func TestSelfDemotionGuards(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context"}, func() {
		alice := login(t, "alice@sd.test")
		org := createOrg(t, alice, "SDCorp")
		bob := joinOrg(t, alice, org, "bob@sd.test", "admin") // a second admin, so last-admin is not the blocker
		aliceID := selfID(t, alice)
		bobID := selfID(t, bob)

		// an admin cannot demote themselves
		status, _ := do(t, http.MethodPatch, "/organizations/"+org+"/members/"+aliceID, alice, org, map[string]string{"role": "member"})
		assert.Equal(t, http.StatusConflict, status)
		// but may demote another admin
		status, _ = do(t, http.MethodPatch, "/organizations/"+org+"/members/"+bobID, alice, org, map[string]string{"role": "member"})
		assert.Equal(t, http.StatusOK, status)

		// a superadmin cannot revoke their own role, but may revoke another
		root := login(t, "root@test.io")
		rootID := selfID(t, root)
		carol := login(t, "carol@sd.test")
		carolID := selfID(t, carol)
		status, res := do(t, http.MethodPost, "/superadmin-invites", root, "", map[string]string{"email": "carol@sd.test"})
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "granted", res["status"]) // carol has an account → granted immediately

		status, _ = do(t, http.MethodDelete, "/superadmins/"+rootID, root, "", nil)
		assert.Equal(t, http.StatusConflict, status)
		status, _ = do(t, http.MethodDelete, "/superadmins/"+carolID, root, "", nil)
		assert.Equal(t, http.StatusNoContent, status)
	})
}

// doList is like do but decodes a JSON array body.
func doList(t *testing.T, method, path, token string) (int, []map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var arr []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&arr)
	return resp.StatusCode, arr
}

func TestCustomerSelfScope(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "platform_role"}, func() {
		alice := login(t, "alice@cust.test")

		// a non-superadmin cannot create arbitrary customers
		status, _ := do(t, http.MethodPost, "/customers", alice, "", map[string]string{"email": "x@y.z", "name": "X"})
		assert.Equal(t, http.StatusForbidden, status)

		// a self-scoped list returns only the caller
		status, listed := doList(t, http.MethodGet, "/customers", alice)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, listed, 1)
		id := listed[0]["id"].(string)

		status, _ = do(t, http.MethodGet, "/customers/"+id, alice, "", nil)
		assert.Equal(t, http.StatusOK, status)

		status, _ = do(t, http.MethodPut, "/customers/"+id, alice, "", map[string]string{"email": "alice2@cust.test", "name": "Alice2", "status": "active"})
		assert.Equal(t, http.StatusOK, status)

		// anonymous is rejected
		status, _ = doList(t, http.MethodGet, "/customers", "")
		assert.Equal(t, http.StatusUnauthorized, status)
	})
}

func TestOrganizationCRUD(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		alice := login(t, "alice@org.test")
		org := createOrg(t, alice, "Acme")

		status, body := do(t, http.MethodGet, "/organizations/"+org, alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Acme", body["name"])

		status, upd := do(t, http.MethodPut, "/organizations/"+org, alice, "", map[string]string{"name": "Acme2", "status": "active"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Acme2", upd["name"])

		status, listed := doList(t, http.MethodGet, "/organizations", alice)
		require.Equal(t, http.StatusOK, status)
		assert.Len(t, listed, 1)

		// Delete now cascades content and re-homes the (stranded) owner, returning 200 with the
		// caller's fresh personal org rather than 204.
		status, del := do(t, http.MethodDelete, "/organizations/"+org, alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.NotEmpty(t, del["newOrgId"]) // alice had only this org, so she was re-homed
	})
}

func TestCampaignUpdateDeleteAndErrors(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "campaign"}, func() {
		alice := login(t, "alice@camp.test")
		org := createOrg(t, alice, "CampCorp")

		status, camp := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "C1"})
		require.Equal(t, http.StatusCreated, status)
		id := camp["id"].(string)

		status, upd := do(t, http.MethodPut, "/campaigns/"+id, alice, org, map[string]string{"name": "C2", "status": "active"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "C2", upd["name"])

		status, _ = do(t, http.MethodDelete, "/campaigns/"+id, alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)

		// gone after delete
		status, _ = do(t, http.MethodGet, "/campaigns/"+id, alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// a malformed id parses as not-found
		status, _ = do(t, http.MethodGet, "/campaigns/not-a-uuid", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}

func TestShortURLCreateAndRedirect(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		// anonymous quick-shorten is public and ownerless
		status, su := do(t, http.MethodPost, "/shorturls", "", "", map[string]string{"target": "http://example.com"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		assert.Nil(t, su["organizationId"])

		// the public redirect returns 302 to the target (no auth, no X-Org-Id)
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
		require.NoError(t, err)
		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := noFollow.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusFound, resp.StatusCode)
		assert.Equal(t, "http://example.com", resp.Header.Get("Location"))
	})
}

// A messenger/social crawler gets the cached Open Graph tags (200) instead of a redirect, so a shared
// short link shows a thumbnail; a normal browser still gets a 302. This is the end-to-end behaviour
// the manual WhatsApp test exercises.
func TestRedirectServesPreviewToCrawler(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "link_preview", "click_event"}
	testdb.WithTables(t, tables, func() {
		status, su := do(t, http.MethodPost, "/shorturls", "", "", map[string]string{"target": "https://example.com/article"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		// seed a cached preview for the link, as the background capture would
		require.NoError(t, preview.Store(context.Background(), key, preview.Meta{
			Title: "Great Article", Description: "Read this", Image: "https://example.com/thumb.png",
		}))

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

		// crawler → 200 with the OG tags
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
		req.Header.Set("User-Agent", "WhatsApp/2.23.20.0 A")
		resp, err := noFollow.Do(req)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, string(body), `property="og:image" content="https://example.com/thumb.png"`)
		assert.Contains(t, string(body), "Great Article")

		// browser → 302 to the target
		req2, _ := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
		req2.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh)")
		resp2, err := noFollow.Do(req2)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		assert.Equal(t, http.StatusFound, resp2.StatusCode)
		assert.Equal(t, "https://example.com/article", resp2.Header.Get("Location"))
	})
}

func TestEntitlements(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@ent.test")
		org := createOrg(t, alice, "EntCorp")

		// a member can read the org's (default free-tier) entitlements
		status, ent := do(t, http.MethodGet, "/organizations/"+org+"/entitlements", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), ent["plan"])
		assert.Equal(t, false, ent["customKeys"])

		// the free plan forbids custom short codes
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com", "key": "vanity"})
		assert.Equal(t, http.StatusForbidden, status)

		// an org admin can't set the plan directly any more: customers go through billing checkout
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/plan", alice, org, map[string]int{"plan": 1})
		assert.Equal(t, http.StatusForbidden, status)

		// a superadmin can (override path); the response echoes the new entitlements
		root := login(t, "root@test.io")
		status, ent = do(t, http.MethodPut, "/organizations/"+org+"/plan", root, "", map[string]int{"plan": 1})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), ent["plan"])
		assert.Equal(t, true, ent["customKeys"])

		status, ent = do(t, http.MethodPut, "/organizations/"+org+"/plan", root, "", map[string]int{"plan": 2})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), ent["plan"])

		// now the custom key is allowed
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com", "key": "vanity"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "vanity", su["key"])
	})
}

func TestShortURLStats(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@stats.test")
		org := createOrg(t, alice, "StatsCorp")

		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		// generate two clicks through the public redirect
		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		chrome := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
		for _, ua := range []string{chrome, chrome, "Googlebot/2.1"} {
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
			require.NoError(t, err)
			req.Header.Set("User-Agent", ua)
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
		}

		// a plan with every series (the free plan sees only the total)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", login(t, "root@test.io"), "", map[string]any{"statsLevel": 3})
		require.Equal(t, http.StatusOK, status)

		// JSON stats as a member of the owning org: humans everywhere, the bot counted apart
		status, st := do(t, http.MethodGet, "/shorturls/"+key+"/stats", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), st["total"])
		assert.Equal(t, float64(1), st["bots"])
		sum := func(m any) (n float64) {
			for _, v := range m.(map[string]any) {
				n += v.(float64)
			}
			return n
		}
		assert.Equal(t, float64(2), sum(st["byDay"]), "the chart bars sum to the total")
		assert.Equal(t, float64(2), sum(st["byHour"]))
		assert.Equal(t, float64(2), sum(st["byCountry"]))
		agents := st["byAgent"].(map[string]any)
		assert.Equal(t, float64(1), agents["device_bot"])
		assert.Equal(t, float64(2), agents["browser_chrome"])

		// CSV export
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/shorturls/"+key+"/stats?format=csv", nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+alice)
		req.Header.Set("X-Org-Id", org)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Contains(t, resp.Header.Get("Content-Type"), "csv")
		body, _ := io.ReadAll(resp.Body)
		assert.Contains(t, string(body), "dimension,bucket,count")
		assert.Contains(t, string(body), "total,,2")
		assert.Contains(t, string(body), "bots,,1")
		assert.Contains(t, string(body), "useragent,device_bot,1")

		// a member of a different org cannot read these stats -> 404 (not owned by their org)
		bob := login(t, "bob@stats.test")
		bobOrg := createOrg(t, bob, "BobCorp")
		status, _ = do(t, http.MethodGet, "/shorturls/"+key+"/stats", bob, bobOrg, nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}

func TestStatsSummary(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@summary.test")
		org := createOrg(t, alice, "SummaryCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		for _, q := range []string{"", "?qr=flyer&ref=news"} {
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key+q, nil)
			require.NoError(t, err)
			req.Header.Set("Referer", "https://t.co/abc")
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, "https://example.com", resp.Header.Get("Location"), "tracking params are not forwarded")
		}

		// a member sees the org (the free plan's depth: totals only)
		status, sum := do(t, http.MethodGet, "/stats/summary?tz=Europe/Berlin", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), sum["total"])
		assert.Equal(t, "Europe/Berlin", sum["tz"])
		assert.Nil(t, sum["dims"])

		// bad input
		status, _ = do(t, http.MethodGet, "/stats/summary?tz=Nowhere/Land", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/stats/summary?campaign=nope", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)

		// another user can't read alice's org, and nobody but a superadmin gets the platform
		bob := login(t, "bob@summary.test")
		status, _ = do(t, http.MethodGet, "/stats/summary", bob, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodGet, "/stats/summary?platform=1", alice, org, nil)
		assert.Equal(t, http.StatusForbidden, status)

		// the superadmin: the whole platform at full depth, or one org; must pick one
		root := login(t, "root@test.io")
		status, sum = do(t, http.MethodGet, "/stats/summary?platform=1", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), sum["total"])
		dims := sum["dims"].(map[string]any)
		assert.Equal(t, map[string]any{"x.com": float64(2)}, dims["referrer"])
		assert.Equal(t, map[string]any{"news": float64(1)}, dims["ref"])
		assert.Equal(t, map[string]any{"(unknown)": float64(1)}, dims["qr"]) // flyer isn't a registered QR code
		status, sum = do(t, http.MethodGet, "/stats/summary", root, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), sum["total"])
		status, _ = do(t, http.MethodGet, "/stats/summary", root, "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

func TestShortURLQRCodes(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "qr_code", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@qr.test")
		org := createOrg(t, alice, "QRCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com"})
		require.Equal(t, http.StatusCreated, status)
		base := "/shorturls/" + su["key"].(string)

		// the old single-design API creates the first QR code (ref "qr")
		status, _ = do(t, http.MethodPut, base+"/qr", alice, org, map[string]string{"fg": "#000000"})
		require.Equal(t, http.StatusOK, status)
		status, list := doListOrg(t, http.MethodGet, base+"/qrcodes", alice, org)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, list, 1)
		assert.Equal(t, "qr", list[0]["ref"])

		// the free plan allows one QR code per link
		status, _ = do(t, http.MethodPost, base+"/qrcodes", alice, org, map[string]any{"name": "Flyer"})
		assert.Equal(t, http.StatusForbidden, status)

		// with more codes but without customQRRefs, refs are assigned in order and a chosen ref is refused
		root := login(t, "root@test.io")
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxQRCodesPerLink": 5})
		require.Equal(t, http.StatusOK, status)
		status, q := do(t, http.MethodPost, base+"/qrcodes", alice, org, map[string]any{"name": "Flyer"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "qr-2", q["ref"])
		status, _ = do(t, http.MethodPost, base+"/qrcodes", alice, org, map[string]any{"ref": "poster"})
		assert.Equal(t, http.StatusForbidden, status)
		// with it, the ref is the one chosen or comes from the name
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxQRCodesPerLink": 5, "customQRRefs": true})
		require.Equal(t, http.StatusOK, status)
		status, q = do(t, http.MethodPost, base+"/qrcodes", alice, org, map[string]any{"ref": "poster"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "poster", q["ref"])
		status, q = do(t, http.MethodPost, base+"/qrcodes", alice, org, map[string]any{"name": "Shop window"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "shop-window", q["ref"])
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{})
		require.Equal(t, http.StatusOK, status)

		// a superadmin isn't limited; the ref comes from the name, and an explicit ref must be unused
		status, q = do(t, http.MethodPost, base+"/qrcodes", root, org, map[string]any{"name": "Spring flyer"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "spring-flyer", q["ref"])
		status, _ = do(t, http.MethodPost, base+"/qrcodes", root, org, map[string]any{"ref": "spring-flyer"})
		assert.Equal(t, http.StatusConflict, status)
		status, _ = do(t, http.MethodPost, base+"/qrcodes", root, org, map[string]any{"ref": "Bad Ref"})
		assert.Equal(t, http.StatusBadRequest, status)

		// rename (the ref stays), and a branded design needs customQR, which the free plan lacks
		status, q = do(t, http.MethodPut, base+"/qrcodes/spring-flyer", alice, org, map[string]any{"name": "Poster"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Poster", q["name"])
		assert.Equal(t, "spring-flyer", q["ref"])
		status, _ = do(t, http.MethodPut, base+"/qrcodes/spring-flyer", alice, org, map[string]any{"config": map[string]string{"logo": "data:x"}})
		assert.Equal(t, http.StatusForbidden, status)

		// another member who didn't create the link can read but not change
		bob := login(t, "bob@qr.test")
		status, _ = do(t, http.MethodGet, base+"/qrcodes", bob, org, nil)
		assert.Equal(t, http.StatusForbidden, status, "bob isn't a member")

		// a scan of the code is counted under its ref
		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := noFollow.Get(srv.URL + "/go/" + su["key"].(string) + "?qr=spring-flyer")
		require.NoError(t, err)
		_ = resp.Body.Close()
		status, sum := do(t, http.MethodGet, "/stats/summary?platform=1", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"spring-flyer": float64(1)}, sum["dims"].(map[string]any)["qr"])

		status, _ = do(t, http.MethodDelete, base+"/qrcodes/spring-flyer", alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodDelete, base+"/qrcodes/spring-flyer", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}

// TestRedirectHourlyLimitUsesUTC guards against the day/hour timezone bug: the redirect's
// limit check must select the same hour/day counter column that stats.Process increments
// (UTC). We force a non-UTC local zone so that a handler using local time would read a
// different (empty) column and fail to enforce the hourly limit.
func TestRedirectHourlyLimitUsesUTC(t *testing.T) {
	orig := time.Local
	time.Local = time.FixedZone("TEST+05", 5*3600) // diverges from UTC on hour/day
	defer func() { time.Local = orig }()

	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		status, su := do(t, http.MethodPost, "/shorturls", "", "", map[string]any{"target": "http://example.com", "hourlyLimit": 1})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		get := func() int {
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
			require.NoError(t, err)
			noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			return resp.StatusCode
		}

		assert.Equal(t, http.StatusFound, get())           // 1st hit is within the hourly limit
		assert.Equal(t, http.StatusTooManyRequests, get()) // 2nd hit exceeds it — same column, UTC
	})
}

// doUpload posts a multipart "file" to path and returns status + decoded JSON body.
func doUpload(t *testing.T, path, token, orgID, filename string, data []byte) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("file", filename)
	require.NoError(t, err)
	_, err = fw.Write(data)
	require.NoError(t, err)
	require.NoError(t, w.Close())

	req, err := http.NewRequest(http.MethodPost, srv.URL+path, &buf)
	require.NoError(t, err)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if orgID != "" {
		req.Header.Set("X-Org-Id", orgID)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	if len(raw) > 0 && raw[0] == '{' {
		_ = json.Unmarshal(raw, &decoded)
	}
	return resp.StatusCode, decoded
}

func TestImageUpload(t *testing.T) {
	// use a filesystem store in a temp dir so the upload writes somewhere real
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	png := noisePNG(t, 16, 16) // a real image: uploads are decoded (and shrunk when large)
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		alice := login(t, "alice@img.test")
		org := createOrg(t, alice, "ImgCorp")

		// a member of the active org can upload; the path is org-scoped
		status, body := doUpload(t, "/images", alice, org, "logo.png", png)
		require.Equal(t, http.StatusCreated, status)
		path, _ := body["path"].(string)
		assert.True(t, strings.HasPrefix(path, "/landingpages/images/"+org+"/"), "path was %q", path)
		assert.True(t, strings.HasSuffix(path, ".png"))

		// a non-member of that org is rejected
		bob := login(t, "bob@img.test")
		bobOrg := createOrg(t, bob, "BobCorp")
		status, _ = doUpload(t, "/images", bob, org, "logo.png", png)
		assert.Equal(t, http.StatusForbidden, status)

		// an unsupported type fails validation (400)
		status, _ = doUpload(t, "/images", bob, bobOrg, "notes.txt", []byte("hello"))
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

func TestPageTemplatesAndPreview(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		alice := login(t, "alice@pg.test")
		org := createOrg(t, alice, "PageCorp")

		// the editor schema: templates with their fields
		status, tpls := doListOrg(t, http.MethodGet, "/page-templates", alice, org)
		require.Equal(t, http.StatusOK, status)
		names := make([]string, 0, len(tpls))
		for _, tpl := range tpls {
			names = append(names, tpl["name"].(string))
		}
		assert.Contains(t, names, "landing")
		assert.Contains(t, names, "visit-card")

		// live preview: bakes HTML from posted config, no save
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/page-preview", strings.NewReader(`{"template":"landing","configuration":{"headline":"Preview me"}}`))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+alice)
		req.Header.Set("X-Org-Id", org)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, resp.Header.Get("Content-Type"), "html")
		body, _ := io.ReadAll(resp.Body)
		assert.Contains(t, string(body), "Preview me")

		// unknown template -> 400
		status, _ = do(t, http.MethodPost, "/page-preview", alice, org, map[string]any{"template": "nope"})
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

// doList variant that passes an org header (page-templates is org-gated).
func doListOrg(t *testing.T, method, path, token, orgID string) (int, []map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Org-Id", orgID)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var arr []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&arr)
	return resp.StatusCode, arr
}

func TestMemberManagement(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@mem.test")
		org := createOrg(t, alice, "MemCorp")

		_, inv := do(t, http.MethodPost, "/invitations", alice, org, map[string]string{"email": "bob@mem.test", "role": "member"})
		token := inv["token"].(string)
		bob := login(t, "bob@mem.test")
		status, _ := do(t, http.MethodPost, "/invitations/accept", bob, "", map[string]string{"token": token})
		require.Equal(t, http.StatusOK, status)

		status, roster := doList(t, http.MethodGet, "/organizations/"+org+"/members", alice)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, roster, 2)

		var bobID string
		for _, m := range roster {
			if m["role"] == "member" {
				bobID = m["customerId"].(string)
			}
		}
		require.NotEmpty(t, bobID)

		// promote bob to admin, then remove him (two admins -> last-admin guard passes)
		status, _ = do(t, http.MethodPatch, "/organizations/"+org+"/members/"+bobID, alice, "", map[string]string{"role": "admin"})
		assert.Equal(t, http.StatusOK, status)

		status, _ = do(t, http.MethodDelete, "/organizations/"+org+"/members/"+bobID, alice, "", nil)
		assert.Equal(t, http.StatusNoContent, status)
	})
}

// redirectLocation issues the public redirect for a key and returns its Location header.
func redirectLocation(t *testing.T, key string) string {
	t.Helper()
	return redirectLocationUA(t, key, "")
}

// redirectLocationUA is redirectLocation with a specific User-Agent (for router conditions).
func redirectLocationUA(t *testing.T, key, ua string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
	require.NoError(t, err)
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	return resp.Header.Get("Location")
}

// pageButtonsUA fetches a page's resolved buttons for a given User-Agent.
func pageButtonsUA(t *testing.T, pageID, ua string) []map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/landingpages/"+pageID+"/buttons", nil)
	require.NoError(t, err)
	req.Header.Set("User-Agent", ua)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Buttons []map[string]any `json:"buttons"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	return body.Buttons
}

func TestPageButtonsConditional(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "router", "router_branch", "landingpage", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@cond.test")
		org := createOrg(t, alice, "CondCorp")
		setPlan(t, org, 1) // conditions are paid

		mk := func(target string) string {
			s, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": target})
			require.Equal(t, http.StatusCreated, s)
			return su["key"].(string)
		}
		iosK, webK := mk("https://ios.example"), mk("https://web.example")

		status, r := do(t, http.MethodPost, "/routers", alice, org, map[string]any{
			"name": "Hub", "mode": "pick",
			"branches": []map[string]any{
				{"label": "iPhone", "targetKey": iosK, "conditionCel": `os == "ios"`},
				{"label": "Website", "targetKey": webK}, // no condition → always shown
			},
		})
		require.Equal(t, http.StatusCreated, status)
		rid := r["id"].(string)

		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Hub", "template": "linkhub", "configuration": map[string]any{"name": "Me"}})
		require.Equal(t, http.StatusCreated, status)
		pid := page["id"].(string)
		status, _ = do(t, http.MethodPut, "/landingpages/"+pid+"/router", alice, org, map[string]any{"routerId": rid})
		require.Equal(t, http.StatusOK, status)

		// an iPhone visitor sees both buttons; a desktop visitor sees only the unconditioned one
		assert.Len(t, pageButtonsUA(t, pid, "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)"), 2)
		desktop := pageButtonsUA(t, pid, "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
		require.Len(t, desktop, 1)
		assert.Equal(t, "Website", desktop[0]["label"])
	})
}

func TestTransparentRouterRedirect(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "router", "router_branch", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@tr.test")
		org := createOrg(t, alice, "TrCorp")

		mk := func(target string) string {
			status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": target})
			require.Equal(t, http.StatusCreated, status)
			return su["key"].(string)
		}
		ios, and, web, entry := mk("https://apps.apple.com/app"), mk("https://play.google.com/app"), mk("https://example.com/web"), mk("https://example.com/entry")

		routerBody := map[string]any{
			"name": "App splitter", "mode": "auto", "defaultTargetKey": web,
			"branches": []map[string]any{
				{"label": "iOS", "targetKey": ios, "conditionCel": `os == "ios"`},
				{"label": "Android", "targetKey": and, "conditionCel": `os == "android"`},
			},
		}
		// the free plan can't use conditional/transparent routing
		status, _ := do(t, http.MethodPost, "/routers", alice, org, routerBody)
		require.Equal(t, http.StatusForbidden, status)

		// upgrade to a paid plan → allowed
		setPlan(t, org, 1)
		status, r := do(t, http.MethodPost, "/routers", alice, org, routerBody)
		require.Equal(t, http.StatusCreated, status)
		rid := r["id"].(string)

		// make the entry link a transparent station (via the attach endpoint)
		status, _ = do(t, http.MethodPut, "/shorturls/"+entry+"/router", alice, org, map[string]any{"routerId": rid})
		require.Equal(t, http.StatusOK, status)

		// the same link now redirects differently per device
		assert.Equal(t, "https://apps.apple.com/app", redirectLocationUA(t, entry, "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)"))
		assert.Equal(t, "https://play.google.com/app", redirectLocationUA(t, entry, "Mozilla/5.0 (Linux; Android 14; Pixel) AppleWebKit/537.36"))
		assert.Equal(t, "https://example.com/web", redirectLocationUA(t, entry, "Mozilla/5.0 (Windows NT 10.0; Win64; x64)"))

		// detach -> back to its own target
		status, _ = do(t, http.MethodPut, "/shorturls/"+entry+"/router", alice, org, map[string]any{"routerId": nil})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "https://example.com/entry", redirectLocationUA(t, entry, "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)"))
	})
}

func TestShortURLLandingPage(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	tables := []string{"customer", "organization", "membership", "platform_role", "landingpage", "shorturl", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@lp.test")
		org := createOrg(t, alice, "LPCorp")

		// create a landing page in alice's org
		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Promo", "template": "landing", "configuration": map[string]any{"headline": "Hi"}})
		require.Equal(t, http.StatusCreated, status)
		pageID := page["id"].(string)

		// attach it to a new short URL; the response echoes landingPageId
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://fallback.example", "landingPageId": pageID})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, pageID, su["landingPageId"])
		key := su["key"].(string)

		// the public redirect resolves to the page's baked path (with the entry key so the page can
		// resolve its CTA), not the fallback target
		assert.Equal(t, "/landingpages/pages/"+pageID+".html?s="+key, redirectLocation(t, key))

		// a page link needs no target: the destination is our own page, so nothing is screened
		// and the target is derived. (Previously a derived relative path tripped URL screening.)
		status, su2 := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"landingPageId": pageID})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, "/landingpages/pages/"+pageID+".html?s="+su2["key"].(string), redirectLocation(t, su2["key"].(string)))

		// a page in another org cannot be attached (scoped validation -> 404)
		bob := login(t, "bob@lp.test")
		bobOrg := createOrg(t, bob, "BobCorp")
		status, bobPage := do(t, http.MethodPost, "/landingpages", bob, bobOrg, map[string]any{"name": "Bob", "template": "landing", "configuration": map[string]any{}})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://x.example", "landingPageId": bobPage["id"].(string)})
		assert.Equal(t, http.StatusNotFound, status)

		// attach/detach a page on an EXISTING plain-URL link without clobbering its target
		status, plain := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://plain.example"})
		require.Equal(t, http.StatusCreated, status)
		plainKey := plain["key"].(string)
		assert.Equal(t, "https://plain.example", redirectLocation(t, plainKey)) // starts as a URL link

		status, _ = do(t, http.MethodPut, "/shorturls/"+plainKey+"/landingpage", alice, org, map[string]any{"landingPageId": pageID})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "/landingpages/pages/"+pageID+".html?s="+plainKey, redirectLocation(t, plainKey)) // now the page

		status, _ = do(t, http.MethodPut, "/shorturls/"+plainKey+"/landingpage", alice, org, map[string]any{"landingPageId": nil})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "https://plain.example", redirectLocation(t, plainKey)) // detached -> original target

		// can't attach a page from another org
		status, _ = do(t, http.MethodPut, "/shorturls/"+plainKey+"/landingpage", alice, org, map[string]any{"landingPageId": bobPage["id"].(string)})
		assert.Equal(t, http.StatusNotFound, status)

		// an interstitial link (real target + page) resolves its onward CTA target publicly by key
		status, tgt := do(t, http.MethodGet, "/shorturls/"+key+"/target", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "https://fallback.example", tgt["target"])

		// a terminal page link (target is the page's own path) has no onward step -> empty
		status, tgt = do(t, http.MethodGet, "/shorturls/"+su2["key"].(string)+"/target", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "", tgt["target"])

		// unknown key -> 404
		status, _ = do(t, http.MethodGet, "/shorturls/nope/target", "", "", nil)
		assert.Equal(t, http.StatusNotFound, status)

		// deleting the page detaches the link (ON DELETE SET NULL) -> redirect falls back to target
		status, _ = do(t, http.MethodDelete, "/landingpages/"+pageID, alice, org, nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, "https://fallback.example", redirectLocation(t, key))
	})
}

func TestRouterAPI(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "router", "router_branch", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@rt.test")
		org := createOrg(t, alice, "RtCorp")

		mkLink := func(target string) string {
			status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": target})
			require.Equal(t, http.StatusCreated, status)
			return su["key"].(string)
		}
		k1, k2, k3 := mkLink("https://ios.example"), mkLink("https://android.example"), mkLink("https://web.example")

		// create a pick router pointing at the org's own links
		status, r := do(t, http.MethodPost, "/routers", alice, org, map[string]any{
			"name": "App splitter", "mode": "pick", "defaultTargetKey": k3,
			"branches": []map[string]any{{"label": "iPhone", "targetKey": k1}, {"label": "Android", "targetKey": k2}},
		})
		require.Equal(t, http.StatusCreated, status)
		rid := r["id"].(string)
		assert.Equal(t, "pick", r["mode"])
		require.Len(t, r["branches"].([]any), 2)
		assert.Equal(t, "iPhone", r["branches"].([]any)[0].(map[string]any)["label"])

		// get + list
		status, got := do(t, http.MethodGet, "/routers/"+rid, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "App splitter", got["name"])
		statusL, list := doListOrg(t, http.MethodGet, "/routers", alice, org)
		require.Equal(t, http.StatusOK, statusL)
		assert.Len(t, list, 1)

		// update replaces the branch set
		status, upd := do(t, http.MethodPut, "/routers/"+rid, alice, org, map[string]any{
			"name": "Renamed", "mode": "pick", "branches": []map[string]any{{"label": "Only", "targetKey": k2}},
		})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Renamed", upd["name"])
		require.Len(t, upd["branches"].([]any), 1)

		// a branch target from another org is rejected (404)
		bob := login(t, "bob@rt.test")
		bobOrg := createOrg(t, bob, "BobCorp")
		statusB, bobSU := do(t, http.MethodPost, "/shorturls", bob, bobOrg, map[string]string{"target": "https://bob.example"})
		require.Equal(t, http.StatusCreated, statusB)
		status, _ = do(t, http.MethodPost, "/routers", alice, org, map[string]any{
			"name": "X", "branches": []map[string]any{{"label": "x", "targetKey": bobSU["key"].(string)}},
		})
		assert.Equal(t, http.StatusNotFound, status)

		// an invalid CEL condition is rejected on save (400, not a silently-broken branch)
		status, _ = do(t, http.MethodPost, "/routers", alice, org, map[string]any{
			"name": "Bad", "mode": "auto",
			"branches": []map[string]any{{"label": "x", "targetKey": k1, "conditionCel": "os =="}},
		})
		assert.Equal(t, http.StatusBadRequest, status)

		// a non-owner member can't mutate the router (owner-or-admin)
		carol := login(t, "carol@rt.test")
		joinOrg(t, alice, org, "carol@rt.test", "member")
		status, _ = do(t, http.MethodPut, "/routers/"+rid, carol, org, map[string]any{"name": "Hijack", "branches": []map[string]any{}})
		assert.Equal(t, http.StatusForbidden, status)

		// owner can delete
		status, _ = do(t, http.MethodDelete, "/routers/"+rid, alice, org, nil)
		require.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodGet, "/routers/"+rid, alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}

func TestPageRouterButtons(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "router", "router_branch", "landingpage", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@hub.test")
		org := createOrg(t, alice, "HubCorp")

		mk := func(target string) string {
			status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": target})
			require.Equal(t, http.StatusCreated, status)
			return su["key"].(string)
		}
		k1, k2 := mk("https://one.example"), mk("https://two.example")

		status, r := do(t, http.MethodPost, "/routers", alice, org, map[string]any{
			"name": "Hub", "mode": "pick",
			"branches": []map[string]any{{"label": "One", "targetKey": k1}, {"label": "Two", "targetKey": k2}},
		})
		require.Equal(t, http.StatusCreated, status)
		rid := r["id"].(string)

		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "My hub", "template": "linkhub", "configuration": map[string]any{"name": "Me"}})
		require.Equal(t, http.StatusCreated, status)
		pid := page["id"].(string)

		// before attach: no buttons (public resolve by page id)
		status, b := do(t, http.MethodGet, "/landingpages/"+pid+"/buttons", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, b["buttons"])

		// attach the router → buttons resolve from its branches
		status, _ = do(t, http.MethodPut, "/landingpages/"+pid+"/router", alice, org, map[string]any{"routerId": rid})
		require.Equal(t, http.StatusOK, status)
		status, b = do(t, http.MethodGet, "/landingpages/"+pid+"/buttons", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		buttons := b["buttons"].([]any)
		require.Len(t, buttons, 2)
		assert.Equal(t, "One", buttons[0].(map[string]any)["label"])
		assert.Contains(t, buttons[0].(map[string]any)["href"], k1)

		// the page JSON exposes routerId, and a normal save must not clobber it
		status, _ = do(t, http.MethodPut, "/landingpages/"+pid, alice, org, map[string]any{"name": "Renamed", "template": "linkhub", "configuration": map[string]any{"name": "Me2"}})
		require.Equal(t, http.StatusOK, status)
		status, got := do(t, http.MethodGet, "/landingpages/"+pid, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, rid, got["routerId"])

		// detach
		status, _ = do(t, http.MethodPut, "/landingpages/"+pid+"/router", alice, org, map[string]any{"routerId": nil})
		require.Equal(t, http.StatusOK, status)
		status, b = do(t, http.MethodGet, "/landingpages/"+pid+"/buttons", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, b["buttons"])

		// a router from another org can't be attached
		bob := login(t, "bob@hub.test")
		bobOrg := createOrg(t, bob, "BobCorp")
		statusBr, bobR := do(t, http.MethodPost, "/routers", bob, bobOrg, map[string]any{"name": "BobR", "branches": []map[string]any{}})
		require.Equal(t, http.StatusCreated, statusBr)
		status, _ = do(t, http.MethodPut, "/landingpages/"+pid+"/router", alice, org, map[string]any{"routerId": bobR["id"].(string)})
		assert.Equal(t, http.StatusNotFound, status)
	})
}

// TestOrgCreationLimit: registration already gives a free user their one org (maxOwnedOrganizations
// = 1), so creating another is forbidden.
func TestOrgCreationLimit(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		u := login(t, "solo@lim.test") // registration created their 1 default org
		status, list := doList(t, http.MethodGet, "/organizations", u)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, list, 1) // the default org
		status, _ = do(t, http.MethodPost, "/organizations", u, "", map[string]string{"name": "Second"})
		require.Equal(t, http.StatusForbidden, status) // free plan: maxOwnedOrganizations = 1
	})
}

// TestSeatLimit: on the free plan (maxSeats 2), members + pending invites can't exceed the cap.
func TestSeatLimit(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context"}, func() {
		alice := login(t, "a@seat.test")
		org := createOrg(t, alice, "SeatCorp") // alice occupies 1 of 2 seats
		status, _ := do(t, http.MethodPost, "/invitations", alice, org, map[string]string{"email": "b@seat.test", "role": "member"})
		require.Equal(t, http.StatusCreated, status) // used = 1 member + 1 pending = 2
		status, _ = do(t, http.MethodPost, "/invitations", alice, org, map[string]string{"email": "c@seat.test", "role": "member"})
		require.Equal(t, http.StatusForbidden, status) // would be 3 > 2
	})
}

// TestClaimGuestLinks: a guest-created ownerless link can be claimed once into an org, and then
// can't be re-claimed or stolen by another account.
func TestClaimGuestLinks(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context", "shorturl", "click_event"}, func() {
		// a guest (no auth) creates an ownerless short link
		status, link := do(t, http.MethodPost, "/shorturls", "", "", map[string]string{"target": "http://example.com/guest"})
		require.Equal(t, http.StatusCreated, status)
		key := link["key"].(string)

		alice := login(t, "alice@claim.test")
		org := createOrg(t, alice, "ClaimCorp")

		// alice claims it
		status, res := do(t, http.MethodPost, "/shorturls/claim", alice, org, map[string][]string{"keys": {key}})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), res["claimed"])

		// re-claiming is a no-op — it now belongs to alice, not ownerless
		status, res = do(t, http.MethodPost, "/shorturls/claim", alice, org, map[string][]string{"keys": {key}})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), res["claimed"])

		// another account cannot steal an already-owned link
		bob := login(t, "bob@claim.test")
		borg := createOrg(t, bob, "BobCorp")
		status, res = do(t, http.MethodPost, "/shorturls/claim", bob, borg, map[string][]string{"keys": {key}})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), res["claimed"])
	})
}

// TestPageOwnerOrAdmin: landing pages are creator-or-admin for edit/delete (matching short URLs) —
// a regular member cannot change another member's page.
func TestPageOwnerOrAdmin(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context", "landingpage"}, func() {
		alice := login(t, "alice@po.test")
		org := createOrg(t, alice, "POCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@po.test", "member")
		dave := joinOrg(t, alice, org, "dave@po.test", "member")

		status, page := do(t, http.MethodPost, "/landingpages", bob, org, map[string]any{"name": "BobPage", "template": "landing", "configuration": map[string]any{"headline": "Hi"}})
		require.Equal(t, http.StatusCreated, status)
		id := page["id"].(string)

		// dave (member, not the owner) can neither edit nor delete it
		status, _ = do(t, http.MethodPut, "/landingpages/"+id, dave, org, map[string]any{"name": "Hijacked", "template": "landing", "configuration": map[string]any{"headline": "X"}})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, "/landingpages/"+id, dave, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// bob (owner) can edit his own
		status, _ = do(t, http.MethodPut, "/landingpages/"+id, bob, org, map[string]any{"name": "BobPage2", "template": "landing", "configuration": map[string]any{"headline": "Hi2"}})
		assert.Equal(t, http.StatusOK, status)

		// alice (admin) can delete another member's page
		status, _ = do(t, http.MethodDelete, "/landingpages/"+id, alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
	})
}

// TestMoveToCampaign: links can be reassigned between campaigns in the org; a foreign campaign is
// rejected; a non-owner member can't move someone else's link.
func TestMoveToCampaign(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context", "campaign", "shorturl"}, func() {
		alice := login(t, "alice@mc.test")
		org := createOrg(t, alice, "MCCorp")
		openSeats(t, alice, org) // top plan: unlimited campaigns (free allows only 1)
		status, c1 := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "C1"})
		require.Equal(t, http.StatusCreated, status)
		status, c2 := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "C2"})
		require.Equal(t, http.StatusCreated, status)

		status, link := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "http://example.com/m"})
		require.Equal(t, http.StatusCreated, status)
		key := link["key"].(string)

		// move it to C1, then C2
		status, res := do(t, http.MethodPost, "/shorturls/campaign", alice, org, map[string]any{"keys": []string{key}, "campaignId": c1["id"]})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), res["moved"])
		status, res = do(t, http.MethodPost, "/shorturls/campaign", alice, org, map[string]any{"keys": []string{key}, "campaignId": c2["id"]})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), res["moved"])

		// a campaign from another org is rejected
		bob := login(t, "bob@mc.test")
		borg := createOrg(t, bob, "BobMC")
		status, bc := do(t, http.MethodPost, "/campaigns", bob, borg, map[string]string{"name": "BC"})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodPost, "/shorturls/campaign", alice, org, map[string]any{"keys": []string{key}, "campaignId": bc["id"]})
		assert.Equal(t, http.StatusNotFound, status) // foreign campaign not visible to alice's org
	})
}

// TestAccountBlocking: a superadmin can block a user (with a note); a blocked user is rejected
// everywhere; unblocking restores access. Non-superadmins can't change status.
func TestAccountBlocking(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		root := login(t, "root@test.io") // genesis superadmin
		bob := login(t, "bob@blk.test")
		bobID := selfID(t, bob)
		carol := login(t, "carol@blk.test") // active, not a superadmin

		// a non-superadmin cannot change status
		status, _ := do(t, http.MethodPut, "/customers/"+bobID+"/status", carol, "", map[string]string{"status": "blocked"})
		assert.Equal(t, http.StatusForbidden, status)

		// superadmin blocks bob with a note
		status, _ = do(t, http.MethodPut, "/customers/"+bobID+"/status", root, "", map[string]string{"status": "blocked", "note": "phishing"})
		require.Equal(t, http.StatusOK, status)

		// bob is now rejected everywhere
		status, body := do(t, http.MethodGet, "/me", bob, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		assert.Equal(t, "phishing", body["note"])

		// superadmin reactivates bob
		status, _ = do(t, http.MethodPut, "/customers/"+bobID+"/status", root, "", map[string]string{"status": "active", "note": ""})
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodGet, "/me", bob, "", nil)
		assert.Equal(t, http.StatusOK, status)
	})
}
