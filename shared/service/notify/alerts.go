package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/service/notify/internal/store"
)

// System alerts (docs/INBOX.md): rules outside this module report the conditions they find; SyncAlerts
// keeps one alert per organization × key × subject, raises new ones (a system.alert event: the inbox and
// the organization's subscriptions), resolves the ones that cleared and re-raises after a cool-down.

// Severities.
const (
	SeverityInfo    = "info"
	SeverityWarning = "warning"
	SeverityProblem = "problem"
)

// Audiences of an organization's alert or inbox item.
const (
	AudienceAdmins  = "admins"
	AudienceMembers = "members"
	AudienceUser    = "user"
	// AudienceUserAdmins: one user (e.g. a token's owner) with the organization's admins in copy.
	AudienceUserAdmins = "user_admins"
	AudienceEveryone   = "everyone" // announcements only
)

// AlertCooldown: a condition that comes back within this time after it was resolved reopens the alert
// quietly; later it is raised again (a new item and event).
var AlertCooldown = 24 * time.Hour

// Alert is a condition a rule found.
type Alert struct {
	OrgID    uuid.UUID
	Key      string     // the rule's key, e.g. "router.dead_target"
	Subject  string     // what it is about within the organization; "" = the organization
	Severity string     // SeverityInfo | SeverityWarning | SeverityProblem
	Audience string     // AudienceAdmins | AudienceMembers | AudienceUser | AudienceUserAdmins
	UserID   *uuid.UUID // AudienceUser, AudienceUserAdmins
	Title    string     // English, short
	Body     string     // English, one line
	Link     string     // in-app route to the fix
	Params   map[string]any
}

func (a *Alert) validate() error {
	switch {
	case a.OrgID == uuid.Nil:
		return fmt.Errorf("alert %s: organization required", a.Key)
	case a.Title == "":
		return fmt.Errorf("alert %s: title required", a.Key)
	case a.Severity != SeverityInfo && a.Severity != SeverityWarning && a.Severity != SeverityProblem:
		return fmt.Errorf("alert %s: bad severity %q", a.Key, a.Severity)
	case a.Audience != AudienceAdmins && a.Audience != AudienceMembers && a.Audience != AudienceUser && a.Audience != AudienceUserAdmins:
		return fmt.Errorf("alert %s: bad audience %q", a.Key, a.Audience)
	case (a.Audience == AudienceUser || a.Audience == AudienceUserAdmins) != (a.UserID != nil):
		return fmt.Errorf("alert %s: a user is required exactly for audiences %q and %q", a.Key, AudienceUser, AudienceUserAdmins)
	case len(a.Subject) > 128:
		return fmt.Errorf("alert %s: subject too long", a.Key)
	}
	return nil
}

// SyncResult counts what a SyncAlerts call changed.
type SyncResult struct {
	Raised   int // new or raised again: an inbox item and a system.alert event each
	Reopened int // came back within the cool-down: the old item, no notification
	Resolved int
	Open     int // open after the call
}

// SyncAlerts makes the stored alerts of key match current, the conditions a rule run found now (all of
// the key's conditions, every organization): new ones are raised, open ones not in current are resolved.
// Runs of the same key are serialized, so several servers may run the rules.
func SyncAlerts(ctx context.Context, now time.Time, key string, current []Alert) (SyncResult, error) {
	return syncKey(ctx, now, nil, key, current)
}

// SyncOrgAlerts is SyncAlerts for one organization: current is the complete set of the key's conditions of
// org, and only org's stored alerts are raised, refreshed or resolved — other organizations' alerts of the
// key are left alone. The instant re-check after a user's action uses it (alerts.Touch, docs/INBOX.md); it
// takes the same per-key lock as SyncAlerts, so it never races the periodic run.
func SyncOrgAlerts(ctx context.Context, now time.Time, org uuid.UUID, key string, current []Alert) (SyncResult, error) {
	if org == uuid.Nil {
		return SyncResult{}, fmt.Errorf("alert sync of %q: organization required", key)
	}
	return syncKey(ctx, now, &org, key, current)
}

// syncKey syncs key's alerts of org (nil: every organization).
func syncKey(ctx context.Context, now time.Time, org *uuid.UUID, key string, current []Alert) (SyncResult, error) {
	var res SyncResult
	now = now.UTC().Truncate(time.Millisecond)
	type id struct {
		org     uuid.UUID
		subject string
	}
	want := make(map[id]*Alert, len(current))
	for i := range current {
		a := &current[i]
		if a.Key != key {
			return res, fmt.Errorf("alert key %q given to the sync of %q", a.Key, key)
		}
		if err := a.validate(); err != nil {
			return res, err
		}
		if org != nil && a.OrgID != *org {
			return res, fmt.Errorf("alert %s of organization %s given to the sync of organization %s", key, a.OrgID, *org)
		}
		if _, dup := want[id{a.OrgID, a.Subject}]; !dup {
			want[id{a.OrgID, a.Subject}] = a
		}
	}
	err := store.InTx(ctx, func(tx pgx.Tx) error {
		if err := store.LockAlertKey(ctx, tx, key); err != nil {
			return err
		}
		stored, err := store.AlertsOfOrgKey(ctx, tx, org, key)
		if err != nil {
			return err
		}
		have := make(map[id]store.Alert, len(stored))
		for _, s := range stored {
			have[id{s.OrgID, s.Subject}] = s
		}
		for k, a := range want {
			row, err := toRow(a, now)
			if err != nil {
				return err
			}
			old, exists := have[k]
			switch {
			case exists && old.ResolvedAt == nil:
				row.ID = old.ID
				if err := store.RefreshAlert(ctx, tx, row, false); err != nil {
					return err
				}
			case exists && now.Sub(*old.ResolvedAt) < AlertCooldown:
				row.ID = old.ID
				if err := store.RefreshAlert(ctx, tx, row, true); err != nil {
					return err
				}
				res.Reopened++
			default:
				if err := store.RaiseAlert(ctx, tx, row); err != nil {
					return err
				}
				if err := publishAlert(ctx, tx, row, a.Params); err != nil {
					return err
				}
				res.Raised++
			}
			res.Open++
		}
		for k, s := range have {
			if _, still := want[k]; still || s.ResolvedAt != nil {
				continue
			}
			if err := store.ResolveAlert(ctx, tx, s.ID, now); err != nil {
				return err
			}
			res.Resolved++
		}
		return nil
	})
	return res, err
}

func toRow(a *Alert, now time.Time) (*store.Alert, error) {
	params := []byte("{}")
	if len(a.Params) > 0 {
		var err error
		if params, err = json.Marshal(a.Params); err != nil {
			return nil, fmt.Errorf("alert %s: bad params: %w", a.Key, err)
		}
	}
	return &store.Alert{
		ID: uuid.Must(uuid.NewV4()), OrgID: a.OrgID, Key: a.Key, Subject: a.Subject, Severity: a.Severity, Audience: a.Audience,
		UserID: a.UserID, Title: a.Title, Body: a.Body, Link: a.Link, Params: compactJSON(params), RaisedAt: now, SeenAt: now,
	}, nil
}

func compactJSON(b []byte) []byte {
	var out bytes.Buffer
	if json.Compact(&out, b) != nil {
		return b
	}
	return out.Bytes()
}

// publishAlert writes the system.alert event of a raised alert into the outbox, in the same transaction.
func publishAlert(ctx context.Context, tx pgx.Tx, a *store.Alert, params map[string]any) error {
	data := AlertData{
		AlertID: a.ID.String(), Key: a.Key, Subject: a.Subject, Severity: a.Severity, Audience: a.Audience,
		Title: a.Title, Body: a.Body, Link: a.Link, URL: appURL(a.Link), Params: params,
	}
	if a.UserID != nil {
		data.UserID = a.UserID.String()
	}
	e, err := NewEvent(TypeSystemAlert, a.OrgID, "/alerts/"+a.Key, data)
	if err != nil {
		return err
	}
	e.Time = a.RaisedAt
	return PublishTx(ctx, tx, e)
}

// appURL makes an in-app route absolute with APP_BASE_URL (its first entry), or "" when it isn't set.
func appURL(link string) string {
	base, _, _ := strings.Cut(os.Getenv("APP_BASE_URL"), ",")
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" || link == "" || !strings.HasPrefix(link, "/") {
		return ""
	}
	return base + link
}
