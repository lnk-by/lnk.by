package service

import (
	"encoding/json"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/stretchr/testify/assert"
)

func Create[T service.Creatable](t *testing.T, createSQL service.CreateSQL[T], entity T) T {
	value, err := service.Create(t.Context(), createSQL, marshal(t, entity))
	assert.NoError(t, err)

	return value
}

// A nil scope disables the authorization filter (superadmin-equivalent), so these
// helpers exercise CRUD mechanics without needing a membership context. Scope
// enforcement is covered by dedicated tests that pass a concrete scope.
func Retrieve[K any, T service.Retrievable[K]](t *testing.T, retrieveSQL service.RetrieveSQL[T], id string) T {
	value, err := service.Retrieve(t.Context(), retrieveSQL, id, nil, func(t T) (T, error) { return t, nil })
	assert.NoError(t, err)

	return value
}

func Update[K any, T service.Updatable[K]](t *testing.T, updateSQL service.UpdateSQL[T], id string, entity T) T {
	value, err := service.Update(t.Context(), updateSQL, id, marshal(t, entity), nil, func(id K, t T) error { return nil })
	assert.NoError(t, err)

	return value
}

func Delete[K any, T service.Identifiable[K]](t *testing.T, deleteSQL service.DeleteSQL[T], id string) {
	err := service.Delete(t.Context(), deleteSQL, id, nil, func(id K) error { return nil })
	assert.NoError(t, err)
}

// DeleteScoped exercises the two-scope delete (org scope + owner scope); nil disables a filter.
func DeleteScoped[K any, T service.Identifiable[K]](t *testing.T, deleteSQL service.DeleteSQL[T], id string, scope, ownerScope *uuid.UUID) {
	err := service.DeleteScoped(t.Context(), deleteSQL, id, scope, ownerScope, func(id K) error { return nil })
	assert.NoError(t, err)
}

func List[K any, T service.Retrievable[K]](t *testing.T, listSQL service.ListSQL[T], scope *uuid.UUID, offset int, limit int) []T {
	value, err := service.List(t.Context(), listSQL, scope, offset, limit, func(t T) (T, error) { return t, nil })
	assert.NoError(t, err)

	return value
}

func marshal(t *testing.T, entity any) []byte {
	bytes, err := json.Marshal(entity)
	assert.NoError(t, err)

	return bytes
}
