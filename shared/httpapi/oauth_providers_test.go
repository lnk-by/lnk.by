package httpapi_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/httpapi"
	testdb "github.com/lnk.by/shared/test/db"
)

// fakeGitHubApple answers GitHub's token, /user and /user/emails endpoints and Apple's token endpoint
// (whose id_token carries the identity). It records the client secret Apple's exchange presented.
type fakeGitHubApple struct {
	mu          sync.Mutex
	appleSecret string
	appleIDTok  string
}

func (f *fakeGitHubApple) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/login/oauth/access_token": // GitHub
		_ = r.ParseForm()
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": r.Form.Get("code")})
	case "/user":
		// a private email: GitHub leaves it out of /user
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "gh-" + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "name": "Octo"})
	case "/user/emails":
		if r.Header.Get("Authorization") == "Bearer noprimary" {
			_ = json.NewEncoder(w).Encode([]map[string]any{{"email": "side@gh.test", "primary": false, "verified": true}})
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"email": "side@gh.test", "primary": false, "verified": true},
			{"email": "octo@gh.test", "primary": true, "verified": true},
		})
	case "/auth/token": // Apple
		_ = r.ParseForm()
		f.mu.Lock()
		f.appleSecret = r.Form.Get("client_secret")
		idTok := f.appleIDTok
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": idTok})
	default:
		http.NotFound(w, r)
	}
}

// oauthStart begins a provider's flow and returns the signed state from the consent redirect.
func oauthStart(t *testing.T, base, provider string) string {
	t.Helper()
	state := auditGetLocation(t, base+"/auth/oauth/"+provider+"/start").Query().Get("state")
	require.NotEmpty(t, state)
	return state
}

// GitHub: a private email is read from /user/emails (the primary one); without a primary email the
// identity is incomplete and sign-in fails.
func TestOAuthGitHubPrivateEmail(t *testing.T) {
	testdb.WithTables(t, auditLocalTables, func() {
		fake := &fakeGitHubApple{}
		prov := httptest.NewServer(fake)
		defer prov.Close()
		target, _ := url.Parse(prov.URL)
		defer httpapi.SetOAuthTransportForTest(auditRewrite{target: target})()
		t.Setenv("OAUTH_GITHUB_CLIENT_ID", "gh-client")
		t.Setenv("OAUTH_GITHUB_CLIENT_SECRET", "gh-secret")
		base := auditLocalServer(t)

		state := oauthStart(t, base, "github")
		loc := auditGetLocation(t, base+"/auth/oauth/github/callback?"+url.Values{"code": {"octo"}, "state": {state}}.Encode())
		assert.Equal(t, "/auth/callback", loc.Path, loc.String())
		assert.NotEmpty(t, loc.Query().Get("token"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM customer WHERE email = 'octo@gh.test'"), "the primary email, not the other one")

		loc = auditGetLocation(t, base+"/auth/oauth/github/callback?"+url.Values{"code": {"noprimary"}, "state": {state}}.Encode())
		assert.Equal(t, "/login", loc.Path)
		assert.Equal(t, "userinfo", loc.Query().Get("authError"))
	})
}

// Apple: enabled only with the full key configuration; the exchange presents an ES256 client secret
// signed with the configured .p8 key; the identity comes from the id_token; the callback is a form POST.
func TestOAuthApple(t *testing.T) {
	testdb.WithTables(t, auditLocalTables, func() {
		fake := &fakeGitHubApple{}
		prov := httptest.NewServer(fake)
		defer prov.Close()
		target, _ := url.Parse(prov.URL)
		defer httpapi.SetOAuthTransportForTest(auditRewrite{target: target})()

		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		der, err := x509.MarshalPKCS8PrivateKey(key)
		require.NoError(t, err)
		t.Setenv("OAUTH_APPLE_CLIENT_ID", "by.lnk.web")
		t.Setenv("OAUTH_APPLE_TEAM_ID", "TEAM123")
		t.Setenv("OAUTH_APPLE_KEY_ID", "KEY456")
		t.Setenv("OAUTH_APPLE_PRIVATE_KEY", "")
		base := auditLocalServer(t)

		// incomplete configuration: the provider is off
		resp, err := auditNoRedirect.Get(base + "/auth/oauth/apple/start")
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusNotFound, resp.StatusCode)

		t.Setenv("OAUTH_APPLE_PRIVATE_KEY", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
		consent := auditGetLocation(t, base+"/auth/oauth/apple/start")
		assert.Equal(t, "form_post", consent.Query().Get("response_mode"))
		state := consent.Query().Get("state")
		require.NotEmpty(t, state)

		callback := func(idToken string) *url.URL {
			t.Helper()
			fake.mu.Lock()
			fake.appleIDTok = idToken
			fake.mu.Unlock()
			resp, err := auditNoRedirect.PostForm(base+"/auth/oauth/apple/callback", url.Values{"code": {"c0de"}, "state": {state}})
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusFound, resp.StatusCode)
			loc, err := url.Parse(resp.Header.Get("Location"))
			require.NoError(t, err)
			return loc
		}
		unsigned := func(claims jwt.MapClaims) string {
			s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("whatever"))
			require.NoError(t, err)
			return s
		}

		// an id_token without an email, and garbage, are refused
		loc := callback(unsigned(jwt.MapClaims{"sub": "apple-1"}))
		assert.Equal(t, "userinfo", loc.Query().Get("authError"))
		loc = callback("not-a-jwt")
		assert.Equal(t, "userinfo", loc.Query().Get("authError"))

		loc = callback(unsigned(jwt.MapClaims{"sub": "apple-1", "email": "ann@apple.test", "email_verified": true}))
		assert.Equal(t, "/auth/callback", loc.Path, loc.String())
		assert.NotEmpty(t, loc.Query().Get("token"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM customer WHERE email = 'ann@apple.test'"))

		// the client secret is an ES256 JWT for Apple, signed with the configured key
		fake.mu.Lock()
		secret := fake.appleSecret
		fake.mu.Unlock()
		tok, err := jwt.Parse(secret, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithValidMethods([]string{"ES256"}))
		require.NoError(t, err)
		claims := tok.Claims.(jwt.MapClaims)
		assert.Equal(t, "TEAM123", claims["iss"])
		assert.Equal(t, "by.lnk.web", claims["sub"])
		assert.Equal(t, "https://appleid.apple.com", claims["aud"])
		assert.Equal(t, "KEY456", tok.Header["kid"])

		// a key that isn't valid PEM fails the exchange
		t.Setenv("OAUTH_APPLE_PRIVATE_KEY", "not a pem")
		loc = callback(unsigned(jwt.MapClaims{"sub": "apple-1", "email": "ann@apple.test"}))
		assert.Equal(t, "exchange", loc.Query().Get("authError"))
	})
}
