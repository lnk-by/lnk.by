package localauth

import (
	"context"
	"testing"

	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Pre-account takeover: someone signs up with another person's address (unverified, a password they
// know) and links a provider that doesn't verify emails. When the real owner proves the inbox, the
// account becomes theirs alone: the squatter's password and social login stop working.
func TestProvingTheInboxClaimsAnUnverifiedAccount(t *testing.T) {
	proofs := map[string]func(ctx context.Context, email string) (*Account, error){
		"verified social login": func(ctx context.Context, email string) (*Account, error) {
			return ResolveOAuth(ctx, ExternalIdentity{Provider: "google", Subject: "owner-" + email, Email: email, EmailVerified: true})
		},
		"one-time email code": ResolveEmailLogin,
	}
	for name, prove := range proofs {
		t.Run(name, func(t *testing.T) {
			testdb.WithTables(t, oauthTables, func() {
				ctx := context.Background()
				const email = "victim@example.com"
				squatter, err := SignUp(ctx, email, "Squatter", "sunflower7!", false)
				require.NoError(t, err)
				// The squatter's own provider account, which doesn't vouch for the email (rule 5 can't
				// link it to an existing account, so attach it the way an earlier sign-in would have).
				require.NoError(t, linkIdentity(ctx, squatter.ID, ExternalIdentity{Provider: "facebook", Subject: "squatter-fb", Email: email}))
				before, err := ByID(ctx, squatter.ID)
				require.NoError(t, err)

				owner, err := prove(ctx, email)
				require.NoError(t, err)
				assert.Equal(t, squatter.ID, owner.ID, "the owner gets the account at their address")
				assert.True(t, owner.EmailVerified)

				_, err = Login(ctx, email, "sunflower7!")
				assert.ErrorIs(t, err, ErrInvalidLogin, "the squatter's password no longer signs in")
				via, err := byIdentity(ctx, "facebook", "squatter-fb")
				require.NoError(t, err)
				assert.Nil(t, via, "the squatter's social login is detached")
				assert.NotEqual(t, before.PasswordAnchor, owner.PasswordAnchor, "reset links issued before are void")

				// Proving again changes nothing: the account is verified now.
				require.NoError(t, SetPassword(ctx, owner.ID, "owner-pass-9!"))
				again, err := prove(ctx, email)
				require.NoError(t, err)
				assert.Equal(t, owner.ID, again.ID)
				_, err = Login(ctx, email, "owner-pass-9!")
				assert.NoError(t, err, "a verified account keeps its password")
			})
		})
	}
}
