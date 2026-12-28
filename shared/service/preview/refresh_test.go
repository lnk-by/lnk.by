package preview

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestEffectiveDays(t *testing.T) {
	ip := func(n int) *int { return &n }
	assert.Equal(t, 7, EffectiveDays(nil, 7, 1), "platform default")
	assert.Equal(t, 30, EffectiveDays(nil, 7, 30), "the plan clamps a faster platform default")
	assert.Equal(t, 14, EffectiveDays(ip(14), 7, 7), "the organization's choice")
	assert.Equal(t, 30, EffectiveDays(ip(3), 7, 30), "the plan clamps a faster organization choice")
	assert.Equal(t, 0, EffectiveDays(ip(0), 7, 1), "off at the organization")
	assert.Equal(t, 0, EffectiveDays(nil, 0, 1), "off at the platform")
	assert.Equal(t, 5, EffectiveDays(ip(5), 0, 1), "an organization may opt in when the platform default is off")
}

func TestRefreshIntervals(t *testing.T) {
	base := 7 * day
	assert.Equal(t, 7*day, unchangedInterval(base, 0))
	assert.Equal(t, 14*day, unchangedInterval(base, 1))
	assert.Equal(t, 28*day, unchangedInterval(base, 2))
	assert.Equal(t, 28*day, unchangedInterval(base, 50), "at most 4× the base")

	assert.Equal(t, 14*day, failureInterval(base, 1))
	assert.Equal(t, 28*day, failureInterval(base, 2))
	assert.Equal(t, 56*day, failureInterval(base, 3))
	assert.Equal(t, 90*day, failureInterval(base, 4), "capped at 90 days")
	assert.Equal(t, 90*day, failureInterval(base, 1000))
	assert.Equal(t, 90*day, failureInterval(365*day, 1), "never above the cap")
}

func TestPlatformRefreshDays(t *testing.T) {
	t.Setenv("PREVIEW_REFRESH_DEFAULT_DAYS", "")
	assert.Equal(t, 7, PlatformRefreshDays())
	t.Setenv("PREVIEW_REFRESH_DEFAULT_DAYS", "0")
	assert.Equal(t, 0, PlatformRefreshDays())
	t.Setenv("PREVIEW_REFRESH_DEFAULT_DAYS", "14")
	assert.Equal(t, 14, PlatformRefreshDays())
	t.Setenv("PREVIEW_REFRESH_DEFAULT_DAYS", "weekly")
	assert.Equal(t, 7, PlatformRefreshDays(), "invalid → default")
}

func TestRecentClicksSQL(t *testing.T) {
	got := recentClicksSQL(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC), 3)
	assert.Equal(t, "EXISTS (SELECT 1 FROM click_event c WHERE c.key = s.key AND c.ts >= '2026-02-28T00:00:00Z'::timestamptz)", got)
}

var refreshTables = []string{"customer", "organization", "landingpage", "router", "shorturl", "link_preview", "link_preview_override", "click_event"}

type linkOpt struct {
	org        *uuid.UUID
	status     string
	validFrom  string // SQL expression
	validUntil string
	landing    *uuid.UUID
	router     *uuid.UUID
}

func insertLink(t *testing.T, key, target string, o linkOpt) {
	t.Helper()
	if o.status == "" {
		o.status = "active"
	}
	if o.validFrom == "" {
		o.validFrom = "now() - interval '1 day'"
	}
	if o.validUntil == "" {
		o.validUntil = "'2050-01-01'"
	}
	execSQL(t, `INSERT INTO shorturl (key, target, status, organization_id, landing_page_id, router_id, valid_from, valid_until)
		VALUES ($1, $2, $3, $4, $5, $6, `+o.validFrom+`, `+o.validUntil+`)`, key, target, o.status, o.org, o.landing, o.router)
}

// clickOn records a click on the link on the given UTC day.
func clickOn(t *testing.T, key string, d time.Time) {
	t.Helper()
	d = d.UTC()
	execSQL(t, "SELECT click_ensure_partition($1::date)", d.Format(time.DateOnly))
	execSQL(t, `INSERT INTO click_event (ts, key, country, referrer, device, os, browser)
		VALUES ($1, $2, 'UNKNOWN', '(direct)', 'desktop', 'other', 'other')`, d, key)
}

func insertOrg(t *testing.T, plan int, days *int) uuid.UUID {
	t.Helper()
	id := service.UUID()
	execSQL(t, `INSERT INTO organization (id, name, status, plan, preview_refresh_days) VALUES ($1, 'Org', 'active', $2, $3)`, id, plan, days)
	return id
}

func dueKeys(t *testing.T, platformDays int) []string {
	t.Helper()
	due, err := selectDue(context.Background(), platformDays, 100)
	require.NoError(t, err)
	keys := make([]string, 0, len(due))
	for _, d := range due {
		keys = append(keys, d.key)
	}
	slices.Sort(keys)
	return keys
}

// Which links an automatic refresh picks: each rule excludes its own link.
func TestRefreshSelection(t *testing.T) {
	ctx := context.Background()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(t.TempDir())))
	testdb.WithTables(t, refreshTables, func() {
		now := time.Now()
		ip := func(n int) *int { return &n }
		off := insertOrg(t, 0, ip(0))
		weekly := insertOrg(t, 1, ip(7))
		inherit := insertOrg(t, 1, nil)
		lpID, rtID := service.UUID(), service.UUID()
		execSQL(t, `INSERT INTO landingpage (id, name, template, style, status) VALUES ($1, 'P', 't', 's', 'active')`, lpID)
		execSQL(t, `INSERT INTO router (id, name, status) VALUES ($1, 'R', 'active')`, rtID)

		links := map[string]linkOpt{
			"ok":         {},
			"ok-weekly":  {org: &weekly},
			"ok-inherit": {org: &inherit},
			"two-ov":     {},
			"no-clicks":  {},
			"old-clicks": {},
			"cancelled":  {status: "cancelled"},
			"expired":    {validUntil: "now() - interval '1 hour'"},
			"scheduled":  {validFrom: "now() + interval '1 day'"},
			"landing":    {landing: &lpID},
			"router":     {router: &rtID},
			"kept":       {},
			"org-off":    {org: &off},
			"not-due":    {},
			"all-ov":     {},
			"ftp":        {},
			"protected":  {},
		}
		for key, o := range links {
			target := "https://example.com/" + key
			if key == "ftp" {
				target = "ftp://example.com/file"
			}
			insertLink(t, key, target, o)
			require.NoError(t, Store(ctx, key, Meta{Title: "T " + key, Image: "/landingpages/images/previews/" + key + ".jpg"}))
			switch key {
			case "no-clicks":
			case "old-clicks":
				clickOn(t, key, now.AddDate(0, 0, -40))
			default:
				clickOn(t, key, now)
			}
		}
		// a password set after the capture (a leftover row): its target must never be fetched again
		execSQL(t, `UPDATE shorturl SET password_hash = 'x' WHERE key = 'protected'`)
		execSQL(t, `UPDATE link_preview SET next_refresh_at = now() - interval '1 minute'`)
		execSQL(t, `UPDATE link_preview SET next_refresh_at = NULL WHERE key = 'ok'`) // captured before scheduling: due
		execSQL(t, `UPDATE link_preview SET next_refresh_at = now() + interval '1 day' WHERE key = 'not-due'`)
		require.NoError(t, SetAutoRefresh(ctx, "kept", false))
		_, err := SetOverride(ctx, "two-ov", Override{Title: "Mine", Description: "Mine too"})
		require.NoError(t, err)
		_, err = SetOverride(ctx, "all-ov", Override{Title: "Mine", Description: "Mine too"})
		require.NoError(t, err)
		require.NoError(t, SetCustomImage(ctx, nil, "all-ov", pngBytes(t, 300, 200)))

		assert.Equal(t, []string{"ok", "ok-inherit", "ok-weekly", "two-ov"}, dueKeys(t, 7))
		assert.Equal(t, []string{"ok-weekly"}, dueKeys(t, 0), "platform off: only an organization that chose an interval")
		due, err := selectDue(ctx, 7, 100)
		require.NoError(t, err)
		assert.Equal(t, "ok", due[0].key, "never-scheduled first")
	})
}

// testSite serves a page whose head the test changes, and an image whose downloads it counts.
type testSite struct {
	srv       *httptest.Server
	head      atomic.Value
	status    atomic.Int32
	pageHits  atomic.Int32
	imageHits atomic.Int32
}

func newTestSite(t *testing.T) *testSite {
	t.Helper()
	s := &testSite{}
	s.status.Store(http.StatusOK)
	img := pngBytes(t, 400, 210)
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/img") {
			s.imageHits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(img)
			return
		}
		if r.URL.Path == "/favicon.ico" {
			http.NotFound(w, r)
			return
		}
		s.pageHits.Add(1)
		w.WriteHeader(int(s.status.Load()))
		_, _ = w.Write([]byte("<html><head>" + s.head.Load().(string) + "</head></html>"))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *testSite) og(title, desc, img string) {
	h := `<meta property="og:title" content="` + title + `"><meta property="og:description" content="` + desc + `">`
	if img != "" {
		h += `<meta property="og:image" content="` + s.srv.URL + img + `">`
	}
	s.head.Store(h)
}

type schedule struct {
	unchanged, failed int
	nextDays          int // rounded days until next_refresh_at
	title, image      string
	source            string
}

func scheduleOf(t *testing.T, key string) schedule {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	var s schedule
	var nextDays float64
	require.NoError(t, conn.QueryRow(context.Background(), `SELECT unchanged_runs, failed_runs,
		extract(epoch FROM next_refresh_at - now()) / 86400, title, image, source_image FROM link_preview WHERE key = $1`, key).
		Scan(&s.unchanged, &s.failed, &nextDays, &s.title, &s.image, &s.source))
	s.nextDays = int(nextDays + 0.5)
	return s
}

func makeDue(t *testing.T, key string) {
	t.Helper()
	execSQL(t, `UPDATE link_preview SET next_refresh_at = now() - interval '1 minute' WHERE key = $1`, key)
}

func refreshNow(t *testing.T) RefreshSummary {
	t.Helper()
	sum, err := RefreshDue(context.Background(), 10)
	require.NoError(t, err)
	return sum
}

// Adaptive scheduling: an unchanged page is checked less often and its image isn't downloaded again;
// a text change re-captures without re-hosting the same og:image; a new og:image URL is re-hosted.
func TestRefreshAdaptive(t *testing.T) {
	ctx := context.Background()
	loopbackClient(t)
	site := newTestSite(t)
	site.og("Title", "Desc", "/img1.png")
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))
	testdb.WithTables(t, refreshTables, func() {
		weekly := insertOrg(t, 2, func(n int) *int { return &n }(7)) // Pro: min 1 day → base 7
		target := site.srv.URL + "/page"
		insertLink(t, "ad1", target, linkOpt{org: &weekly})
		clickOn(t, "ad1", time.Now())
		_, err := Refresh(ctx, "ad1", target)
		require.NoError(t, err)
		s := scheduleOf(t, "ad1")
		assert.Equal(t, schedule{nextDays: 7, title: "Title", image: "/landingpages/images/previews/ad1.jpg", source: site.srv.URL + "/img1.png"}, s)
		require.Equal(t, int32(1), site.imageHits.Load())
		imgFile := filepath.Join(dir, "landingpages/images/previews/ad1.jpg")
		require.NoError(t, os.WriteFile(imgFile, []byte("marker"), 0o600)) // to see whether it's rewritten

		// nothing changed: 2× then 4× the base, at most 4×; no download, the image untouched
		for i, want := range []int{14, 28, 28} {
			makeDue(t, "ad1")
			assert.Equal(t, RefreshSummary{Unchanged: 1}, refreshNow(t))
			s = scheduleOf(t, "ad1")
			assert.Equal(t, i+1, s.unchanged)
			assert.Equal(t, want, s.nextDays)
		}
		assert.Equal(t, int32(1), site.imageHits.Load(), "no re-download of an unchanged og:image")
		data, _ := os.ReadFile(imgFile)
		assert.Equal(t, "marker", string(data))

		// the text changed, the og:image URL didn't: re-captured, the re-hosted image kept
		site.og("New title", "Desc", "/img1.png")
		makeDue(t, "ad1")
		assert.Equal(t, RefreshSummary{Changed: 1}, refreshNow(t))
		s = scheduleOf(t, "ad1")
		assert.Equal(t, schedule{nextDays: 7, title: "New title", image: "/landingpages/images/previews/ad1.jpg", source: site.srv.URL + "/img1.png"}, s)
		assert.Equal(t, int32(1), site.imageHits.Load())
		data, _ = os.ReadFile(imgFile)
		assert.Equal(t, "marker", string(data))

		// a new og:image URL: re-hosted
		site.og("New title", "Desc", "/img2.png")
		makeDue(t, "ad1")
		assert.Equal(t, RefreshSummary{Changed: 1}, refreshNow(t))
		assert.Equal(t, int32(2), site.imageHits.Load())
		assert.Equal(t, site.srv.URL+"/img2.png", scheduleOf(t, "ad1").source)
		data, _ = os.ReadFile(imgFile)
		assert.NotEqual(t, "marker", string(data))

		// a fresh capture (target change / 🔄) resets the counters
		makeDue(t, "ad1")
		refreshNow(t)
		assert.Equal(t, 1, scheduleOf(t, "ad1").unchanged)
		_, err = Refresh(ctx, "ad1", target)
		require.NoError(t, err)
		assert.Equal(t, 0, scheduleOf(t, "ad1").unchanged)
	})
}

// A failed refresh never makes a preview worse: an HTTP error, a page with nothing usable (a consent or
// bot wall) or an unreachable site keep the stored preview, and the link backs off; a success resets it.
func TestRefreshNeverWorse(t *testing.T) {
	ctx := context.Background()
	loopbackClient(t)
	site := newTestSite(t)
	site.og("Title", "Desc", "/img1.png")
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(t.TempDir())))
	testdb.WithTables(t, refreshTables, func() {
		weekly := insertOrg(t, 2, func(n int) *int { return &n }(7))
		target := site.srv.URL + "/page"
		insertLink(t, "nw1", target, linkOpt{org: &weekly})
		clickOn(t, "nw1", time.Now())
		_, err := Refresh(ctx, "nw1", target)
		require.NoError(t, err)
		good, err := LoadState(ctx, "nw1")
		require.NoError(t, err)

		steps := []struct {
			name  string
			setup func()
			days  int
		}{
			{"HTTP 503", func() { site.status.Store(http.StatusServiceUnavailable) }, 14},
			{"consent wall", func() {
				site.status.Store(http.StatusOK)
				site.head.Store(`<meta name="description" content="We value your privacy">`)
			}, 28},
			{"empty page", func() { site.head.Store(``) }, 56},
			{"still failing", func() {}, 90},
		}
		for i, step := range steps {
			step.setup()
			makeDue(t, "nw1")
			assert.Equal(t, RefreshSummary{Failed: 1}, refreshNow(t), step.name)
			s := scheduleOf(t, "nw1")
			assert.Equal(t, i+1, s.failed, step.name)
			assert.Equal(t, step.days, s.nextDays, step.name)
			st, err := LoadState(ctx, "nw1")
			require.NoError(t, err)
			assert.Equal(t, good.Automatic, st.Automatic, "%s: the preview is kept", step.name)
		}

		site.og("Title", "Desc", "/img1.png")
		makeDue(t, "nw1")
		assert.Equal(t, RefreshSummary{Unchanged: 1}, refreshNow(t))
		assert.Equal(t, 0, scheduleOf(t, "nw1").failed, "a success resets the backoff")

		site.srv.Close() // unreachable
		makeDue(t, "nw1")
		assert.Equal(t, RefreshSummary{Failed: 1}, refreshNow(t))
		st, err := LoadState(ctx, "nw1")
		require.NoError(t, err)
		assert.Equal(t, good.Automatic, st.Automatic)
	})
}

// The owner's "keep this preview" survives every capture upsert.
func TestAutoRefreshSurvivesCapture(t *testing.T) {
	ctx := context.Background()
	withLink(t, "ar1", "https://example.com/a", func(string) {
		st, err := LoadState(ctx, "ar1")
		require.NoError(t, err)
		assert.True(t, st.AutoRefresh, "on by default, even before a capture")

		require.NoError(t, SetAutoRefresh(ctx, "ar1", false))
		_, ok := Load(ctx, "ar1")
		assert.False(t, ok, "the choice alone serves nothing")
		require.NoError(t, Store(ctx, "ar1", Meta{Title: "T", Image: "https://example.com/i.png"}))
		require.NoError(t, Store(ctx, "ar1", Meta{Title: "T2", Image: "https://example.com/i.png"}))
		st, err = LoadState(ctx, "ar1")
		require.NoError(t, err)
		assert.False(t, st.AutoRefresh)
		assert.Equal(t, "T2", st.Automatic.Title)
		assert.NotNil(t, st.CheckedAt)
		assert.NotNil(t, st.NextRefreshAt)

		require.NoError(t, SetAutoRefresh(ctx, "ar1", true))
		st, _ = LoadState(ctx, "ar1")
		assert.True(t, st.AutoRefresh)
	})
}

// At most hostCapPerRun links of one host per run; the rest stay due, their schedule untouched.
func TestRefreshPerHostCap(t *testing.T) {
	loopbackClient(t)
	site := newTestSite(t)
	site.og("Title", "Desc", "")
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(t.TempDir())))
	testdb.WithTables(t, refreshTables, func() {
		other := strings.Replace(site.srv.URL, "127.0.0.1", "localhost", 1) // same server, another host name
		for i := 0; i < 5; i++ {
			key := fmt.Sprintf("hc%d", i)
			insertLink(t, key, site.srv.URL+"/p"+key, linkOpt{})
			clickOn(t, key, time.Now())
			require.NoError(t, Store(context.Background(), key, Meta{Title: "Old", Image: "/x.jpg"}))
		}
		insertLink(t, "hcx", other+"/x", linkOpt{})
		clickOn(t, "hcx", time.Now())
		require.NoError(t, Store(context.Background(), "hcx", Meta{Title: "Old", Image: "/x.jpg"}))
		execSQL(t, `UPDATE link_preview SET next_refresh_at = now() - interval '1 minute'`)

		sum := refreshNow(t)
		assert.Equal(t, 4, sum.Changed)
		assert.Equal(t, 2, sum.Deferred)
		assert.Equal(t, int32(4), site.pageHits.Load(), "sequential, capped per host")
		assert.Equal(t, 2, testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE next_refresh_at < now()`), "the deferred stay due")
		assert.Equal(t, "Old", scheduleOf(t, "hc4").title)

		sum = refreshNow(t)
		assert.Equal(t, 2, sum.Changed)
		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE next_refresh_at < now()`))
	})
}

// The run also deletes the captured previews of links expired over 30 days ago (the overrides stay).
func TestRefreshDeletesLongExpired(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))
	testdb.WithTables(t, refreshTables, func() {
		ctx := context.Background()
		insertLink(t, "ex-old", "https://example.com/a", linkOpt{validFrom: "now() - interval '90 days'", validUntil: "now() - interval '40 days'"})
		insertLink(t, "ex-new", "https://example.com/b", linkOpt{validFrom: "now() - interval '90 days'", validUntil: "now() - interval '10 days'"})
		for _, k := range []string{"ex-old", "ex-new"} {
			path, err := landingpage.SavePreviewImage(ctx, k, []byte("jpg"))
			require.NoError(t, err)
			require.NoError(t, Store(ctx, k, Meta{Title: "T", Image: path}))
		}
		_, err := SetOverride(ctx, "ex-old", Override{Title: "Mine"})
		require.NoError(t, err)

		assert.Equal(t, RefreshSummary{Expired: 1}, refreshNow(t))
		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE key = 'ex-old'`))
		assert.Equal(t, 1, testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE key = 'ex-new'`))
		assert.Equal(t, 1, testdb.ScanInt(t, `SELECT count(*) FROM link_preview_override WHERE key = 'ex-old'`))
		_, err = os.Stat(filepath.Join(dir, "landingpages/images/previews/ex-old.jpg"))
		assert.True(t, os.IsNotExist(err))
	})
}

// The organization's setting: validated against the range and the plan, and a faster choice pulls in
// links scheduled further out.
func TestSetOrgRefreshDays(t *testing.T) {
	ctx := context.Background()
	ip := func(n int) *int { return &n }
	testdb.WithTables(t, refreshTables, func() {
		starter := insertOrg(t, 1, nil) // min 7
		p, err := PolicyFor(ctx, &starter)
		require.NoError(t, err)
		assert.Equal(t, Policy{PlatformDays: 7, PlanMinDays: 7, EffectiveDays: 7}, p)

		for _, bad := range []int{-1, 366, 3} {
			_, err = SetOrgRefreshDays(ctx, starter, ip(bad))
			assert.ErrorIs(t, err, service.ErrValidation, "%d", bad)
		}
		_, err = SetOrgRefreshDays(ctx, starter, ip(3))
		assert.ErrorContains(t, err, "at most every 7 days")

		insertLink(t, "so1", "https://example.com/a", linkOpt{org: &starter})
		require.NoError(t, Store(ctx, "so1", Meta{Title: "T", Image: "/x.jpg"}))
		execSQL(t, `UPDATE link_preview SET next_refresh_at = now() + interval '60 days' WHERE key = 'so1'`)
		p, err = SetOrgRefreshDays(ctx, starter, ip(14))
		require.NoError(t, err)
		assert.Equal(t, Policy{RefreshDays: ip(14), PlatformDays: 7, PlanMinDays: 7, EffectiveDays: 14}, p)
		assert.Equal(t, 14, scheduleOf(t, "so1").nextDays, "pulled in to the new interval")

		p, err = SetOrgRefreshDays(ctx, starter, ip(0))
		require.NoError(t, err)
		assert.Equal(t, 0, p.EffectiveDays)
		p, err = SetOrgRefreshDays(ctx, starter, nil)
		require.NoError(t, err)
		assert.Nil(t, p.RefreshDays)
		assert.Equal(t, 7, p.EffectiveDays)
	})
}

func TestRunRefreshLoopStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		RunRefreshLoop(ctx, time.Hour, 1)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunRefreshLoop didn't stop on cancel")
	}
}
