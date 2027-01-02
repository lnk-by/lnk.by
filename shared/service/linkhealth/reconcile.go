package linkhealth

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/entitlement"
)

// reconcileLockID serializes reconciles across nodes (pg advisory lock; the others skip the run).
const reconcileLockID = 0x6c6e6b6865616c31

// giftMemory is how long a stopped gift is remembered (and its health.monitoring_stopped alert shown).
const giftMemory = 30 * 24 * time.Hour

// Coverage is why an organization's links on a host are monitored.
type Coverage string

const (
	CoverageNone  Coverage = ""
	CoverageOwn   Coverage = "own"   // the organization's own slot
	CoverageGift  Coverage = "gift"  // another organization's slot, shared (popular host): free, no slot used
	CoverageHouse Coverage = "house" // no sponsor left, kept on by us (very popular host)
)

// ReconcileSummary counts what one reconcile did.
type ReconcileSummary struct {
	Skipped     bool `json:"skipped"` // another node was reconciling
	Hosts       int  `json:"hosts"`   // host targets checked
	URLs        int  `json:"urls"`    // url targets checked
	Links       int  `json:"links"`   // monitored links
	OverQuota   int  `json:"overQuota"`
	Gifts       int  `json:"gifts"`         // organization × host pairs monitored for free
	GiftsEnded  int  `json:"giftsEnded"`    // gifts that stopped in this run
	HouseHosts  int  `json:"houseHosts"`    // hosts kept on the house
	LinkChanges int  `json:"linkChanges"`   // links whose status changed
	Removed     int  `json:"removedTarget"` // targets no longer needed
}

// giftKey is an organization × host pair.
type giftKey struct {
	org  uuid.UUID
	host string
}

type sub struct {
	org     uuid.UUID
	host    string
	active  bool
	orgLive bool
}

type linkRow struct {
	key    string
	org    uuid.UUID
	target string
	host   string
}

// hostPlan is a covered host as the reconcile decided it.
type hostPlan struct {
	sponsors map[uuid.UUID]bool
	interval time.Duration
	house    bool
	root     string // the URL a host check requests
	orgs     int    // distinct organizations with active links to it
}

// Reconcile makes the derived data match what users set (docs/LINK_HEALTH.md, "The checker engine"): slots
// against quotas, host intervals, coverage (own / gift / house), health_link, the url targets, gifts that
// ended; then the status and failover of every monitored link. One node at a time (advisory lock).
func Reconcile(ctx context.Context, now time.Time) (ReconcileSummary, error) {
	var sum ReconcileSummary
	rules := RulesFromSettings(ctx)

	// 1. slots against quotas (outside the transaction: entitlement resolution uses its own connections)
	subs, err := loadSubs(ctx)
	if err != nil {
		return sum, err
	}
	orgInterval := map[uuid.UUID]time.Duration{}
	orgLimit := map[uuid.UUID]int{}
	for _, s := range subs {
		if _, done := orgLimit[s.org]; done || !s.orgLive {
			continue
		}
		ent, err := entitlement.ForOrg(ctx, s.org)
		if err != nil {
			return sum, fmt.Errorf("entitlements of %s: %w", s.org, err)
		}
		orgLimit[s.org] = ent.MaxMonitoredHosts
		orgInterval[s.org] = time.Duration(max(ent.HealthCheckMinutes, 1)) * time.Minute
	}
	used := map[uuid.UUID]int{}
	for i := range subs {
		s := &subs[i]
		limit, ok := orgLimit[s.org]
		want := ok && s.orgLive && (entitlement.Unlimited(limit) || used[s.org] < limit)
		if want {
			used[s.org]++
		} else {
			sum.OverQuota++
		}
		s.active = want
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return sum, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return sum, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var locked bool
	if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", reconcileLockID).Scan(&locked); err != nil {
		return sum, err
	}
	if !locked {
		sum.Skipped = true
		return sum, nil
	}
	for _, s := range subs {
		if _, err := tx.Exec(ctx, "UPDATE health_host_sub SET active = $3 WHERE organization_id = $1 AND host = $2 AND active <> $3", s.org, s.host, s.active); err != nil {
			return sum, err
		}
	}

	// 2. hosts: sponsored ones and those already checked (candidates for the house)
	plans := map[string]*hostPlan{}
	for _, s := range subs {
		if !s.active {
			continue
		}
		p := plans[s.host]
		if p == nil {
			p = &hostPlan{sponsors: map[uuid.UUID]bool{}}
			plans[s.host] = p
		}
		p.sponsors[s.org] = true
	}
	existing := map[string]bool{}
	if err := collect(ctx, tx, "SELECT host FROM health_target WHERE kind = 'host'", nil, func(r pgx.Rows) error {
		var h string
		if err := r.Scan(&h); err != nil {
			return err
		}
		existing[h] = true
		return nil
	}); err != nil {
		return sum, err
	}
	type giftRow struct {
		giftKey
		stopped bool
		at      time.Time
	}
	var gifts []giftRow
	if err := collect(ctx, tx, "SELECT organization_id, host, stopped_at IS NOT NULL, COALESCE(stopped_at, since) FROM health_gift", nil, func(r pgx.Rows) error {
		var g giftRow
		if err := r.Scan(&g.org, &g.host, &g.stopped, &g.at); err != nil {
			return err
		}
		gifts = append(gifts, g)
		return nil
	}); err != nil {
		return sum, err
	}
	candidates := make([]string, 0, len(plans)+len(existing)+len(gifts))
	seen := map[string]bool{}
	add := func(h string) {
		if !seen[h] {
			candidates, seen[h] = append(candidates, h), true
		}
	}
	for h := range plans {
		add(h)
	}
	for h := range existing {
		add(h)
	}
	for _, g := range gifts {
		add(g.host) // to know whether the organization still links there
	}

	// links per candidate host: which organizations link there (a sponsor only sponsors while it does)
	orgsOn := map[string]map[uuid.UUID]bool{}
	if err := collect(ctx, tx, `SELECT DISTINCT s.target_host, s.organization_id FROM shorturl s
		JOIN organization o ON o.id = s.organization_id AND o.status = 'active'
		WHERE `+activeLinkSQL+` AND s.target_host = ANY($1)`, []any{candidates}, func(r pgx.Rows) error {
		var h string
		var org uuid.UUID
		if err := r.Scan(&h, &org); err != nil {
			return err
		}
		if orgsOn[h] == nil {
			orgsOn[h] = map[uuid.UUID]bool{}
		}
		orgsOn[h][org] = true
		return nil
	}); err != nil {
		return sum, err
	}
	// the root a host check requests: the origin of one of its links, an https one when there is
	originOn := map[string]string{}
	if err := collect(ctx, tx, `SELECT DISTINCT ON (s.target_host) s.target_host, s.target FROM shorturl s
		WHERE `+activeLinkSQL+` AND s.target_host = ANY($1)
		ORDER BY s.target_host, (s.target ILIKE 'https:%') DESC, s.target`, []any{candidates}, func(r pgx.Rows) error {
		var h, target string
		if err := r.Scan(&h, &target); err != nil {
			return err
		}
		originOn[h] = rootURL(target)
		return nil
	}); err != nil {
		return sum, err
	}
	for h, p := range plans {
		for org := range p.sponsors {
			if !orgsOn[h][org] {
				delete(p.sponsors, org) // no link of its own there (any more): not a sponsor
			}
		}
		if len(p.sponsors) == 0 {
			delete(plans, h)
		}
	}
	for _, h := range candidates {
		n := len(orgsOn[h])
		if p := plans[h]; p != nil {
			p.orgs = n
			for org := range p.sponsors {
				if iv := orgInterval[org]; p.interval == 0 || iv < p.interval {
					p.interval = iv
				}
			}
		} else if existing[h] && n >= rules.HouseMinOrgs {
			plans[h] = &hostPlan{sponsors: map[uuid.UUID]bool{}, interval: rules.HouseInterval, house: true, orgs: n}
			sum.HouseHosts++
		}
		if p := plans[h]; p != nil {
			p.root = originOn[h]
		}
	}
	hosts := make([]string, 0, len(plans))
	for h := range plans {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)

	// 3. coverage of every active link on a covered host
	var links []linkRow
	if err := collect(ctx, tx, `SELECT s.key, s.organization_id, s.target, s.target_host FROM shorturl s
		JOIN organization o ON o.id = s.organization_id AND o.status = 'active'
		WHERE `+activeLinkSQL+` AND s.target_host = ANY($1) ORDER BY s.key`, []any{hosts}, func(r pgx.Rows) error {
		var l linkRow
		if err := r.Scan(&l.key, &l.org, &l.target, &l.host); err != nil {
			return err
		}
		links = append(links, l)
		return nil
	}); err != nil {
		return sum, err
	}
	coverage := map[giftKey]Coverage{}
	keep := make([]string, 0, len(links))
	urlInterval := map[string]time.Duration{}
	urlHost := map[string]string{}
	wantURL := func(u, host string, iv time.Duration) {
		if old, ok := urlInterval[u]; !ok || iv < old {
			urlInterval[u], urlHost[u] = iv, host
		}
	}
	linkByKey := map[string]linkRow{}
	for _, l := range links {
		p := plans[l.host]
		c := coverageOf(p, l.org, rules)
		if c == CoverageNone {
			continue
		}
		coverage[giftKey{l.org, l.host}] = c
		keep = append(keep, l.key)
		linkByKey[l.key] = l
		wantURL(l.target, l.host, p.interval*time.Duration(rules.URLFactor))
	}
	sum.Links = len(keep)

	// backups of monitored links are checked too (the redirect only fails over to a backup that is up)
	if err := collect(ctx, tx, "SELECT key, backups FROM link_failover WHERE key = ANY($1) AND cardinality(backups) > 0", []any{keep}, func(r pgx.Rows) error {
		var key string
		var backups []string
		if err := r.Scan(&key, &backups); err != nil {
			return err
		}
		l := linkByKey[key]
		iv := plans[l.host].interval * time.Duration(rules.URLFactor)
		for _, b := range backups {
			if h := HostOf(b); h != "" {
				wantURL(b, h, iv)
			}
		}
		return nil
	}); err != nil {
		return sum, err
	}

	// 4. write: host targets, url targets, health_link
	hostURLs := make([]string, 0, len(hosts))
	for _, h := range hosts {
		p := plans[h]
		u := p.root
		if u == "" {
			u = "https://" + h + "/"
		}
		hostURLs = append(hostURLs, u)
		if _, err := tx.Exec(ctx, `INSERT INTO health_target (kind, host, url, interval_seconds, on_house) VALUES ('host', $1, $2, $3, $4)
			ON CONFLICT (kind, url) DO UPDATE SET host = EXCLUDED.host, on_house = EXCLUDED.on_house,
				next_check_at = LEAST(health_target.next_check_at, now() + make_interval(secs => EXCLUDED.interval_seconds)),
				interval_seconds = EXCLUDED.interval_seconds`,
			h, u, int(p.interval/time.Second), p.house); err != nil {
			return sum, err
		}
	}
	tag, err := tx.Exec(ctx, "DELETE FROM health_target WHERE kind = 'host' AND NOT (url = ANY($1))", hostURLs)
	if err != nil {
		return sum, err
	}
	sum.Removed += int(tag.RowsAffected())
	urls := make([]string, 0, len(urlInterval))
	for u := range urlInterval {
		urls = append(urls, u)
	}
	sort.Strings(urls)
	for _, u := range urls {
		if _, err := tx.Exec(ctx, `INSERT INTO health_target (kind, host, url, interval_seconds) VALUES ('url', $1, $2, $3)
			ON CONFLICT (kind, url) DO UPDATE SET host = EXCLUDED.host,
				next_check_at = LEAST(health_target.next_check_at, now() + make_interval(secs => EXCLUDED.interval_seconds)),
				interval_seconds = EXCLUDED.interval_seconds`,
			urlHost[u], u, int(urlInterval[u]/time.Second)); err != nil {
			return sum, err
		}
	}
	if tag, err = tx.Exec(ctx, "DELETE FROM health_target WHERE kind = 'url' AND NOT (url = ANY($1))", urls); err != nil {
		return sum, err
	}
	sum.Removed += int(tag.RowsAffected())
	sum.Hosts, sum.URLs = len(hosts), len(urls)

	if _, err := tx.Exec(ctx, "DELETE FROM health_link WHERE NOT (key = ANY($1))", keep); err != nil {
		return sum, err
	}
	for _, key := range keep {
		l := linkByKey[key]
		if _, err := tx.Exec(ctx, `INSERT INTO health_link (key, organization_id, host, coverage) VALUES ($1, $2, $3, $4)
			ON CONFLICT (key) DO UPDATE SET organization_id = EXCLUDED.organization_id, coverage = EXCLUDED.coverage,
				status = CASE WHEN health_link.host = EXCLUDED.host THEN health_link.status ELSE 'unknown' END,
				cause = CASE WHEN health_link.host = EXCLUDED.host THEN health_link.cause ELSE '' END,
				host = EXCLUDED.host, updated_at = now()
			WHERE health_link.organization_id <> EXCLUDED.organization_id OR health_link.host <> EXCLUDED.host OR health_link.coverage <> EXCLUDED.coverage`,
			key, l.org, l.host, string(coverage[giftKey{l.org, l.host}])); err != nil {
			return sum, err
		}
	}

	// 5. gifts: remember who is monitored for free; a gift that ends without the organization taking a slot
	// becomes health.monitoring_stopped (unless the house keeps it)
	free := map[giftKey]bool{}
	for k, c := range coverage {
		if c == CoverageGift || c == CoverageHouse {
			free[k] = true
		}
	}
	sum.Gifts = len(free)
	known := map[giftKey]bool{}
	for _, g := range gifts {
		known[g.giftKey] = true
		switch {
		case free[g.giftKey]:
			if g.stopped {
				_, err = tx.Exec(ctx, "UPDATE health_gift SET stopped_at = NULL WHERE organization_id = $1 AND host = $2", g.org, g.host)
			}
		case coverage[g.giftKey] == CoverageOwn, !orgsOn[g.host][g.org],
			g.stopped && now.Sub(g.at) > giftMemory:
			_, err = tx.Exec(ctx, "DELETE FROM health_gift WHERE organization_id = $1 AND host = $2", g.org, g.host)
		case !g.stopped:
			_, err = tx.Exec(ctx, "UPDATE health_gift SET stopped_at = $3 WHERE organization_id = $1 AND host = $2", g.org, g.host, now)
			sum.GiftsEnded++
		}
		if err != nil {
			return sum, err
		}
	}
	for k := range free {
		if !known[k] {
			if _, err := tx.Exec(ctx, "INSERT INTO health_gift (organization_id, host, since) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING", k.org, k.host, now); err != nil {
				return sum, err
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return sum, err
	}

	// 6. status and failover of every monitored link (and clear failover where monitoring ended)
	changes, err := refreshLinks(ctx, nil)
	if err != nil {
		return sum, err
	}
	sum.LinkChanges = len(changes)
	return sum, nil
}

// coverageOf decides an organization's coverage on a host plan (nil = not covered at all).
func coverageOf(p *hostPlan, org uuid.UUID, rules Rules) Coverage {
	switch {
	case p == nil:
		return CoverageNone
	case p.sponsors[org]:
		return CoverageOwn
	case p.house:
		return CoverageHouse
	case len(p.sponsors) > 0 && p.orgs >= rules.ShareMinOrgs:
		return CoverageGift
	}
	return CoverageNone
}

// activeLinkSQL selects the links whose target can be monitored (alias s): active now, a web target (not a
// landing page or a router), owned by an organization.
const activeLinkSQL = `s.status = 'active' AND now() BETWEEN s.valid_from AND s.valid_until
	AND s.landing_page_id IS NULL AND s.router_id IS NULL AND s.organization_id IS NOT NULL AND s.target_host IS NOT NULL`

func loadSubs(ctx context.Context) ([]sub, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var out []sub
	err = collect(ctx, conn, `SELECT s.organization_id, s.host, s.active, o.status = 'active' FROM health_host_sub s
		JOIN organization o ON o.id = s.organization_id ORDER BY s.organization_id, s.created_at, s.host`, nil, func(r pgx.Rows) error {
		var s sub
		if err := r.Scan(&s.org, &s.host, &s.active, &s.orgLive); err != nil {
			return err
		}
		out = append(out, s)
		return nil
	})
	return out, err
}

// querier is a connection or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// collect runs sql and scans every row.
func collect(ctx context.Context, q querier, sql string, args []any, scan func(pgx.Rows) error) error {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.Fields(sql)[0], err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
