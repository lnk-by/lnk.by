package audit

import (
	"context"
	"strings"

	"github.com/lnk.by/shared/service/notify"
)

// activityActions are the organization actions also published as org.activity notifications
// (docs/AUDIT.md, "Notifications"): who joins, leaves or gets which role, API tokens, and changes to the
// organization's status, settings, limits and plan. A prefix ends with ".".
var activityActions = []string{
	"member.",
	"api_token.",
	"org.status_changed", "org.settings_changed", "org.entitlements_changed", "org.content_moved",
	"plan.changed",
	"subscription.canceled", "subscription.resumed", "subscription.renewal_failed",
}

func isActivity(action string) bool {
	for _, a := range activityActions {
		if action == a || strings.HasSuffix(a, ".") && strings.HasPrefix(action, a) {
			return true
		}
	}
	return false
}

// publishActivity records e's org.activity event with q, so it exists only if the entry (and, inside a
// transaction, the change) does. Nothing is written unless a subscription of the organization listens.
// The client IP and user agent stay in the audit log: they are personal data a webhook doesn't need.
func publishActivity(ctx context.Context, q Execer, e *Entry) error {
	d := activityData(e)
	if d == nil {
		return nil
	}
	ev, err := notify.NewEvent(notify.TypeOrgActivity, *e.OrgID, "/audit/"+e.ID.String(), *d)
	if err != nil {
		return err
	}
	ev.Time = e.OccurredAt.UTC()
	return notify.PublishTx(ctx, q, ev)
}

// activityData is e's org.activity payload, or nil when e is not an organization's activity.
func activityData(e *Entry) *notify.ActivityData {
	if e.OrgID == nil || !isActivity(e.Action) {
		return nil
	}
	d := &notify.ActivityData{Action: e.Action, Result: e.Result, ActorKind: string(e.ActorKind)}
	if e.ActorID != nil || e.ActorEmail != "" || e.TokenName != "" || e.ActorSystem != "" {
		a := &notify.Actor{Email: e.ActorEmail}
		if e.ActorID != nil {
			a.ID = e.ActorID.String()
		}
		switch {
		case e.TokenName != "":
			a.Name = "API token " + e.TokenName
		case e.ActorSystem != "":
			a.Name = e.ActorSystem
		}
		d.Actor = a
	}
	if e.ObjectType != "" {
		d.Object = &notify.ActivityObject{Type: e.ObjectType, ID: e.ObjectID, Label: e.ObjectLabel}
	}
	if len(e.Changes) > 0 {
		d.Changes = make(map[string]notify.ActivityChange, len(e.Changes))
		for k, c := range e.Changes {
			d.Changes[k] = notify.ActivityChange{Before: c.Before, After: c.After, Note: c.Note}
		}
	}
	return d
}
