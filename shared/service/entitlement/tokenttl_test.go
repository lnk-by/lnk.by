package entitlement

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseTokenTTLs(t *testing.T) {
	ttls, err := ParseTokenTTLs(" 24H, 7d ,never")
	require.NoError(t, err)
	assert.Equal(t, []TokenTTL{{"24h", 24 * time.Hour}, {"7d", 7 * 24 * time.Hour}, {"never", 0}}, ttls)

	s, err := NormalizeTokenTTLs("30D,090d")
	require.NoError(t, err)
	assert.Equal(t, "30d,90d", s)

	for _, bad := range []string{"", " , ", "0d", "-1h", "3651d", "87601h", "30", "30w", "d", "forever", "30d,30d", "1d,24h,1d"} {
		_, err := ParseTokenTTLs(bad)
		assert.Error(t, err, bad)
	}
	_, err = ParseTokenTTLs("1d,24h") // the same length, written two ways, is allowed
	assert.NoError(t, err)
}
