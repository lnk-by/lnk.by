package settings

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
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

func TestSettingsStore(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "platform_setting"}, func() {
		ctx := context.Background()

		// Unset → catalog default (org invite TTL default is 168h).
		assert.Equal(t, 168*time.Hour, Duration(ctx, KeyInviteTTLOrg))
		assert.Equal(t, 12*time.Hour, Duration(ctx, KeyInviteTTLSuperadmin))
		assert.True(t, Bool(ctx, KeyURLScreening)) // default "on"

		// Override persists and wins over the default.
		require.NoError(t, Set(ctx, KeyInviteTTLSuperadmin, "6h", uuid.Nil))
		assert.Equal(t, 6*time.Hour, Duration(ctx, KeyInviteTTLSuperadmin))

		// Validation: bad duration and unknown key are rejected.
		assert.ErrorIs(t, Set(ctx, KeyInviteTTLSuperadmin, "soon", uuid.Nil), service.ErrValidation)
		assert.ErrorIs(t, Set(ctx, "no.such.key", "x", uuid.Nil), service.ErrValidation)
		assert.ErrorIs(t, Set(ctx, KeySupportEmail, "not-an-email", uuid.Nil), service.ErrValidation)

		// List reports the override source and every catalog key.
		items, err := List(ctx)
		require.NoError(t, err)
		visible := 0
		for _, d := range Catalog {
			if !d.Hidden {
				visible++
			}
		}
		assert.Len(t, items, visible, "hidden settings (own screens) are not listed")
		assert.True(t, IsHidden(KeyProviderRules))
		require.Error(t, Set(ctx, KeyProviderRules, "{", uuid.Nil), "a JSON setting must be JSON")
		bySource := map[string]string{}
		for _, it := range items {
			bySource[it.Key] = it.Source
		}
		assert.Equal(t, "db", bySource[KeyInviteTTLSuperadmin]) // we set it above
		assert.Equal(t, "default", bySource[KeyInviteTTLOrg])   // untouched
	})
}
