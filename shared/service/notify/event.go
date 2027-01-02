// Package notify is the notification service: events published by other parts of the application are
// delivered to webhooks and chat tools (Slack, Microsoft Teams, Telegram, Discord) chosen per
// organization, filtered by CEL and shaped by jq. Design and rules: docs/NOTIFICATIONS.md.
//
// It is a module with a service boundary, so it can move to its own process without touching
// producers:
//   - producers use only Publish / PublishTx / PublishStmt and the Event envelope (with its data types);
//   - the envelope is self-contained: the worker never reads other domains' tables;
//   - its data lives in the Postgres schema "notify", touched by no code outside this package;
//   - internals are under notify/internal, which Go keeps out of reach of other packages.
package notify

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gofrs/uuid"
)

// SpecVersion is the envelope version. Additive changes (new fields, new event types) keep it; a
// breaking change bumps it.
const SpecVersion = "1.0"

// Event types.
const (
	TypeFormSubmitted    = "form.submitted"
	TypeLinkCreated      = "link.created"
	TypeLinkUpdated      = "link.updated"
	TypeLinkDeleted      = "link.deleted"
	TypeLinkLimitReached = "link.limit_reached"
	TypeLinkClicked      = "link.clicked"
	TypeLinkDown         = "link.down"      // a monitored link's target went down (docs/LINK_HEALTH.md)
	TypeLinkRecovered    = "link.recovered" // a monitored link that was down works again
	TypeOrgActivity      = "org.activity"
	TypeTest             = "notification.test"
	TypeSystemAlert      = "system.alert"      // a rule-based alert (docs/INBOX.md); always delivered to the inbox too
	TypeRequestCreated   = "request.created"   // a request needs a decision (docs/REQUESTS.md)
	TypeRequestCommented = "request.commented" // a comment in a request's thread
	TypeRequestDecided   = "request.decided"   // a request was approved, rejected or withdrawn
)

// EventTypes lists the types a subscription may choose, in display order.
var EventTypes = []string{TypeFormSubmitted, TypeLinkCreated, TypeLinkUpdated, TypeLinkDeleted, TypeLinkLimitReached, TypeLinkClicked, TypeLinkDown, TypeLinkRecovered, TypeSystemAlert,
	TypeRequestCreated, TypeRequestCommented, TypeRequestDecided, TypeOrgActivity, TypeTest}

// IsEventType reports whether t is a known event type.
func IsEventType(t string) bool {
	for _, x := range EventTypes {
		if x == t {
			return true
		}
	}
	return false
}

// Event is the envelope of every notification, and the body a generic webhook receives. data is a
// full snapshot of what happened (never a reference to look up), so a consumer — and this service's
// own worker — needs nothing else.
type Event struct {
	ID          string          `json:"id"`          // unique per event (UUID); receivers dedupe on it
	Type        string          `json:"type"`        // e.g. "form.submitted"
	SpecVersion string          `json:"specVersion"` // "1.0"
	Time        time.Time       `json:"time"`        // when it happened (UTC, RFC 3339)
	OrgID       string          `json:"orgId"`       // the organization it belongs to
	Source      string          `json:"source"`      // what it is about, e.g. "/shorturls/abc", "/landingpages/<id>"
	Data        json.RawMessage `json:"data"`        // the snapshot; its shape depends on Type
}

// NewEvent builds an envelope with a fresh id and the current time; data is marshalled as the snapshot.
func NewEvent(typ string, orgID uuid.UUID, source string, data any) (Event, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return Event{}, fmt.Errorf("failed to marshal %s event data: %w", typ, err)
	}
	return Event{
		ID:          uuid.Must(uuid.NewV4()).String(),
		Type:        typ,
		SpecVersion: SpecVersion,
		Time:        time.Now().UTC().Truncate(time.Millisecond),
		OrgID:       orgID.String(),
		Source:      source,
		Data:        raw,
	}, nil
}

// Validate checks the envelope's required fields.
func (e Event) Validate() error {
	switch {
	case e.ID == "":
		return fmt.Errorf("event id is required")
	case !IsEventType(e.Type):
		return fmt.Errorf("unknown event type %q", e.Type)
	case e.SpecVersion == "":
		return fmt.Errorf("event specVersion is required")
	case e.Time.IsZero():
		return fmt.Errorf("event time is required")
	case e.OrgID == "":
		return fmt.Errorf("event orgId is required")
	case len(e.Data) == 0 || !json.Valid(e.Data):
		return fmt.Errorf("event data must be valid JSON")
	}
	if _, err := uuid.FromString(e.OrgID); err != nil {
		return fmt.Errorf("event orgId must be a UUID")
	}
	if _, err := uuid.FromString(e.ID); err != nil {
		return fmt.Errorf("event id must be a UUID")
	}
	return nil
}

// ---- data snapshots (the public schema of each event's data; docs/NOTIFICATIONS.md) -----------------

// Link is a short link as of the event.
type Link struct {
	Key           string     `json:"key"`
	ShortURL      string     `json:"shortUrl"`
	Target        string     `json:"target"`
	CampaignID    string     `json:"campaignId,omitempty"`
	CampaignName  string     `json:"campaignName,omitempty"`
	LandingPageID string     `json:"landingPageId,omitempty"`
	RouterID      string     `json:"routerId,omitempty"`
	ValidFrom     *time.Time `json:"validFrom,omitempty"`
	ValidUntil    *time.Time `json:"validUntil,omitempty"`
	TotalLimit    int        `json:"totalLimit,omitempty"`  // 0 = none
	DailyLimit    int        `json:"dailyLimit,omitempty"`  // 0 = none
	HourlyLimit   int        `json:"hourlyLimit,omitempty"` // 0 = none
}

// Actor is who caused an event (a member, or an API token acting as one).
type Actor struct {
	ID    string `json:"id,omitempty"`
	Email string `json:"email,omitempty"`
	Name  string `json:"name,omitempty"`
}

// LinkData is the data of link.created / link.updated / link.deleted.
type LinkData struct {
	Link     Link   `json:"link"`
	Previous *Link  `json:"previous,omitempty"` // link.updated: the link before the change
	Actor    *Actor `json:"actor,omitempty"`
}

// LimitData is the data of link.limit_reached: the click that used up a limit of the period.
type LimitData struct {
	Link   Link   `json:"link"`
	Period string `json:"period"` // total | day | hour
	// Bucket names the period that is used up: "" for total, "2026-12-20" for day, "2026-12-20T14" for hour (UTC).
	Bucket string `json:"bucket,omitempty"`
}

// LinkHealthData is the data of link.down / link.recovered (docs/LINK_HEALTH.md): a monitored link's target
// stopped working, or works again.
type LinkHealthData struct {
	Link        Link   `json:"link"`
	Host        string `json:"host"`
	Status      string `json:"status"`                // down | up
	Cause       string `json:"cause,omitempty"`       // link.down: unreachable | failing | gone
	HTTP        int    `json:"httpStatus,omitempty"`  // the target's last HTTP status, 0 = no answer
	Backup      string `json:"backup,omitempty"`      // the backup URL visitors are sent to meanwhile
	Unavailable bool   `json:"unavailable,omitempty"` // visitors see the "temporarily unavailable" page meanwhile
}

// Click is one click of a short link.
type Click struct {
	Key         string    `json:"key"`
	ShortURL    string    `json:"shortUrl,omitempty"`
	Target      string    `json:"target,omitempty"`
	Time        time.Time `json:"time"`
	Country     string    `json:"country,omitempty"` // ISO-3166 alpha-2, "" if unknown
	Device      string    `json:"device,omitempty"`  // mobile | tablet | desktop | bot | other
	OS          string    `json:"os,omitempty"`
	Browser     string    `json:"browser,omitempty"`
	Referrer    string    `json:"referrer,omitempty"` // host of the referring page, "" = direct
	QR          *string   `json:"qr,omitempty"`       // the QR code's ref when it was a scan
	Ref         string    `json:"ref,omitempty"`      // ?ref= / ?via=
	UTMSource   string    `json:"utmSource,omitempty"`
	UTMMedium   string    `json:"utmMedium,omitempty"`
	UTMCampaign string    `json:"utmCampaign,omitempty"`
	Bot         bool      `json:"bot,omitempty"`
}

// ClickBatch is the data of a delivered link.clicked event: clicks are batched (docs/NOTIFICATIONS.md).
type ClickBatch struct {
	Count  int     `json:"count"`
	Clicks []Click `json:"clicks"`
}

// Page is a landing page as of the event.
type Page struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// Submission is one form submission. Field values are strings, or lists of strings for a field sent
// more than once (checkboxes), as the form posted them.
type Submission struct {
	ID          string         `json:"id"`
	SubmittedAt time.Time      `json:"submittedAt"`
	Fields      map[string]any `json:"fields"`
}

// FormData is the data of form.submitted.
type FormData struct {
	Page       Page       `json:"page"`
	Submission Submission `json:"submission"`
}

// ActivityData is the data of org.activity: a team, access or plan change from the organization's audit
// log (docs/AUDIT.md lists the actions). Changes are as the audit log records them: secrets show only
// whether they were set.
type ActivityData struct {
	Action    string                    `json:"action"` // e.g. "member.role_changed", "api_token.created"
	Result    string                    `json:"result"` // success | failure
	ActorKind string                    `json:"actorKind"`
	Actor     *Actor                    `json:"actor,omitempty"`
	Object    *ActivityObject           `json:"object,omitempty"`
	Changes   map[string]ActivityChange `json:"changes,omitempty"`
}

// ActivityObject is what an org.activity action was done to.
type ActivityObject struct {
	Type  string `json:"type"`
	ID    string `json:"id,omitempty"`
	Label string `json:"label,omitempty"`
}

// ActivityChange is one field's before and after (Note "redacted" for a secret, "omitted" for a bulky one).
type ActivityChange struct {
	Before any    `json:"before,omitempty"`
	After  any    `json:"after,omitempty"`
	Note   string `json:"note,omitempty"`
}

// TestData is the data of notification.test.
type TestData struct {
	Message      string `json:"message"`
	Subscription string `json:"subscription"` // the tested subscription's name
}

// AlertData is the data of system.alert: an alert raised by a rule (docs/INBOX.md).
type AlertData struct {
	AlertID  string         `json:"alertId"`
	Key      string         `json:"key"`               // the rule, e.g. "router.dead_target", "usage.full"
	Subject  string         `json:"subject,omitempty"` // what it is about: a router id, a link key, a meter name
	Severity string         `json:"severity"`          // info | warning | problem
	Audience string         `json:"audience"`          // admins | members | user
	UserID   string         `json:"userId,omitempty"`  // audience user
	Title    string         `json:"title"`
	Body     string         `json:"body,omitempty"`
	Link     string         `json:"link,omitempty"` // the in-app route to the fix, e.g. "/plan"
	URL      string         `json:"url,omitempty"`  // the same as an absolute address (APP_BASE_URL), when known
	Params   map[string]any `json:"params,omitempty"`
}

// RequestRef is a request as of the event (docs/REQUESTS.md).
type RequestRef struct {
	ID     string `json:"id"`
	Type   string `json:"type"`   // more_capacity | custom_plan | blocked_appeal | …
	Status string `json:"status"` // pending | approved | rejected | withdrawn | expired
	Title  string `json:"title"`
	Link   string `json:"link"`          // the in-app route, /requests/<id>
	URL    string `json:"url,omitempty"` // the same as an absolute address (APP_BASE_URL), when known
}

// RequestData is the data of request.created, request.commented and request.decided.
type RequestData struct {
	Request RequestRef `json:"request"`
	Actor   Actor      `json:"actor"`             // who created, commented or decided
	Comment string     `json:"comment,omitempty"` // the comment, or the decision's note
}

// NewRequestEvent builds a request event; the absolute URL follows APP_BASE_URL like alert links.
func NewRequestEvent(typ string, orgID uuid.UUID, d RequestData) (Event, error) {
	if d.Request.URL == "" {
		d.Request.URL = appURL(d.Request.Link)
	}
	return NewEvent(typ, orgID, "/requests/"+d.Request.ID, d)
}

// FieldsOf converts posted form values (url.Values-like) into Submission.Fields: one value → string,
// several → list.
func FieldsOf(values map[string][]string) map[string]any {
	out := make(map[string]any, len(values))
	for k, vs := range values {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if len(vs) == 1 {
			out[k] = vs[0]
		} else {
			out[k] = append([]string(nil), vs...)
		}
	}
	return out
}
