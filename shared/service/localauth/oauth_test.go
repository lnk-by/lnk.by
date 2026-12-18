package localauth

import (
	"context"
	"testing"

	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var oauthTables = []string{"customer", "organization", "membership", "platform_role", "auth_identity"}

func TestResolveOAuth(t *testing.T) {
	testdb.WithTables(t, oauthTables, func() {
		ctx := context.Background()

		// 1. New verified identity → creates an account, verified.
		a1, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "google", Subject: "g-1", Email: "sam@example.com", EmailVerified: true, Name: "Sam"})
		require.NoError(t, err)
		assert.True(t, a1.EmailVerified)

		// Same identity again → same account (idempotent login).
		a1b, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "google", Subject: "g-1", Email: "sam@example.com", EmailVerified: true})
		require.NoError(t, err)
		assert.Equal(t, a1.ID, a1b.ID)

		// 2. A different provider with the same verified email → links to the SAME account.
		a2, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "github", Subject: "gh-9", Email: "sam@example.com", EmailVerified: true})
		require.NoError(t, err)
		assert.Equal(t, a1.ID, a2.ID)

		// 3. Unverified email that's already in use → refuse to auto-link.
		_, err = ResolveOAuth(ctx, ExternalIdentity{Provider: "facebook", Subject: "fb-3", Email: "sam@example.com", EmailVerified: false})
		assert.ErrorIs(t, err, ErrLinkRequired)

		// 4. A brand-new email → new separate account.
		a3, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "google", Subject: "g-2", Email: "pat@example.com", EmailVerified: true})
		require.NoError(t, err)
		assert.NotEqual(t, a1.ID, a3.ID)
	})
}
