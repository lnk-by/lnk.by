package auth

import (
	"fmt"
	"net/http"

	"github.com/gofrs/uuid"
	"github.com/golang-jwt/jwt/v5"
)

// JWTAuthenticator verifies a Bearer JWT's signature (via keyFunc) and its
// issuer/audience/expiry, then maps the claims to a Principal. This replaces the
// old unverified header decode — a forged token now fails verification.
type JWTAuthenticator struct {
	keyFunc  jwt.Keyfunc
	issuer   string
	audience string
}

// NewJWTAuthenticator builds a JWT authenticator. keyFunc supplies the
// verification key(s) (e.g. from a JWKS endpoint, see JWKSKeyfunc); issuer and
// audience are enforced when non-empty. Note: Cognito *access* tokens have no
// "aud" claim, so leave audience empty for those and rely on the issuer.
func NewJWTAuthenticator(keyFunc jwt.Keyfunc, issuer, audience string) *JWTAuthenticator {
	return &JWTAuthenticator{keyFunc: keyFunc, issuer: issuer, audience: audience}
}

func (a *JWTAuthenticator) Authenticate(r *http.Request) (*Principal, error) {
	raw, err := bearerToken(r)
	if err != nil {
		return nil, err
	}

	opts := []jwt.ParserOption{jwt.WithValidMethods([]string{"RS256", "RS384", "RS512"})}
	if a.issuer != "" {
		opts = append(opts, jwt.WithIssuer(a.issuer))
	}
	if a.audience != "" {
		opts = append(opts, jwt.WithAudience(a.audience))
	}

	token, err := jwt.Parse(raw, a.keyFunc, opts...)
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

// rolesFromClaims pulls roles from common claim shapes (Cognito groups, "roles").
func rolesFromClaims(claims jwt.MapClaims) []string {
	for _, key := range []string{"cognito:groups", "roles", "groups"} {
		if raw, ok := claims[key]; ok {
			if roles := toStringSlice(raw); len(roles) > 0 {
				return roles
			}
		}
	}
	return nil
}

func toStringSlice(v any) []string {
	switch vv := v.(type) {
	case []string:
		return vv
	case []any:
		out := make([]string, 0, len(vv))
		for _, e := range vv {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		return []string{vv}
	}
	return nil
}
