package tenant

import (
	"context"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/platformrole"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegisterCustomerValidation(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()

		// Empty name falls back to the email.
		c, err := RegisterCustomer(ctx, "noname@example.com", "", false)
		require.NoError(t, err)
		assert.Equal(t, "noname@example.com", c.Name)

		// No email (and so no name) → rejected, nothing written.
		before := count(t, "SELECT count(*) FROM customer")
		_, err = RegisterCustomer(ctx, "", "", false)
		assert.ErrorIs(t, err, service.ErrNameRequired)
		_, err = RegisterCustomer(ctx, "", "Name Only", false)
		assert.Error(t, err)
		assert.Equal(t, before, count(t, "SELECT count(*) FROM customer"))
	})
}

// The Cognito post-confirmation trigger may fire more than once for the same sub: the retry must be a
// no-op (no second default org), but a superadmin grant on the retry still applies.
func TestRegisterCustomerWithIDIsIdempotent(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()
		sub := uuid.Must(uuid.NewV4())

		c, err := RegisterCustomerWithID(ctx, sub, "sub@example.com", "Sub", false)
		require.NoError(t, err)
		assert.Equal(t, sub, c.ID, "caller-provided id is used")
		require.Len(t, orgsOf(t, sub), 1, "default org created")

		_, err = RegisterCustomerWithID(ctx, sub, "sub@example.com", "Sub", true)
		require.NoError(t, err)
		assert.Len(t, orgsOf(t, sub), 1, "retry must not create another default org")
		assert.Equal(t, 1, count(t, "SELECT count(*) FROM customer WHERE id = $1", sub))

		roles, err := platformrole.Roles(ctx, sub)
		require.NoError(t, err)
		assert.Equal(t, []string{platformrole.RoleSuperadmin}, roles)
	})
}

func TestRegisterCreatesAdminOfDefaultOrg(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()
		c, err := RegisterCustomer(ctx, "home@example.com", "Home", false)
		require.NoError(t, err)
		orgs := orgsOf(t, c.ID)
		require.Len(t, orgs, 1)
		role, ok, err := membership.Role(ctx, c.ID, orgs[0])
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, membership.RoleAdmin, role)
		assert.Equal(t, 1, count(t, "SELECT count(*) FROM organization WHERE id = $1 AND name = $2 AND entitlement_id IS NOT NULL", orgs[0], defaultOrgName))
	})
}

func TestCreateOrganizationRequiresName(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()
		owner, err := RegisterCustomer(ctx, "o@example.com", "O", false)
		require.NoError(t, err)
		_, err = CreateOrganizationWithOwner(ctx, "", owner.ID)
		assert.ErrorIs(t, err, service.ErrNameRequired)
		assert.Len(t, orgsOf(t, owner.ID), 1, "no org or membership was added")

		// An unknown owner violates the membership FK; the org insert is rolled back with it.
		orgsBefore := count(t, "SELECT count(*) FROM organization")
		_, err = CreateOrganizationWithOwner(ctx, "Orphan", uuid.Must(uuid.NewV4()))
		assert.Error(t, err)
		assert.Equal(t, orgsBefore, count(t, "SELECT count(*) FROM organization"), "the transaction is atomic")
	})
}

func TestMoveContentToSameOrgRejected(t *testing.T) {
	org := uuid.Must(uuid.NewV4())
	_, err := MoveContent(context.Background(), org, org)
	assert.ErrorIs(t, err, service.ErrValidation)
}

func TestMoveContentEmptySource(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()
		owner, err := RegisterCustomer(ctx, "empty@example.com", "E", false)
		require.NoError(t, err)
		src := orgsOf(t, owner.ID)[0]
		dst, err := CreateOrganizationWithOwner(ctx, "Dst", owner.ID)
		require.NoError(t, err)
		cc, err := MoveContent(ctx, src, dst.ID)
		require.NoError(t, err)
		assert.Equal(t, ContentCounts{}, cc)
	})
}

func TestDeleteImpactMembersAndUnknownOrg(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()
		_, err := DeleteImpact(ctx, uuid.Must(uuid.NewV4()))
		assert.Error(t, err, "unknown org")

		owner, err := RegisterCustomer(ctx, "own@example.com", "Own", false)
		require.NoError(t, err)
		guest, err := RegisterCustomer(ctx, "guest@example.com", "Guest", false)
		require.NoError(t, err)
		org := orgsOf(t, owner.ID)[0]
		exec(t, membership.InsertSQL, guest.ID, org, membership.RoleMember)
		exec(t, "INSERT INTO campaign (id, name, organization_id, status) VALUES ($1, 'C', $2, 'active')", uuid.Must(uuid.NewV4()), org)

		impact, err := DeleteImpact(ctx, org)
		require.NoError(t, err)
		require.Len(t, impact.Members, 2)
		byID := map[uuid.UUID]MemberImpact{}
		for _, m := range impact.Members {
			byID[m.CustomerID] = m
		}
		assert.True(t, byID[owner.ID].Stranded, "owner has no other org")
		assert.Equal(t, membership.RoleAdmin, byID[owner.ID].Role)
		assert.False(t, byID[guest.ID].Stranded, "guest keeps their own default org")
		assert.Equal(t, "guest@example.com", byID[guest.ID].Email)
		assert.Equal(t, ContentCounts{Campaigns: 1}, impact.Content)
	})
}

func TestDeleteCascadeUnknownOrgAndBundleCleanup(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()
		_, err := DeleteCascade(ctx, uuid.Must(uuid.NewV4()))
		assert.Error(t, err, "deleting an unknown org is an error, not a silent no-op")

		owner, err := RegisterCustomer(ctx, "bundle@example.com", "B", false)
		require.NoError(t, err)
		extra, err := CreateOrganizationWithOwner(ctx, "Extra", owner.ID)
		require.NoError(t, err)
		bundle := bundleOf(t, extra.ID)
		require.Equal(t, 1, count(t, "SELECT count(*) FROM entitlement WHERE id = $1", bundle))

		// Owner still has their default org, so nobody is stranded.
		healed, err := DeleteCascade(ctx, extra.ID)
		require.NoError(t, err)
		assert.Empty(t, healed)
		assert.Len(t, orgsOf(t, owner.ID), 1)
		assert.Equal(t, 0, count(t, "SELECT count(*) FROM entitlement WHERE id = $1", bundle), "the org's override bundle is not leaked")
		assert.Equal(t, 1, count(t, "SELECT count(*) FROM audit_log WHERE action = 'org.deleted' AND object_id = $1", extra.ID.String()))
	})
}

func bundleOf(t *testing.T, orgID uuid.UUID) string {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var id string
	require.NoError(t, conn.QueryRow(ctx, "SELECT entitlement_id FROM organization WHERE id = $1", orgID).Scan(&id))
	return id
}
