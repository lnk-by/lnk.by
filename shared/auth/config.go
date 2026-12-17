package auth

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// IsSuperadminEmail reports whether email is listed in SUPERADMIN_EMAILS
// (comma-separated, case-insensitive). This is the genesis bootstrap: only an
// operator can set the env var, so a user cannot self-promote by registering.
func IsSuperadminEmail(email string) bool {
	want := strings.ToLower(strings.TrimSpace(email))
	if want == "" {
		return false
	}
	for _, e := range strings.Split(os.Getenv("SUPERADMIN_EMAILS"), ",") {
		if strings.ToLower(strings.TrimSpace(e)) == want {
			return true
		}
	}
	return false
}

// FromEnv builds the Authenticator selected by the AUTH_MODE environment variable:
//
//	""|"anonymous"  AnonymousAuthenticator (default — run behind your own perimeter)
//	"apikey"        APIKeyAuthenticator           (API_KEY)
//	"jwt"           JWTAuthenticator, JWKS-backed (JWT_JWKS_URL, JWT_ISSUER, JWT_AUDIENCE)
//	"dev"           DevAuthenticator, local HS256 (DEV_AUTH_SECRET) — INSECURE, local only
func FromEnv(ctx context.Context) (Authenticator, error) {
	switch mode := os.Getenv("AUTH_MODE"); mode {
	case "", "anonymous":
		return AnonymousAuthenticator{}, nil

	case "dev":
		return NewDevAuthenticator(DevSecret()), nil

	case "local":
		secret := SessionSecret()
		if secret == "" {
			return nil, fmt.Errorf("AUTH_MODE=local requires SESSION_SECRET")
		}
		return NewLocalAuthenticator(secret), nil

	case "apikey":
		key := os.Getenv("API_KEY")
		if key == "" {
			return nil, fmt.Errorf("AUTH_MODE=apikey requires API_KEY")
		}
		return NewAPIKeyAuthenticator(map[string]*Principal{
			key: {Roles: []string{"service"}},
		}), nil

	case "jwt":
		jwksURL := os.Getenv("JWT_JWKS_URL")
		if jwksURL == "" {
			return nil, fmt.Errorf("AUTH_MODE=jwt requires JWT_JWKS_URL")
		}
		keyFunc, err := JWKSKeyfunc(ctx, jwksURL)
		if err != nil {
			return nil, err
		}
		return NewJWTAuthenticator(keyFunc, os.Getenv("JWT_ISSUER"), os.Getenv("JWT_AUDIENCE")), nil

	default:
		return nil, fmt.Errorf("unknown AUTH_MODE %q (want anonymous|dev|local|apikey|jwt)", mode)
	}
}
