package service

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToUUID(t *testing.T) {
	id := UUID()
	got := ToUUID(id.String())
	require.NotNil(t, got)
	assert.Equal(t, id, *got)

	assert.Nil(t, ToUUID(""))
	assert.Nil(t, ToUUID("not-a-uuid"))
}

func TestCreateAndUpdateFromReqBody(t *testing.T) {
	ctx := context.Background()
	cleanThings(t)
	defer cleanThings(t)

	created, err := CreateFromReqBody(ctx, thingCreateSQL, io.NopCloser(strings.NewReader(`{"name":"alpha"}`)))
	require.NoError(t, err)
	assert.Equal(t, "alpha", created.Name)

	updated, err := UpdateFromReqBody(ctx, thingUpdateSQL, created.ID.String(),
		io.NopCloser(strings.NewReader(`{"name":"beta"}`)), nil, func(id uuid.UUID, e *testThing) error { return nil })
	require.NoError(t, err)
	assert.Equal(t, "beta", updated.Name)
}

// thingRetrieveByNameSQL uses a %[1]s arg so RetrieveValue's Sprintf branch runs.
var thingRetrieveByNameSQL RetrieveSQL[*testThing] = "SELECT id, name FROM test_thing WHERE id = $1 AND name = '%[1]s'"

func TestRetrieveValueWithArgs(t *testing.T) {
	ctx := context.Background()
	cleanThings(t)
	defer cleanThings(t)

	created, err := Create(ctx, thingCreateSQL, []byte(`{"name":"gamma"}`))
	require.NoError(t, err)

	got, err := RetrieveValue(ctx, thingRetrieveByNameSQL, created.ID.String(), created.Name)
	require.NoError(t, err)
	assert.Equal(t, "gamma", got.Name)
}
