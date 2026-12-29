package notify

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/notify/internal/worker"
)

func alertOf(org uuid.UUID, key, subject string) Alert {
	return Alert{OrgID: org, Key: key, Subject: subject, Severity: SeverityWarning, Audience: AudienceMembers,
		Title: "Router " + subject + " has a problem", Body: "Fix it.", Link: "/?focus=" + subject, Params: map[string]any{"n": 1}}
}

func syncAlerts(t *testing.T, now time.Time, key string, alerts ...Alert) SyncResult {
	t.Helper()
	r, err := SyncAlerts(context.Background(), now, key, alerts)
	require.NoError(t, err)
	return r
}

func inboxWorker(c *clock) *worker.Worker {
	return worker.New(worker.Config{Now: c.Now})
}

func list(t *testing.T, r InboxReader, q InboxQuery) []InboxItem {
	t.Helper()
	p, err := ListInbox(context.Background(), r, q)
	require.NoError(t, err)
	return p.Items
}

func unreadOf(t *testing.T, r InboxReader) int {
	t.Helper()
	n, err := UnreadCount(context.Background(), r)
	require.NoError(t, err)
	return n
}

// An alert is raised once (an inbox item and a system.alert event), deduplicated while open, resolved when
// the condition clears, quietly reopened within the cool-down and raised again after it.
func TestSyncAlertsRaiseDedupResolveReraise(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	user := uuid.Must(uuid.NewV4())
	reader := InboxReader{UserID: user, OrgID: &org}
	c := newClock()
	w := inboxWorker(c)
	const key = "router.dead_target"

	r := syncAlerts(t, c.Now(), key, alertOf(org, key, "r1"))
	assert.Equal(t, SyncResult{Raised: 1, Open: 1}, r)
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM notify.outbox WHERE type = 'system.alert'`), "published although no subscription listens: the inbox does")
	drain(t, w)
	items := list(t, reader, InboxQuery{})
	require.Len(t, items, 1)
	assert.Equal(t, "Router r1 has a problem", items[0].Title)
	assert.Equal(t, key, items[0].Source)
	assert.Equal(t, "/?focus=r1", items[0].Link)
	assert.JSONEq(t, `{"n":1}`, string(items[0].Params))
	assert.False(t, items[0].Read)
	assert.Equal(t, 1, unreadOf(t, reader))

	// the same condition again: no new item or event; a changed text follows
	c.Add(time.Hour)
	changed := alertOf(org, key, "r1")
	changed.Body = "Fix it now."
	r = syncAlerts(t, c.Now(), key, changed)
	assert.Equal(t, SyncResult{Open: 1}, r)
	drain(t, w)
	items = list(t, reader, InboxQuery{})
	require.Len(t, items, 1)
	assert.Equal(t, "Fix it now.", items[0].Body)

	// cleared → resolved (no longer unread)
	c.Add(time.Hour)
	r = syncAlerts(t, c.Now(), key)
	assert.Equal(t, SyncResult{Resolved: 1}, r)
	items = list(t, reader, InboxQuery{})
	require.Len(t, items, 1)
	assert.True(t, items[0].Resolved)
	assert.Zero(t, unreadOf(t, reader))
	assert.Empty(t, list(t, reader, InboxQuery{UnreadOnly: true}))

	// back within the cool-down → the same item, open again, no notification
	c.Add(time.Hour)
	r = syncAlerts(t, c.Now(), key, alertOf(org, key, "r1"))
	assert.Equal(t, SyncResult{Reopened: 1, Open: 1}, r)
	assert.Zero(t, countRows(t, `SELECT count(*) FROM notify.outbox`))
	items = list(t, reader, InboxQuery{})
	require.Len(t, items, 1)
	assert.False(t, items[0].Resolved)

	// cleared, then back after the cool-down → raised again: a second item
	syncAlerts(t, c.Now(), key)
	c.Add(AlertCooldown + time.Minute)
	r = syncAlerts(t, c.Now(), key, alertOf(org, key, "r1"))
	assert.Equal(t, SyncResult{Raised: 1, Open: 1}, r)
	drain(t, w)
	items = list(t, reader, InboxQuery{})
	require.Len(t, items, 2)
	assert.False(t, items[0].Resolved, "the new one")
	assert.True(t, items[1].Resolved, "the old one stays resolved")

	// another key's sync leaves this key alone; a bad alert is refused
	syncAlerts(t, c.Now(), "usage.full")
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM notify.alert WHERE resolved_at IS NULL`))
	_, err := SyncAlerts(ctx, c.Now(), key, []Alert{{OrgID: org, Key: key, Title: "x", Severity: "fatal", Audience: AudienceMembers}})
	assert.Error(t, err)
	_, err = SyncAlerts(ctx, c.Now(), key, []Alert{alertOf(org, "other.key", "x")})
	assert.Error(t, err)
}

// An alert resolved before the worker dispatched its event becomes a resolved item.
func TestAlertResolvedBeforeDispatch(t *testing.T) {
	clean(t)
	org := uuid.Must(uuid.NewV4())
	c := newClock()
	syncAlerts(t, c.Now(), "links.expiring", alertOf(org, "links.expiring", ""))
	syncAlerts(t, c.Now().Add(time.Minute), "links.expiring")
	drain(t, inboxWorker(c))
	items := list(t, InboxReader{UserID: uuid.Must(uuid.NewV4()), OrgID: &org}, InboxQuery{})
	require.Len(t, items, 1)
	assert.True(t, items[0].Resolved)
}

// The same system.alert also reaches the organization's subscriptions to it, filtered as usual.
func TestSystemAlertReachesSubscriptions(t *testing.T) {
	clean(t)
	t.Setenv("APP_BASE_URL", "https://app.example.test/, https://other.example.test")
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	c := newClock()
	sub := subscribe(t, org, SubscriptionInput{Name: "problems", EventTypes: []string{TypeSystemAlert}, Preset: PresetGeneric,
		Filter: `data.severity == "problem"`, Target: Target{URL: rcv.URL}})

	warn := alertOf(org, "usage.high", "maxShortURLs")
	prob := alertOf(org, "usage.full", "maxRouters")
	prob.Severity, prob.Audience, prob.Link = SeverityProblem, AudienceAdmins, "/plan"
	syncAlerts(t, c.Now(), "usage.high", warn)
	syncAlerts(t, c.Now(), "usage.full", prob)
	drain(t, newWorker(rcv, c, nil))

	reqs := rcv.requests()
	require.Len(t, reqs, 1, "only the problem passes the filter")
	var ev struct {
		Type string    `json:"type"`
		Data AlertData `json:"data"`
	}
	require.NoError(t, json.Unmarshal(reqs[0].Body, &ev))
	assert.Equal(t, TypeSystemAlert, ev.Type)
	assert.Equal(t, "usage.full", ev.Data.Key)
	assert.Equal(t, "admins", ev.Data.Audience)
	assert.Equal(t, "https://app.example.test/plan", ev.Data.URL)
	assert.Len(t, deliveriesOf(t, org, sub.ID), 1)
	// and both are in the inbox (an admin sees both)
	assert.Len(t, list(t, InboxReader{UserID: uuid.Must(uuid.NewV4()), OrgID: &org, Admin: true}, InboxQuery{}), 2)
}

// Who sees what: members see members' items, admins also admins' items, a user their own items in any
// organization, everyone the announcements; nobody another organization's items. Read state is per user.
func TestInboxScopingAndReadState(t *testing.T) {
	clean(t)
	ctx := context.Background()
	orgA, orgB := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
	admin, member, owner := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
	c := newClock()

	forMembers := alertOf(orgA, "router.loop", "r1")
	forAdmins := alertOf(orgA, "billing.past_due", "")
	forAdmins.Audience, forAdmins.Severity = AudienceAdmins, SeverityProblem
	forOwner := alertOf(orgA, "api_token.expiring", "t1")
	forOwner.Audience, forOwner.UserID = AudienceUser, &owner
	otherOrg := alertOf(orgB, "router.loop", "r9")
	syncAlerts(t, c.Now(), "router.loop", forMembers, otherOrg)
	c.Add(time.Second)
	syncAlerts(t, c.Now(), "billing.past_due", forAdmins)
	c.Add(time.Second)
	syncAlerts(t, c.Now(), "api_token.expiring", forOwner)
	drain(t, inboxWorker(c))
	_, err := PostAnnouncement(ctx, Announcement{Title: "Maintenance on Sunday", Body: "Short downtime.", Link: "/plan"})
	require.NoError(t, err)

	sources := func(items []InboxItem) []string {
		out := []string{}
		for _, it := range items {
			out = append(out, it.Source)
		}
		return out
	}
	asMember := InboxReader{UserID: member, OrgID: &orgA}
	asAdmin := InboxReader{UserID: admin, OrgID: &orgA, Admin: true}
	asOwnerElsewhere := InboxReader{UserID: owner, OrgID: &orgB}
	noOrg := InboxReader{UserID: uuid.Must(uuid.NewV4())}

	assert.ElementsMatch(t, []string{"router.loop", SourceAnnouncement}, sources(list(t, asMember, InboxQuery{})))
	assert.ElementsMatch(t, []string{"router.loop", "billing.past_due", SourceAnnouncement}, sources(list(t, asAdmin, InboxQuery{})))
	assert.ElementsMatch(t, []string{"api_token.expiring", "router.loop", SourceAnnouncement}, sources(list(t, asOwnerElsewhere, InboxQuery{})),
		"the owner's own item from org A, org B's members item, the announcement")
	assert.ElementsMatch(t, []string{SourceAnnouncement}, sources(list(t, noOrg, InboxQuery{})))
	assert.ElementsMatch(t, []string{"billing.past_due"}, sources(list(t, asAdmin, InboxQuery{Severity: SeverityProblem})))

	// a member can't mark (or learn about) an admins' item
	adminItem := list(t, asAdmin, InboxQuery{Severity: SeverityProblem})[0]
	assert.ErrorIs(t, MarkRead(ctx, asMember, uuid.FromStringOrNil(adminItem.ID)), service.ErrNotFound)

	// read state is per user
	memberItems := list(t, asMember, InboxQuery{})
	require.NoError(t, MarkRead(ctx, asMember, uuid.FromStringOrNil(memberItems[0].ID)))
	assert.Equal(t, 1, unreadOf(t, asMember))
	assert.Equal(t, 3, unreadOf(t, asAdmin), "another user's read doesn't count")
	require.NoError(t, MarkAllRead(ctx, asMember))
	assert.Zero(t, unreadOf(t, asMember))
	assert.Equal(t, 3, unreadOf(t, asAdmin))
	assert.Len(t, list(t, asMember, InboxQuery{}), 2, "read items stay listed")
	assert.Empty(t, list(t, asMember, InboxQuery{UnreadOnly: true}))

	// mute: hidden for this user only
	require.NoError(t, SetInboxMute(ctx, admin, "billing.past_due", true))
	assert.ElementsMatch(t, []string{"router.loop", SourceAnnouncement}, sources(list(t, asAdmin, InboxQuery{})))
	assert.Equal(t, 2, unreadOf(t, asAdmin))
	mutes, err := InboxMutes(ctx, admin)
	require.NoError(t, err)
	assert.Equal(t, []string{"billing.past_due"}, mutes)
	require.NoError(t, SetInboxMute(ctx, admin, "billing.past_due", false))
	assert.Equal(t, 3, unreadOf(t, asAdmin))
	assert.Error(t, SetInboxMute(ctx, admin, "DROP TABLE", true))

	// deleting org A removes its items (not the announcement or org B's)
	require.NoError(t, DeleteOrg(ctx, orgA))
	assert.ElementsMatch(t, []string{SourceAnnouncement}, sources(list(t, asAdmin, InboxQuery{})))
	assert.ElementsMatch(t, []string{"router.loop", SourceAnnouncement}, sources(list(t, asOwnerElsewhere, InboxQuery{})))
}

func TestInboxPagingAndValidation(t *testing.T) {
	clean(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		_, err := PostAnnouncement(ctx, Announcement{Title: "News", Severity: SeverityInfo})
		require.NoError(t, err)
	}
	r := InboxReader{UserID: uuid.Must(uuid.NewV4())}
	seen := map[string]bool{}
	before := ""
	for pages := 0; ; pages++ {
		require.Less(t, pages, 5)
		p, err := ListInbox(ctx, r, InboxQuery{Limit: 2, Before: before})
		require.NoError(t, err)
		for _, it := range p.Items {
			assert.False(t, seen[it.ID], "no item twice")
			seen[it.ID] = true
		}
		if p.NextBefore == "" {
			break
		}
		before = p.NextBefore
	}
	assert.Len(t, seen, 5)

	_, err := ListInbox(ctx, r, InboxQuery{Before: "nope"})
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = ListInbox(ctx, r, InboxQuery{Severity: "fatal"})
	assert.ErrorIs(t, err, service.ErrValidation)
	for _, bad := range []Announcement{{}, {Title: "x", Severity: SeverityProblem}, {Title: "x", Link: "javascript:alert(1)"}, {Title: "x", Link: "//evil.example"}} {
		_, err := PostAnnouncement(ctx, bad)
		assert.ErrorIs(t, err, service.ErrValidation, "%+v", bad)
	}
}

// Items older than the retention go, with resolved alerts; an open alert and its item stay.
func TestInboxRetentionPurge(t *testing.T) {
	clean(t)
	org := uuid.Must(uuid.NewV4())
	c := newClock()
	syncAlerts(t, c.Now(), "router.loop", alertOf(org, "router.loop", "old"))
	syncAlerts(t, c.Now(), "router.loop") // resolved
	syncAlerts(t, c.Now(), "usage.full", alertOf(org, "usage.full", "open"))
	drain(t, inboxWorker(c))
	assert.Equal(t, 2, countRows(t, `SELECT count(*) FROM notify.inbox_item`))

	c.Add(91 * 24 * time.Hour)
	_, err := inboxWorker(c).RunOnce(context.Background()) // the hourly purge runs on the first round
	require.NoError(t, err)
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM notify.inbox_item`), "the open alert's item stays while the problem does")
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM notify.alert`), "the open alert is kept")
	_, err = PostAnnouncement(context.Background(), Announcement{Title: "old news"})
	require.NoError(t, err)
	syncAlerts(t, c.Now(), "usage.full") // resolved now
	c.Add(91 * 24 * time.Hour)
	_, err = inboxWorker(c).RunOnce(context.Background())
	require.NoError(t, err)
	assert.Zero(t, countRows(t, `SELECT count(*) FROM notify.inbox_item`), "resolved items and announcements past the retention go")
}

// Migration 0063 creates the inbox schema and can be run again.
func TestMigration0063(t *testing.T) {
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	sql, err := os.ReadFile("../../db/migrations/0063_inbox_alerts.sql")
	require.NoError(t, err)
	for range 2 {
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)
	}
	var n int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'notify'
		AND table_name IN ('alert', 'inbox_item', 'inbox_read', 'inbox_mute')`).Scan(&n))
	assert.Equal(t, 4, n)
}

// AudienceUserAdmins: one user (a token's owner) with the organization's admins in copy. The owner sees it
// in any organization, the admins of its organization see it too; members and other organizations don't.
// An owner who is also an admin gets it once.
func TestInboxUserWithAdminsInCopy(t *testing.T) {
	clean(t)
	orgA, orgB := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
	owner := uuid.Must(uuid.NewV4())
	c := newClock()

	a := alertOf(orgA, "api_token.expiring", "t1")
	a.Audience, a.UserID = AudienceUserAdmins, &owner
	syncAlerts(t, c.Now(), "api_token.expiring", a)
	drain(t, inboxWorker(c))

	count := func(r InboxReader) int { return len(list(t, r, InboxQuery{})) }
	assert.Equal(t, 1, count(InboxReader{UserID: owner, OrgID: &orgB}), "the owner, from another organization")
	assert.Equal(t, 1, count(InboxReader{UserID: owner, OrgID: &orgA, Admin: true}), "an owner who is also an admin: once")
	assert.Equal(t, 1, count(InboxReader{UserID: uuid.Must(uuid.NewV4()), OrgID: &orgA, Admin: true}), "an admin in copy")
	assert.Zero(t, count(InboxReader{UserID: uuid.Must(uuid.NewV4()), OrgID: &orgA}), "a member doesn't see it")
	assert.Zero(t, count(InboxReader{UserID: uuid.Must(uuid.NewV4()), OrgID: &orgB, Admin: true}), "another organization's admin doesn't")

	// the validation: this audience needs a user
	bad := alertOf(orgA, "api_token.expiring", "t2")
	bad.Audience = AudienceUserAdmins
	assert.Error(t, bad.validate())
}

// NotifyUsersTx puts a personal item into each named user's inbox (requests, docs/REQUESTS.md), with or
// without an organization; other users and an organization's members don't see it.
func TestNotifyUsersTx(t *testing.T) {
	clean(t)
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	org := uuid.Must(uuid.NewV4())
	a, b, c := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())

	require.NoError(t, NotifyUsersTx(ctx, conn, Note{OrgID: &org, UserIDs: []uuid.UUID{a, b, a}, Title: "New request: more links",
		Body: "Spring sale", Link: "/requests/1", Source: "request.created", Params: map[string]any{"type": "more_capacity"}}))
	require.NoError(t, NotifyUsersTx(ctx, conn, Note{UserIDs: []uuid.UUID{a}, Severity: SeverityWarning, Title: "Request rejected", Source: "request.decided"}))

	items := list(t, InboxReader{UserID: a, OrgID: &org}, InboxQuery{})
	require.Len(t, items, 2, "a duplicate id gets one item; the org-less item is personal")
	assert.Equal(t, "request.decided", items[0].Source)
	assert.Empty(t, items[0].OrgID)
	assert.Equal(t, AudienceUser, items[1].Audience)
	assert.JSONEq(t, `{"type":"more_capacity"}`, string(items[1].Params))
	assert.Len(t, list(t, InboxReader{UserID: b}, InboxQuery{}), 1, "personal items show without the organization selected")
	assert.Empty(t, list(t, InboxReader{UserID: c, OrgID: &org, Admin: true}, InboxQuery{}), "not for the organization's members")

	assert.Error(t, NotifyUsersTx(ctx, conn, Note{UserIDs: []uuid.UUID{a}, Title: "x", Source: "Bad Source"}))
	assert.Error(t, NotifyUsersTx(ctx, conn, Note{UserIDs: []uuid.UUID{a}, Title: " ", Source: "request.created"}))
	assert.Error(t, NotifyUsersTx(ctx, conn, Note{UserIDs: []uuid.UUID{a}, Title: "x", Source: "request.created", Severity: "fatal"}))
	// the table still refuses an organization item without an organization
	_, err = conn.Exec(ctx, `INSERT INTO notify.inbox_item (id, audience, severity, title, source) VALUES ($1, 'members', 'info', 't', 'x')`, uuid.Must(uuid.NewV4()))
	assert.Error(t, err)
}
