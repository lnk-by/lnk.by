package authz

import (
	"context"
	"os"
	"testing"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/platformrole"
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

// Resolve enriches the principal with its platform roles and, for the active org, its
// membership role.
func TestResolveEnrichesPlatformAndOrgRoles(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		ctx := context.Background()
		alice := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "a@x.io", Name: "Alice"})
		org := testsvc.Create(t, organization.CreateSQL, &organization.Organization{Name: "Acme"})

		conn, err := db.Get(ctx)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, membership.InsertSQL, alice.ID, org.ID, membership.RoleAdmin)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, platformrole.InsertSQL, alice.ID, platformrole.RoleSuperadmin)
		require.NoError(t, err)
		conn.Release()

		ac, err := Resolve(ctx, &auth.Principal{ID: alice.ID, Email: "a@x.io"}, &org.ID)
		require.NoError(t, err)
		assert.True(t, ac.IsSuperadmin())
		assert.Equal(t, membership.RoleAdmin, ac.OrgRole)
		assert.True(t, ac.IsOrgAdmin())
		assert.True(t, ac.HasActiveOrg())
	})
}

func TestResolveAnonymous(t *testing.T) {
	ac, err := Resolve(context.Background(), auth.Anonymous, nil)
	require.NoError(t, err)
	assert.False(t, ac.IsSuperadmin())
	assert.False(t, ac.HasActiveOrg())
}
