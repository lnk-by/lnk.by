package organization

import (
	"context"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/stretchr/testify/assert"
)

// SetExpectedCountry validates (and normalizes) before touching the DB, so these rejection cases are
// a pure unit test: a malformed or unknown code never reaches a connection. "ZZ"/"XX" are well-formed
// 2-letter codes but not real countries (no country_count column), so they must be rejected too.
func TestSetExpectedCountryRejectsInvalid(t *testing.T) {
	ctx := context.Background()
	id := uuid.Must(uuid.NewV4())
	for _, bad := range []string{"USA", "U", "12", "U1", "U.", "israel", "ZZ", "XX", "UK"} {
		err := SetExpectedCountry(ctx, id, bad)
		assert.ErrorIsf(t, err, service.ErrValidation, "input %q should be rejected as invalid", bad)
	}
}
