package localauth

import (
	"context"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignUpValidation(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()

		// Blank / whitespace-only email is refused before any DB work.
		_, err := SignUp(ctx, "   ", "X", "sunflower7!", true)
		assert.ErrorIs(t, err, auth.ErrWeakPassword)

		// Password policy: too short, letters only, digits only.
		for _, pw := range []string{"ab1!", "onlyletterspassword", "1234567890123"} {
			_, err := SignUp(ctx, "policy@example.com", "P", pw, true)
			assert.ErrorIs(t, err, auth.ErrWeakPassword, "password %q should be rejected", pw)
		}
		// None of the rejected attempts created an account.
		acc, err := ByEmail(ctx, "policy@example.com")
		require.NoError(t, err)
		assert.Nil(t, acc)

		// Empty name defaults to the email's local part; surrounding whitespace is trimmed.
		acc, err = SignUp(ctx, "  river.song@example.com ", "", "sunflower7!", true)
		require.NoError(t, err)
		assert.Equal(t, "river.song", acc.Name)
		assert.Equal(t, "river.song@example.com", acc.Email)
	})
}

func TestByIDAndByEmailMisses(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		acc, err := ByID(ctx, uuid.Must(uuid.NewV4()))
		require.NoError(t, err)
		assert.Nil(t, acc)

		acc, err = ByEmail(ctx, "nobody@example.com")
		require.NoError(t, err)
		assert.Nil(t, acc)
	})
}

func TestByEmailIgnoresCancelledAccounts(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		acc, err := SignUp(ctx, "gone@example.com", "G", "sunflower7!", true)
		require.NoError(t, err)
		setStatus(t, ctx, acc.ID, "cancelled")

		got, err := ByEmail(ctx, "gone@example.com")
		require.NoError(t, err)
		assert.Nil(t, got, "a cancelled account is not live")

		_, err = Login(ctx, "gone@example.com", "sunflower7!")
		assert.ErrorIs(t, err, ErrInvalidLogin, "a cancelled account cannot log in")

		// The email is free again for a new sign-up.
		again, err := SignUp(ctx, "gone@example.com", "G2", "sunflower7!", true)
		require.NoError(t, err)
		assert.NotEqual(t, acc.ID, again.ID)
	})
}

func TestLoginPasswordlessAccountIsGenericFailure(t *testing.T) {
	testdb.WithTables(t, oauthTables, func() {
		ctx := context.Background()
		// OAuth-created accounts have no password; any password must fail with the generic error.
		_, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "google", Subject: "g-np", Email: "np@example.com", EmailVerified: true})
		require.NoError(t, err)
		_, err = Login(ctx, "np@example.com", "")
		assert.ErrorIs(t, err, ErrInvalidLogin)
		_, err = Login(ctx, "np@example.com", "anything1!")
		assert.ErrorIs(t, err, ErrInvalidLogin)
	})
}

func TestSetPasswordAndMarkVerifiedErrors(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		ghost := uuid.Must(uuid.NewV4())

		// Policy is enforced before touching the DB.
		assert.ErrorIs(t, SetPassword(ctx, ghost, "short"), auth.ErrWeakPassword)
		// Unknown account → ErrNoRows (no silent success).
		assert.ErrorIs(t, SetPassword(ctx, ghost, "sunflower7!"), pgx.ErrNoRows)
		assert.ErrorIs(t, MarkVerified(ctx, ghost), pgx.ErrNoRows)

		acc, err := SignUp(ctx, "sp@example.com", "S", "sunflower7!", true)
		require.NoError(t, err)
		// A weak new password leaves the old one intact.
		require.ErrorIs(t, SetPassword(ctx, acc.ID, "password123"), auth.ErrWeakPassword)
		_, err = Login(ctx, "sp@example.com", "sunflower7!")
		assert.NoError(t, err)
	})
}

func TestResolveOAuthRules(t *testing.T) {
	testdb.WithTables(t, oauthTables, func() {
		ctx := context.Background()

		// Missing subject or provider → refused.
		_, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "google", Email: "a@example.com"})
		assert.ErrorIs(t, err, auth.ErrWeakPassword)
		_, err = ResolveOAuth(ctx, ExternalIdentity{Subject: "s", Email: "a@example.com"})
		assert.ErrorIs(t, err, auth.ErrWeakPassword)

		// Rule 5: unverified email, not in use → new unverified account; name from the local part.
		a, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "github", Subject: "gh-1", Email: "dev.one@example.com"})
		require.NoError(t, err)
		assert.False(t, a.EmailVerified)
		assert.Equal(t, "dev.one", a.Name)

		// Rule 1 wins over email changes: the known (provider, subject) returns the same account,
		// even if the provider now reports a different email.
		again, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "github", Subject: "gh-1", Email: "other@example.com", EmailVerified: true})
		require.NoError(t, err)
		assert.Equal(t, a.ID, again.ID)

		// Rule 2: a verified identity whose email matches an existing UNVERIFIED password account links
		// to it and marks the email verified.
		pw, err := SignUp(ctx, "linkme@example.com", "L", "sunflower7!", false)
		require.NoError(t, err)
		require.False(t, pw.EmailVerified)
		linked, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "google", Subject: "g-link", Email: "LinkMe@example.com", EmailVerified: true})
		require.NoError(t, err)
		assert.Equal(t, pw.ID, linked.ID)
		assert.True(t, linked.EmailVerified)

		ids, err := ListIdentities(ctx, pw.ID)
		require.NoError(t, err)
		assert.Equal(t, []LinkedIdentity{{Provider: "google", Email: "LinkMe@example.com"}}, ids)
	})
}

func TestResolveEmailLogin(t *testing.T) {
	testdb.WithTables(t, oauthTables, func() {
		ctx := context.Background()

		// New email → verified, passwordless account named after the local part.
		a, err := ResolveEmailLogin(ctx, "  code.user@example.com ")
		require.NoError(t, err)
		assert.True(t, a.EmailVerified)
		assert.Equal(t, "code.user", a.Name)
		assert.Equal(t, "code.user@example.com", a.Email)

		// Same email again → same account.
		b, err := ResolveEmailLogin(ctx, "CODE.USER@example.com")
		require.NoError(t, err)
		assert.Equal(t, a.ID, b.ID)

		// Existing unverified password account → proving the inbox verifies it.
		pw, err := SignUp(ctx, "unv@example.com", "U", "sunflower7!", false)
		require.NoError(t, err)
		c, err := ResolveEmailLogin(ctx, "unv@example.com")
		require.NoError(t, err)
		assert.Equal(t, pw.ID, c.ID)
		assert.True(t, c.EmailVerified)
	})
}

func TestLinkListUnlink(t *testing.T) {
	testdb.WithTables(t, oauthTables, func() {
		ctx := context.Background()

		// A passwordless account created through Google.
		social, err := ResolveOAuth(ctx, ExternalIdentity{Provider: "google", Subject: "g-s", Email: "social@example.com", EmailVerified: true})
		require.NoError(t, err)

		// Its only sign-in method can't be removed.
		assert.ErrorIs(t, Unlink(ctx, social.ID, "google"), auth.ErrWeakPassword)

		// Link GitHub explicitly; re-linking the same identity is idempotent and refreshes the email.
		gh := ExternalIdentity{Provider: "github", Subject: "gh-s", Email: "old@example.com"}
		require.NoError(t, LinkToAccount(ctx, social.ID, gh))
		gh.Email = "new@example.com"
		require.NoError(t, LinkToAccount(ctx, social.ID, gh))

		ids, err := ListIdentities(ctx, social.ID)
		require.NoError(t, err)
		assert.Equal(t, []LinkedIdentity{
			{Provider: "github", Email: "new@example.com"},
			{Provider: "google", Email: "social@example.com"},
		}, ids, "ordered by provider")

		// Another user can't claim an identity already linked to someone else.
		other, err := SignUp(ctx, "other@example.com", "O", "sunflower7!", true)
		require.NoError(t, err)
		assert.ErrorIs(t, LinkToAccount(ctx, other.ID, gh), auth.ErrWeakPassword)

		// With two identities, one can be removed; then the last one is protected again.
		require.NoError(t, Unlink(ctx, social.ID, "google"))
		assert.ErrorIs(t, Unlink(ctx, social.ID, "github"), auth.ErrWeakPassword)
		ids, err = ListIdentities(ctx, social.ID)
		require.NoError(t, err)
		assert.Equal(t, []LinkedIdentity{{Provider: "github", Email: "new@example.com"}}, ids)

		// A password account may drop its only identity (it can still log in with the password).
		require.NoError(t, LinkToAccount(ctx, other.ID, ExternalIdentity{Provider: "google", Subject: "g-o", Email: "other@example.com"}))
		require.NoError(t, Unlink(ctx, other.ID, "google"))
		ids, err = ListIdentities(ctx, other.ID)
		require.NoError(t, err)
		assert.Empty(t, ids)

		// Unknown customer → error (row not found), no panic.
		assert.Error(t, Unlink(ctx, uuid.Must(uuid.NewV4()), "google"))
	})
}

func setStatus(t *testing.T, ctx context.Context, id uuid.UUID, status string) {
	t.Helper()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, "UPDATE customer SET status = $2 WHERE id = $1", id, status)
	require.NoError(t, err)
}
