package localauth

import (
	"context"
	"os"
	"testing"

	"github.com/lnk.by/shared/auth"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/lnk.by/shared/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

// 'entitlement' is NOT truncated — RegisterCustomer provisions against its seed bundles.
var tables = []string{"customer", "organization", "membership", "platform_role"}

func TestSignUpLoginResetJourney(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()

		// Sign up (auto-verified in this test).
		acc, err := SignUp(ctx, "Jane@Example.com", "Jane", "sunflower7!", true)
		require.NoError(t, err)
		assert.True(t, acc.EmailVerified)
		assert.Equal(t, utils.StatusActive, acc.Status)
		anchor0 := acc.PasswordAnchor
		assert.NotEmpty(t, anchor0)

		// Duplicate email (case-insensitive) is rejected.
		_, err = SignUp(ctx, "jane@example.com", "J2", "otherpass9!", true)
		assert.ErrorIs(t, err, ErrEmailTaken)

		// Weak password rejected.
		_, err = SignUp(ctx, "weak@example.com", "W", "password123", true)
		assert.ErrorIs(t, err, auth.ErrWeakPassword)

		// Login: right vs wrong password, case-insensitive email. Unknown email → same generic error.
		got, err := Login(ctx, "JANE@example.com", "sunflower7!")
		require.NoError(t, err)
		assert.Equal(t, acc.ID, got.ID)
		_, err = Login(ctx, "jane@example.com", "nope")
		assert.ErrorIs(t, err, ErrInvalidLogin)
		_, err = Login(ctx, "ghost@example.com", "whatever")
		assert.ErrorIs(t, err, ErrInvalidLogin)

		// Reset changes the password and bumps the anchor (which invalidates old reset tokens).
		require.NoError(t, SetPassword(ctx, acc.ID, "moonbeam42!"))
		after, err := ByID(ctx, acc.ID)
		require.NoError(t, err)
		assert.NotEqual(t, anchor0, after.PasswordAnchor)
		_, err = Login(ctx, "jane@example.com", "sunflower7!")
		assert.ErrorIs(t, err, ErrInvalidLogin) // old password no longer works
		_, err = Login(ctx, "jane@example.com", "moonbeam42!")
		assert.NoError(t, err)
	})
}

func TestSignUpUnverified(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		acc, err := SignUp(ctx, "p@example.com", "P", "sunflower7!", false)
		require.NoError(t, err)
		assert.False(t, acc.EmailVerified)
		require.NoError(t, MarkVerified(ctx, acc.ID))
		got, _ := ByID(ctx, acc.ID)
		assert.True(t, got.EmailVerified)
	})
}
