package linkhealth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/orgchange"
	"github.com/lnk.by/shared/service/shorturl"
)

// MaxBackups is the most backup URLs a link may have.
const MaxBackups = 5

// Quota is an organization's monitoring quota.
type Quota struct {
	Limit           int  `json:"limit"` // plan + bonus; -1 = unlimited
	Plan            int  `json:"plan"`
	Bonus           int  `json:"bonus"` // from grants (Referral bonus 🎁, superadmin comps)
	Used            int  `json:"used"`  // slots taken (over-quota ones included)
	IntervalMinutes int  `json:"intervalMinutes"`
	SlotFree        bool `json:"slotFree"`
}

func quotaOf(ent entitlement.Entitlements, used int) Quota {
	q := Quota{Limit: ent.MaxMonitoredHosts, Bonus: ent.Bonus["maxMonitoredHosts"], Used: used, IntervalMinutes: ent.HealthCheckMinutes}
	q.Plan = q.Limit - q.Bonus
	if entitlement.Unlimited(q.Limit) {
		q.Plan, q.Bonus = -1, 0
	}
	q.SlotFree = entitlement.Unlimited(q.Limit) || used < q.Limit
	return q
}

// HostView is one host on the Monitored hosts page.
type HostView struct {
	Host          string     `json:"host"`
	Coverage      Coverage   `json:"coverage"`  // own | gift | house | "" (not monitored)
	Slot          bool       `json:"slot"`      // the organization has a slot for it
	OverQuota     bool       `json:"overQuota"` // the slot is over the quota (a downgrade): not monitoring
	Links         int        `json:"links"`     // the organization's active links on it
	Broken        int        `json:"broken"`    // of them down
	State         State      `json:"state"`     // the host check: unknown | up | down
	Cause         Cause      `json:"cause,omitempty"`
	LastStatus    int        `json:"lastStatus,omitempty"`
	LastCheckedAt *time.Time `json:"lastCheckedAt,omitempty"`
	AddedAt       *time.Time `json:"addedAt,omitempty"`
	Stopped       bool       `json:"stopped,omitempty"` // a gift that ended (health.monitoring_stopped)
}

// HostsPage is GET /monitoring/hosts.
type HostsPage struct {
	Quota Quota      `json:"quota"`
	Hosts []HostView `json:"hosts"`
}

// Hosts lists the organization's hosts: its slots, the hosts its links use (monitored as a gift, on the house,
// or not at all), and gifts that ended — slots first, then by host.
func Hosts(ctx context.Context, org uuid.UUID) (HostsPage, error) {
	ent, err := entitlement.ForOrg(ctx, org)
	if err != nil {
		return HostsPage{}, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return HostsPage{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var hosts []HostView
	err = collect(ctx, conn, `
		WITH linked AS (
			SELECT s.target_host AS host, count(*) AS links FROM shorturl s
			 WHERE `+activeLinkSQL+` AND s.organization_id = $1 GROUP BY s.target_host
		), mon AS (
			SELECT host, min(coverage) AS coverage, count(*) FILTER (WHERE status = 'down') AS broken
			  FROM health_link WHERE organization_id = $1 GROUP BY host
		), names AS (
			SELECT host FROM linked UNION SELECT host FROM health_host_sub WHERE organization_id = $1
			UNION SELECT host FROM health_gift WHERE organization_id = $1
		)
		SELECT n.host, COALESCE(l.links, 0), sb.host IS NOT NULL, COALESCE(NOT sb.active, false), sb.created_at,
			COALESCE(m.coverage, ''), COALESCE(m.broken, 0), COALESCE(ht.state, 'unknown'), COALESCE(ht.cause, ''),
			COALESCE(ht.last_status, 0), ht.last_checked_at, g.stopped_at IS NOT NULL
		  FROM names n
		  LEFT JOIN linked l ON l.host = n.host
		  LEFT JOIN health_host_sub sb ON sb.organization_id = $1 AND sb.host = n.host
		  LEFT JOIN mon m ON m.host = n.host
		  LEFT JOIN health_target ht ON ht.kind = 'host' AND ht.host = n.host
		  LEFT JOIN health_gift g ON g.organization_id = $1 AND g.host = n.host
		 ORDER BY sb.host IS NULL, n.host`, []any{org}, func(r pgx.Rows) error {
		var h HostView
		var cov, state, cause string
		if err := r.Scan(&h.Host, &h.Links, &h.Slot, &h.OverQuota, &h.AddedAt, &cov, &h.Broken, &state, &cause, &h.LastStatus, &h.LastCheckedAt, &h.Stopped); err != nil {
			return err
		}
		h.Coverage, h.State, h.Cause = Coverage(cov), State(state), Cause(cause)
		if h.Slot && !h.OverQuota {
			h.Coverage = CoverageOwn // monitored from the next reconcile on, whether or not it ran yet
		}
		if h.Coverage != CoverageNone {
			h.Stopped = false
		}
		hosts = append(hosts, h)
		return nil
	})
	if err != nil {
		return HostsPage{}, err
	}
	used := 0
	for _, h := range hosts {
		if h.Slot {
			used++
		}
	}
	if hosts == nil {
		hosts = []HostView{}
	}
	return HostsPage{Quota: quotaOf(ent, used), Hosts: hosts}, nil
}

// slotCount is the organization's slots (over-quota ones included).
func slotCount(ctx context.Context, q pgx.Row) (int, error) {
	var n int
	return n, q.Scan(&n)
}

// AddHost takes a slot for host (403 at the quota). The organization must have an active link on it.
func AddHost(ctx context.Context, org uuid.UUID, user *uuid.UUID, host string) error {
	h := NormalizeHost(host)
	if h == "" || !shorturl.MonitorableHost(ctx, h) {
		return fmt.Errorf("%w: %q is not a public web host", service.ErrValidation, host)
	}
	ent, err := entitlement.ForOrg(ctx, org)
	if err != nil {
		return err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var links int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM shorturl s WHERE `+activeLinkSQL+` AND s.organization_id = $1 AND s.target_host = $2`, org, h).Scan(&links); err != nil {
		return err
	}
	if links == 0 {
		return fmt.Errorf("%w: none of your active links points to %s", service.ErrValidation, h)
	}
	used, err := slotCount(ctx, conn.QueryRow(ctx, "SELECT count(*) FROM health_host_sub WHERE organization_id = $1", org))
	if err != nil {
		return err
	}
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM health_host_sub WHERE organization_id = $1 AND host = $2)", org, h).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	if !quotaOf(ent, used).SlotFree {
		if ent.MaxMonitoredHosts == 0 {
			return fmt.Errorf("%w: link monitoring is not available on plan %d", service.ErrForbidden, ent.Plan)
		}
		return fmt.Errorf("%w: monitored host quota of %d reached for plan %d", service.ErrForbidden, ent.MaxMonitoredHosts, ent.Plan)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO health_host_sub (organization_id, host, created_by) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING", org, h, user); err != nil {
		return err
	}
	audit.Log(context.WithoutCancel(ctx), audit.Entry{Action: "health.host_added", OrgID: &org, ObjectType: "host", ObjectID: h, ObjectLabel: h})
	changed(org)
	return nil
}

// RemoveHost gives a slot back: an organization admin, or the member who took it (admin false, user set).
// Not found when the organization has no slot for host.
func RemoveHost(ctx context.Context, org uuid.UUID, user *uuid.UUID, admin bool, host string) error {
	h := NormalizeHost(host)
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var by *uuid.UUID
	if err := conn.QueryRow(ctx, "SELECT created_by FROM health_host_sub WHERE organization_id = $1 AND host = $2", org, h).Scan(&by); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: %s is not monitored by this organization", service.ErrNotFound, host)
		}
		return err
	}
	if !admin && (user == nil || by == nil || *by != *user) {
		return fmt.Errorf("%w: only an organization admin or the member who added %s can stop monitoring it", service.ErrForbidden, h)
	}
	if _, err := conn.Exec(ctx, "DELETE FROM health_host_sub WHERE organization_id = $1 AND host = $2", org, h); err != nil {
		return err
	}
	audit.Log(context.WithoutCancel(ctx), audit.Entry{Action: "health.host_removed", OrgID: &org, ObjectType: "host", ObjectID: h, ObjectLabel: h})
	changed(org)
	return nil
}

// changed asks for a reconcile and re-checks the organization's alerts.
func changed(org uuid.UUID) {
	Touch()
	orgchange.Changed(org)
}

// CoverageView says how a host would be monitored for an organization (the link form, before saving).
type CoverageView struct {
	Host        string   `json:"host"`                // "" when the target has none (not monitorable)
	Monitorable bool     `json:"monitorable"`         // a public web host
	Coverage    Coverage `json:"coverage"`            // own | gift | house | ""
	Quota       Quota    `json:"quota"`               //
	Entitled    bool     `json:"entitled"`            // the plan (with bonus) allows monitoring at all
	OverQuota   bool     `json:"overQuota,omitempty"` // the organization's slot for it is over the quota
}

// CoverageFor tells how target's host is (or would be) monitored for org. A gift is told only when the
// threshold of distinct organizations is reached (this one counted), so it never reveals a lone other customer.
func CoverageFor(ctx context.Context, org uuid.UUID, target string) (CoverageView, error) {
	ent, err := entitlement.ForOrg(ctx, org)
	if err != nil {
		return CoverageView{}, err
	}
	v := CoverageView{Host: HostOf(target)}
	v.Monitorable = v.Host != "" && shorturl.MonitorableHost(ctx, v.Host)
	conn, err := db.Get(ctx)
	if err != nil {
		return v, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	used, err := slotCount(ctx, conn.QueryRow(ctx, "SELECT count(*) FROM health_host_sub WHERE organization_id = $1", org))
	if err != nil {
		return v, err
	}
	v.Quota = quotaOf(ent, used)
	v.Entitled = ent.MaxMonitoredHosts != 0
	if !v.Monitorable {
		return v, nil
	}
	rules := RulesFromSettings(ctx)
	var ownActive *bool
	var sponsors, orgs int
	var house bool
	err = conn.QueryRow(ctx, `SELECT
		(SELECT active FROM health_host_sub WHERE organization_id = $1 AND host = $2),
		(SELECT count(DISTINCT sb.organization_id) FROM health_host_sub sb JOIN organization o ON o.id = sb.organization_id AND o.status = 'active'
		  WHERE sb.host = $2 AND sb.active AND sb.organization_id <> $1
		    AND EXISTS (SELECT 1 FROM shorturl s WHERE `+activeLinkSQL+` AND s.organization_id = sb.organization_id AND s.target_host = $2)),
		(SELECT count(DISTINCT s.organization_id) FROM shorturl s WHERE `+activeLinkSQL+` AND s.target_host = $2 AND s.organization_id <> $1),
		COALESCE((SELECT on_house FROM health_target WHERE kind = 'host' AND host = $2 LIMIT 1), false)`, org, v.Host).
		Scan(&ownActive, &sponsors, &orgs, &house)
	if err != nil {
		return v, err
	}
	switch {
	case ownActive != nil && *ownActive:
		v.Coverage = CoverageOwn
	case house:
		v.Coverage = CoverageHouse
	case sponsors > 0 && orgs+1 >= rules.ShareMinOrgs:
		v.Coverage = CoverageGift
	}
	v.OverQuota = ownActive != nil && !*ownActive
	return v, nil
}

// LinkSettings are what a user sets per link.
type LinkSettings struct {
	Backups         []string `json:"backups"`
	UnavailablePage bool     `json:"unavailablePage"`
}

// LinkStatus is a link's health as the link editor shows it.
type LinkStatus struct {
	Monitored     bool       `json:"monitored"` // checked (a health_link row), or about to be (its host has the org's slot)
	Coverage      Coverage   `json:"coverage"`
	Status        State      `json:"status"`
	Cause         Cause      `json:"cause,omitempty"`
	LastStatus    int        `json:"lastStatus,omitempty"`
	LastError     string     `json:"lastError,omitempty"`
	LastCheckedAt *time.Time `json:"lastCheckedAt,omitempty"`
	ChangedAt     *time.Time `json:"changedAt,omitempty"`
	Failover      *string    `json:"failover,omitempty"` // the backup in use ("" = the unavailable page)
	Host          string     `json:"host"`
}

// LinkHealth is GET /shorturls/:key/health.
type LinkHealth struct {
	Key      string       `json:"key"`
	Settings LinkSettings `json:"settings"`
	Status   LinkStatus   `json:"status"`
	Coverage CoverageView `json:"coverageInfo"`
}

// errNotLink is a link that isn't the organization's (or doesn't exist).
func errNotLink(key string) error {
	return fmt.Errorf("%w: short URL %q", service.ErrNotFound, key)
}

// linkOf reads the organization's link: its target, whether it has one (not a page or router).
func linkOf(ctx context.Context, q pgx.Row, key string) (target string, web bool, err error) {
	var page, router *uuid.UUID
	if err := q.Scan(&target, &page, &router); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, errNotLink(key)
		}
		return "", false, err
	}
	return target, page == nil && router == nil && HostOf(target) != "", nil
}

// GetLinkHealth reads a link's settings, status and coverage (org scope: the link must be the organization's).
func GetLinkHealth(ctx context.Context, org uuid.UUID, key string) (LinkHealth, error) {
	out := LinkHealth{Key: key, Settings: LinkSettings{Backups: []string{}}}
	target, err := readLinkHealth(ctx, org, key, &out)
	if err != nil {
		return out, err
	}
	if out.Coverage, err = CoverageFor(ctx, org, target); err != nil {
		return out, err
	}
	if st := &out.Status; !st.Monitored && out.Coverage.Coverage != CoverageNone {
		st.Monitored, st.Coverage = true, out.Coverage.Coverage // pending: the next reconcile adds it
	}
	return out, nil
}

// readLinkHealth fills the settings and the stored status of the organization's link; returns its target.
func readLinkHealth(ctx context.Context, org uuid.UUID, key string, out *LinkHealth) (string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	target, _, err := linkOf(ctx, conn.QueryRow(ctx, "SELECT target, landing_page_id, router_id FROM shorturl WHERE key = $1 AND organization_id = $2 AND status = 'active'", key, org), key)
	if err != nil {
		return "", err
	}
	err = conn.QueryRow(ctx, "SELECT backups, unavailable_page FROM link_failover WHERE key = $1", key).Scan(&out.Settings.Backups, &out.Settings.UnavailablePage)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	st := &out.Status
	st.Status, st.Host = StateUnknown, HostOf(target)
	var cov, status, cause string
	err = conn.QueryRow(ctx, `SELECT hl.coverage, hl.status, hl.cause, hl.changed_at, s.failover,
			COALESCE(CASE WHEN ht.state = 'down' THEN ht.last_status ELSE ut.last_status END, 0),
			COALESCE(CASE WHEN ht.state = 'down' THEN ht.last_error ELSE ut.last_error END, ''),
			COALESCE(ut.last_checked_at, ht.last_checked_at)
		FROM health_link hl JOIN shorturl s ON s.key = hl.key
		LEFT JOIN health_target ht ON ht.kind = 'host' AND ht.host = hl.host
		LEFT JOIN health_target ut ON ut.kind = 'url' AND ut.url = s.target
		WHERE hl.key = $1`, key).Scan(&cov, &status, &cause, &st.ChangedAt, &st.Failover, &st.LastStatus, &st.LastError, &st.LastCheckedAt)
	switch {
	case err == nil:
		st.Monitored, st.Coverage, st.Status, st.Cause = true, Coverage(cov), State(status), Cause(cause)
	case !errors.Is(err, pgx.ErrNoRows):
		return "", err
	}
	return target, nil
}

// SetLinkHealthInput is PUT /shorturls/:key/health.
type SetLinkHealthInput struct {
	Monitor         bool     `json:"monitor"` // take a slot for the link's host when it isn't covered yet
	Backups         []string `json:"backups"`
	UnavailablePage bool     `json:"unavailablePage"`
}

// SetLinkHealth saves a link's backups and unavailable-page switch, and with Monitor takes a slot for its host
// (unless it is already covered). Backups are screened like targets (public web addresses, URL-risk screening).
func SetLinkHealth(ctx context.Context, org uuid.UUID, user *uuid.UUID, key string, in SetLinkHealthInput) (LinkHealth, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return LinkHealth{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	target, web, err := linkOf(ctx, conn.QueryRow(ctx, "SELECT target, landing_page_id, router_id FROM shorturl WHERE key = $1 AND organization_id = $2 AND status = 'active'", key, org), key)
	conn.Release()
	if err != nil {
		return LinkHealth{}, err
	}
	backups, err := cleanBackups(ctx, in.Backups, target, org, user)
	if err != nil {
		return LinkHealth{}, err
	}
	if !web && (in.Monitor || len(backups) > 0 || in.UnavailablePage) {
		return LinkHealth{}, fmt.Errorf("%w: only a link with a web target can be monitored (not a landing page or a router)", service.ErrValidation)
	}
	if in.Monitor {
		cv, err := CoverageFor(ctx, org, target)
		if err != nil {
			return LinkHealth{}, err
		}
		if cv.Coverage == CoverageNone {
			if err := AddHost(ctx, org, user, cv.Host); err != nil {
				return LinkHealth{}, err
			}
		}
	}
	conn, err = db.Get(ctx)
	if err != nil {
		return LinkHealth{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	var before LinkSettings
	hadRow := true
	if err := conn.QueryRow(ctx, "SELECT backups, unavailable_page FROM link_failover WHERE key = $1", key).Scan(&before.Backups, &before.UnavailablePage); errors.Is(err, pgx.ErrNoRows) {
		hadRow = false
	} else if err != nil {
		conn.Release()
		return LinkHealth{}, err
	}
	if len(backups) == 0 && !in.UnavailablePage {
		_, err = conn.Exec(ctx, "DELETE FROM link_failover WHERE key = $1", key)
	} else {
		_, err = conn.Exec(ctx, `INSERT INTO link_failover (key, backups, unavailable_page, updated_by, updated_at) VALUES ($1, $2, $3, $4, now())
			ON CONFLICT (key) DO UPDATE SET backups = EXCLUDED.backups, unavailable_page = EXCLUDED.unavailable_page,
				updated_by = EXCLUDED.updated_by, updated_at = now()`, key, backups, in.UnavailablePage, user)
	}
	conn.Release()
	if err != nil {
		return LinkHealth{}, err
	}
	if !hadRow || strings.Join(before.Backups, "\n") != strings.Join(backups, "\n") || before.UnavailablePage != in.UnavailablePage {
		audit.Log(context.WithoutCancel(ctx), audit.Entry{Action: "link.failover_changed", OrgID: &org, ObjectType: "link", ObjectID: key, ObjectLabel: key,
			Changes: audit.Fields(map[string]any{"backups": len(backups), "unavailablePage": in.UnavailablePage})})
		if _, err := refreshLinks(ctx, []string{key}); err != nil {
			return LinkHealth{}, err
		}
		changed(org)
	}
	return GetLinkHealth(ctx, org, key)
}

// cleanBackups validates backup URLs: at most MaxBackups, distinct, not the target, each screened like a target.
func cleanBackups(ctx context.Context, in []string, target string, org uuid.UUID, user *uuid.UUID) ([]string, error) {
	out := []string{}
	seen := map[string]bool{strings.TrimSpace(target): true}
	for _, b := range in {
		b = strings.TrimSpace(b)
		if b == "" || seen[b] {
			continue
		}
		if len(b) > shorturl.MaxTargetLen {
			return nil, fmt.Errorf("%w: a backup URL is longer than %d characters", service.ErrValidation, shorturl.MaxTargetLen)
		}
		if err := shorturl.ScreenTarget(ctx, b, &org, user); err != nil {
			return nil, fmt.Errorf("backup URL %s: %w", b, err)
		}
		seen[b] = true
		out = append(out, b)
	}
	if len(out) > MaxBackups {
		return nil, fmt.Errorf("%w: at most %d backup URLs", service.ErrValidation, MaxBackups)
	}
	return out, nil
}

// LinkBadge is one monitored link on the Links list.
type LinkBadge struct {
	Key      string   `json:"key"`
	Status   State    `json:"status"`
	Cause    Cause    `json:"cause,omitempty"`
	Coverage Coverage `json:"coverage"`
	Failover bool     `json:"failover,omitempty"` // a backup (or the unavailable page) is in use
}

// Badges lists the organization's monitored links with their status (GET /link-health).
func Badges(ctx context.Context, org uuid.UUID) ([]LinkBadge, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	out := []LinkBadge{}
	err = collect(ctx, conn, `SELECT hl.key, hl.status, hl.cause, hl.coverage, s.failover IS NOT NULL FROM health_link hl
		JOIN shorturl s ON s.key = hl.key WHERE hl.organization_id = $1 ORDER BY hl.key`, []any{org}, func(r pgx.Rows) error {
		var b LinkBadge
		var st, cause, cov string
		if err := r.Scan(&b.Key, &st, &cause, &cov, &b.Failover); err != nil {
			return err
		}
		b.Status, b.Cause, b.Coverage = State(st), Cause(cause), Coverage(cov)
		out = append(out, b)
		return nil
	})
	return out, err
}
