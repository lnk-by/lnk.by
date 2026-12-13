package platformrole

import (
	"context"
	"os"
	"testing"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/customer"
	testdb "github.com/lnk.by/shared/test/db"
	testsvc "github.com/lnk.by/shared/test/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := testdb.Start(context.Background())
			defer stop()
			return m.Run()
		}(),
	)
}

func TestGrantRevokeAndLastSuperadminGuard(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "platform_role"}, func() {
		ctx := context.Background()
		alice := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "a@x.io", Name: "Alice"})
		bob := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "b@x.io", Name: "Bob"})

		roles, err := Roles(ctx, alice.ID)
		require.NoError(t, err)
		assert.Empty(t, roles)

		require.NoError(t, Grant(ctx, alice.ID))
		roles, err = Roles(ctx, alice.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{RoleSuperadmin}, roles)

		// granting again is idempotent
		require.NoError(t, Grant(ctx, alice.ID))

		// the sole superadmin cannot be revoked
		assert.ErrorIs(t, EnsureNotLastSuperadmin(ctx, alice.ID), service.ErrConflict)

		// with a second superadmin, alice may be revoked
		require.NoError(t, Grant(ctx, bob.ID))
		require.NoError(t, EnsureNotLastSuperadmin(ctx, alice.ID))
		require.NoError(t, Revoke(ctx, alice.ID))

		roles, err = Roles(ctx, alice.ID)
		require.NoError(t, err)
		assert.Empty(t, roles)

		// revoking a role that is not held is ErrNotFound
		assert.ErrorIs(t, Revoke(ctx, uuid.Must(uuid.NewV4())), service.ErrNotFound)
	})
}

func TestAddByEmail(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "platform_role", "sealed_context", "platform_setting"}, func() {
		ctx := context.Background()
		root := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "root@x.io", Name: "Root"})
		testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "dev@x.io", Name: "Dev"})

		// Existing account, not yet superadmin → granted immediately.
		r, err := AddByEmail(ctx, root.ID, "dev@x.io")
		require.NoError(t, err)
		assert.Equal(t, "granted", r.Status)

		// Same account again (case-insensitive) → already.
		r, err = AddByEmail(ctx, root.ID, "DEV@x.io")
		require.NoError(t, err)
		assert.Equal(t, "already", r.Status)

		// No account yet → invited, with a token.
		r, err = AddByEmail(ctx, root.ID, "fresh@x.io")
		require.NoError(t, err)
		assert.Equal(t, "invited", r.Status)
		assert.NotEmpty(t, r.Token)
	})
}

func TestGrantByEmailAndInviteFlow(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "platform_role", "sealed_context", "platform_setting"}, func() {
		ctx := context.Background()
		root := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "root@x.io", Name: "Root"})
		carol := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "carol@x.io", Name: "Carol"})

		// Grant to an existing account by email (case-insensitive); unknown email is ErrNotFound.
		require.NoError(t, GrantByEmail(ctx, "CAROL@x.io"))
		roles, err := Roles(ctx, carol.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{RoleSuperadmin}, roles)
		assert.ErrorIs(t, GrantByEmail(ctx, "ghost@x.io"), service.ErrNotFound)

		// Invite an email with no account yet; it shows up as pending.
		token, err := Invite(ctx, root.ID, "newadmin@x.io")
		require.NoError(t, err)
		pend, err := ListPendingInvites(ctx)
		require.NoError(t, err)
		require.Len(t, pend, 1)
		assert.Equal(t, "newadmin@x.io", pend[0].Email)
		assert.Equal(t, "root@x.io", pend[0].InvitedBy)

		// The invitee signs up, then accepts. A mismatched email cannot accept.
		newadmin := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "newadmin@x.io", Name: "New"})
		assert.Error(t, AcceptInvite(ctx, token, newadmin.ID, "intruder@x.io"))
		require.NoError(t, AcceptInvite(ctx, token, newadmin.ID, "newadmin@x.io"))
		roles, err = Roles(ctx, newadmin.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{RoleSuperadmin}, roles)

		// Consumed: gone from pending, and a second accept fails.
		pend, err = ListPendingInvites(ctx)
		require.NoError(t, err)
		assert.Empty(t, pend)
		assert.Error(t, AcceptInvite(ctx, token, newadmin.ID, "newadmin@x.io"))
	})
}
