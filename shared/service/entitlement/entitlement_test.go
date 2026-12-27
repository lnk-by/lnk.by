package entitlement

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/lnk.by/shared/service"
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

// The seeded catalog (create.sql) is the ladder the hardcoded version used to hold.
func TestForResolvesSeededCatalog(t *testing.T) {
	ctx := context.Background()

	// free tier (0): bounded, no custom keys
	free, err := For(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, 0, free.Plan)
	assert.Equal(t, "Free", free.Name)
	assert.False(t, free.CustomKeys)
	assert.Equal(t, 25, free.MaxShortURLs)
	assert.Equal(t, 1, free.MaxCampaigns)
	assert.Equal(t, 5, free.MaxURLsPerCampaign)
	assert.Equal(t, 1, free.StatsLevel)
	assert.Equal(t, 1, free.MaxQRCodesPerLink)
	assert.Equal(t, 30, free.PreviewRefreshMinDays)
	for plan, days := range map[int]int{1: 7, 2: 1, 3: 1} {
		e, err := For(ctx, plan)
		require.NoError(t, err)
		assert.Equalf(t, days, e.PreviewRefreshMinDays, "plan %d", plan)
	}
	assert.False(t, free.CustomQRRefs)
	assert.Equal(t, "30d,90d,365d", free.APITokenTTLs)
	assert.False(t, free.QRStats)
	assert.False(t, free.LinkPasswords)
	assert.Equal(t, 1, free.MaxNotificationSubscriptions)
	assert.Equal(t, 30, free.StatsHistoryDays)

	// the top seeded tier unlocks everything
	ent, err := For(ctx, 3)
	require.NoError(t, err)
	assert.True(t, Unlimited(ent.MaxCampaigns))
	assert.True(t, Unlimited(ent.MaxURLsPerCampaign))
	assert.Equal(t, 3, ent.StatsLevel)

	// a paid tier unlocks custom keys
	starter, err := For(ctx, 1)
	require.NoError(t, err)
	assert.True(t, starter.CustomKeys)
	assert.Equal(t, 5, starter.MaxQRCodesPerLink)
	assert.True(t, starter.CustomQRRefs)
	assert.Equal(t, "30d,90d,365d,never", starter.APITokenTTLs)
	assert.True(t, starter.QRStats, "QR statistics from Starter, below statsLevel 3")
	assert.True(t, starter.LinkPasswords, "password-protected links from Starter")
	assert.Equal(t, 5, starter.MaxNotificationSubscriptions)
	assert.Equal(t, 365, starter.StatsHistoryDays)

	// the top seeded tier is unlimited
	top, err := For(ctx, 3)
	require.NoError(t, err)
	assert.True(t, Unlimited(top.MaxShortURLs))
	assert.True(t, Unlimited(top.MaxQRCodesPerLink))
	assert.True(t, Unlimited(top.StatsHistoryDays))

	// a level above the catalog clamps to the top tier but echoes the requested level
	high, err := For(ctx, 99)
	require.NoError(t, err)
	assert.Equal(t, 99, high.Plan)
	assert.True(t, high.CustomKeys)
	assert.True(t, Unlimited(high.MaxShortURLs))
}

// CRUD round-trip for a superadmin-managed tier, kept off the seeded levels so it is isolated.
func TestPlanCRUD(t *testing.T) {
	ctx := context.Background()
	const lvl = 7

	created, err := Create(ctx, Entitlements{Plan: lvl, Name: "Team", PriceCents: 4900, MaxShortURLs: 2500, CustomKeys: true}, Access{}, false)
	require.NoError(t, err)
	assert.Equal(t, "USD", created.Currency) // defaulted

	// duplicate level -> conflict
	_, err = Create(ctx, Entitlements{Plan: lvl, Name: "Dup"}, Access{}, false)
	assert.ErrorIs(t, err, service.ErrConflict)

	// it shows up in the catalog
	all, err := List(ctx)
	require.NoError(t, err)
	assert.True(t, contains(all, lvl), "created plan should be listed")

	// resolve the exact level
	got, err := For(ctx, lvl)
	require.NoError(t, err)
	assert.Equal(t, 2500, got.MaxShortURLs)

	// update it
	_, err = Update(ctx, lvl, Entitlements{Name: "Team", PriceCents: 5900, MaxShortURLs: -1, CustomKeys: true})
	require.NoError(t, err)
	got, err = For(ctx, lvl)
	require.NoError(t, err)
	assert.True(t, Unlimited(got.MaxShortURLs))

	// delete it; afterwards it resolves DOWN to the next lower tier, never failing
	require.NoError(t, Delete(ctx, lvl))
	assert.ErrorIs(t, Delete(ctx, lvl), service.ErrNotFound)
	after, err := For(ctx, lvl)
	require.NoError(t, err)
	assert.Equal(t, lvl, after.Plan)          // echoes requested level
	assert.Equal(t, "Enterprise", after.Name) // clamped down to level 3 (the highest seeded tier below 7)
}

// validation is enforced before any DB write
func TestPlanValidation(t *testing.T) {
	ctx := context.Background()
	_, err := Create(ctx, Entitlements{Plan: -1, Name: "x"}, Access{}, false)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = Create(ctx, Entitlements{Plan: 50, Name: ""}, Access{}, false)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = Create(ctx, Entitlements{Plan: 50, Name: "x", StatsLevel: 9}, Access{}, false) // out of 0..3
	assert.ErrorIs(t, err, service.ErrValidation)

	// updating a non-existent level is a not-found, not a silent create
	_, err = Update(ctx, 500, Entitlements{Name: "ghost"})
	assert.True(t, errors.Is(err, service.ErrNotFound))
}

func TestUnlimited(t *testing.T) {
	assert.True(t, Unlimited(-1))
	assert.False(t, Unlimited(0))
	assert.False(t, Unlimited(25))
}

func contains(plans []Entitlements, level int) bool {
	for _, p := range plans {
		if p.Plan == level {
			return true
		}
	}
	return false
}
