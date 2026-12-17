package tenant

import (
	"context"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/membership"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Note: 'entitlement' is intentionally NOT truncated — it holds the seed bundles (root, def:org:N,
// def:usr:N) that registration/provisioning references via parent_id; wiping them breaks the FK.
var orgDeleteTables = []string{"customer", "organization", "membership", "platform_role", "campaign", "shorturl"}

// orgsOf returns the organization ids a customer is a member of.
func orgsOf(t *testing.T, cid uuid.UUID) []uuid.UUID {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT organization_id FROM membership WHERE customer_id = $1", cid)
	require.NoError(t, err)
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		require.NoError(t, rows.Scan(&id))
		out = append(out, id)
	}
	return out
}

func exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, sql, args...)
	require.NoError(t, err)
}

func count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var n int
	require.NoError(t, conn.QueryRow(ctx, sql, args...).Scan(&n))
	return n
}

// Deleting an org cascade-removes its content, and re-homes only the members for whom it was the
// only org — leaving no one org-less and not touching members who have another org.
func TestDeleteCascadeRehomesStranded(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()

		owner, err := RegisterCustomer(ctx, "owner@example.com", "Owner", false)
		require.NoError(t, err)
		member, err := RegisterCustomer(ctx, "member@example.com", "Member", false)
		require.NoError(t, err)

		ownerOrg := orgsOf(t, owner.ID)[0]    // the org we'll delete — owner's only one
		memberHome := orgsOf(t, member.ID)[0] // member keeps this one

		// Member joins the org too (so they have two), then add content to it.
		exec(t, membership.InsertSQL, member.ID, ownerOrg, membership.RoleMember)
		exec(t, "INSERT INTO campaign (id, name, organization_id, status) VALUES ($1, 'C', $2, 'active')", uuid.Must(uuid.NewV4()), ownerOrg)
		exec(t, "INSERT INTO shorturl (key, target, organization_id) VALUES ('tkcasc', 'https://e.com', $1)", ownerOrg)

		healed, err := DeleteCascade(ctx, ownerOrg)
		require.NoError(t, err)

		// Only the owner was stranded (member still has their home org).
		require.Len(t, healed, 1)
		assert.Equal(t, owner.ID, healed[0].CustomerID)
		assert.NotEqual(t, ownerOrg, healed[0].NewOrgID)

		// Org + its content are gone.
		assert.Equal(t, 0, count(t, "SELECT count(*) FROM organization WHERE id = $1", ownerOrg))
		assert.Equal(t, 0, count(t, "SELECT count(*) FROM campaign WHERE organization_id = $1", ownerOrg))
		assert.Equal(t, 0, count(t, "SELECT count(*) FROM shorturl WHERE organization_id = $1", ownerOrg))

		// Owner has exactly one org again (the fresh one); member still has their home, minus the deleted org.
		ownerOrgs := orgsOf(t, owner.ID)
		require.Len(t, ownerOrgs, 1)
		assert.Equal(t, healed[0].NewOrgID, ownerOrgs[0])
		assert.Equal(t, []uuid.UUID{memberHome}, orgsOf(t, member.ID))
	})
}

func TestMoveContent(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()
		owner, err := RegisterCustomer(ctx, "mv@example.com", "Mv", false)
		require.NoError(t, err)
		src := orgsOf(t, owner.ID)[0]
		dst, err := CreateOrganizationWithOwner(ctx, "Dest", owner.ID)
		require.NoError(t, err)

		exec(t, "INSERT INTO shorturl (key, target, organization_id) VALUES ('tkmove', 'https://e.com', $1)", src)
		exec(t, "INSERT INTO campaign (id, name, organization_id, status) VALUES ($1, 'C', $2, 'active')", uuid.Must(uuid.NewV4()), src)

		counts, err := MoveContent(ctx, src, dst.ID)
		require.NoError(t, err)
		assert.Equal(t, 1, counts.ShortURLs)
		assert.Equal(t, 1, counts.Campaigns)

		assert.Equal(t, 0, count(t, "SELECT count(*) FROM shorturl WHERE organization_id = $1", src))
		assert.Equal(t, 1, count(t, "SELECT count(*) FROM shorturl WHERE organization_id = $1", dst.ID))
		assert.Equal(t, 1, count(t, "SELECT count(*) FROM campaign WHERE organization_id = $1", dst.ID))
	})
}

func TestDeleteImpact(t *testing.T) {
	testdb.WithTables(t, orgDeleteTables, func() {
		ctx := context.Background()
		owner, err := RegisterCustomer(ctx, "imp@example.com", "Imp", false)
		require.NoError(t, err)
		org := orgsOf(t, owner.ID)[0]
		exec(t, "INSERT INTO shorturl (key, target, organization_id) VALUES ('tkimp', 'https://e.com', $1)", org)

		impact, err := DeleteImpact(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, "active", impact.Status)
		require.Len(t, impact.Members, 1)
		assert.True(t, impact.Members[0].Stranded) // owner's only org
		assert.Equal(t, 1, impact.Content.ShortURLs)
	})
}
