package auth

import (
	"net/http"
	"os"
	"time"

	"github.com/gofrs/uuid"
)

// defaultDevSecret is used for AUTH_MODE=dev when DEV_AUTH_SECRET is unset.
// It is intentionally well-known — dev mode is INSECURE and must never run in
// production.
const defaultDevSecret = "dev-secret-change-me"

// DevSecret returns the HMAC secret used by dev mode (DEV_AUTH_SECRET or a
// well-known default). Both the DevAuthenticator and the token minter use it so
// they agree.
func DevSecret() string {
	if s := os.Getenv("DEV_AUTH_SECRET"); s != "" {
		return s
	}
	return defaultDevSecret
}

// DevAuthenticator verifies an HS256 JWT signed with a local shared secret, so
// authenticated flows work offline without a real identity provider. INSECURE —
// for local development only.
type DevAuthenticator struct {
	secret []byte
}

// NewDevAuthenticator builds a dev authenticator for the given HMAC secret.
func NewDevAuthenticator(secret string) *DevAuthenticator {
	return &DevAuthenticator{secret: []byte(secret)}
}

func (a *DevAuthenticator) Authenticate(r *http.Request) (*Principal, error) {
	raw, err := bearerToken(r)
	if err != nil {
		return nil, err
	}

	return parseHS256Principal(raw, a.secret)
}

// GenerateDevToken mints an HS256 token the DevAuthenticator accepts. For local
// development only. Same shape as a local-auth session token.
func GenerateDevToken(secret string, sub uuid.UUID, email string, roles []string, ttl time.Duration) (string, error) {
	return GenerateSessionToken(secret, sub, email, roles, ttl)
}
