package customer

import (
	"context"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/stretchr/testify/assert"
)

// These exercise the service layer's typed error paths directly (not via the
// test helpers, which assert success). They rely on the embedded Postgres
// started by TestMain in customer_test.go.

func TestCreateInvalidJSON(t *testing.T) {
	_, err := service.Create(context.Background(), CreateSQL, []byte("{ not valid json"))
	assert.ErrorIs(t, err, service.ErrInvalidInput)
}

func TestCreateValidationError(t *testing.T) {
	// a customer without a name fails validation
	_, err := service.Create(context.Background(), CreateSQL, []byte(`{"email":"x@example.com"}`))
	assert.ErrorIs(t, err, service.ErrValidation)
	assert.ErrorIs(t, err, service.ErrNameRequired) // specific cause preserved via multi-wrap
}

func TestRetrieveNotFound(t *testing.T) {
	id := uuid.Must(uuid.NewV4()).String()
	_, err := service.Retrieve(context.Background(), RetrieveSQL, id, nil, func(c *Customer) (*Customer, error) { return c, nil })
	assert.ErrorIs(t, err, service.ErrNotFound)
}

func TestRetrieveBadID(t *testing.T) {
	_, err := service.Retrieve(context.Background(), RetrieveSQL, "not-a-uuid", nil, func(c *Customer) (*Customer, error) { return c, nil })
	assert.ErrorIs(t, err, service.ErrNotFound)
}

func TestDeleteNotFound(t *testing.T) {
	id := uuid.Must(uuid.NewV4()).String()
	err := service.Delete(context.Background(), DeleteSQL, id, nil, func(id uuid.UUID) error { return nil })
	assert.ErrorIs(t, err, service.ErrNotFound)
}
