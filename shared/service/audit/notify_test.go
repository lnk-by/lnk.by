package audit

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/notify"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestIsActivity(t *testing.T) {
	for _, a := range []string{"member.role_changed", "member.added", "api_token.created", "plan.changed", "org.settings_changed"} {
		assert.True(t, isActivity(a), a)
	}
	for _, a := range []string{"link.created", "org.updated", "auth.login.failed", "api.post", "members.x", "plan.changed.x"} {
		assert.False(t, isActivity(a), a)
	}
}

// recorder is a notify.Publisher that keeps what is published (whether anyone listens is notify's concern,
// tested there; the notify schema is off limits outside its package).
type recorder struct {
	mu     sync.Mutex
	events []notify.Event
}

func (r *recorder) Publish(_ context.Context, e notify.Event, _ ...notify.Option) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return nil
}

func (r *recorder) PublishTx(ctx context.Context, _ notify.Tx, e notify.Event, opts ...notify.Option) error {
	return r.Publish(ctx, e, opts...)
}

// An organization's team and access changes are published as org.activity; other actions and platform
// entries are not.
func TestActivityPublished(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		rec := &recorder{}
		prev := notify.Default
		notify.Default = rec
		defer func() { notify.Default = prev }()

		org, user := newID(), newID()
		ctx := userCtx(user, "maria@example.com")
		Log(ctx, Entry{OrgID: &org, Action: "member.role_changed", ObjectType: "member", ObjectID: "m1", ObjectLabel: "ada@example.com",
			Changes: map[string]Change{"role": {Before: "member", After: "admin"}}})
		Log(ctx, Entry{OrgID: &org, Action: "link.created", ObjectType: "link", ObjectID: "abc"})
		Log(ctx, Entry{Action: "superadmin.granted", ObjectType: "user", ObjectID: "x"})
		require.Len(t, rec.events, 1, "only the org's member change")

		ev := rec.events[0]
		require.NoError(t, ev.Validate())
		assert.Equal(t, notify.TypeOrgActivity, ev.Type)
		assert.Equal(t, org.String(), ev.OrgID)
		var d notify.ActivityData
		require.NoError(t, json.Unmarshal(ev.Data, &d))
		assert.Equal(t, "member.role_changed", d.Action)
		assert.Equal(t, "success", d.Result)
		assert.Equal(t, "maria@example.com", d.Actor.Email)
		assert.Equal(t, "ada@example.com", d.Object.Label)
		assert.Equal(t, "admin", d.Changes["role"].After)
		assert.NotContains(t, string(ev.Data), "203.0.113.7", "the client IP stays in the audit log")
	})
}
