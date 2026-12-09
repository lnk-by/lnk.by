package auth

import (
	"context"
	"fmt"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
)

// JWKSKeyfunc returns a jwt.Keyfunc backed by a remote JWKS endpoint (e.g. a
// Cognito user pool's /.well-known/jwks.json). Keys are fetched once and
// refreshed in the background.
func JWKSKeyfunc(ctx context.Context, jwksURL string) (jwt.Keyfunc, error) {
	k, err := keyfunc.NewDefaultCtx(ctx, []string{jwksURL})
	if err != nil {
		return nil, fmt.Errorf("failed to build JWKS keyfunc from %q: %w", jwksURL, err)
	}
	return k.Keyfunc, nil
}
