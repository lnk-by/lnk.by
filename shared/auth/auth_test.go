package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func reqWithBearer(token string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func genKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return key
}

func staticKeyfunc(key *rsa.PrivateKey) jwt.Keyfunc {
	return func(*jwt.Token) (any, error) { return &key.PublicKey, nil }
}

func sign(t *testing.T, key *rsa.PrivateKey, claims jwt.MapClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
	require.NoError(t, err)
	return s
}

// ---- Principal ----

func TestPrincipal(t *testing.T) {
	assert.True(t, Anonymous.IsAnonymous())
	assert.Nil(t, Anonymous.UserID())

	id := uuid.Must(uuid.NewV4())
	p := &Principal{ID: id, Roles: []string{"admin"}}
	assert.False(t, p.IsAnonymous())
	require.NotNil(t, p.UserID())
	assert.Equal(t, id, *p.UserID())
	assert.True(t, p.HasRole("admin"))
	assert.False(t, p.HasRole("member"))
}

// ---- Anonymous ----

func TestAnonymousAuthenticator(t *testing.T) {
	p, err := AnonymousAuthenticator{}.Authenticate(reqWithBearer("anything"))
	require.NoError(t, err)
	assert.True(t, p.IsAnonymous())
}

// ---- API key ----

func TestAPIKeyAuthenticator(t *testing.T) {
	svc := &Principal{Roles: []string{"service"}}
	a := NewAPIKeyAuthenticator(map[string]*Principal{"secret-key": svc})

	// valid
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-API-Key", "secret-key")
	p, err := a.Authenticate(r)
	require.NoError(t, err)
	assert.True(t, p.HasRole("service"))

	// missing -> no credentials
	_, err = a.Authenticate(httptest.NewRequest(http.MethodGet, "/", nil))
	assert.ErrorIs(t, err, ErrNoCredentials)

	// wrong key -> invalid
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.Header.Set("X-API-Key", "nope")
	_, err = a.Authenticate(r2)
	assert.ErrorIs(t, err, ErrInvalidCredentials)
}

// ---- JWT ----

func validClaims(id uuid.UUID) jwt.MapClaims {
	return jwt.MapClaims{
		"sub":            id.String(),
		"email":          "user@example.com",
		"cognito:groups": []string{"admin"},
		"iss":            "https://issuer.example.com",
		"aud":            "client-123",
		"exp":            time.Now().Add(time.Hour).Unix(),
	}
}

func TestJWTAuthenticatorValid(t *testing.T) {
	key := genKey(t)
	a := NewJWTAuthenticator(staticKeyfunc(key), "https://issuer.example.com", "client-123")

	id := uuid.Must(uuid.NewV4())
	p, err := a.Authenticate(reqWithBearer(sign(t, key, validClaims(id))))
	require.NoError(t, err)
	assert.Equal(t, id, p.ID)
	assert.Equal(t, "user@example.com", p.Email)
	assert.Equal(t, []string{"admin"}, p.Roles)
}

func TestJWTAuthenticatorRejects(t *testing.T) {
	key := genKey(t)
	a := NewJWTAuthenticator(staticKeyfunc(key), "https://issuer.example.com", "client-123")
	id := uuid.Must(uuid.NewV4())

	// no token -> no credentials (treated as anonymous upstream)
	_, err := a.Authenticate(reqWithBearer(""))
	assert.ErrorIs(t, err, ErrNoCredentials)

	// forged: signed with a different key
	forged := sign(t, genKey(t), validClaims(id))
	_, err = a.Authenticate(reqWithBearer(forged))
	assert.ErrorIs(t, err, ErrInvalidCredentials)

	// expired
	exp := validClaims(id)
	exp["exp"] = time.Now().Add(-time.Hour).Unix()
	_, err = a.Authenticate(reqWithBearer(sign(t, key, exp)))
	assert.ErrorIs(t, err, ErrInvalidCredentials)

	// wrong issuer
	iss := validClaims(id)
	iss["iss"] = "https://evil.example.com"
	_, err = a.Authenticate(reqWithBearer(sign(t, key, iss)))
	assert.ErrorIs(t, err, ErrInvalidCredentials)

	// wrong audience
	aud := validClaims(id)
	aud["aud"] = "someone-else"
	_, err = a.Authenticate(reqWithBearer(sign(t, key, aud)))
	assert.ErrorIs(t, err, ErrInvalidCredentials)

	// sub is not a uuid
	bad := validClaims(id)
	bad["sub"] = "not-a-uuid"
	_, err = a.Authenticate(reqWithBearer(sign(t, key, bad)))
	assert.ErrorIs(t, err, ErrInvalidCredentials)
}

// ---- FromEnv selector ----

func TestFromEnv(t *testing.T) {
	ctx := context.Background()

	t.Setenv("AUTH_MODE", "") // default
	a, err := FromEnv(ctx)
	require.NoError(t, err)
	_, ok := a.(AnonymousAuthenticator)
	assert.True(t, ok, "default should be anonymous")

	t.Setenv("AUTH_MODE", "apikey")
	t.Setenv("API_KEY", "k")
	a, err = FromEnv(ctx)
	require.NoError(t, err)
	_, ok = a.(*APIKeyAuthenticator)
	assert.True(t, ok)

	t.Setenv("API_KEY", "")
	_, err = FromEnv(ctx)
	assert.Error(t, err, "apikey mode without API_KEY must fail")

	t.Setenv("AUTH_MODE", "jwt")
	t.Setenv("JWT_JWKS_URL", "")
	_, err = FromEnv(ctx)
	assert.Error(t, err, "jwt mode without JWKS url must fail")

	t.Setenv("AUTH_MODE", "dev")
	a, err = FromEnv(ctx)
	require.NoError(t, err)
	_, ok = a.(*DevAuthenticator)
	assert.True(t, ok)

	t.Setenv("AUTH_MODE", "bogus")
	_, err = FromEnv(ctx)
	assert.Error(t, err, "unknown mode must fail")
}

func TestDevAuthenticator(t *testing.T) {
	const secret = "test-secret"
	a := NewDevAuthenticator(secret)
	id := uuid.Must(uuid.NewV4())

	// valid round-trip
	tok, err := GenerateDevToken(secret, id, "dev@example.com", []string{"admin"}, time.Hour)
	require.NoError(t, err)
	p, err := a.Authenticate(reqWithBearer(tok))
	require.NoError(t, err)
	assert.Equal(t, id, p.ID)
	assert.Equal(t, "dev@example.com", p.Email)
	assert.Equal(t, []string{"admin"}, p.Roles)

	// wrong secret -> invalid
	bad, err := GenerateDevToken("other-secret", id, "x", nil, time.Hour)
	require.NoError(t, err)
	_, err = a.Authenticate(reqWithBearer(bad))
	assert.ErrorIs(t, err, ErrInvalidCredentials)

	// expired -> invalid
	exp, err := GenerateDevToken(secret, id, "x", nil, -time.Hour)
	require.NoError(t, err)
	_, err = a.Authenticate(reqWithBearer(exp))
	assert.ErrorIs(t, err, ErrInvalidCredentials)

	// no token -> no credentials
	_, err = a.Authenticate(reqWithBearer(""))
	assert.ErrorIs(t, err, ErrNoCredentials)
}
