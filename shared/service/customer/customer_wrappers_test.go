package customer

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingReader always errors, to exercise the request-body read-error path.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read boom") }
func (failingReader) Close() error             { return nil }

func TestCreateFromReqBody(t *testing.T) {
	db.WithTable(t, "customer", func() {
		body := io.NopCloser(strings.NewReader(`{"email":"a@b.com","name":"A"}`))
		c, err := service.CreateFromReqBody(context.Background(), CreateSQL, body)
		require.NoError(t, err)
		assert.Equal(t, "A", c.Name)
		assert.Equal(t, "a@b.com", c.Email)
	})
}

func TestCreateFromReqBodyReadError(t *testing.T) {
	_, err := service.CreateFromReqBody(context.Background(), CreateSQL, failingReader{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read request body")
}

func TestUpdateFromReqBody(t *testing.T) {
	db.WithTable(t, "customer", func() {
		created, err := service.Create(context.Background(), CreateSQL, []byte(`{"email":"a@b.com","name":"A"}`))
		require.NoError(t, err)

		body := io.NopCloser(strings.NewReader(`{"email":"a2@b.com","name":"A2","status":"active"}`))
		updated, err := service.UpdateFromReqBody(context.Background(), UpdateSQL, created.ID.String(), body, nil,
			func(id uuid.UUID, c *Customer) error { return nil })
		require.NoError(t, err)
		assert.Equal(t, created.ID, updated.ID)
		assert.Equal(t, "A2", updated.Name)
		assert.Equal(t, "a2@b.com", updated.Email)
	})
}

func TestUpdateFromReqBodyReadError(t *testing.T) {
	_, err := service.UpdateFromReqBody(context.Background(), UpdateSQL, uuid.Must(uuid.NewV4()).String(), failingReader{}, nil,
		func(id uuid.UUID, c *Customer) error { return nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read request body")
}
