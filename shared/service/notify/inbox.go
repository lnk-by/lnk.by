package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/notify/internal/store"
)

// The in-app inbox (docs/INBOX.md): system alerts delivered by the worker and superadmin announcements,
// read per user. The HTTP routes call only these functions.

// InboxReader is who reads: a user, in their active organization (nil: none) as an admin of it or not.
type InboxReader struct {
	UserID uuid.UUID
	OrgID  *uuid.UUID
	Admin  bool // an admin of OrgID (superadmins count as admins)
}

func (r InboxReader) store() store.Reader {
	return store.Reader{UserID: r.UserID, OrgID: r.OrgID, Admin: r.Admin}
}

// InboxItem is the API view of an inbox item.
type InboxItem struct {
	ID         string          `json:"id"`
	OrgID      string          `json:"orgId,omitempty"` // absent for announcements
	Audience   string          `json:"audience"`        // admins | members | user | everyone
	Severity   string          `json:"severity"`        // info | warning | problem
	Title      string          `json:"title"`
	Body       string          `json:"body,omitempty"`
	Link       string          `json:"link,omitempty"`
	Source     string          `json:"source"` // the alert key, or "announcement"
	Params     json.RawMessage `json:"params,omitempty"`
	Read       bool            `json:"read"`
	Resolved   bool            `json:"resolved"`
	ResolvedAt *time.Time      `json:"resolvedAt,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
}

// InboxPage is a page of items, newest first; NextBefore continues it ("" = the end).
type InboxPage struct {
	Items      []InboxItem `json:"items"`
	NextBefore string      `json:"nextBefore,omitempty"`
}

// InboxQuery narrows a list.
type InboxQuery struct {
	UnreadOnly bool
	Severity   string // "" = any
	Before     string // a NextBefore cursor
	Limit      int    // 1..100, default 50
}

// SourceAnnouncement is the source of superadmin announcements.
const SourceAnnouncement = "announcement"

func itemView(it store.InboxItem) InboxItem {
	v := InboxItem{
		ID: it.ID.String(), Audience: it.Audience, Severity: it.Severity, Title: it.Title, Body: it.Body, Link: it.Link,
		Source: it.Source, Read: it.Read, Resolved: it.ResolvedAt != nil, ResolvedAt: it.ResolvedAt, CreatedAt: it.CreatedAt,
	}
	if it.OrgID != nil {
		v.OrgID = it.OrgID.String()
	}
	if len(it.Params) > 0 && string(it.Params) != "{}" {
		v.Params = it.Params
	}
	return v
}

// ListInbox returns a reader's items, newest first.
func ListInbox(ctx context.Context, r InboxReader, q InboxQuery) (*InboxPage, error) {
	if q.Severity != "" && q.Severity != SeverityInfo && q.Severity != SeverityWarning && q.Severity != SeverityProblem {
		return nil, validationErr("severity must be info, warning or problem")
	}
	if q.Limit <= 0 || q.Limit > 100 {
		q.Limit = 50
	}
	sq := store.InboxQuery{UnreadOnly: q.UnreadOnly, Severity: q.Severity, Limit: q.Limit + 1}
	if q.Before != "" {
		ts, id, ok := strings.Cut(q.Before, "_")
		t, err := time.Parse(time.RFC3339Nano, ts)
		uid, uerr := uuid.FromString(id)
		if !ok || err != nil || uerr != nil {
			return nil, validationErr("bad cursor")
		}
		sq.Before, sq.BeforeID = &t, uid
	}
	items, err := store.ListInbox(ctx, r.store(), sq)
	if err != nil {
		return nil, err
	}
	page := &InboxPage{Items: make([]InboxItem, 0, min(len(items), q.Limit))}
	for i, it := range items {
		if i == q.Limit {
			last := items[i-1]
			page.NextBefore = last.CreatedAt.UTC().Format(time.RFC3339Nano) + "_" + last.ID.String()
			break
		}
		page.Items = append(page.Items, itemView(it))
	}
	return page, nil
}

// UnreadCount counts a reader's unread items (resolved ones don't count).
func UnreadCount(ctx context.Context, r InboxReader) (int, error) {
	return store.UnreadCount(ctx, r.store())
}

// MarkRead marks one item read for the reader (service.ErrNotFound when they can't see it).
func MarkRead(ctx context.Context, r InboxReader, id uuid.UUID) error {
	return store.MarkRead(ctx, r.store(), id)
}

// MarkAllRead marks everything the reader sees read.
func MarkAllRead(ctx context.Context, r InboxReader) error {
	_, err := store.MarkAllRead(ctx, r.store())
	return err
}

var alertKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)*$`)

// InboxMutes lists the alert keys a user muted.
func InboxMutes(ctx context.Context, userID uuid.UUID) ([]string, error) {
	return store.Mutes(ctx, userID)
}

// SetInboxMute mutes (on) or unmutes an alert key for a user: muted items are hidden from their inbox.
func SetInboxMute(ctx context.Context, userID uuid.UUID, key string, on bool) error {
	key = strings.TrimSpace(key)
	if len(key) > 64 || !alertKeyPattern.MatchString(key) {
		return validationErr("key must be an alert type such as usage.full")
	}
	return store.SetMute(ctx, userID, key, on)
}

// Announcement is a superadmin's message to every user.
type Announcement struct {
	Severity string `json:"severity"` // info (default) | warning
	Title    string `json:"title"`
	Body     string `json:"body"`
	Link     string `json:"link"` // optional in-app route ("/plan") or https URL
}

// PostAnnouncement puts an announcement into every user's inbox.
func PostAnnouncement(ctx context.Context, a Announcement) (*InboxItem, error) {
	a.Title, a.Body, a.Link = strings.TrimSpace(a.Title), strings.TrimSpace(a.Body), strings.TrimSpace(a.Link)
	if a.Severity == "" {
		a.Severity = SeverityInfo
	}
	switch {
	case a.Severity != SeverityInfo && a.Severity != SeverityWarning:
		return nil, validationErr("severity must be info or warning")
	case a.Title == "" || len([]rune(a.Title)) > 200:
		return nil, validationErr("title is required (at most 200 characters)")
	case len([]rune(a.Body)) > 1000:
		return nil, validationErr("body is at most 1000 characters")
	case a.Link != "" && !(strings.HasPrefix(a.Link, "/") && !strings.HasPrefix(a.Link, "//")) && !strings.HasPrefix(a.Link, "https://"):
		return nil, validationErr("link must be an in-app path (/plan) or an https URL")
	}
	it := store.InboxItem{
		Audience: AudienceEveryone, Severity: a.Severity, Title: a.Title, Body: a.Body, Link: a.Link,
		Source: SourceAnnouncement, CreatedAt: time.Now().UTC().Truncate(time.Millisecond),
	}
	if err := store.InsertInboxItemNow(ctx, &it); err != nil {
		return nil, fmt.Errorf("failed to post the announcement: %w", err)
	}
	v := itemView(it)
	return &v, nil
}
