package service

import (
	"context"
	"encoding/base64"
	"io"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func bearerWithSub(sub string) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"` + sub + `"}`))
	return "Bearer header." + payload + ".signature"
}

func TestGetUUIDFromAuthorization(t *testing.T) {
	id := UUID()
	got := GetUUIDFromAuthorization(bearerWithSub(id.String()))
	require.NotNil(t, got)
	assert.Equal(t, id, *got)

	assert.Nil(t, GetUUIDFromAuthorization(""))                 // no header
	assert.Nil(t, GetUUIDFromAuthorization("Bearer not.a.jwt")) // undecodable payload
	assert.Nil(t, GetUUIDFromAuthorization("Bearer two.parts")) // wrong segment count
	assert.Nil(t, GetUUIDFromAuthorization(bearerWithSub("")))  // sub empty -> not a uuid
}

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
		io.NopCloser(strings.NewReader(`{"name":"beta"}`)), func(id uuid.UUID, e *testThing) error { return nil })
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
