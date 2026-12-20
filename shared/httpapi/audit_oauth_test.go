package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/service/audit"
	testdb "github.com/lnk.by/shared/test/db"
)

// auditFakeProvider is a stand-in for an OAuth provider's token and userinfo endpoints. The code is
// returned as the access token, which selects the identity userinfo answers with; code "bad" fails the
// exchange and an unknown token fails userinfo.
type auditFakeProvider struct {
	mu         sync.Mutex
	identities map[string]map[string]any
}

func (p *auditFakeProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/token"):
		_ = r.ParseForm()
		code := r.Form.Get("code")
		if code == "bad" || r.Form.Get("code_verifier") == "" {
			http.Error(w, "invalid_grant", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": code})
	case strings.HasSuffix(r.URL.Path, "/userinfo"):
		p.mu.Lock()
		id, ok := p.identities[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		p.mu.Unlock()
		if !ok {
			http.Error(w, "nope", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(id)
	default:
		http.NotFound(w, r)
	}
}

// auditRewrite sends every request to the fake provider, whatever host it was addressed to.
type auditRewrite struct{ target *url.URL }

func (rw auditRewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host, r.Host = rw.target.Scheme, rw.target.Host, rw.target.Host
	return http.DefaultTransport.RoundTrip(r)
}

var auditNoRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func auditGetLocation(t *testing.T, u string) *url.URL {
	t.Helper()
	resp, err := auditNoRedirect.Get(u)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	return loc
}

// auditOAuthState starts the flow and returns the signed state from the consent redirect.
func auditOAuthState(t *testing.T, base, query string) string {
	t.Helper()
	loc := auditGetLocation(t, base+"/auth/oauth/google/start?"+query)
	state := loc.Query().Get("state")
	require.NotEmpty(t, state)
	return state
}

func auditOAuthFailure(t *testing.T, reason, label string) audit.Entry {
	t.Helper()
	for _, e := range auditEvents(t, "auth.login.failed") {
		if auditChange(e, "reason") == reason {
			auditAssertFailure(t, e, reason, label, http.StatusFound)
			assert.Equal(t, "oauth:google", auditChange(e, "method"))
			return e
		}
	}
	require.Failf(t, "no auth.login.failed entry", "reason %s", reason)
	return audit.Entry{}
}

// Social sign-in: every failure on the way records why; a sign-in and an identity link record success.
func TestAuditOAuthSignIn(t *testing.T) {
	testdb.WithTables(t, auditLocalTables, func() {
		fake := &auditFakeProvider{identities: map[string]map[string]any{
			"new":     {"sub": "g-new", "email": "olga@oauth.test", "email_verified": true, "name": "Olga"},
			"noemail": {"sub": "g-noemail"},
			"claim":   {"sub": "g-claim", "email": "pat@oauth.test", "email_verified": false},
			"blocked": {"sub": "g-blocked", "email": "blk@oauth.test", "email_verified": true},
			"link":    {"sub": "g-pat", "email": "pat.other@oauth.test", "email_verified": true},
		}}
		prov := httptest.NewServer(fake)
		defer prov.Close()
		target, _ := url.Parse(prov.URL)
		defer httpapi.SetOAuthTransportForTest(auditRewrite{target: target})()
		t.Setenv("OAUTH_GOOGLE_CLIENT_ID", "client-id")
		t.Setenv("OAUTH_GOOGLE_CLIENT_SECRET", "client-secret")
		base := auditLocalServer(t)
		callback := func(q url.Values) *url.URL {
			return auditGetLocation(t, base+"/auth/oauth/google/callback?"+q.Encode())
		}
		authError := func(loc *url.URL) string {
			assert.Equal(t, "/login", loc.Path)
			return loc.Query().Get("authError")
		}
		state := auditOAuthState(t, base, "next=/links")

		// the user declined at the provider
		assert.Equal(t, "denied", authError(callback(url.Values{"error": {"access_denied"}})))
		auditOAuthFailure(t, "oauth_denied", "")
		// a forged / missing state
		assert.Equal(t, "state", authError(callback(url.Values{"code": {"new"}, "state": {"forged"}})))
		auditOAuthFailure(t, "oauth_state", "")
		// the provider refuses the code
		assert.Equal(t, "exchange", authError(callback(url.Values{"code": {"bad"}, "state": {state}})))
		auditOAuthFailure(t, "oauth_exchange", "")
		// userinfo fails
		assert.Equal(t, "userinfo", authError(callback(url.Values{"code": {"unknown"}, "state": {state}})))
		auditOAuthFailure(t, "oauth_userinfo", "")
		assert.Equal(t, "userinfo", authError(callback(url.Values{"code": {"noemail"}, "state": {state}})))

		// an unverified provider email that belongs to an existing account: linking needs a sign-in first
		auditSignUp(t, "pat@oauth.test", true)
		assert.Equal(t, "link_required", authError(callback(url.Values{"code": {"claim"}, "state": {state}})))
		auditOAuthFailure(t, "oauth_link_required", "pat@oauth.test")

		// a blocked account
		auditSignUp(t, "blk@oauth.test", true)
		auditBlock(t, "blk@oauth.test")
		assert.Equal(t, "account_blocked", authError(callback(url.Values{"code": {"blocked"}, "state": {state}})))
		auditOAuthFailure(t, "account_blocked", "blk@oauth.test")
		assert.Empty(t, auditEvents(t, "auth.login"), "no success so far")

		// success: a new account, the session handed to the SPA
		loc := callback(url.Values{"code": {"new"}, "state": {state}})
		assert.Equal(t, "/auth/callback", loc.Path)
		assert.NotEmpty(t, loc.Query().Get("token"))
		assert.Equal(t, "/links", loc.Query().Get("next"))
		e := auditOneEvent(t, "auth.login")
		assert.Equal(t, audit.ResultSuccess, e.Result)
		assert.Equal(t, audit.ActorUser, e.ActorKind)
		assert.Equal(t, "olga@oauth.test", e.ActorEmail)
		assert.Equal(t, "olga@oauth.test", e.ObjectLabel)
		assert.Equal(t, "oauth:google", auditChange(e, "method"))
		assert.Equal(t, http.StatusFound, e.HTTPStatus)

		// link mode: a signed-in user attaches the provider to their account
		status, sess := auditLocalPost(t, base+"/auth/login", "", map[string]string{"email": "pat@oauth.test", "password": auditLocalPW})
		require.Equal(t, http.StatusOK, status)
		status, lt := auditLocalPost(t, base+"/auth/link-token", sess["accessToken"].(string), nil)
		require.Equal(t, http.StatusOK, status)
		linkState := auditOAuthState(t, base, "link="+url.QueryEscape(lt["linkToken"].(string)))
		loc = callback(url.Values{"code": {"link"}, "state": {linkState}})
		assert.Equal(t, "/settings", loc.Path)
		assert.Equal(t, "google", loc.Query().Get("linked"))
		e = auditOneEvent(t, "auth.identity_linked")
		assert.Equal(t, "pat@oauth.test", e.ActorEmail)
		assert.Equal(t, "google", auditChange(e, "provider"))
		// an expired/invalid link token: refused, nothing linked or recorded
		bogus := auditOAuthState(t, base, "link=not-a-token")
		assert.Equal(t, "link_expired", authError(callback(url.Values{"code": {"link"}, "state": {bogus}})))
		assert.Len(t, auditEvents(t, "auth.identity_linked"), 1)
	})
}
