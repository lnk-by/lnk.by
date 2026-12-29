package alerts

import (
	"context"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/notify"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

var tables = []string{"organization", "customer"}

func exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	conn, err := shareddb.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}

func newOrg(t *testing.T, plan int) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV4())
	exec(t, `INSERT INTO organization (id, name, status, plan) VALUES ($1, 'Acme', 'active', $2)`, id, plan)
	return id
}

func newUser(t *testing.T, org uuid.UUID, role string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV4())
	exec(t, `INSERT INTO customer (id, email, name, status) VALUES ($1, $2, 'U', 'active')`, id, id.String()+"@x.io")
	exec(t, `INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $2, $3)`, id, org, role)
	return id
}

// link adds an active short link valid until `until` (zero: the default far future).
func link(t *testing.T, org uuid.UUID, key string, until time.Time) {
	t.Helper()
	if until.IsZero() {
		exec(t, `INSERT INTO shorturl (key, target, organization_id, status) VALUES ($1, 'https://example.com', $2, 'active')`, key, org)
		return
	}
	exec(t, `INSERT INTO shorturl (key, target, organization_id, status, valid_from, valid_until) VALUES ($1, 'https://example.com', $2, 'active', $3, $4)`,
		key, org, until.Add(-30*24*time.Hour), until)
}

func newRouter(t *testing.T, org uuid.UUID, name, mode string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV4())
	exec(t, `INSERT INTO router (id, name, mode, organization_id, status) VALUES ($1, $2, $3, $4, 'active')`, id, name, mode, org)
	return id
}

func addBranch(t *testing.T, router uuid.UUID, pos int, target, cel, ui string) {
	t.Helper()
	exec(t, `INSERT INTO router_branch (id, router_id, position, target_key, condition_cel, condition_ui) VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, '')::jsonb)`,
		uuid.Must(uuid.NewV4()), router, pos, target, cel, ui)
}

func ofKey(alerts []notify.Alert, key string) []notify.Alert {
	var out []notify.Alert
	for _, a := range alerts {
		if a.Key == key {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Subject < out[j].Subject })
	return out
}

func TestRouterAlerts(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		now := time.Now()
		org := newOrg(t, 3)
		for _, k := range []string{"entry", "ok", "gone", "old", "hub", "a", "b"} {
			link(t, org, k, time.Time{})
		}
		link(t, org, "expired", now.Add(-time.Hour))
		exec(t, `UPDATE shorturl SET status = 'cancelled' WHERE key = 'gone'`)

		// dead targets + a rule after an unconditional rule + a broken condition; in use through "entry"
		bad := newRouter(t, org, "Promo", "auto")
		exec(t, `UPDATE shorturl SET router_id = $1 WHERE key = 'entry'`, bad)
		addBranch(t, bad, 0, "expired", `country == "DE"`, "")
		addBranch(t, bad, 1, "gone", `country ==`, "")
		addBranch(t, bad, 2, "ok", "", "")
		addBranch(t, bad, 3, "ok", `country == "FR"`, "")

		// fine, but not in use: nothing reported even with problems
		unused := newRouter(t, org, "Unused", "auto")
		addBranch(t, unused, 0, "expired", "", "")

		// split over 100 % in one group (two groups of 60 % each are fine)
		split := newRouter(t, org, "AB", "auto")
		exec(t, `UPDATE shorturl SET router_id = $1 WHERE key = 'old'`, split)
		addBranch(t, split, 0, "ok", `rnd < 0.7`, `{"kind":"branch","v":1,"attrCel":"","schedule":null,"split":70}`)
		addBranch(t, split, 1, "ok", `rnd < 1.0`, `{"kind":"branch","v":1,"attrCel":"","schedule":null,"split":45}`)
		addBranch(t, split, 2, "ok", `(country == "IL") && (rnd < 0.6)`, `{"kind":"branch","v":1,"attrCel":"country == \"IL\"","schedule":null,"split":60}`)

		// a loop: hub → a (→ router 2) → b (→ hub); a pick router with an unconditional button is fine
		hub := newRouter(t, org, "Hub", "pick")
		r2 := newRouter(t, org, "Second", "auto")
		exec(t, `UPDATE shorturl SET router_id = $1 WHERE key = 'a'`, r2)
		exec(t, `UPDATE shorturl SET router_id = $1 WHERE key = 'b'`, hub)
		page := uuid.Must(uuid.NewV4())
		exec(t, `INSERT INTO landingpage (id, name, template, style, organization_id, status, router_id) VALUES ($1, 'P', 't', 's', $2, 'active', $3)`, page, org, hub)
		addBranch(t, hub, 0, "a", "", "")
		addBranch(t, hub, 1, "ok", "", "")
		addBranch(t, r2, 0, "b", "", "")

		got, err := routerAlerts(ctx, now, nil)
		require.NoError(t, err)

		dead := ofKey(got, KeyRouterDeadTarget)
		require.Len(t, dead, 1)
		assert.Equal(t, bad.String(), dead[0].Subject)
		assert.Equal(t, "/?focus=entry", dead[0].Link)
		assert.Equal(t, notify.SeverityProblem, dead[0].Severity)
		assert.Equal(t, notify.AudienceMembers, dead[0].Audience)
		assert.Equal(t, "expired (expired), gone (cancelled)", dead[0].Params["links"])
		assert.Contains(t, dead[0].Title, "Promo")

		unreachable := ofKey(got, KeyRouterUnreachable)
		require.Len(t, unreachable, 1)
		assert.Equal(t, "2, 4", unreachable[0].Params["rules"], "rule 2 is broken, rule 4 follows the unconditional rule 3")

		splits := ofKey(got, KeyRouterSplit)
		require.Len(t, splits, 1)
		assert.Equal(t, split.String(), splits[0].Subject)
		assert.Equal(t, 115, splits[0].Params["total"])

		loops := ofKey(got, KeyRouterLoop)
		require.Len(t, loops, 2, "both routers of the loop are in use")
		byID := map[string]notify.Alert{loops[0].Subject: loops[0], loops[1].Subject: loops[1]}
		assert.Equal(t, "/?focus=b", byID[hub.String()].Link, "a link using the router comes before its page")
		assert.Equal(t, "/?focus=a", byID[r2.String()].Link)
		exec(t, `UPDATE shorturl SET router_id = NULL WHERE key = 'b'`)
		got, err = routerAlerts(ctx, now, nil)
		require.NoError(t, err)
		assert.Empty(t, ofKey(got, KeyRouterLoop))
		// the hub's button to a deleted link: reported with the page that uses the hub
		exec(t, `UPDATE shorturl SET status = 'deleted' WHERE key = 'a'`)
		got, err = routerAlerts(ctx, now, nil)
		require.NoError(t, err)
		var hubDead []notify.Alert
		for _, a := range ofKey(got, KeyRouterDeadTarget) {
			if a.Subject == hub.String() {
				hubDead = append(hubDead, a)
			}
		}
		require.Len(t, hubDead, 1)
		assert.Equal(t, "/pages/"+page.String(), hubDead[0].Link, "only its page uses it now")
		assert.Equal(t, "a (deleted)", hubDead[0].Params["links"])

		// a blocked organization isn't checked
		exec(t, `UPDATE organization SET status = 'blocked' WHERE id = $1`, org)
		got, err = routerAlerts(ctx, now, nil)
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func TestUsageAlerts(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 0) // Free: 1 campaign, 25 links, 1 router, 2 seats
		newUser(t, org, "admin")
		exec(t, `INSERT INTO campaign (id, name, organization_id, status) VALUES ($1, 'C', $2, 'active')`, uuid.Must(uuid.NewV4()), org)
		for i := 0; i < 20; i++ {
			link(t, org, "k"+uuid.Must(uuid.NewV4()).String()[:8], time.Time{})
		}
		got, err := usageAlerts(ctx, time.Now(), nil)
		require.NoError(t, err)

		full := ofKey(got, KeyUsageFull)
		require.Len(t, full, 1)
		assert.Equal(t, "maxCampaigns", full[0].Subject)
		assert.Equal(t, notify.AudienceAdmins, full[0].Audience)
		assert.Equal(t, "/plan", full[0].Link)
		assert.Equal(t, "Campaigns: 1 of 1 used", full[0].Title)

		high := ofKey(got, KeyUsageHigh)
		require.Len(t, high, 1)
		assert.Equal(t, "maxShortURLs", high[0].Subject)
		assert.Equal(t, 80, high[0].Params["pct"])

		// unlimited meters never alert
		exec(t, `UPDATE organization SET plan = 3 WHERE id = $1`, org)
		got, err = usageAlerts(ctx, time.Now(), nil)
		require.NoError(t, err)
		assert.Empty(t, ofKey(got, KeyUsageHigh))
		assert.Empty(t, ofKey(got, KeyUsageFull))
	})
}

func TestLinkAndTokenAlerts(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		now := time.Now()
		org := newOrg(t, 3)
		owner := newUser(t, org, "member")
		link(t, org, "full", time.Time{})
		link(t, org, "half", time.Time{})
		exec(t, `UPDATE shorturl SET total_limit = 100, archived_clicks = 100 WHERE key = 'full'`)
		exec(t, `UPDATE shorturl SET total_limit = 100, archived_clicks = 120, archived_bot_clicks = 30 WHERE key = 'half'`) // 90 human clicks
		link(t, org, "soon", now.Add(2*24*time.Hour))
		link(t, org, "later", now.Add(30*24*time.Hour))
		exec(t, `INSERT INTO link_preview (key, failed_runs) VALUES ('full', 3), ('half', 1)`)
		exec(t, `INSERT INTO api_token (id, organization_id, customer_id, name, prefix, token_hash, expires_at) VALUES
			($1, $3, $4, 'CI', 'lnk_ab', 'h1', $5), ($2, $3, $4, 'Later', 'lnk_cd', 'h2', $6)`,
			uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4()), org, owner, now.Add(36*time.Hour), now.Add(60*24*time.Hour))

		got, err := linkAlerts(ctx, now, nil)
		require.NoError(t, err)
		limit := ofKey(got, KeyClickLimit)
		require.Len(t, limit, 1)
		assert.Equal(t, "full", limit[0].Subject)
		assert.Equal(t, "/?focus=full", limit[0].Link)

		exp := ofKey(got, KeyLinksExpiring)
		require.Len(t, exp, 1)
		assert.Equal(t, "Link soon expires in 2 days", exp[0].Title)
		assert.Equal(t, "/?focus=soon", exp[0].Link)
		link(t, org, "soon2", now.Add(3*24*time.Hour))
		got, err = linkAlerts(ctx, now, nil)
		require.NoError(t, err)
		exp = ofKey(got, KeyLinksExpiring)
		require.Len(t, exp, 1, "one per organization")
		assert.Equal(t, "2 links expire within 7 days", exp[0].Title)
		assert.Equal(t, "soon, soon2", exp[0].Params["keys"])
		// not on the Free plan: its links all expire after 30 days
		exec(t, `UPDATE organization SET plan = 0 WHERE id = $1`, org)
		got, err = linkAlerts(ctx, now, nil)
		require.NoError(t, err)
		assert.Empty(t, ofKey(got, KeyLinksExpiring), "no expiry alert on Free")
		assert.Len(t, ofKey(got, KeyClickLimit), 1, "other link alerts still apply on Free")
		exec(t, `UPDATE organization SET plan = 3 WHERE id = $1`, org)

		prev := ofKey(got, KeyPreviewFailing)
		require.Len(t, prev, 1)
		assert.Equal(t, "/?focus=full", prev[0].Link)

		tokens, err := tokenAlerts(ctx, now, nil)
		require.NoError(t, err)
		require.Len(t, tokens, 1)
		assert.Equal(t, notify.AudienceUserAdmins, tokens[0].Audience, "the owner, admins in copy")
		assert.Equal(t, owner, *tokens[0].UserID)
		assert.Equal(t, "API token “CI” expires in 2 days", tokens[0].Title)
		assert.Equal(t, "/api-tokens", tokens[0].Link)
	})
}

func TestBillingAlerts(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		now := time.Now()
		pastDue, cancelling, term, fine := newOrg(t, 1), newOrg(t, 1), newOrg(t, 1), newOrg(t, 1)
		sub := func(org uuid.UUID, status string, end time.Time, cancel bool, billed int, termPeriods *int) {
			exec(t, `INSERT INTO subscription (id, org_id, plan, currency, period, status, quote, period_start, period_end, provider, cancel_at_end, periods_billed, term_periods, next_retry_at)
				VALUES ($1, $2, 1, 'USD', 'month', $3::text, '{}', $4, $5, 'fake', $6, $7, $8, CASE WHEN $3::text = 'past_due' THEN $5::timestamptz + interval '1 day' END)`,
				uuid.Must(uuid.NewV4()), org, status, end.Add(-30*24*time.Hour), end, cancel, billed, termPeriods)
		}
		three := 3
		sub(pastDue, "past_due", now.Add(-time.Hour), false, 1, nil)
		sub(cancelling, "active", now.Add(3*24*time.Hour), true, 1, nil)
		sub(term, "active", now.Add(5*24*time.Hour), false, 3, &three)
		sub(fine, "active", now.Add(3*24*time.Hour), false, 2, &three)

		got, err := billingAlerts(ctx, now, nil)
		require.NoError(t, err)
		require.Len(t, got, 3)
		pd := ofKey(got, KeyPastDue)
		require.Len(t, pd, 1)
		assert.Equal(t, pastDue, pd[0].OrgID)
		assert.Equal(t, notify.SeverityProblem, pd[0].Severity)
		ce := ofKey(got, KeyCancelAtEnd)
		require.Len(t, ce, 1)
		assert.Equal(t, cancelling, ce[0].OrgID)
		assert.Equal(t, "Your subscription ends in 3 days", ce[0].Title)
		te := ofKey(got, KeyTermEnding)
		require.Len(t, te, 1)
		assert.Equal(t, term, te[0].OrgID)
	})
}

// RunOnce end to end: raised into the inbox once, kept while the condition holds, resolved when it clears.
func TestRunOnceRaisesAndResolves(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		now := time.Now()
		org := newOrg(t, 1)
		admin := newUser(t, org, "admin")
		member := newUser(t, org, "member")
		exec(t, `INSERT INTO subscription (id, org_id, plan, currency, period, status, quote, period_start, period_end, provider)
			VALUES ($1, $2, 1, 'USD', 'month', 'past_due', '{}', $3, $4, 'fake')`, uuid.Must(uuid.NewV4()), org, now.Add(-31*24*time.Hour), now.Add(-24*time.Hour))
		asAdmin := notify.InboxReader{UserID: admin, OrgID: &org, Admin: true}
		asMember := notify.InboxReader{UserID: member, OrgID: &org}
		pastDue := func(r notify.InboxReader) []notify.InboxItem {
			p, err := notify.ListInbox(ctx, r, notify.InboxQuery{})
			require.NoError(t, err)
			var out []notify.InboxItem
			for _, it := range p.Items {
				if it.Source == KeyPastDue {
					out = append(out, it)
				}
			}
			return out
		}

		for range 2 {
			_, err := RunOnce(ctx, now)
			require.NoError(t, err)
			_, err = notify.DrainOnce(ctx)
			require.NoError(t, err)
		}
		items := pastDue(asAdmin)
		require.Len(t, items, 1, "raised once")
		assert.Equal(t, "/plan", items[0].Link)
		assert.False(t, items[0].Resolved)
		assert.Empty(t, pastDue(asMember), "billing is for admins")

		exec(t, `UPDATE subscription SET status = 'active' WHERE org_id = $1`, org)
		_, err := RunOnce(ctx, now.Add(time.Hour))
		require.NoError(t, err)
		items = pastDue(asAdmin)
		require.Len(t, items, 1)
		assert.True(t, items[0].Resolved)
	})
}
