package organization

import (
	"context"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/test/db"
)

// An org's link defaults start with UTM passthrough off, round-trip, and an unknown org is not found
// (for both read and write).
func TestLinkSettings(t *testing.T) {
	db.WithTable(t, "organization", func() {
		ctx := context.Background()
		org, err := service.Create(ctx, CreateSQL, []byte(`{"name":"UTM Org"}`))
		require.NoError(t, err)

		ls, err := GetLinkSettings(ctx, org.ID)
		require.NoError(t, err)
		assert.False(t, ls.UTMPassthrough)

		require.NoError(t, SetLinkSettings(ctx, org.ID, LinkSettings{UTMPassthrough: true}))
		ls, err = GetLinkSettings(ctx, org.ID)
		require.NoError(t, err)
		assert.True(t, ls.UTMPassthrough)

		require.NoError(t, SetLinkSettings(ctx, org.ID, LinkSettings{}))
		ls, _ = GetLinkSettings(ctx, org.ID)
		assert.False(t, ls.UTMPassthrough)

		unknown := uuid.Must(uuid.NewV4())
		_, err = GetLinkSettings(ctx, unknown)
		assert.ErrorIs(t, err, service.ErrNotFound)
		assert.ErrorIs(t, SetLinkSettings(ctx, unknown, LinkSettings{UTMPassthrough: true}), service.ErrNotFound)
	})
}
