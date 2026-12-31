package linkhealth

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/shorturl"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		_ = os.Setenv("URL_SCREENING", "off") // backups are screened like targets; no reputation lookups in tests
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

var tables = []string{"organization", "customer", "health_target", "health_host_sub", "health_gift", "link_failover", "entitlement_grant", "platform_setting"}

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

func newLink(t *testing.T, org uuid.UUID, key, target string) {
	t.Helper()
	exec(t, `INSERT INTO shorturl (key, target, organization_id, status) VALUES ($1, $2, $3, 'active')`, key, target, org)
}

// fakeWeb answers requests by host name with in-memory handlers: no network at all. An unknown host fails
// like a name that doesn't resolve.
type fakeWeb struct {
	mu       sync.Mutex
	handlers map[string]http.HandlerFunc
	hits     map[string]int
}

func newFakeWeb() *fakeWeb {
	return &fakeWeb{handlers: map[string]http.HandlerFunc{}, hits: map[string]int{}}
}

func (f *fakeWeb) set(host string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[host] = h
}

func (f *fakeWeb) status(host string, code int) {
	f.set(host, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
}

func (f *fakeWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	h := f.handlers[r.URL.Hostname()]
	f.hits[r.URL.Hostname()]++
	f.mu.Unlock()
	if h == nil {
		return nil, &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: r.URL.Hostname(), IsNotFound: true}}
	}
	rec := httptest.NewRecorder()
	h(rec, r)
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

// recorder captures published notification events (the real outbox writes only for subscribed types).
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

func (r *recorder) count(typ string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, e := range r.events {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func record(t *testing.T) *recorder {
	r := &recorder{}
	old := notify.Default
	notify.Default = r
	t.Cleanup(func() { notify.Default = old })
	return r
}

func testEngine(web *fakeWeb) *Engine {
	cfg := DefaultConfig()
	cfg.HostSpacing = 0
	cfg.Thresholds.Retry = time.Millisecond // confirmation re-checks come due at once
	return &Engine{Cfg: cfg, Checker: NewChecker(CheckerOptions{Transport: web}), Node: "test"}
}

// dueNow makes every target due (as if their interval passed).
func dueNow(t *testing.T) {
	exec(t, "UPDATE health_target SET next_check_at = now() - interval '1 second'")
}

// rounds runs n rounds, each after making everything due.
func rounds(t *testing.T, e *Engine, n int) RoundSummary {
	t.Helper()
	var last RoundSummary
	for range n {
		dueNow(t)
		sum, err := e.Round(context.Background())
		require.NoError(t, err)
		last = sum
	}
	return last
}

func reconcile(t *testing.T) ReconcileSummary {
	t.Helper()
	sum, err := Reconcile(context.Background(), time.Now())
	require.NoError(t, err)
	require.False(t, sum.Skipped)
	return sum
}

func redirectFailover(t *testing.T, key string) *string {
	t.Helper()
	u, err := service.RetrieveValue(context.Background(), shorturl.RetrieveValidSQL, key)
	require.NoError(t, err)
	return u.Failover()
}

func TestHostOfMatchesSQL(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		org := newOrg(t, 1)
		targets := []string{"https://Shop.Example.com/a?b#c", "http://user:pw@example.com:8080/x", "HTTPS://EXAMPLE.ORG.", "https://www.example.net",
			"https://[2001:db8::1]/", "ftp://files.example.com/x", "https://a.b.c.example.co.uk:443/path/to?q=1"}
		for i, target := range targets {
			key := "k" + string(rune('a'+i))
			newLink(t, org, key, target)
			conn, err := shareddb.Get(context.Background())
			require.NoError(t, err)
			var got *string
			require.NoError(t, conn.QueryRow(context.Background(), "SELECT target_host FROM shorturl WHERE key = $1", key).Scan(&got))
			conn.Release()
			want := HostOf(target)
			if target == "ftp://files.example.com/x" {
				want = "files.example.com" // SQL reads any scheme's host; such links are never monitored (not http/https targets)
			}
			if want == "" {
				assert.Nil(t, got, target)
			} else if assert.NotNil(t, got, target) {
				assert.Equal(t, want, *got, target)
			}
		}
	})
}

// The whole flow: a slot, the reconcile, checks, confirmation, failover in the redirect lookup, recovery.
func TestMonitoringAndFailover(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		web := newFakeWeb()
		web.status("shop.test", 200)
		web.status("backup.test", 200)
		e := testEngine(web)
		events := record(t)

		org := newOrg(t, 1) // Starter: 3 hosts, every 15 minutes
		newLink(t, org, "sale", "https://shop.test/sale")
		newLink(t, org, "other", "https://shop.test/other")
		user := uuid.Must(uuid.NewV4())

		// Free can't monitor; Starter can, for a host it links to
		free := newOrg(t, 0)
		newLink(t, free, "freelink", "https://shop.test/free")
		err := AddHost(ctx, free, nil, "shop.test")
		require.ErrorIs(t, err, service.ErrForbidden)
		assert.Contains(t, err.Error(), "not available on plan")
		require.ErrorIs(t, AddHost(ctx, org, &user, "nolinks.test"), service.ErrValidation)
		require.ErrorIs(t, AddHost(ctx, org, &user, "localhost"), service.ErrValidation)

		lh, err := SetLinkHealth(ctx, org, &user, "sale", SetLinkHealthInput{Monitor: true, Backups: []string{" https://backup.test/sale ", "https://shop.test/sale", ""}, UnavailablePage: true})
		require.NoError(t, err)
		assert.Equal(t, []string{"https://backup.test/sale"}, lh.Settings.Backups, "trimmed, the target itself and blanks dropped")
		assert.True(t, lh.Status.Monitored)
		assert.Equal(t, CoverageOwn, lh.Status.Coverage)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'health.host_added'"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'link.failover_changed'"))

		sum := reconcile(t)
		assert.Equal(t, 1, sum.Hosts)
		assert.Equal(t, 3, sum.URLs, "two link targets and the backup")
		assert.Equal(t, 2, sum.Links)
		assert.Equal(t, 900, testdb.ScanInt(t, "SELECT interval_seconds FROM health_target WHERE kind = 'host'"))
		assert.Equal(t, 3600, testdb.ScanInt(t, "SELECT min(interval_seconds) FROM health_target WHERE kind = 'url'"), "URLs every 4 × the host interval")

		rounds(t, e, 1)
		badges, err := Badges(ctx, org)
		require.NoError(t, err)
		require.Len(t, badges, 2)
		for _, b := range badges {
			assert.Equal(t, StateUp, b.Status, b.Key)
		}
		fo := redirectFailover(t, "sale")
		assert.Nil(t, fo)

		// the page goes 404: down after 3 checks, the redirect goes to the backup
		web.set("shop.test", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/sale" {
				w.WriteHeader(404)
				return
			}
			w.WriteHeader(200)
		})
		rounds(t, e, 2)
		lh, err = GetLinkHealth(ctx, org, "sale")
		require.NoError(t, err)
		assert.Equal(t, StateUp, lh.Status.Status, "2 failures aren't enough")
		sumRound := rounds(t, e, 1)
		assert.Equal(t, 1, sumRound.LinkChanges)
		lh, err = GetLinkHealth(ctx, org, "sale")
		require.NoError(t, err)
		assert.Equal(t, StateDown, lh.Status.Status)
		assert.Equal(t, CauseGone, lh.Status.Cause)
		assert.Equal(t, 404, lh.Status.LastStatus)
		require.NotNil(t, lh.Status.Failover)
		assert.Equal(t, "https://backup.test/sale", *lh.Status.Failover)
		fo = redirectFailover(t, "sale")
		require.NotNil(t, fo)
		assert.Equal(t, "https://backup.test/sale", *fo)
		assert.Equal(t, 1, events.count(notify.TypeLinkDown))
		otherFo := redirectFailover(t, "other")
		assert.Nil(t, otherFo, "the other page of the host is fine")

		// the backup breaks too: the unavailable page
		web.status("backup.test", 500)
		rounds(t, e, 3)
		fo = redirectFailover(t, "sale")
		require.NotNil(t, fo)
		assert.Equal(t, FailoverUnavailable, *fo)

		// without the unavailable page: the normal redirect
		_, err = SetLinkHealth(ctx, org, &user, "sale", SetLinkHealthInput{Backups: []string{"https://backup.test/sale"}})
		require.NoError(t, err)
		fo = redirectFailover(t, "sale")
		assert.Nil(t, fo)

		// recovery: up after 2 good checks, the redirect back to normal, link.recovered sent
		web.status("shop.test", 200)
		rounds(t, e, 2)
		lh, err = GetLinkHealth(ctx, org, "sale")
		require.NoError(t, err)
		assert.Equal(t, StateUp, lh.Status.Status)
		assert.Equal(t, 1, events.count(notify.TypeLinkRecovered))

		// the whole site goes away: every link of the host is down (host check), with backup failover
		web.set("shop.test", nil)
		web.status("backup.test", 200)
		rounds(t, e, 3)
		badges, err = Badges(ctx, org)
		require.NoError(t, err)
		for _, b := range badges {
			assert.Equal(t, StateDown, b.Status, b.Key)
			assert.Equal(t, CauseUnreachable, b.Cause, b.Key)
		}
		fo = redirectFailover(t, "sale")
		require.NotNil(t, fo)

		page, err := Hosts(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, Quota{Limit: 3, Plan: 3, Used: 1, IntervalMinutes: 15, SlotFree: true}, page.Quota)
		require.NotEmpty(t, page.Hosts)
		assert.Equal(t, "shop.test", page.Hosts[0].Host)
		assert.Equal(t, CoverageOwn, page.Hosts[0].Coverage)
		assert.Equal(t, StateDown, page.Hosts[0].State)
		assert.Equal(t, 2, page.Hosts[0].Broken)

		// removing the slot ends monitoring: no target, no failover
		require.NoError(t, RemoveHost(ctx, org, nil, true, "shop.test"))
		require.ErrorIs(t, RemoveHost(ctx, org, nil, true, "shop.test"), service.ErrNotFound)
		reconcile(t)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM health_link"))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM health_target"))
		fo = redirectFailover(t, "sale")
		assert.Nil(t, fo)
	})
}

func TestQuotaAndDowngrade(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		for _, h := range []string{"a.test", "b.test", "c.test", "d.test"} {
			newLink(t, org, h[:1], "https://"+h+"/")
		}
		for _, h := range []string{"a.test", "b.test", "c.test"} {
			require.NoError(t, AddHost(ctx, org, nil, h))
		}
		require.NoError(t, AddHost(ctx, org, nil, "a.test"), "adding again is a no-op")
		err := AddHost(ctx, org, nil, "d.test")
		require.ErrorIs(t, err, service.ErrForbidden)
		assert.Contains(t, err.Error(), "monitored host quota of 3 reached for plan 1")

		// a referral bonus slot
		exec(t, `INSERT INTO entitlement_grant (id, org_id, feature, delta, source_kind, status) VALUES (gen_random_uuid(), $1, 'max_monitored_hosts', 1, 'referral_step', 'active')`, org)
		cv, err := CoverageFor(ctx, org, "https://d.test/x")
		require.NoError(t, err)
		assert.Equal(t, Quota{Limit: 4, Plan: 3, Bonus: 1, Used: 3, IntervalMinutes: 15, SlotFree: true}, cv.Quota)
		require.NoError(t, AddHost(ctx, org, nil, "d.test"))

		// downgrade to Free: every slot over the quota, nothing checked
		exec(t, "DELETE FROM entitlement_grant")
		exec(t, "UPDATE organization SET plan = 0 WHERE id = $1", org)
		sum := reconcile(t)
		assert.Equal(t, 4, sum.OverQuota)
		assert.Equal(t, 0, sum.Hosts)
		page, err := Hosts(ctx, org)
		require.NoError(t, err)
		for _, h := range page.Hosts {
			assert.True(t, h.OverQuota, h.Host)
			assert.Equal(t, CoverageNone, h.Coverage, h.Host)
		}
		// back on Pro: the oldest slots come back first
		exec(t, "UPDATE organization SET plan = 2 WHERE id = $1", org)
		sum = reconcile(t)
		assert.Equal(t, 0, sum.OverQuota)
		assert.Equal(t, 4, sum.Hosts)
		assert.Equal(t, 300, testdb.ScanInt(t, "SELECT min(interval_seconds) FROM health_target WHERE kind = 'host'"), "Pro: every 5 minutes")
	})
}

// Shared monitoring: a gift from 3 organizations on, never below; when the sponsor stops a popular host stays on
// the house, an unpopular one ends with a health_gift row (the monitoring_stopped alert).
func TestGiftsAndHouse(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		sponsor := newOrg(t, 2)
		newLink(t, sponsor, "s1", "https://popular.test/s")
		require.NoError(t, AddHost(ctx, sponsor, nil, "popular.test"))

		rider := newOrg(t, 0) // a Free organization: no slots at all
		newLink(t, rider, "r1", "https://popular.test/r")
		cv, err := CoverageFor(ctx, rider, "https://popular.test/r")
		require.NoError(t, err)
		assert.Equal(t, CoverageNone, cv.Coverage, "2 organizations: nothing shared, nothing revealed")
		reconcile(t)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM health_link WHERE organization_id = $1", rider))

		third := newOrg(t, 0)
		cv, err = CoverageFor(ctx, third, "https://popular.test/t")
		require.NoError(t, err)
		assert.Equal(t, CoverageGift, cv.Coverage, "this one would be the third: a gift")
		newLink(t, third, "t1", "https://popular.test/t")
		sum := reconcile(t)
		assert.Equal(t, 2, sum.Gifts)
		var cov string
		conn, err := shareddb.Get(ctx)
		require.NoError(t, err)
		require.NoError(t, conn.QueryRow(ctx, "SELECT coverage FROM health_link WHERE key = 'r1'").Scan(&cov))
		conn.Release()
		assert.Equal(t, "gift", cov)
		assert.Equal(t, 300, testdb.ScanInt(t, "SELECT interval_seconds FROM health_target WHERE kind = 'host'"), "free riders get the sponsor's interval")

		// the sponsor stops with 3 organizations (< 5): checks stop, the gifts end
		require.NoError(t, RemoveHost(ctx, sponsor, nil, true, "popular.test"))
		sum = reconcile(t)
		assert.Equal(t, 2, sum.GiftsEnded)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM health_target"))
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM health_gift WHERE stopped_at IS NOT NULL"))
		page, err := Hosts(ctx, rider)
		require.NoError(t, err)
		require.Len(t, page.Hosts, 1)
		assert.True(t, page.Hosts[0].Stopped)
		// reconciling again changes nothing
		sum = reconcile(t)
		assert.Equal(t, 0, sum.GiftsEnded)

		// a rider leaving the host forgets its gift
		exec(t, "UPDATE shorturl SET status = 'cancelled' WHERE key = 't1'")
		reconcile(t)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM health_gift"))

		// 5 organizations: the sponsor comes back, then stops; the host stays on the house
		exec(t, "UPDATE shorturl SET status = 'active' WHERE key = 't1'")
		for i := range 2 {
			o := newOrg(t, 0)
			newLink(t, o, "x"+string(rune('a'+i)), "https://popular.test/x")
		}
		require.NoError(t, AddHost(ctx, sponsor, nil, "popular.test"))
		reconcile(t)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM health_gift WHERE stopped_at IS NOT NULL"), "the gift is back")
		require.NoError(t, RemoveHost(ctx, sponsor, nil, true, "popular.test"))
		sum = reconcile(t)
		assert.Equal(t, 1, sum.HouseHosts)
		assert.Equal(t, 0, sum.GiftsEnded)
		assert.Equal(t, 3600, testdb.ScanInt(t, "SELECT interval_seconds FROM health_target WHERE kind = 'host' AND on_house"))
		cv, err = CoverageFor(ctx, rider, "https://popular.test/r")
		require.NoError(t, err)
		assert.Equal(t, CoverageHouse, cv.Coverage)

		// the gift settings come from System settings
		exec(t, "INSERT INTO platform_setting (key, value) VALUES ('health.share_min_orgs', '10')")
		assert.Equal(t, 10, RulesFromSettings(ctx).ShareMinOrgs)
	})
}

// Two nodes claiming at once never get the same target; URL checks are capped per host and round.
func TestClaimIsExclusive(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		for i := range 40 {
			exec(t, "INSERT INTO health_target (kind, host, url, interval_seconds) VALUES ('url', $1, $2, 60)", "h"+string(rune('a'+i%4))+".test", "https://x.test/"+string(rune('a'+i)))
		}
		var wg sync.WaitGroup
		got := make([][]target, 4)
		for n := range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ts, err := claim(ctx, "node"+string(rune('0'+n)), 40, 100)
				assert.NoError(t, err)
				got[n] = ts
			}()
		}
		wg.Wait()
		seen := map[int64]bool{}
		total := 0
		for _, ts := range got {
			for _, tg := range ts {
				assert.False(t, seen[tg.ID], "target %d claimed twice", tg.ID)
				seen[tg.ID] = true
				total++
			}
		}
		assert.Equal(t, 40, total)
		more, err := claim(ctx, "late", 40, 100)
		require.NoError(t, err)
		assert.Empty(t, more, "claimed targets are no longer due")

		dueNow(t)
		capped, err := claim(ctx, "capped", 40, 3)
		require.NoError(t, err)
		assert.Len(t, capped, 12, "3 URLs of each of the 4 hosts")
	})
}

func TestReconcileLock(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		conn, err := shareddb.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()
		tx, err := conn.Begin(ctx)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback(ctx) }()
		_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", reconcileLockID)
		require.NoError(t, err)
		sum, err := Reconcile(ctx, time.Now())
		require.NoError(t, err)
		assert.True(t, sum.Skipped)
	})
}

func TestLinkHealthValidation(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		other := newOrg(t, 1)
		newLink(t, org, "web", "https://site.test/")
		page := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO landingpage (id, name, template, style, organization_id, status) VALUES ($1, 'P', 't', 's', $2, 'active')", page, org)
		exec(t, "INSERT INTO shorturl (key, target, organization_id, status, landing_page_id) VALUES ('page', '', $1, 'active', $2)", org, page)

		_, err := GetLinkHealth(ctx, other, "web")
		require.ErrorIs(t, err, service.ErrNotFound, "another organization's link")
		_, err = SetLinkHealth(ctx, org, nil, "page", SetLinkHealthInput{Monitor: true})
		require.ErrorIs(t, err, service.ErrValidation)
		_, err = SetLinkHealth(ctx, org, nil, "web", SetLinkHealthInput{Backups: []string{"javascript:alert(1)"}})
		require.Error(t, err)
		_, err = SetLinkHealth(ctx, org, nil, "web", SetLinkHealthInput{Backups: []string{"https://1.test/", "https://2.test/", "https://3.test/", "https://4.test/", "https://5.test/", "https://6.test/"}})
		require.ErrorIs(t, err, service.ErrValidation)

		lh, err := GetLinkHealth(ctx, org, "web")
		require.NoError(t, err)
		assert.False(t, lh.Status.Monitored)
		assert.Equal(t, "site.test", lh.Status.Host)
		assert.True(t, lh.Coverage.Entitled)
		assert.True(t, lh.Coverage.Monitorable)
		assert.Empty(t, lh.Settings.Backups)

		// clearing everything removes the row
		_, err = SetLinkHealth(ctx, org, nil, "web", SetLinkHealthInput{Backups: []string{"https://1.test/"}})
		require.NoError(t, err)
		_, err = SetLinkHealth(ctx, org, nil, "web", SetLinkHealthInput{})
		require.NoError(t, err)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM link_failover"))

		// a member removes only the slot they took
		alice, bob := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		for _, id := range []uuid.UUID{alice, bob} {
			exec(t, "INSERT INTO customer (id, email, name, status) VALUES ($1, $2, 'U', 'active')", id, id.String()+"@x.io")
		}
		require.NoError(t, AddHost(ctx, org, &alice, "site.test"))
		require.ErrorIs(t, RemoveHost(ctx, org, &bob, false, "site.test"), service.ErrForbidden)
		require.NoError(t, RemoveHost(ctx, org, &alice, false, "site.test"))
	})
}

// RunOnce (the lambda) reconciles and checks everything due; RunLoop stops with its context and honours Touch.
func TestRunOnceAndLoop(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		web := newFakeWeb()
		web.status("loop.test", 200)
		org := newOrg(t, 1)
		newLink(t, org, "l", "https://loop.test/")
		require.NoError(t, AddHost(ctx, org, nil, "loop.test"))
		e := testEngine(web)
		rec, round, err := e.RunOnce(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1, rec.Hosts)
		assert.Equal(t, 2, round.Checked)

		Touch() // no loop: nothing happens
		e.Cfg.Tick, e.Cfg.ReconcileInterval = 20*time.Millisecond, time.Hour
		touchDebounce, touchMinGap = time.Millisecond, 0
		lctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { e.RunLoop(lctx); close(done) }()
		newLink(t, org, "l2", "https://loop.test/two")
		require.Eventually(t, func() bool {
			Touch()
			return testdb.ScanInt(t, "SELECT count(*) FROM health_link") == 2
		}, 5*time.Second, 20*time.Millisecond)
		cancel()
		<-done
	})
}
