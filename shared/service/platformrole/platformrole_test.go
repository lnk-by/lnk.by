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
