package invitation

import (
	"context"
	"os"
	"testing"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/tenant"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var tables = []string{"customer", "organization", "membership", "platform_role", "sealed_context"}

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := testdb.Start(context.Background())
			defer stop()
			return m.Run()
		}(),
	)
}

func TestCreateDescribeAccept(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		owner, err := tenant.RegisterCustomer(ctx, "owner@example.com", "Owner", false)
		require.NoError(t, err)
		org, err := tenant.CreateOrganizationWithOwner(ctx, "Acme", owner.ID)
		require.NoError(t, err)

		token, err := Create(ctx, org.ID, owner.ID, "newbie@example.com", membership.RoleMember)
		require.NoError(t, err)

		d, err := Describe(ctx, token)
		require.NoError(t, err)
		assert.Equal(t, "Acme", d.OrganizationName)
		assert.Equal(t, membership.RoleMember, d.Role)
		assert.Equal(t, "newbie@example.com", d.Email)
		assert.False(t, d.Expired)

		newbie, err := tenant.RegisterCustomer(ctx, "newbie@example.com", "Newbie", false)
		require.NoError(t, err)

		gotOrg, err := Accept(ctx, token, newbie.ID, "newbie@example.com")
		require.NoError(t, err)
		assert.Equal(t, org.ID, gotOrg)

		role, ok, err := membership.Role(ctx, newbie.ID, org.ID)
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, membership.RoleMember, role)

		// single-use: a second accept fails
		_, err = Accept(ctx, token, newbie.ID, "newbie@example.com")
		assert.ErrorIs(t, err, service.ErrConflict)
	})
}

func TestAcceptWrongEmailDoesNotJoin(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		owner, err := tenant.RegisterCustomer(ctx, "owner2@example.com", "Owner", false)
		require.NoError(t, err)
		org, err := tenant.CreateOrganizationWithOwner(ctx, "Acme2", owner.ID)
		require.NoError(t, err)

		token, err := Create(ctx, org.ID, owner.ID, "invited@example.com", membership.RoleMember)
		require.NoError(t, err)

		intruder, err := tenant.RegisterCustomer(ctx, "intruder@example.com", "Intruder", false)
		require.NoError(t, err)

		_, err = Accept(ctx, token, intruder.ID, "intruder@example.com")
		assert.ErrorIs(t, err, service.ErrValidation) // email mismatch wraps ErrValidation

		_, ok, err := membership.Role(ctx, intruder.ID, org.ID)
		require.NoError(t, err)
		assert.False(t, ok) // did not join
	})
}

func TestCreateRejectsInvalidRole(t *testing.T) {
	_, err := Create(context.Background(), uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4()), "x@example.com", "superuser")
	assert.ErrorIs(t, err, service.ErrValidation)
}
