package stats

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/test/db"
)

const flowUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0.0.0 Safari/537.36"

var flowTables = []string{"organization", "shorturl", "router", "router_branch", "landingpage", "click_event", "exit_event", "click_archive"}

func TestParseFrom(t *testing.T) {
	id := uuid.Must(uuid.NewV4())
	require.NotNil(t, ParseFrom("p."+id.String()))
	assert.Equal(t, id, *ParseFrom(" p."+id.String()+" "))
	assert.Nil(t, ParseFrom("r."+id.String()), "router flows are recorded server-side only")
	assert.Nil(t, ParseFrom(id.String()))
	assert.Nil(t, ParseFrom("p.not-a-uuid"))
	assert.Nil(t, ParseFrom("p."+uuid.Nil.String()))
	assert.Nil(t, ParseFrom(""))

	var e Event
	e.SetQuery(map[string]string{FromParam: "p." + id.String()})
	require.NotNil(t, e.FromPage)
	assert.Equal(t, id, *e.FromPage)
}

func TestNormalizeExit(t *testing.T) {
	for _, c := range []struct{ id, href, want string }{
		{"", "tel:+972-50-123", "tel:+972-50-123"},
		{"", "MAILTO:a@b.c", "mailto:a@b.c"},
		{"", "https://WA.ME/972501234567", "https://wa.me/972501234567"},
		{"", "https://Example.com/", "https://example.com"},
		{"", "https://example.com/a/?x=1", "https://example.com/a/?x=1"},
		{"Call-Us", "tel:1", "id:call-us"},
		{"", "tg://resolve?domain=x", "tg://resolve?domain=x"},
	} {
		got, ok := NormalizeExit(c.id, c.href)
		assert.True(t, ok, c.href)
		assert.Equal(t, c.want, got, c.href)
	}
	for _, bad := range []string{"javascript:alert(1)", "data:text/html,x", "/relative", "", "https:///nohost", "ftp://x.y"} {
		_, ok := NormalizeExit("", bad)
		assert.False(t, ok, bad)
	}
	long, ok := NormalizeExit("", "https://e.com/"+strings.Repeat("ж", 300))
	assert.True(t, ok)
	assert.LessOrEqual(t, len(long), maxExitIDLen)
	assert.Equal(t, "a b", cleanLabel("  a \n\t b "))
	assert.Len(t, []rune(cleanLabel(strings.Repeat("я", 100))), maxLabelLen)
}

// flowFixture is two organizations, a router and two pages of A, a page of B, and links.
type flowFixture struct {
	a, b                 uuid.UUID
	router               uuid.UUID
	page, pageOff, pageB uuid.UUID
}

func newFlowFixture(t *testing.T) flowFixture {
	t.Helper()
	f := flowFixture{a: uuid.Must(uuid.NewV4()), b: uuid.Must(uuid.NewV4()), router: uuid.Must(uuid.NewV4()),
		page: uuid.Must(uuid.NewV4()), pageOff: uuid.Must(uuid.NewV4()), pageB: uuid.Must(uuid.NewV4())}
	exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A'), ($2, 'B')", f.a, f.b)
	exec(t, `INSERT INTO landingpage (id, name, template, style, organization_id, status) VALUES
		($1, 'Menu', 'links', 'default', $4, 'active'), ($2, 'Off', 'links', 'default', $4, 'cancelled'), ($3, 'Theirs', 'links', 'default', $5, 'active')`,
		f.page, f.pageOff, f.pageB, f.a, f.b)
	exec(t, `INSERT INTO router (id, name, mode, organization_id, status) VALUES ($1, 'Split', 'auto', $2, 'active')`, f.router, f.a)
	exec(t, `INSERT INTO shorturl (key, target, organization_id, router_id) VALUES ('fentry', 'https://entry.example', $1, $2)`, f.a, f.router)
	exec(t, `INSERT INTO shorturl (key, target, organization_id) VALUES ('fa', 'https://a.example', $1), ('fb', 'https://b.example', $1),
		('fsecret', 'https://secret.example', $1), ('fbee', 'https://bee.example', $2)`, f.a, f.b)
	exec(t, `INSERT INTO shorturl (key, target, organization_id, landing_page_id) VALUES ('fpage', 'https://unused.example', $1, $2)`, f.a, f.page)
	exec(t, `INSERT INTO router_branch (id, router_id, position, label, condition_cel, target_key) VALUES
		($1, $3, 0, 'A', 'rnd < 0.5', 'fa'), ($2, $3, 1, 'B', 'rnd < 0.9', 'fb')`, uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4()), f.router)
	return f
}

// TestProcessFlows: a routed click writes the entry row (to_router) and a click row of each picked link
// (from_router); a protected branch is an exit row instead; a page tag is kept only for an active page of
// the link's organization.
func TestProcessFlows(t *testing.T) {
	db.WithTables(t, flowTables, func() {
		ctx := context.Background()
		f := newFlowFixture(t)
		now := time.Now().UTC()
		r := f.router

		require.NoError(t, Process(ctx, Event{Key: "fentry", IP: "203.0.113.9", UserAgent: flowUA, Timestamp: now, QR: ptr("poster"), UTMSource: "news",
			ToRouter: &r, Hops: []Hop{{Router: r, Key: "fpage", ToPage: &f.page}}}))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = 'fentry' AND to_router = $1 AND from_router IS NULL", r))
		assert.Equal(t, 1, db.ScanInt(t, `SELECT count(*) FROM click_event WHERE key = 'fpage' AND from_router = $1 AND to_page = $2 AND to_router IS NULL
			AND qr IS NULL AND utm_source = 'news' AND org_id = $3`, r, f.page, f.a), "the hop keeps the campaign tags, not the QR code")
		assert.Equal(t, 1, db.ScanInt(t, `SELECT count(DISTINCT visitor) FROM click_event WHERE key IN ('fentry', 'fpage') AND visitor IS NOT NULL`), "same visitor code")

		// a protected branch: no click row of the link (it's recorded when it opens), an exit row of the router
		require.NoError(t, Process(ctx, Event{Key: "fentry", UserAgent: flowUA, Timestamp: now, ToRouter: &r,
			Hops: []Hop{{Router: r, Key: "fsecret", Label: "Secret", Protected: true}}}))
		assert.Equal(t, 0, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = 'fsecret'"))
		assert.Equal(t, 1, db.ScanInt(t, `SELECT count(*) FROM exit_event WHERE src_kind = 'router' AND src_id = $1 AND exit_kind = 'link'
			AND exit_id = 'fsecret' AND label = 'Secret' AND org_id = $2`, r, f.a))
		// …but not for a bot
		require.NoError(t, Process(ctx, Event{Key: "fentry", UserAgent: "Googlebot/2.1 (+http://www.google.com/bot.html)", Timestamp: now, ToRouter: &r,
			Hops: []Hop{{Router: r, Key: "fsecret", Protected: true}, {Router: r, Key: "fa"}}}))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM exit_event"))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = 'fa' AND bot"), "a bot's hop is a bot click of the picked link")

		// page tags
		for _, c := range []struct {
			key  string
			page uuid.UUID
			kept bool
		}{{"fa", f.page, true}, {"fb", f.pageOff, false}, {"fb", f.pageB, false}, {"fbee", f.page, false}, {"fb", uuid.Must(uuid.NewV4()), false}} {
			page := c.page
			exec(t, "TRUNCATE click_event")
			require.NoError(t, Process(ctx, Event{Key: c.key, UserAgent: flowUA, Timestamp: now, FromPage: &page}))
			assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1", c.key), "the click counts either way")
			want := 0
			if c.kept {
				want = 1
			}
			assert.Equal(t, want, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND from_page = $2", c.key, page), "%s tagged %s", c.key, page)
		}

		// beacon exits
		require.NoError(t, RecordPageExit(ctx, f.page, "tel:+1", "  Call\nus ", now))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM exit_event WHERE src_kind = 'page' AND src_id = $1 AND exit_kind = 'url' AND exit_id = 'tel:+1' AND label = 'Call us' AND org_id = $2", f.page, f.a))
	})
}

func ptr(s string) *string { return &s }

// ensureMonth creates the partitions of ts's month for the test, and drops them afterwards when the test
// created them.
func ensureMonth(t *testing.T, ts time.Time) {
	t.Helper()
	name := ts.UTC().Format("y2006m01")
	if db.ScanInt(t, "SELECT count(*) FROM pg_class WHERE relname = $1", "click_event_"+name) > 0 {
		return
	}
	require.NoError(t, EnsurePartition(context.Background(), ts))
	t.Cleanup(func() { exec(t, "DROP TABLE IF EXISTS click_event_"+name+", exit_event_"+name) })
}

// flowClick inserts a human click row with flow columns.
func flowClick(t *testing.T, n int, key string, org uuid.UUID, ts time.Time, toRouter, toPage, fromRouter, fromPage *uuid.UUID) {
	t.Helper()
	ensureMonth(t, ts)
	for i := 0; i < n; i++ {
		exec(t, `INSERT INTO click_event (ts, key, org_id, bot, country, referrer, device, os, browser, to_router, to_page, from_router, from_page)
			VALUES ($1, $2, $3, false, 'DE', '(direct)', 'desktop', 'windows', 'chrome', $4, $5, $6, $7)`, ts, key, org, toRouter, toPage, fromRouter, fromPage)
	}
}

func exitRow(t *testing.T, n int, ts time.Time, org uuid.UUID, kind string, src uuid.UUID, exitKind, exitID, label string) {
	t.Helper()
	ensureMonth(t, ts)
	for i := 0; i < n; i++ {
		exec(t, `INSERT INTO exit_event (ts, org_id, src_kind, src_id, exit_kind, exit_id, label) VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''))`,
			ts, org, kind, src, exitKind, exitID, label)
	}
}

// TestFlowOf: the report reads entries and exits from the raw rows, per local day in the viewer's zone,
// within the caller's organization.
func TestFlowOf(t *testing.T) {
	db.WithTables(t, flowTables, func() {
		ctx := context.Background()
		f := newFlowFixture(t)
		r := f.router
		jer, err := time.LoadLocation("Asia/Jerusalem")
		require.NoError(t, err)
		now := time.Now().In(jer)
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, jer)
		yesterday := today.AddDate(0, 0, -1)
		// 23:30 UTC the day before yesterday is already "yesterday" in Jerusalem
		lateUTC := time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 0, 30, 0, 0, jer).UTC()

		// router: 10 entries; 4 → fa (one at the edge of the day), 3 → fb, 1 → the protected fsecret; 2 no match
		flowClick(t, 9, "fentry", f.a, today.Add(10*time.Hour), &r, nil, nil, nil)
		flowClick(t, 1, "fentry", f.a, lateUTC, &r, nil, nil, nil)
		flowClick(t, 3, "fa", f.a, today.Add(10*time.Hour), nil, nil, &r, nil)
		flowClick(t, 1, "fa", f.a, lateUTC, nil, nil, &r, nil)
		flowClick(t, 3, "fb", f.a, today.Add(10*time.Hour), nil, nil, &r, nil)
		exitRow(t, 1, today.Add(10*time.Hour), f.a, SourceRouter, r, ExitLink, "fsecret", "Secret")
		// noise: a bot entry, another org's row, an old row
		exec(t, `INSERT INTO click_event (ts, key, org_id, bot, country, referrer, device, os, browser, to_router)
			VALUES ($1, 'fentry', $2, true, 'DE', '(direct)', 'desktop', 'windows', 'chrome', $3)`, today.Add(time.Hour), f.a, r)
		flowClick(t, 1, "fbee", f.b, today.Add(time.Hour), &r, nil, nil, nil)
		flowClick(t, 1, "fentry", f.a, today.AddDate(0, 0, -40), &r, nil, nil, nil)

		q := FlowQuery{Kind: SourceRouter, ID: r, OrgID: &f.a, From: yesterday, To: today, Loc: jer, HistoryDays: -1}
		rep, err := FlowOf(ctx, q, 2)
		require.NoError(t, err)
		assert.Equal(t, "Split", rep.Name)
		assert.Equal(t, "auto", rep.Mode)
		assert.Equal(t, []string{"fentry"}, rep.EntryLinks)
		assert.Equal(t, 10, rep.Entries)
		assert.Equal(t, map[string]int{yesterday.Format(time.DateOnly): 1, today.Format(time.DateOnly): 9}, rep.EntriesByDay)
		require.Len(t, rep.Exits, 3, "the branches in order, then the protected link")
		assert.Equal(t, FlowExit{Kind: ExitLink, ID: "fa", Label: "A", Target: "https://a.example", Clicks: 4,
			ByDay: map[string]int{yesterday.Format(time.DateOnly): 1, today.Format(time.DateOnly): 3}}, rep.Exits[0])
		assert.Equal(t, "fb", rep.Exits[1].ID)
		assert.Equal(t, 3, rep.Exits[1].Clicks)
		assert.Equal(t, "fsecret", rep.Exits[2].ID)
		assert.Equal(t, "Secret", rep.Exits[2].Label)
		assert.Equal(t, 1, rep.Exits[2].Clicks)
		assert.Equal(t, 8, rep.Exited)
		assert.Equal(t, 2, rep.NoExit)

		// totals only at level 1; a branch nobody took is still listed
		exec(t, `INSERT INTO router_branch (id, router_id, position, label, target_key) VALUES ($1, $2, 2, 'C', 'fpage')`, uuid.Must(uuid.NewV4()), r)
		rep, err = FlowOf(ctx, q, 1)
		require.NoError(t, err)
		assert.Nil(t, rep.EntriesByDay)
		assert.Nil(t, rep.Exits[0].ByDay)
		assert.Equal(t, "fpage", rep.Exits[2].ID)
		assert.Equal(t, 0, rep.Exits[2].Clicks)

		// the plan's history window clamps the range
		old := q
		old.From, old.HistoryDays = today.AddDate(0, 0, -60), 30
		rep, err = FlowOf(ctx, old, 2)
		require.NoError(t, err)
		assert.Equal(t, today.AddDate(0, 0, -30).Format(time.DateOnly), rep.HistoryFrom)
		assert.Equal(t, 10, rep.Entries)

		// another organization can't see it; the platform sees every org's rows
		_, err = FlowOf(ctx, FlowQuery{Kind: SourceRouter, ID: r, OrgID: &f.b, From: yesterday, To: today, Loc: jer, HistoryDays: -1}, 2)
		assert.ErrorIs(t, err, service.ErrNotFound)
		rep, err = FlowOf(ctx, FlowQuery{Kind: SourceRouter, ID: r, From: yesterday, To: today, Loc: jer, HistoryDays: -1}, 2)
		require.NoError(t, err)
		assert.Equal(t, 11, rep.Entries)
		_, err = FlowOf(ctx, FlowQuery{Kind: "funnel", ID: r, OrgID: &f.a}, 2)
		assert.ErrorIs(t, err, service.ErrValidation)

		// page: entries are the rows that opened it, exits its tagged clicks and beacon rows, busiest first
		p := f.page
		flowClick(t, 6, "fpage", f.a, today.Add(9*time.Hour), nil, &p, nil, nil)
		flowClick(t, 1, "fa", f.a, today.Add(9*time.Hour), nil, nil, nil, &p)
		exitRow(t, 3, today.Add(9*time.Hour), f.a, SourcePage, p, ExitURL, "tel:+1", "Call")
		exitRow(t, 1, today.Add(11*time.Hour), f.a, SourcePage, p, ExitURL, "tel:+1", "Call us")
		rep, err = FlowOf(ctx, FlowQuery{Kind: SourcePage, ID: p, OrgID: &f.a, From: yesterday, To: today, Loc: jer, HistoryDays: -1}, 2)
		require.NoError(t, err)
		assert.Equal(t, "Menu", rep.Name)
		assert.Equal(t, []string{"fpage"}, rep.EntryLinks)
		assert.Equal(t, 6, rep.Entries)
		require.Len(t, rep.Exits, 2)
		assert.Equal(t, FlowExit{Kind: ExitURL, ID: "tel:+1", Label: "Call us", Clicks: 4, ByDay: map[string]int{today.Format(time.DateOnly): 4}}, rep.Exits[0], "the latest label")
		assert.Equal(t, "fa", rep.Exits[1].ID)
		assert.Equal(t, 5, rep.Exited)
		assert.Equal(t, 1, rep.NoExit)

		csv, err := FlowCSV(rep)
		require.NoError(t, err)
		assert.Contains(t, csv, "date,exit_kind,exit,label,clicks\n")
		assert.Contains(t, csv, today.Format(time.DateOnly)+",,(entries),,6\n")
		assert.Contains(t, csv, "total,url,tel:+1,Call us,4\n")
		assert.Contains(t, csv, "total,,(no exit),,1\n")
	})
}

func TestFoldURLExits(t *testing.T) {
	var exits []FlowExit
	exits = append(exits, FlowExit{Kind: ExitLink, ID: "k", Clicks: 1})
	for i := 0; i < maxURLExits+3; i++ {
		exits = append(exits, FlowExit{Kind: ExitURL, ID: "u" + string(rune('a'+i%26)), Clicks: 2, ByDay: map[string]int{"2026-12-01": 2}})
	}
	out := foldURLExits(exits, true)
	require.Len(t, out, 1+maxURLExits+1)
	last := out[len(out)-1]
	assert.Equal(t, ValueOther, last.ID)
	assert.Equal(t, 6, last.Clicks)
	assert.Equal(t, 6, last.ByDay["2026-12-01"])
	assert.Len(t, foldURLExits(exits[:5], false), 5)
}

// TestFlowSourceTriggers: deleting a page or a router deletes its exit rows; moving one to another
// organization moves them; deleting an organization takes them too (tenant.DeleteOrg does it explicitly).
func TestFlowSourceTriggers(t *testing.T) {
	db.WithTables(t, flowTables, func() {
		f := newFlowFixture(t)
		now := time.Now()
		exitRow(t, 2, now, f.a, SourcePage, f.page, ExitURL, "tel:1", "")
		exitRow(t, 1, now, f.a, SourcePage, f.pageOff, ExitURL, "tel:1", "")
		exitRow(t, 1, now, f.a, SourceRouter, f.router, ExitLink, "fsecret", "")
		exec(t, "UPDATE landingpage SET organization_id = $1 WHERE id = $2", f.b, f.page)
		assert.Equal(t, 2, db.ScanInt(t, "SELECT count(*) FROM exit_event WHERE org_id = $1", f.b))
		exec(t, "DELETE FROM landingpage WHERE id = $1", f.page)
		assert.Equal(t, 0, db.ScanInt(t, "SELECT count(*) FROM exit_event WHERE src_id = $1", f.page))
		exec(t, "UPDATE router SET organization_id = $1 WHERE id = $2", f.b, f.router)
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM exit_event WHERE org_id = $1", f.b))
		exec(t, "DELETE FROM router_branch")
		exec(t, "DELETE FROM shorturl WHERE router_id IS NOT NULL")
		exec(t, "DELETE FROM router WHERE id = $1", f.router)
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM exit_event"), "only the other page's row is left")
	})
}

// TestFlowOfCampaign: a router's flow narrowed to one campaign counts the entries through that campaign's
// links and only the hops (and protected exits) of those visits, paired with their entry row; a page's flow
// can't be narrowed.
func TestFlowOfCampaign(t *testing.T) {
	db.WithTables(t, append(append([]string{}, flowTables...), "campaign"), func() {
		ctx := context.Background()
		f := newFlowFixture(t)
		r := f.router
		camp := uuid.Must(uuid.NewV4())
		exec(t, `INSERT INTO campaign (id, name, organization_id, status) VALUES ($1, 'Poster', $2, 'active')`, camp, f.a)
		exec(t, `UPDATE shorturl SET campaign_id = $1 WHERE key = 'fentry'`, camp)
		exec(t, `INSERT INTO shorturl (key, target, organization_id, router_id) VALUES ('fnews', 'https://news.example', $1, $2)`, f.a, r)

		now := time.Now().UTC().Truncate(time.Second)
		click := func(entry, picked string, at time.Time, ip string, protected bool) {
			ev := Event{Key: entry, IP: ip, UserAgent: flowUA, Timestamp: at, ToRouter: &r}
			if picked != "" {
				ev.Hops = []Hop{{Router: r, Key: picked, Protected: protected}}
			}
			require.NoError(t, Process(ctx, ev))
		}
		// the poster (campaign): 3 visits → fa, fa, protected fsecret; 1 no match
		click("fentry", "fa", now.Add(-4*time.Minute), "203.0.113.1", false)
		click("fentry", "fa", now.Add(-3*time.Minute), "203.0.113.2", false)
		click("fentry", "fsecret", now.Add(-2*time.Minute), "203.0.113.3", true)
		click("fentry", "", now.Add(-1*time.Minute), "203.0.113.4", false)
		// the newsletter (no campaign): 2 visits → fb, one at the same instant as a poster visit
		click("fnews", "fb", now.Add(-4*time.Minute), "198.51.100.1", false)
		click("fnews", "fb", now.Add(-30*time.Second), "198.51.100.2", false)

		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		q := FlowQuery{Kind: SourceRouter, ID: r, OrgID: &f.a, From: day.AddDate(0, 0, -1), To: day, Loc: time.UTC, HistoryDays: -1}
		exitsOf := func(rep *FlowReport) map[string]int {
			m := map[string]int{}
			for _, e := range rep.Exits {
				m[e.ID] = e.Clicks
			}
			return m
		}

		all, err := FlowOf(ctx, q, 2)
		require.NoError(t, err)
		assert.Equal(t, 6, all.Entries)
		assert.Equal(t, map[string]int{"fa": 2, "fb": 2, "fsecret": 1}, exitsOf(all))

		q.CampaignID = &camp
		poster, err := FlowOf(ctx, q, 2)
		require.NoError(t, err)
		assert.Equal(t, 4, poster.Entries)
		assert.Equal(t, map[string]int{"fa": 2, "fb": 0, "fsecret": 1}, exitsOf(poster), "the newsletter's hop at the same instant is another visitor")
		assert.Equal(t, 1, poster.NoExit)

		q.CampaignID, q.NoCampaign = nil, true
		none, err := FlowOf(ctx, q, 2)
		require.NoError(t, err)
		assert.Equal(t, 2, none.Entries)
		assert.Equal(t, map[string]int{"fa": 0, "fb": 2}, exitsOf(none))
		assert.Equal(t, 0, none.NoExit)

		_, err = FlowOf(ctx, FlowQuery{Kind: SourcePage, ID: f.page, OrgID: &f.a, From: q.From, To: q.To, Loc: time.UTC, HistoryDays: -1, CampaignID: &camp}, 2)
		assert.ErrorIs(t, err, service.ErrValidation)
	})
}
