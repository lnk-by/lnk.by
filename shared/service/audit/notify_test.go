package audit

import (
	"context"
	"encoding/json"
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

// An organization's team and access changes are published as org.activity, only when a subscription
// listens; other actions and platform entries are not. (Counted through notify's public API: only the
// notify package touches its schema.)
func TestActivityPublished(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org, user := newID(), newID()
		pending := func() int {
			p, err := notify.Pending(ctx, org)
			require.NoError(t, err)
			return p[notify.TypeOrgActivity]
		}
		role := Entry{OrgID: &org, Action: "member.role_changed", ObjectType: "member", ObjectID: "m1", ObjectLabel: "ada@example.com",
			Changes: map[string]Change{"role": {Before: "member", After: "admin"}}}
		Log(userCtx(user, "maria@example.com"), role)
		assert.Equal(t, 0, pending(), "nobody listens")

		_, err := notify.CreateSubscription(ctx, org, nil, notify.SubscriptionInput{Name: "security", EventTypes: []string{notify.TypeOrgActivity},
			Preset: notify.PresetGeneric, Target: notify.Target{URL: "https://example.com/hook"}})
		require.NoError(t, err)
		defer func() { _ = notify.DeleteOrg(ctx, org) }()

		Log(userCtx(user, "maria@example.com"), role)
		Log(userCtx(user, "maria@example.com"), Entry{OrgID: &org, Action: "link.created", ObjectType: "link", ObjectID: "abc"})
		Log(userCtx(user, "maria@example.com"), Entry{Action: "superadmin.granted", ObjectType: "user", ObjectID: "x"})
		assert.Equal(t, 1, pending(), "only the org's member change")
	})
}

// The org.activity payload: the action, its actor, object and changes, but not the client IP.
func TestActivityData(t *testing.T) {
	org, user := newID(), newID()
	e := Entry{OrgID: &org, Action: "member.role_changed", Result: "success", ActorKind: ActorUser, ActorID: &user,
		ActorEmail: "maria@example.com", ClientIP: "203.0.113.7", UserAgent: "test-agent",
		ObjectType: "member", ObjectID: "m1", ObjectLabel: "ada@example.com",
		Changes: map[string]Change{"role": {Before: "member", After: "admin"}}}
	d := activityData(&e)
	require.NotNil(t, d)
	assert.Equal(t, "member.role_changed", d.Action)
	assert.Equal(t, "success", d.Result)
	assert.Equal(t, "maria@example.com", d.Actor.Email)
	assert.Equal(t, user.String(), d.Actor.ID)
	assert.Equal(t, "ada@example.com", d.Object.Label)
	assert.Equal(t, "admin", d.Changes["role"].After)
	b, err := json.Marshal(d)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "203.0.113.7", "the client IP stays in the audit log")
	assert.NotContains(t, string(b), "test-agent")

	assert.Nil(t, activityData(&Entry{OrgID: &org, Action: "link.created"}), "not an activity")
	assert.Nil(t, activityData(&Entry{Action: "member.added"}), "a platform entry")
}
