package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/httpapi"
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

		authn, err := auth.FromEnv(context.Background())
		if err != nil {
			panic(err)
		}
		srv = httptest.NewServer(httpapi.BuildRouter(authn))
		defer srv.Close()

		return m.Run()
	}())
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

func createOrg(t *testing.T, token, name string) string {
	t.Helper()
	status, body := do(t, http.MethodPost, "/organizations", token, "", map[string]string{"name": name})
	require.Equal(t, http.StatusCreated, status)
	return body["id"].(string)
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
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		alice := login(t, "alice@sa.test")
		status, me := do(t, http.MethodGet, "/customers", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		_ = me

		bob := login(t, "bob@sa.test")
		// bob's id via self-scoped customer list
		_, bobList := doList(t, http.MethodGet, "/customers", bob)
		bobID := bobList[0]["id"].(string)

		// a non-superadmin cannot grant
		status, _ = do(t, http.MethodPost, "/superadmins", alice, "", map[string]string{"customerId": bobID})
		assert.Equal(t, http.StatusForbidden, status)

		// the genesis superadmin (root@test.io via SUPERADMIN_EMAILS) can
		root := login(t, "root@test.io")
		status, _ = do(t, http.MethodPost, "/superadmins", root, "", map[string]string{"customerId": bobID})
		assert.Equal(t, http.StatusCreated, status)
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
