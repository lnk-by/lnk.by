package tenant

import (
	"context"
	"os"
	"testing"

	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/platformrole"
	"github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := db.Start(context.Background())
			defer stop()
			return m.Run()
		}(),
	)
}

func TestRegisterCustomerPlain(t *testing.T) {
	db.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		c, err := RegisterCustomer(context.Background(), "u@example.com", "U", false)
		require.NoError(t, err)
		assert.Equal(t, "u@example.com", c.Email)

		roles, err := platformrole.Roles(context.Background(), c.ID)
		require.NoError(t, err)
		assert.Empty(t, roles) // not a superadmin
	})
}

func TestRegisterCustomerSuperadmin(t *testing.T) {
	db.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		c, err := RegisterCustomer(context.Background(), "root@example.com", "Root", true)
		require.NoError(t, err)

		roles, err := platformrole.Roles(context.Background(), c.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{platformrole.RoleSuperadmin}, roles)
	})
}

// Registration gives a user their own default org (as admin); creating another makes them its
// admin too.
func TestCreateOrganizationWithOwnerMakesAdmin(t *testing.T) {
	db.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		owner, err := RegisterCustomer(context.Background(), "owner@example.com", "Owner", false)
		require.NoError(t, err)

		n, err := membership.CountAdminFor(context.Background(), owner.ID)
		require.NoError(t, err)
		assert.Equal(t, 1, n) // the default org created at registration

		org, err := CreateOrganizationWithOwner(context.Background(), "Acme", owner.ID)
		require.NoError(t, err)
		assert.Equal(t, "Acme", org.Name)

		role, ok, err := membership.Role(context.Background(), owner.ID, org.ID)
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, membership.RoleAdmin, role)

		n, err = membership.CountAdminFor(context.Background(), owner.ID)
		require.NoError(t, err)
		assert.Equal(t, 2, n) // default org + Acme
	})
}
