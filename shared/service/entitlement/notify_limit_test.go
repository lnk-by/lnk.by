package entitlement

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
)

// maxNotificationSubscriptions follows the other count limits: -1 is unlimited, 0 is none, below -1 is refused.
func TestValidateMaxNotificationSubscriptions(t *testing.T) {
	for _, n := range []int{-1, 0, 1, 25} {
		require.NoError(t, validate(&Entitlements{Plan: 50, Name: "x", MaxNotificationSubscriptions: n}), n)
	}
	err := validate(&Entitlements{Plan: 50, Name: "x", MaxNotificationSubscriptions: -2})
	assert.ErrorIs(t, err, service.ErrValidation)
	assert.ErrorContains(t, err, "maxNotificationSubscriptions")
}
