package preview

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/landingpage"
)

// Automatic refresh (docs/LINK_PREVIEW.md): re-capture the automatic preview of links that are still
// in use, on the link's policy, adaptively — a page that doesn't change is checked less often, a
// failing one backs off — and never make a preview worse: a failed or empty fetch keeps the old one.
const (
	hostCapPerRun     = 3  // politeness: links of one host fetched per run; the rest wait for the next run
	recentClickDays   = 30 // only links clicked in this many days are refreshed
	expiredGraceDays  = 30 // previews of links expired longer than this are deleted
	refreshFetchLimit = 25 * time.Second
	maxRunCounter     = 1000               // unchanged_runs / failed_runs stop counting here (SMALLINT)
	refreshLockID     = 0x6c6e6b7072657631 // pg advisory lock: one refresh run at a time across instances
)

// RefreshSummary counts what one run did.
type RefreshSummary struct {
	Changed   int  `json:"changed"`   // re-captured: the page changed
	Unchanged int  `json:"unchanged"` // checked, nothing new: the stored preview kept
	Failed    int  `json:"failed"`    // fetch failed or got nothing usable: the stored preview kept
	Deferred  int  `json:"deferred"`  // due, but over the per-host cap: left for the next run
	Expired   int  `json:"expired"`   // previews of long-expired links deleted
	Skipped   bool `json:"skipped"`   // another instance is running
}

// dueLink is a link selected for an automatic refresh, with its stored capture.
type dueLink struct {
	key, target               string
	orgID                     *uuid.UUID
	orgDays                   *int16
	title, description, image string
	sourceImage               string
	generated                 *bool
	unchangedRuns, failedRuns int
}

// recentClicksSQL is a condition on daily_count dc: a click on one of the last `days` days (UTC,
// today included). daily_count has a row per (key, yr, mon) and a column per day (d01..d31).
func recentClicksSQL(now time.Time, days int) string {
	type month struct{ y, m int }
	cols := map[month][]string{}
	var order []month
	for i := 0; i < days; i++ {
		d := now.UTC().AddDate(0, 0, -i)
		k := month{d.Year(), int(d.Month())}
		if _, ok := cols[k]; !ok {
			order = append(order, k)
		}
		cols[k] = append(cols[k], fmt.Sprintf("dc.d%02d", d.Day()))
	}
	parts := make([]string, 0, len(order))
	for _, k := range order {
		parts = append(parts, fmt.Sprintf("(dc.yr = %d AND dc.mon = %d AND GREATEST(%s) > 0)", k.y, k.m, strings.Join(cols[k], ", ")))
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// dueSQL selects the links due for an automatic refresh, most overdue first ($1 = the platform default
// days, $2 = limit): the link is active now (status + validity window, as the redirect), points to an
// http(s) target (not a landing page or a router), isn't password-protected (its target is never
// fetched for a preview, docs/LINK_PASSWORD.md), the owner hasn't kept its preview (auto_refresh),
// its organization (or the platform default) hasn't turned refresh off, it's due (NULL = captured before
// scheduling), it was clicked recently, and not every field is overridden (nothing would show).
func dueSQL(now time.Time) string {
	return `SELECT s.key, s.target, s.organization_id, org.preview_refresh_days,
		lp.title, lp.description, lp.image, lp.source_image, lp.generated, lp.unchanged_runs, lp.failed_runs
	FROM link_preview lp
	JOIN shorturl s ON s.key = lp.key
	LEFT JOIN organization org ON org.id = s.organization_id
	LEFT JOIN link_preview_override o ON o.key = lp.key
	WHERE lp.auto_refresh
	  AND (lp.next_refresh_at IS NULL OR lp.next_refresh_at <= now())
	  AND s.status = 'active' AND now() BETWEEN s.valid_from AND s.valid_until
	  AND s.landing_page_id IS NULL AND s.router_id IS NULL
	  AND s.password_hash IS NULL
	  AND s.target ~* '^https?://'
	  AND COALESCE(org.preview_refresh_days, $1) <> 0
	  AND NOT (COALESCE(o.title, '') <> '' AND COALESCE(o.description, '') <> '' AND COALESCE(o.image, '') <> '')
	  AND EXISTS (SELECT 1 FROM daily_count dc WHERE dc.key = s.key AND ` + recentClicksSQL(now, recentClickDays) + `)
	ORDER BY lp.next_refresh_at NULLS FIRST, s.key
	LIMIT $2`
}

func selectDue(ctx context.Context, platformDays, limit int) ([]dueLink, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, dueSQL(time.Now()), platformDays, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dueLink
	for rows.Next() {
		var d dueLink
		var unchanged, failed int16
		if err := rows.Scan(&d.key, &d.target, &d.orgID, &d.orgDays, &d.title, &d.description, &d.image,
			&d.sourceImage, &d.generated, &unchanged, &failed); err != nil {
			return nil, err
		}
		d.unchangedRuns, d.failedRuns = int(unchanged), int(failed)
		out = append(out, d)
	}
	return out, rows.Err()
}

// hostOf is a target's host name, lower-case and without "www." — the unit of the per-host cap.
func hostOf(target string) string {
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

// RefreshDue runs one automatic-refresh pass: it re-captures up to batch due links (sequentially, at
// most hostCapPerRun per host) and deletes the previews of links expired over expiredGraceDays ago.
// One run at a time across instances (a Postgres advisory lock): a concurrent call returns Skipped.
func RefreshDue(ctx context.Context, batch int) (RefreshSummary, error) {
	var sum RefreshSummary
	if batch <= 0 {
		return sum, nil
	}
	lock, err := db.Get(ctx)
	if err != nil {
		return sum, err
	}
	defer lock.Release()
	var locked bool
	if err := lock.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, int64(refreshLockID)).Scan(&locked); err != nil {
		return sum, err
	}
	if !locked {
		sum.Skipped = true
		return sum, nil
	}
	defer func() {
		_, _ = lock.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, int64(refreshLockID))
	}()

	platform := PlatformRefreshDays()
	due, err := selectDue(ctx, platform, batch*(hostCapPerRun+1)) // spare rows for the ones the host cap defers
	if err != nil {
		return sum, err
	}
	perHost := map[string]int{}
	planMins := map[uuid.UUID]int{}
	done := 0
	for _, d := range due {
		if done >= batch || ctx.Err() != nil {
			break
		}
		host := hostOf(d.target)
		if perHost[host] >= hostCapPerRun {
			sum.Deferred++
			continue
		}
		perHost[host]++
		done++

		planMin := entitlementMinCached(ctx, d.orgID, planMins)
		var orgDays *int
		if d.orgDays != nil {
			v := int(*d.orgDays)
			orgDays = &v
		}
		base := time.Duration(EffectiveDays(orgDays, platform, planMin)) * day
		if base <= 0 {
			continue // the policy went off since the selection
		}
		switch outcome, err := refreshOne(ctx, d, base); {
		case err != nil:
			slog.Warn("preview refresh store failed", "key", d.key, "error", err)
		case outcome == outcomeChanged:
			sum.Changed++
		case outcome == outcomeUnchanged:
			sum.Unchanged++
		default:
			sum.Failed++
		}
	}
	n, err := deleteExpiredPreviews(ctx, batch)
	sum.Expired = n
	return sum, err
}

func entitlementMinCached(ctx context.Context, orgID *uuid.UUID, cache map[uuid.UUID]int) int {
	if orgID == nil {
		return planMinDays(ctx, nil)
	}
	if v, ok := cache[*orgID]; ok {
		return v
	}
	v := planMinDays(ctx, orgID)
	cache[*orgID] = v
	return v
}

type outcome int

const (
	outcomeFailed outcome = iota
	outcomeUnchanged
	outcomeChanged
)

// refreshOne fetches one due link and records the outcome. Unchanged (same title, description and
// og:image URL): only the schedule moves, with a growing interval; the stored image isn't touched.
// Changed: re-captured — the og:image is re-hosted only if its URL changed. Failed (fetch error,
// HTTP error, or nothing usable — no title and no image, e.g. a consent or bot wall): the stored
// preview is kept as it is and the link backs off.
func refreshOne(ctx context.Context, d dueLink, base time.Duration) (outcome, error) {
	fctx, cancel := context.WithTimeout(ctx, refreshFetchLimit)
	defer cancel()
	m, err := Fetch(fctx, d.target)
	if err != nil || (m.Title == "" && m.Image == "") {
		if err != nil {
			slog.Debug("preview refresh fetch failed", "key", d.key, "error", err)
		}
		next := time.Now().Add(failureInterval(base, d.failedRuns+1))
		return outcomeFailed, execOne(ctx, `UPDATE link_preview SET failed_runs = LEAST(failed_runs + 1, $3), next_refresh_at = $2 WHERE key = $1`,
			d.key, next, maxRunCounter)
	}
	if m.Title == "" {
		m.Title = domainOf(d.target) // as a capture stores it
	}
	sameImage := m.Image == d.sourceImage
	if m.Title == d.title && m.Description == d.description && sameImage {
		next := time.Now().Add(unchangedInterval(base, d.unchangedRuns+1))
		return outcomeUnchanged, execOne(ctx, `UPDATE link_preview SET unchanged_runs = LEAST(unchanged_runs + 1, $3), failed_runs = 0,
			checked_at = now(), next_refresh_at = $2 WHERE key = $1`, d.key, next, maxRunCounter)
	}

	if sameImage && m.Image != "" && d.generated != nil && !*d.generated {
		// only the text changed: keep the re-hosted copy of the same og:image
		m.SourceImage, m.Image = d.sourceImage, d.image
	} else {
		ov, _ := LoadOverride(ctx, d.key)
		resolveImage(fctx, d.key, d.target, &m, ov)
		if m.Image == "" { // not even a card could be made: keep the old preview
			next := time.Now().Add(failureInterval(base, d.failedRuns+1))
			return outcomeFailed, execOne(ctx, `UPDATE link_preview SET failed_runs = LEAST(failed_runs + 1, $3), next_refresh_at = $2 WHERE key = $1`,
				d.key, next, maxRunCounter)
		}
	}
	return outcomeChanged, storeCapture(ctx, d.key, m, base)
}

func execOne(ctx context.Context, sql string, args ...any) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, sql, args...)
	return err
}

// deleteExpiredPreviews drops up to limit captured previews (row and image) of links that expired more
// than expiredGraceDays ago — the sweep behind the lazy CleanupExpired. The owner's overrides are kept.
func deleteExpiredPreviews(ctx context.Context, limit int) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, err
	}
	rows, err := conn.Query(ctx, `DELETE FROM link_preview WHERE key IN (
			SELECT lp.key FROM link_preview lp JOIN shorturl s ON s.key = lp.key
			WHERE s.valid_until < now() - make_interval(days => $1) LIMIT $2)
		RETURNING key`, expiredGraceDays, limit)
	if err != nil {
		conn.Release()
		return 0, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err == nil {
			keys = append(keys, k)
		}
	}
	err = rows.Err()
	rows.Close()
	conn.Release()
	for _, k := range keys {
		_ = landingpage.DeletePreviewImage(ctx, k)
	}
	return len(keys), err
}

// RunRefreshLoop runs RefreshDue now and then every interval until ctx is cancelled.
func RunRefreshLoop(ctx context.Context, every time.Duration, batch int) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		sum, err := RefreshDue(ctx, batch)
		switch {
		case err != nil:
			slog.Warn("preview refresh failed", "error", err, "summary", sum)
		case sum.Changed+sum.Unchanged+sum.Failed+sum.Expired > 0:
			slog.Info("preview refresh", "summary", sum)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
