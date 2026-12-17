package organization

import (
	"context"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/stretchr/testify/assert"
)

func TestIsAlpha(t *testing.T) {
	assert.True(t, isAlpha("US"))
	assert.True(t, isAlpha("us"))
	assert.True(t, isAlpha("Il"))
	assert.False(t, isAlpha("U1"))
	assert.False(t, isAlpha("U-"))
	assert.False(t, isAlpha("1"))
}

// SetExpectedCountry validates (and normalizes) before touching the DB, so these rejection cases are
// a pure unit test: a malformed code never reaches a connection.
func TestSetExpectedCountryRejectsInvalid(t *testing.T) {
	ctx := context.Background()
	id := uuid.Must(uuid.NewV4())
	for _, bad := range []string{"USA", "U", "12", "U1", "U.", "israel"} {
		err := SetExpectedCountry(ctx, id, bad)
		assert.ErrorIsf(t, err, service.ErrValidation, "input %q should be rejected as invalid", bad)
	}
}
