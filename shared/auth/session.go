package auth

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/gofrs/uuid"
	"github.com/golang-jwt/jwt/v5"
)

// SessionSecret is the HMAC secret for local-auth session + purpose tokens. Unlike dev mode there is
// NO default — local mode must refuse to start without it (see FromEnv).
func SessionSecret() string { return os.Getenv("SESSION_SECRET") }

// parseHS256Principal verifies an HS256 session JWT with secret and returns its Principal. Shared by
// the dev and local authenticators.
func parseHS256Principal(raw string, secret []byte) (*Principal, error) {
	token, err := jwt.Parse(raw, func(*jwt.Token) (any, error) { return secret, nil },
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

// GenerateSessionToken mints an HS256 session token (what login/signup return and the LocalAuthenticator
// accepts). Dev mode reuses this via GenerateDevToken.
func GenerateSessionToken(secret string, sub uuid.UUID, email string, roles []string, ttl time.Duration) (string, error) {
	return signSession(secret, sub, email, roles, ttl, "")
}

// clientClaim names the client a session token was minted for; ordinary sessions don't carry it.
const (
	clientClaim     = "client"
	ClientExtension = "extension"
)

// GenerateExtensionToken mints the browser extension's session token: an ordinary session, tagged so the
// server can tell it apart (an extension token can't mint another one; see IsExtensionRequest).
func GenerateExtensionToken(secret string, sub uuid.UUID, email string, ttl time.Duration) (string, error) {
	return signSession(secret, sub, email, nil, ttl, ClientExtension)
}

func signSession(secret string, sub uuid.UUID, email string, roles []string, ttl time.Duration, client string) (string, error) {
	claims := jwt.MapClaims{
		"sub":   sub.String(),
		"email": email,
		"exp":   time.Now().Add(ttl).Unix(),
	}
	if len(roles) > 0 {
		claims["roles"] = roles
	}
	if client != "" {
		claims[clientClaim] = client
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
}

// IsExtensionRequest reports whether the request's bearer token was minted for the browser extension. It
// reads the claim without verifying the signature, so call it only on a request already authenticated.
func IsExtensionRequest(r *http.Request) bool {
	raw, err := bearerToken(r)
	if err != nil {
		return false
	}
	var claims jwt.MapClaims
	if _, _, err := jwt.NewParser().ParseUnverified(raw, &claims); err != nil {
		return false
	}
	c, _ := claims[clientClaim].(string)
	return c == ClientExtension
}

// PeekSubject reads the `sub` from a token WITHOUT verifying its signature. Used by the reset flow to
// find the account (and thus its current signing anchor) before verifying — never trust its output for
// anything but a lookup; the real verification happens in ParsePurposeToken.
func PeekSubject(raw string) (uuid.UUID, error) {
	var claims jwt.MapClaims
	if _, _, err := jwt.NewParser().ParseUnverified(raw, &claims); err != nil {
		return uuid.Nil, fmt.Errorf("%w: %v", ErrInvalidCredentials, err)
	}
	sub, _ := claims["sub"].(string)
	id, err := uuid.FromString(sub)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: bad subject", ErrInvalidCredentials)
	}
	return id, nil
}

// Purpose-scoped tokens back the email-verify and password-reset links. They are stateless: a reset
// token is signed with secret+extra, where extra is the account's pw_changed_at — so once the password
// changes, every outstanding reset token for that user is invalid (single-use without a table).

const (
	PurposeVerify = "verify"
	PurposeReset  = "reset"
	PurposeLink   = "link" // authenticated user attaching a social provider to their account
)

// GeneratePurposeToken mints a short-lived token for a one-off action (verify/reset). extra is mixed
// into the signing key (pass the account's pw_changed_at for reset; "" for verify).
func GeneratePurposeToken(secret, extra string, sub uuid.UUID, purpose string, ttl time.Duration) (string, error) {
	claims := jwt.MapClaims{
		"sub":     sub.String(),
		"purpose": purpose,
		"exp":     time.Now().Add(ttl).Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret + extra))
}

// ParsePurposeToken verifies a purpose token and returns its subject. extra must match what it was
// signed with (the current pw_changed_at for reset) — a stale value fails verification.
func ParsePurposeToken(raw, secret, extra, wantPurpose string) (uuid.UUID, error) {
	token, err := jwt.Parse(raw, func(*jwt.Token) (any, error) { return []byte(secret + extra), nil },
		jwt.WithValidMethods([]string{"HS256"}))
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: %v", ErrInvalidCredentials, err)
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !token.Valid {
		return uuid.Nil, ErrInvalidCredentials
	}
	if p, _ := claims["purpose"].(string); p != wantPurpose {
		return uuid.Nil, fmt.Errorf("%w: wrong token purpose", ErrInvalidCredentials)
	}
	sub, _ := claims["sub"].(string)
	id, err := uuid.FromString(sub)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: bad subject", ErrInvalidCredentials)
	}
	return id, nil
}
