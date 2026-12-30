package platformrole

import (
	"context"
	"testing"
	"time"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/sealedcontext"
	testdb "github.com/lnk.by/shared/test/db"
	testsvc "github.com/lnk.by/shared/test/service"
	"github.com/lnk.by/shared/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var inviteTables = []string{"customer", "platform_role", "sealed_context", "platform_setting"}

func TestEmailRequired(t *testing.T) {
	testdb.WithTables(t, inviteTables, func() {
		ctx := context.Background()
		root := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "root@x.io", Name: "Root"})

		_, err := AddByEmail(ctx, root.ID, "   ")
		assert.ErrorIs(t, err, service.ErrValidation)
		_, err = Invite(ctx, root.ID, "")
		assert.ErrorIs(t, err, service.ErrValidation)

		pend, err := ListPendingInvites(ctx)
		require.NoError(t, err)
		assert.Empty(t, pend, "nothing was minted")
	})
}

func TestInactiveAccountIsNotGrantedByEmail(t *testing.T) {
	testdb.WithTables(t, inviteTables, func() {
		ctx := context.Background()
		root := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "root@x.io", Name: "Root"})
		blocked := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "blk@x.io", Name: "Blk", Status: utils.StatusBlocked})

		// A non-active account is invisible to the by-email lookups.
		assert.ErrorIs(t, GrantByEmail(ctx, "blk@x.io"), service.ErrNotFound)
		r, err := AddByEmail(ctx, root.ID, "blk@x.io")
		require.NoError(t, err)
		assert.Equal(t, "invited", r.Status, "falls back to an invitation instead of elevating a blocked account")

		roles, err := Roles(ctx, blocked.ID)
		require.NoError(t, err)
		assert.Empty(t, roles)
	})
}

func TestListSuperadmins(t *testing.T) {
	testdb.WithTables(t, inviteTables, func() {
		ctx := context.Background()
		list, err := ListSuperadmins(ctx)
		require.NoError(t, err)
		assert.Empty(t, list)

		zed := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "zed@x.io", Name: "Zed"})
		amy := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "amy@x.io", Name: "Amy"})
		testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "plain@x.io", Name: "Plain"})
		require.NoError(t, Grant(ctx, zed.ID))
		require.NoError(t, Grant(ctx, amy.ID))

		list, err = ListSuperadmins(ctx)
		require.NoError(t, err)
		require.Len(t, list, 2, "non-superadmins are excluded")
		assert.Equal(t, Superadmin{CustomerID: amy.ID, Email: "amy@x.io", Name: "Amy"}, *list[0], "ordered by email")
		assert.Equal(t, zed.ID, list[1].CustomerID)
	})
}

func TestDescribeAndCancelInvite(t *testing.T) {
	testdb.WithTables(t, inviteTables, func() {
		ctx := context.Background()
		root := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "root@x.io", Name: "Root"})

		token, err := Invite(ctx, root.ID, "  invitee@x.io ")
		require.NoError(t, err)
		email, expired, err := DescribeInvite(ctx, token)
		require.NoError(t, err)
		assert.Equal(t, "invitee@x.io", email, "email is trimmed before binding")
		assert.False(t, expired)

		require.NoError(t, CancelInvite(ctx, token))
		_, _, err = DescribeInvite(ctx, token)
		assert.ErrorIs(t, err, sealedcontext.ErrNotFound)
		assert.ErrorIs(t, CancelInvite(ctx, token), sealedcontext.ErrNotFound)

		invitee := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "invitee@x.io", Name: "I"})
		assert.ErrorIs(t, AcceptInvite(ctx, token, invitee.ID, "invitee@x.io"), sealedcontext.ErrNotFound)
		roles, err := Roles(ctx, invitee.ID)
		require.NoError(t, err)
		assert.Empty(t, roles, "a cancelled invite grants nothing")

		_, _, err = DescribeInvite(ctx, "no-such-token")
		assert.ErrorIs(t, err, sealedcontext.ErrNotFound)
	})
}

func TestExpiredInvite(t *testing.T) {
	testdb.WithTables(t, inviteTables, func() {
		ctx := context.Background()
		root := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "root@x.io", Name: "Root"})
		email := "late@x.io"
		token, err := sealedcontext.Mint(ctx, sealedcontext.KindSuperadminInvite, map[string]any{}, &email, nil, &root.ID, -time.Hour, 1)
		require.NoError(t, err)

		got, expired, err := DescribeInvite(ctx, token)
		require.NoError(t, err)
		assert.Equal(t, email, got)
		assert.True(t, expired)

		pend, err := ListPendingInvites(ctx)
		require.NoError(t, err)
		assert.Empty(t, pend, "expired invites are not pending")

		late := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: email, Name: "Late"})
		assert.ErrorIs(t, AcceptInvite(ctx, token, late.ID, email), sealedcontext.ErrExpired)
		roles, err := Roles(ctx, late.ID)
		require.NoError(t, err)
		assert.Empty(t, roles)
	})
}

// A token of another kind (an org invite) must not elevate anyone, and since the failed accept rolls
// back, the org invite keeps its use.
func TestAcceptRejectsOtherKinds(t *testing.T) {
	testdb.WithTables(t, inviteTables, func() {
		ctx := context.Background()
		root := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: "root@x.io", Name: "Root"})
		email := "member@x.io"
		token, err := sealedcontext.Mint(ctx, sealedcontext.KindOrgInvite, map[string]any{"role": "member"}, &email, nil, &root.ID, time.Hour, 1)
		require.NoError(t, err)

		_, _, err = DescribeInvite(ctx, token)
		assert.ErrorIs(t, err, sealedcontext.ErrNotFound)

		member := testsvc.Create(t, customer.CreateSQL, &customer.Customer{Email: email, Name: "M"})
		assert.ErrorIs(t, AcceptInvite(ctx, token, member.ID, email), sealedcontext.ErrNotFound)
		roles, err := Roles(ctx, member.ID)
		require.NoError(t, err)
		assert.Empty(t, roles)

		sc, err := sealedcontext.Get(ctx, token)
		require.NoError(t, err)
		assert.Zero(t, sc.UsedCount, "the rejected accept must not burn the org invite")

		pend, err := ListPendingInvites(ctx)
		require.NoError(t, err)
		assert.Empty(t, pend, "org invites are not listed as superadmin invites")
	})
}
