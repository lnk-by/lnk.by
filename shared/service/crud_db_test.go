package service

import (
	"context"
	"os"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testThing is a minimal entity used to exercise the generic CRUD directly,
// backed by a throwaway table created in TestMain.
type testThing struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

func (e *testThing) FieldsPtrs() []any { return []any{&e.ID, &e.Name} }
func (e *testThing) FieldsVals() []any { return []any{e.ID, e.Name} }
func (e *testThing) Validate() error {
	if e.Name == "" {
		return ErrNameRequired
	}
	return nil
}
func (e *testThing) Generate() {
	if e.ID == uuid.Nil {
		e.ID = UUID()
	}
}
func (e *testThing) ParseID(s string) (uuid.UUID, error) { return uuid.FromString(s) }
func (e *testThing) WithID(id uuid.UUID)                 { e.ID = id }

var (
	thingCreateSQL   CreateSQL[*testThing]   = "INSERT INTO test_thing (id, name) VALUES ($1, $2)"
	thingRetrieveSQL RetrieveSQL[*testThing] = "SELECT id, name FROM test_thing WHERE id = $1 AND ($2::uuid IS NULL OR id = $2)"
	thingUpdateSQL   UpdateSQL[*testThing]   = "UPDATE test_thing SET name = $2 WHERE id = $1 AND ($3::uuid IS NULL OR id = $3)"
	thingDeleteSQL   DeleteSQL[*testThing]   = "DELETE FROM test_thing WHERE id = $1 AND ($2::uuid IS NULL OR id = $2)"
	thingListSQL     ListSQL[*testThing]     = "SELECT id, name FROM test_thing WHERE ($1::uuid IS NULL OR id = $1) OFFSET $2 LIMIT $3"
)

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			ctx := context.Background()
			stop := testdb.Start(ctx)
			defer stop()

			conn, err := db.Get(ctx)
			if err != nil {
				panic(err)
			}
			if _, err := conn.Exec(ctx, "CREATE TABLE IF NOT EXISTS test_thing (id UUID PRIMARY KEY, name TEXT NOT NULL)"); err != nil {
				panic(err)
			}
			conn.Release()

			return m.Run()
		}(),
	)
}

func cleanThings(t *testing.T) {
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), "TRUNCATE TABLE test_thing")
	require.NoError(t, err)
}

func identity(e *testThing) (*testThing, error) { return e, nil }

func TestCRUDGeneric(t *testing.T) {
	ctx := context.Background()
	cleanThings(t)
	defer cleanThings(t)

	created, err := Create(ctx, thingCreateSQL, []byte(`{"name":"alpha"}`))
	require.NoError(t, err)
	assert.Equal(t, "alpha", created.Name)
	assert.NotEqual(t, uuid.Nil, created.ID)

	got, err := Retrieve(ctx, thingRetrieveSQL, created.ID.String(), nil, identity)
	require.NoError(t, err)
	assert.Equal(t, "alpha", got.Name)

	updated, err := Update(ctx, thingUpdateSQL, created.ID.String(), []byte(`{"name":"beta"}`), nil, func(id uuid.UUID, e *testThing) error { return nil })
	require.NoError(t, err)
	assert.Equal(t, "beta", updated.Name)

	list, err := List(ctx, thingListSQL, nil, 0, 10, identity)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "beta", list[0].Name)

	require.NoError(t, Delete(ctx, thingDeleteSQL, created.ID.String(), nil, func(id uuid.UUID) error { return nil }))

	list, err = List(ctx, thingListSQL, nil, 0, 10, identity)
	require.NoError(t, err)
	assert.Len(t, list, 0)
}

func TestCreateValidationAndInput(t *testing.T) {
	ctx := context.Background()

	_, err := Create(ctx, thingCreateSQL, []byte(`{}`)) // missing name
	assert.ErrorIs(t, err, ErrValidation)
	assert.ErrorIs(t, err, ErrNameRequired)

	_, err = Create(ctx, thingCreateSQL, []byte(`{bad json`))
	assert.ErrorIs(t, err, ErrInvalidInput)
}

func TestRetrieveErrors(t *testing.T) {
	ctx := context.Background()

	_, err := Retrieve(ctx, thingRetrieveSQL, uuid.Must(uuid.NewV4()).String(), nil, identity)
	assert.ErrorIs(t, err, ErrNotFound) // no rows

	_, err = Retrieve(ctx, thingRetrieveSQL, "not-a-uuid", nil, identity)
	assert.ErrorIs(t, err, ErrNotFound) // ParseID failure
}

func TestUpdateDeleteNotFound(t *testing.T) {
	ctx := context.Background()

	_, err := Update(ctx, thingUpdateSQL, uuid.Must(uuid.NewV4()).String(), []byte(`{"name":"x"}`), nil, func(id uuid.UUID, e *testThing) error { return nil })
	assert.ErrorIs(t, err, ErrNotFound)

	err = Delete(ctx, thingDeleteSQL, uuid.Must(uuid.NewV4()).String(), nil, func(id uuid.UUID) error { return nil })
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestCreateDuplicateKeyConflict(t *testing.T) {
	ctx := context.Background()
	cleanThings(t)
	defer cleanThings(t)

	first, err := Create(ctx, thingCreateSQL, []byte(`{"name":"dup"}`))
	require.NoError(t, err)

	// reuse the same id (generateFromIteration=1 keeps the id on the first attempt),
	// so the insert hits the primary-key conflict -> ErrConflict
	dup := &testThing{ID: first.ID, Name: "dup2"}
	_, err = CreateRecord(ctx, thingCreateSQL, dup, 1)
	assert.ErrorIs(t, err, ErrConflict)
}
