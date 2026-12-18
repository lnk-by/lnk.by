package auth

import "net/http"

// LocalAuthenticator verifies an HS256 session JWT minted by the server's own login/signup endpoints
// (AUTH_MODE=local). Identical verification to dev mode, but keyed by SESSION_SECRET with no insecure
// default — this is the self-hosted / standalone production path.
type LocalAuthenticator struct {
	secret []byte
}

// NewLocalAuthenticator builds a local authenticator for the given session secret.
func NewLocalAuthenticator(secret string) *LocalAuthenticator {
	return &LocalAuthenticator{secret: []byte(secret)}
}

func (a *LocalAuthenticator) Authenticate(r *http.Request) (*Principal, error) {
	raw, err := bearerToken(r)
	if err != nil {
		return nil, err
	}
	return parseHS256Principal(raw, a.secret)
}
