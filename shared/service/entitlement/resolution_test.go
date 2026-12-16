package entitlement

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

func exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}

// TestTreeResolution exercises the override tree end to end: inherit from the plan default,
// override a single field, follow a plan change, and the member / personal / anon contexts.
func TestTreeResolution(t *testing.T) {
	ctx := context.Background()
	orgID, custID := service.UUID(), service.UUID()
	exec(t, "INSERT INTO customer (id, email, name, status, plan) VALUES ($1, 'a@b.c', 'A', 'active', 0)", custID)
	exec(t, "INSERT INTO organization (id, name, status, plan) VALUES ($1, 'Org', 'active', 0)", orgID)
	exec(t, "INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $2, 'admin')", custID, orgID)

	orgBundle, err := OrgBundleID(ctx, orgID)
	require.NoError(t, err)
	memBundle, err := MemberBundleID(ctx, orgID, custID)
	require.NoError(t, err)
	t.Cleanup(func() {
		exec(t, "DELETE FROM membership WHERE organization_id = $1", orgID)
		exec(t, "DELETE FROM organization WHERE id = $1", orgID)
		exec(t, "DELETE FROM customer WHERE id = $1", custID)
		exec(t, "DELETE FROM entitlement WHERE id = $1", memBundle) // child first (parent = org bundle)
		exec(t, "DELETE FROM entitlement WHERE id = $1", orgBundle)
	})

	// Fresh org inherits the free (plan 0) default: no custom keys, 25 URLs.
	got, err := ForOrg(ctx, orgID)
	require.NoError(t, err)
	assert.Equal(t, "Free", got.Name)
	assert.False(t, got.CustomKeys)
	assert.Equal(t, 25, got.MaxShortURLs)

	// Override ONE field on the org bundle (a superadmin comp): grant custom keys on the free plan.
	yes := true
	require.NoError(t, UpdateBundle(ctx, orgBundle, &Bundle{CustomKeys: &yes}))
	got, err = ForOrg(ctx, orgID)
	require.NoError(t, err)
	assert.True(t, got.CustomKeys, "override beats the plan default")
	assert.Equal(t, 25, got.MaxShortURLs, "un-overridden field still inherits")

	// Change the plan to Pro: inherited values follow (10000 URLs), the explicit override survives.
	got, err = ChangeOrgPlan(ctx, orgID, 2)
	require.NoError(t, err)
	assert.Equal(t, "Pro", got.Name)
	assert.Equal(t, 10000, got.MaxShortURLs, "inherited value follows the new tier")
	assert.True(t, got.CustomKeys, "explicit override is preserved across a plan change")

	// Clear the override (nil = re-inherit): custom keys now comes from the Pro default (true anyway),
	// but max_short_urls proves inheritance is live.
	require.NoError(t, UpdateBundle(ctx, orgBundle, &Bundle{}))
	b, err := GetBundle(ctx, orgBundle)
	require.NoError(t, err)
	assert.Nil(t, b.CustomKeys, "override cleared to inherit")

	// Member override: deny smart routing for this one member even though the Pro org has it.
	no := false
	require.NoError(t, UpdateBundle(ctx, memBundle, &Bundle{SmartRouting: &no}))
	mem, err := ForMember(ctx, orgID, custID)
	require.NoError(t, err)
	assert.False(t, mem.SmartRouting, "member override (deny) beats the org/plan grant")
	org, err := ForOrg(ctx, orgID)
	require.NoError(t, err)
	assert.True(t, org.SmartRouting, "the org itself still has it")

	// Independent (org-less) user with no personal override inherits the def:usr:0 free defaults.
	cust, err := ForCustomer(ctx, custID)
	require.NoError(t, err)
	assert.Equal(t, 25, cust.MaxShortURLs)
	assert.False(t, cust.CustomKeys)

	// Anonymous floor is locked down.
	anon, err := ForAnon(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, anon.MaxShortURLs)
	assert.False(t, anon.CustomKeys)
}
