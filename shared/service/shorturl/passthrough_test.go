package shorturl

import (
	"context"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/test/db"
)

// A qr ref that isn't a valid ref at all is unknown without a DB lookup; a valid one is looked up
// among the link's own QR codes only.
func TestHasQRRef(t *testing.T) {
	db.WithTables(t, append([]string{"qr_code"}, statsTables...), func() {
		ctx := context.Background()
		su, err := CreateShortURL(ctx, []byte(`{"target":"https://example.com/q","utmPassthrough":"on"}`), nil, nil)
		require.NoError(t, err)
		other, err := CreateShortURL(ctx, []byte(`{"target":"https://example.com/o"}`), nil, nil)
		require.NoError(t, err)
		_, err = CreateQRCode(ctx, su.Key, "poster", "Poster", nil, true)
		require.NoError(t, err)

		assert.True(t, HasQRRef(ctx, su.Key, "poster"))
		assert.False(t, HasQRRef(ctx, other.Key, "poster"), "another link's ref")
		assert.False(t, HasQRRef(ctx, su.Key, "flyer"))
		for _, bad := range []string{"", "Poster!", "a b", "'; DROP TABLE qr_code; --"} {
			assert.Falsef(t, HasQRRef(ctx, su.Key, bad), "invalid ref %q", bad)
		}

		// end to end on the link: a known ref becomes the source; an invalid one only the medium
		got, err := service.Retrieve(ctx, RetrieveSQL, su.Key, nil, func(u *ShortURL) (*ShortURL, error) { return u, nil })
		require.NoError(t, err)
		require.True(t, got.ForwardsParams())
		assert.Equal(t, "https://example.com/q?utm_medium=qr&utm_source=poster", got.WithForwardedParams(ctx, got.Target, url.Values{"qr": {"poster"}}))
		assert.Equal(t, "https://example.com/q?utm_medium=qr", got.WithForwardedParams(ctx, got.Target, url.Values{"qr": {"bad ref!"}}))
		assert.Equal(t, "https://example.com/q", got.WithForwardedParams(ctx, got.Target, nil))

		off, err := service.Retrieve(ctx, RetrieveSQL, other.Key, nil, func(u *ShortURL) (*ShortURL, error) { return u, nil })
		require.NoError(t, err)
		assert.False(t, off.ForwardsParams(), "no org, no setting → off")
		assert.Equal(t, "https://example.com/o", off.WithForwardedParams(ctx, off.Target, url.Values{"utm_source": {"x"}}))
	})
}
