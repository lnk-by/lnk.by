package auth

import (
	"errors"
	"net/http"
	"strings"
)

var (
	// ErrNoCredentials means the request carried no credentials. Callers should
	// treat the request as anonymous rather than rejecting it (401).
	ErrNoCredentials = errors.New("no credentials")
	// ErrInvalidCredentials means credentials were present but invalid. Callers
	// should reject the request with 401.
	ErrInvalidCredentials = errors.New("invalid credentials")
)

// Authenticator validates an HTTP request and returns the caller's Principal.
// It returns ErrNoCredentials when the request is unauthenticated, and
// ErrInvalidCredentials (possibly wrapped) when credentials are present but bad.
type Authenticator interface {
	Authenticate(r *http.Request) (*Principal, error)
}

// AnonymousAuthenticator treats every request as anonymous. Use it for the
// "run behind your own perimeter" self-host mode.
type AnonymousAuthenticator struct{}

func (AnonymousAuthenticator) Authenticate(*http.Request) (*Principal, error) {
	return Anonymous, nil
}

// APIKeyAuthenticator authenticates machine callers via an X-API-Key header,
// mapping each key to a principal.
type APIKeyAuthenticator struct {
	keys map[string]*Principal
}

// NewAPIKeyAuthenticator maps API keys to the principals they authenticate.
func NewAPIKeyAuthenticator(keys map[string]*Principal) *APIKeyAuthenticator {
	return &APIKeyAuthenticator{keys: keys}
}

func (a *APIKeyAuthenticator) Authenticate(r *http.Request) (*Principal, error) {
	key := r.Header.Get("X-API-Key")
	if key == "" {
		return nil, ErrNoCredentials
	}
	p, ok := a.keys[key]
	if !ok {
		return nil, ErrInvalidCredentials
	}
	return p, nil
}

// bearerToken extracts the token from an "Authorization: Bearer <token>" header.
func bearerToken(r *http.Request) (string, error) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return "", ErrNoCredentials
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(h, prefix) {
		return "", ErrInvalidCredentials
	}
	token := strings.TrimSpace(strings.TrimPrefix(h, prefix))
	if token == "" {
		return "", ErrInvalidCredentials
	}
	return token, nil
}
