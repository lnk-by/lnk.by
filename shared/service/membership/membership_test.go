package membership

import (
	"context"
	"os"
	"testing"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/organization"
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

func addMember(t *testing.T, customerID, orgID uuid.UUID, role string) {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), InsertSQL, customerID, orgID, role)
	require.NoError(t, err)
}

func TestMembershipLifecycle(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership"}, func() {
		ctx := context.Background()
		org := testsvc.Create(t, organization.CreateSQL, &organization.Organization{Name: "Acme"})
		alice := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "a@x.io", Name: "Alice"})
		bob := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "b@x.io", Name: "Bob"})

		addMember(t, alice.ID, org.ID, RoleAdmin)
		addMember(t, bob.ID, org.ID, RoleMember)

		role, ok, err := Role(ctx, alice.ID, org.ID)
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, RoleAdmin, role)

		_, ok, err = Role(ctx, uuid.Must(uuid.NewV4()), org.ID)
		require.NoError(t, err)
		assert.False(t, ok) // not a member

		members, err := ListByOrg(ctx, org.ID)
		require.NoError(t, err)
		assert.Len(t, members, 2)

		n, err := CountAdmins(ctx, org.ID)
		require.NoError(t, err)
		assert.Equal(t, 1, n)

		// the sole admin cannot be removed/demoted; a member is unguarded
		assert.ErrorIs(t, EnsureNotLastAdmin(ctx, alice.ID, org.ID), service.ErrConflict)
		require.NoError(t, EnsureNotLastAdmin(ctx, bob.ID, org.ID))

		// promote bob -> two admins -> alice may now be removed
		require.NoError(t, UpdateRole(ctx, bob.ID, org.ID, RoleAdmin))
		require.NoError(t, EnsureNotLastAdmin(ctx, alice.ID, org.ID))
		require.NoError(t, Remove(ctx, alice.ID, org.ID))

		members, err = ListByOrg(ctx, org.ID)
		require.NoError(t, err)
		assert.Len(t, members, 1)

		// removing a non-member is ErrNotFound
		assert.ErrorIs(t, Remove(ctx, uuid.Must(uuid.NewV4()), org.ID), service.ErrNotFound)

		// an invalid role is rejected
		assert.ErrorIs(t, UpdateRole(ctx, bob.ID, org.ID, "superuser"), service.ErrValidation)
	})
}
