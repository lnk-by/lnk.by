package httpapi_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/service/audit"
	testdb "github.com/lnk.by/shared/test/db"
)

var auditTables = []string{"customer", "organization", "membership", "platform_role", "campaign", "shorturl", "api_token",
	"sealed_context", "audit_log", "landingpage"}

// doReq sends a request with extra headers and returns status, headers and the raw body.
func doReq(t *testing.T, method, path, token, orgID string, body any, headers map[string]string) (int, http.Header, []byte) {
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
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, raw
}

// auditEntries reads the platform log as the superadmin.
func auditEntries(t *testing.T, query string) []map[string]any {
	t.Helper()
	status, _, raw := doReq(t, http.MethodGet, "/audit?limit=500&"+query, login(t, "root@test.io"), "", nil, nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var page struct {
		Entries []map[string]any `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(raw, &page))
	return page.Entries
}

func byRequest(t *testing.T, rid string) []map[string]any {
	return auditEntries(t, "requestId="+url.QueryEscape(rid))
}

// The automatic layer records signed-in mutating requests (route template, never the body), skips public
// traffic, and a request with an explicit entry gets exactly one entry.
func TestAuditMiddleware(t *testing.T) {
	testdb.WithTables(t, auditTables, func() {
		alice := login(t, "alice@audit.test")
		org := createOrg(t, alice, "Acme")

		// a failing mutation: automatic entry with the route template and status, and no body content
		missing := uuid.Must(uuid.NewV4()).String()
		status, hdr, _ := doReq(t, http.MethodPut, "/campaigns/"+missing, alice, org,
			map[string]string{"name": "MARKER-BODY-1234"}, map[string]string{"X-Request-Id": "rid-fail-1"})
		require.Equal(t, http.StatusNotFound, status)
		assert.Equal(t, "rid-fail-1", hdr.Get("X-Request-Id"))
		es := byRequest(t, "rid-fail-1")
		require.Len(t, es, 1)
		assert.Equal(t, "api.put", es[0]["action"])
		assert.Equal(t, "PUT /campaigns/:id", es[0]["route"])
		assert.Equal(t, missing, es[0]["objectId"])
		assert.Equal(t, "failure", es[0]["result"])
		assert.EqualValues(t, 404, es[0]["httpStatus"])
		assert.Equal(t, org, es[0]["orgId"])
		assert.Equal(t, "alice@audit.test", es[0]["actorEmail"])
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE audit_log::text LIKE '%MARKER-BODY%'"))

		// a mutation with an explicit entry: just that one
		status, _, raw := doReq(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Launch"}, map[string]string{"X-Request-Id": "rid-create-1"})
		require.Equal(t, http.StatusCreated, status, string(raw))
		es = byRequest(t, "rid-create-1")
		require.Len(t, es, 1)
		assert.Equal(t, "campaign.created", es[0]["action"])
		assert.Equal(t, "Launch", es[0]["objectLabel"])

		// public traffic is not recorded: anonymous quick-shorten, the redirect
		before := testdb.ScanInt(t, "SELECT count(*) FROM audit_log")
		status, su := do(t, http.MethodPost, "/shorturls", "", "", map[string]string{"target": "https://example.com/anon"})
		require.Equal(t, http.StatusCreated, status)
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+su["key"].(string), nil)
		require.NoError(t, err)
		resp, err := http.DefaultTransport.RoundTrip(req) // don't follow the redirect
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusFound, resp.StatusCode)
		assert.Equal(t, before, testdb.ScanInt(t, "SELECT count(*) FROM audit_log"))

		// a malformed request id is replaced
		_, hdr, _ = doReq(t, http.MethodGet, "/me", alice, "", nil, map[string]string{"X-Request-Id": "bad id with spaces"})
		assert.Regexp(t, `^[0-9a-f]{24}$`, hdr.Get("X-Request-Id"))
	})
}

// Explicit entries carry the readable before/after.
func TestAuditExplicitEntries(t *testing.T) {
	testdb.WithTables(t, auditTables, func() {
		alice := login(t, "alice@audit.test")
		org := createOrg(t, alice, "Acme")
		openSeats(t, alice, org)

		status, camp := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Spring"})
		require.Equal(t, http.StatusCreated, status)
		id := camp["id"].(string)
		status, _, _ = doReq(t, http.MethodPut, "/campaigns/"+id, alice, org, map[string]any{"name": "Summer", "status": "active"}, map[string]string{"X-Request-Id": "rid-upd"})
		require.Equal(t, http.StatusOK, status)
		es := byRequest(t, "rid-upd")
		require.Len(t, es, 1)
		e := es[0]
		assert.Equal(t, "campaign.updated", e["action"])
		assert.Equal(t, id, e["objectId"])
		assert.Equal(t, org, e["orgId"])
		assert.Equal(t, "Acme", e["orgName"])
		ch := e["changes"].(map[string]any)
		assert.Equal(t, map[string]any{"before": "Spring", "after": "Summer"}, ch["name"])

		status, _, _ = doReq(t, http.MethodDelete, "/campaigns/"+id, alice, org, nil, map[string]string{"X-Request-Id": "rid-del"})
		require.Equal(t, http.StatusNoContent, status)
		es = byRequest(t, "rid-del")
		require.Len(t, es, 1)
		assert.Equal(t, "campaign.deleted", es[0]["action"])
		assert.Equal(t, "Summer", fieldOf(es[0], "name", "before"))

		// membership: invite (the token is never recorded), accept, role change, removal
		status, _, raw := doReq(t, http.MethodPost, "/invitations", alice, org, map[string]string{"email": "bob@audit.test", "role": "member"}, map[string]string{"X-Request-Id": "rid-inv"})
		require.Equal(t, http.StatusCreated, status)
		var inv map[string]string
		require.NoError(t, json.Unmarshal(raw, &inv))
		es = byRequest(t, "rid-inv")
		require.Len(t, es, 1)
		assert.Equal(t, "member.invited", es[0]["action"])
		assert.Equal(t, "bob@audit.test", es[0]["objectLabel"])
		assert.True(t, strings.HasPrefix(es[0]["objectId"].(string), "inv:"))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE audit_log::text LIKE '%' || $1 || '%'", inv["token"]))

		bob := login(t, "bob@audit.test")
		status, _, _ = doReq(t, http.MethodPost, "/invitations/accept", bob, "", map[string]string{"token": inv["token"]}, map[string]string{"X-Request-Id": "rid-acc"})
		require.Equal(t, http.StatusOK, status)
		es = byRequest(t, "rid-acc")
		require.Len(t, es, 1)
		assert.Equal(t, "member.added", es[0]["action"])
		assert.Equal(t, org, es[0]["orgId"])
		assert.Equal(t, "bob@audit.test", es[0]["actorEmail"])
		bobID := selfID(t, bob)

		status, _, _ = doReq(t, http.MethodPatch, "/organizations/"+org+"/members/"+bobID, alice, org, map[string]string{"role": "admin"}, map[string]string{"X-Request-Id": "rid-role"})
		require.Equal(t, http.StatusOK, status)
		es = byRequest(t, "rid-role")
		require.Len(t, es, 1)
		assert.Equal(t, "member.role_changed", es[0]["action"])
		assert.Equal(t, map[string]any{"before": "member", "after": "admin"}, es[0]["changes"].(map[string]any)["role"])

		status, _, _ = doReq(t, http.MethodDelete, "/organizations/"+org+"/members/"+bobID, alice, org, nil, map[string]string{"X-Request-Id": "rid-rm"})
		require.Equal(t, http.StatusNoContent, status)
		es = byRequest(t, "rid-rm")
		require.Len(t, es, 1)
		assert.Equal(t, "member.removed", es[0]["action"])
		assert.Equal(t, bobID, es[0]["objectId"])

		// the superadmin's plan override
		status, _, _ = doReq(t, http.MethodPut, "/organizations/"+org+"/plan", login(t, "root@test.io"), "", map[string]int{"plan": 2}, map[string]string{"X-Request-Id": "rid-plan"})
		require.Equal(t, http.StatusOK, status)
		es = byRequest(t, "rid-plan")
		require.Len(t, es, 1)
		assert.Equal(t, "plan.changed", es[0]["action"])
		assert.Equal(t, map[string]any{"before": float64(3), "after": float64(2)}, es[0]["changes"].(map[string]any)["plan"])
		assert.Equal(t, "support", es[0]["actorKind"], "a superadmin acting in an org they don't belong to")

		// deleting the organization: org.deleted, platform-level, in the same transaction
		status, _, _ = doReq(t, http.MethodDelete, "/organizations/"+org, alice, "", nil, map[string]string{"X-Request-Id": "rid-orgdel"})
		require.Equal(t, http.StatusOK, status)
		es = byRequest(t, "rid-orgdel")
		require.Len(t, es, 1)
		assert.Equal(t, "org.deleted", es[0]["action"])
		assert.Nil(t, es[0]["orgId"])
		assert.Equal(t, org, es[0]["objectId"])
		assert.Equal(t, "Acme", es[0]["objectLabel"])
		// the org's own entries are kept (for the grace period), still under its id and name
		assert.Positive(t, len(auditEntries(t, "org="+org)))
	})
}

func fieldOf(e map[string]any, field, side string) any {
	ch, _ := e["changes"].(map[string]any)
	f, _ := ch[field].(map[string]any)
	return f[side]
}

// Sign-in events: success and failure (dev login here; local password login is covered below).
func TestAuditSignIn(t *testing.T) {
	testdb.WithTables(t, auditTables, func() {
		login(t, "carol@audit.test")
		es := auditEntries(t, "action=auth.login&actor=carol@audit.test")
		require.NotEmpty(t, es)
		assert.Equal(t, "auth.login", es[0]["action"])
		assert.Equal(t, "user", es[0]["actorKind"])
		assert.Equal(t, "dev", fieldOf(es[0], "method", "after"))
		assert.NotEmpty(t, es[0]["clientIp"])

		// a blocked account's dev login fails: recorded against the account
		root := login(t, "root@test.io")
		id := selfID(t, login(t, "carol@audit.test"))
		status, _ := do(t, http.MethodPut, "/customers/"+id+"/status", root, "", map[string]string{"status": "blocked"})
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/dev/login", "", "", map[string]string{"email": "carol@audit.test"})
		require.NotEqual(t, http.StatusOK, status)
		es = auditEntries(t, "action=auth.login.failed")
		require.NotEmpty(t, es)
		assert.Equal(t, "carol@audit.test", es[0]["objectLabel"])
		assert.Equal(t, "anonymous", es[0]["actorKind"])
		assert.Equal(t, "failure", es[0]["result"])
		es = auditEntries(t, "action=user.status_changed")
		require.Len(t, es, 1)
		assert.Equal(t, map[string]any{"before": "active", "after": "blocked"}, es[0]["changes"].(map[string]any)["status"])
	})
}

// Org scoping, the plan window, support masking, sorting, paging and CSV.
func TestAuditViews(t *testing.T) {
	testdb.WithTables(t, auditTables, func() {
		alice := login(t, "alice@audit.test")
		org := createOrg(t, alice, "Acme")
		bob := login(t, "bob@audit.test")
		other := createOrg(t, bob, "Other")
		root := login(t, "root@test.io")

		// Free plan: no audit view
		status, _, _ := doReq(t, http.MethodGet, "/organizations/"+other+"/audit", bob, "", nil, nil)
		assert.Equal(t, http.StatusForbidden, status)
		setPlan(t, org, 1) // Starter: 30 days

		for _, n := range []string{"A", "B", "C"} {
			status, _ := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": n})
			require.Equal(t, http.StatusCreated, status)
		}
		// the superadmin acts in Acme without being a member: "support"
		status, camp := do(t, http.MethodPost, "/campaigns", root, org, map[string]string{"name": "Support"})
		require.Equal(t, http.StatusCreated, status)
		require.NotEmpty(t, camp)
		// an old entry, beyond a 30-day window
		orgID := uuid.FromStringOrNil(org)
		audit.Log(context.Background(), audit.Entry{Action: "campaign.created", OrgID: &orgID, ObjectLabel: "Ancient",
			OccurredAt: time.Now().Add(-40 * 24 * time.Hour), Actor: &audit.Actor{Kind: audit.ActorSystem, System: "test"}})

		// a plain member, another org's admin, and a non-superadmin on the platform log: no access
		dave := joinOrg(t, alice, org, "dave@audit.test", "member")
		status, _, _ = doReq(t, http.MethodGet, "/organizations/"+org+"/audit", dave, "", nil, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _, _ = doReq(t, http.MethodGet, "/organizations/"+org+"/audit", bob, "", nil, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _, _ = doReq(t, http.MethodGet, "/audit", alice, "", nil, nil)
		assert.Equal(t, http.StatusForbidden, status)

		status, _, raw := doReq(t, http.MethodGet, "/organizations/"+org+"/audit?action=campaign.&sort=objectLabel&order=asc", alice, "", nil, nil)
		require.Equal(t, http.StatusOK, status, string(raw))
		var page struct {
			Entries    []map[string]any `json:"entries"`
			WindowDays int              `json:"windowDays"`
		}
		require.NoError(t, json.Unmarshal(raw, &page))
		assert.Equal(t, 30, page.WindowDays)
		var labels []string
		for _, e := range page.Entries {
			labels = append(labels, e["objectLabel"].(string))
			assert.Equal(t, org, e["orgId"])
			if e["actorKind"] == "support" {
				assert.Nil(t, e["actorEmail"], "support staff are anonymous to the org")
				assert.Nil(t, e["clientIp"])
			}
		}
		assert.Equal(t, []string{"A", "B", "C", "Support"}, labels, "sorted by object label; the 40-day-old entry is outside the window")

		// support's identity can't be searched for in the org's view either
		status, _, raw = doReq(t, http.MethodGet, "/organizations/"+org+"/audit?actor=root@", alice, "", nil, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, string(raw), `"entries":[]`)

		// the superadmin sees everything, including the old entry and support's identity
		es := auditEntries(t, "org="+org+"&action=campaign.")
		assert.Len(t, es, 5)
		for _, e := range es {
			if e["actorKind"] == "support" {
				assert.Equal(t, "root@test.io", e["actorEmail"])
			}
		}
		assert.Empty(t, auditEntries(t, "org="+other+"&action=campaign."))

		// keyset paging
		status, _, raw = doReq(t, http.MethodGet, "/organizations/"+org+"/audit?action=campaign.&limit=2", alice, "", nil, nil)
		require.Equal(t, http.StatusOK, status)
		var p1 struct {
			Entries    []map[string]any `json:"entries"`
			NextCursor string           `json:"nextCursor"`
		}
		require.NoError(t, json.Unmarshal(raw, &p1))
		require.Len(t, p1.Entries, 2)
		require.NotEmpty(t, p1.NextCursor)
		status, _, raw = doReq(t, http.MethodGet, "/organizations/"+org+"/audit?action=campaign.&limit=2&cursor="+p1.NextCursor, alice, "", nil, nil)
		require.Equal(t, http.StatusOK, status)
		var p2 struct {
			Entries []map[string]any `json:"entries"`
		}
		require.NoError(t, json.Unmarshal(raw, &p2))
		require.Len(t, p2.Entries, 2)
		assert.NotEqual(t, p1.Entries[1]["id"], p2.Entries[0]["id"])

		// CSV export (support masked), itself recorded
		status, hdr, raw := doReq(t, http.MethodGet, "/organizations/"+org+"/audit?action=campaign.&format=csv", alice, "", nil, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, hdr.Get("Content-Type"), "text/csv")
		recs, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
		require.NoError(t, err)
		assert.Len(t, recs, 5)
		assert.NotContains(t, string(raw), "root@test.io")
		assert.Len(t, auditEntries(t, "action=audit.exported"), 1)

		status, _, _ = doReq(t, http.MethodGet, "/audit?ip=not-an-ip", root, "", nil, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _, _ = doReq(t, http.MethodGet, "/audit?sort=nope", root, "", nil, nil)
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

// An API token's actions are attributed to the token (by name), as its member.
func TestAuditAPITokenActor(t *testing.T) {
	testdb.WithTables(t, auditTables, func() {
		alice := login(t, "alice@audit.test")
		org := createOrg(t, alice, "Acme")
		setPlan(t, org, 1)
		status, created := do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "CI bot"})
		require.Equal(t, http.StatusCreated, status)
		tok := created["token"].(string)
		es := auditEntries(t, "action=api_token.created")
		require.Len(t, es, 1)
		assert.Equal(t, "CI bot", es[0]["objectLabel"])
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE audit_log::text LIKE '%' || $1 || '%'", tok))

		status, _ = do(t, http.MethodPost, "/shorturls", tok, "", map[string]string{"target": "https://example.com/tok"})
		require.Equal(t, http.StatusCreated, status)
		es = auditEntries(t, "action=link.created")
		require.Len(t, es, 1)
		assert.Equal(t, "api_token", es[0]["actorKind"])
		assert.Equal(t, "CI bot", es[0]["tokenName"])
		assert.Equal(t, "alice@audit.test", es[0]["actorEmail"])
		assert.Equal(t, org, es[0]["orgId"])
	})
}

// Local (password) sign-in: signup, a failed login for an existing and for an unknown email, a login, logout.
func TestAuditLocalSignIn(t *testing.T) {
	testdb.WithTables(t, auditTables, func() {
		t.Setenv("AUTH_MODE", "local")
		t.Setenv("SESSION_SECRET", "audit-test-session-secret-0123456789")
		t.Setenv("REQUIRE_EMAIL_VERIFICATION", "false")
		authn, err := auth.FromEnv(context.Background())
		require.NoError(t, err)
		local := httptest.NewServer(httpapi.BuildRouter(authn))
		defer local.Close()
		post := func(path, token string, body any) int {
			b, _ := json.Marshal(body)
			req, _ := http.NewRequest(http.MethodPost, local.URL+path, bytes.NewReader(b))
			req.Header.Set("Content-Type", "application/json")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			return resp.StatusCode
		}
		const pw = "correct horse battery staple 42"
		require.Equal(t, http.StatusOK, post("/auth/signup", "", map[string]string{"email": "erin@audit.test", "name": "Erin", "password": pw}))
		assert.Equal(t, http.StatusForbidden, post("/auth/login", "", map[string]string{"email": "erin@audit.test", "password": "wrong password!!"}))
		assert.Equal(t, http.StatusForbidden, post("/auth/login", "", map[string]string{"email": "nobody@audit.test", "password": "wrong password!!"}))

		b, _ := json.Marshal(map[string]string{"email": "erin@audit.test", "password": pw})
		resp, err := http.Post(local.URL+"/auth/login", "application/json", bytes.NewReader(b))
		require.NoError(t, err)
		var sess map[string]string
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&sess))
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, http.StatusNoContent, post("/auth/logout", sess["accessToken"], nil))
		// BuildRouter swapped the package's authenticator; put the dev one back for the shared server
		httpapi.BuildRouter(auth.NewDevAuthenticator(auth.DevSecret()))

		assert.Len(t, auditEntries(t, "action=auth.signup&objectType=user&object=erin@audit.test"), 1)
		ok := auditEntries(t, "action=auth.login&result=success&actor=erin@audit.test")
		require.Len(t, ok, 1)
		assert.Equal(t, "erin@audit.test", ok[0]["actorEmail"])
		assert.Equal(t, "password", fieldOf(ok[0], "method", "after"))
		failed := auditEntries(t, "action=auth.login.failed&sort=objectLabel&order=desc")
		require.Len(t, failed, 2)
		assert.Equal(t, "erin@audit.test", failed[0]["objectLabel"], "an existing account is named")
		assert.Nil(t, failed[1]["objectLabel"], "an unknown email is not stored")
		assert.Len(t, fieldOf(failed[1], "emailSha256", "after"), 16)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE audit_log::text LIKE '%nobody@audit.test%' OR audit_log::text LIKE '%wrong password%' OR audit_log::text LIKE '%battery staple%'"))
		assert.Len(t, auditEntries(t, "action=auth.logout"), 1)
	})
}
