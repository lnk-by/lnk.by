package notify

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEventValidate(t *testing.T) {
	good, err := NewEvent(TypeLinkCreated, uuid.Must(uuid.NewV4()), "/shorturls/k", LinkData{Link: Link{Key: "k"}})
	require.NoError(t, err)
	require.NoError(t, good.Validate())

	for name, tc := range map[string]struct {
		mod  func(e *Event)
		want string
	}{
		"no id":         {func(e *Event) { e.ID = "" }, "id is required"},
		"id not a uuid": {func(e *Event) { e.ID = "e1" }, "id must be a UUID"},
		"unknown type":  {func(e *Event) { e.Type = "link.exploded" }, "unknown event type"},
		"no spec":       {func(e *Event) { e.SpecVersion = "" }, "specVersion"},
		"no time":       {func(e *Event) { e.Time = time.Time{} }, "time is required"},
		"no org":        {func(e *Event) { e.OrgID = "" }, "orgId is required"},
		"org not uuid":  {func(e *Event) { e.OrgID = "acme" }, "orgId must be a UUID"},
		"no data":       {func(e *Event) { e.Data = nil }, "valid JSON"},
		"bad data":      {func(e *Event) { e.Data = json.RawMessage(`{"a":`) }, "valid JSON"},
	} {
		e := good
		tc.mod(&e)
		err := e.Validate()
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.want, name)
	}
}

func TestNewEventRefusesUnmarshalableData(t *testing.T) {
	_, err := NewEvent(TypeLinkCreated, uuid.Must(uuid.NewV4()), "/x", map[string]any{"c": make(chan int)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "link.created")
}

func TestFieldsOf(t *testing.T) {
	got := FieldsOf(map[string][]string{"name": {"Ada"}, "tags": {"a", "b"}, "  ": {"dropped"}, " email ": {"a@b.c"}})
	assert.Equal(t, map[string]any{"name": "Ada", "tags": []string{"a", "b"}, "email": "a@b.c"}, got)
}
