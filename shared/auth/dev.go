package auth

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/gofrs/uuid"
	"github.com/golang-jwt/jwt/v5"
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

	token, err := jwt.Parse(raw, func(*jwt.Token) (any, error) { return a.secret, nil },
		jwt.WithValidMethods([]string{"HS256"}))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCredentials, err)
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !token.Valid {
		return nil, ErrInvalidCredentials
	}

	sub, _ := claims["sub"].(string)
	id, err := uuid.FromString(sub)
	if err != nil {
		return nil, fmt.Errorf("%w: sub %q is not a uuid", ErrInvalidCredentials, sub)
	}
	email, _ := claims["email"].(string)

	return &Principal{ID: id, Email: email, Roles: rolesFromClaims(claims)}, nil
}

// GenerateDevToken mints an HS256 token the DevAuthenticator accepts. For local
// development only.
func GenerateDevToken(secret string, sub uuid.UUID, email string, roles []string, ttl time.Duration) (string, error) {
	claims := jwt.MapClaims{
		"sub":   sub.String(),
		"email": email,
		"exp":   time.Now().Add(ttl).Unix(),
	}
	if len(roles) > 0 {
		claims["roles"] = roles
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
}
