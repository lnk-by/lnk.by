package linkhealth

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/orgchange"
)

// FailoverUnavailable is the shorturl.failover value that makes the redirect show the "temporarily unavailable"
// page (NULL = the normal redirect, anything else = the backup URL).
const FailoverUnavailable = ""

// linkStatusSQL computes the status of the monitored links ($1 = their keys; NULL = all): down when the host is
// down (unreachable / failing) or the link's own URL is down; unverifiable when the URL is; up when the URL is
// up; otherwise unknown. Changed rows are written to health_link and returned with the status they had.
const linkStatusSQL = `
WITH c AS (
	SELECT hl.key, hl.organization_id, hl.host, s.target, hl.status AS old_status,
		CASE WHEN ht.state = 'down' THEN 'down'
		     WHEN ut.state = 'down' THEN 'down'
		     WHEN ut.state = 'unverifiable' THEN 'unverifiable'
		     WHEN ut.state = 'up' THEN 'up'
		     ELSE 'unknown' END AS status,
		CASE WHEN ht.state = 'down' THEN ht.cause
		     WHEN ut.state IN ('down', 'unverifiable') THEN ut.cause
		     ELSE '' END AS cause,
		COALESCE(CASE WHEN ht.state = 'down' THEN ht.last_status ELSE ut.last_status END, 0) AS http_status
	FROM health_link hl
	JOIN shorturl s ON s.key = hl.key
	LEFT JOIN health_target ht ON ht.kind = 'host' AND ht.host = hl.host
	LEFT JOIN health_target ut ON ut.kind = 'url' AND ut.url = s.target
	WHERE $1::text[] IS NULL OR hl.key = ANY($1)
)
UPDATE health_link hl SET status = c.status, cause = c.cause, changed_at = now(), updated_at = now()
  FROM c
 WHERE hl.key = c.key AND (hl.status <> c.status OR hl.cause <> c.cause)
RETURNING hl.key, hl.organization_id, hl.host, c.target, c.old_status, c.status, c.cause, c.http_status`

// failoverSQL writes the redirect's failover decision for the links ($1 = their keys; NULL = all monitored and
// every link that still has one): for a down link the first backup whose URL check is up, else ” when the
// link asks for the unavailable page, else NULL; NULL for every other link. Changed rows are returned.
const failoverSQL = `
WITH c AS (
	SELECT s.key,
		CASE WHEN hl.status = 'down' THEN COALESCE(
			(SELECT x.b FROM unnest(f.backups) WITH ORDINALITY AS x(b, i)
			   JOIN health_target bt ON bt.kind = 'url' AND bt.url = x.b AND bt.state = 'up'
			  ORDER BY x.i LIMIT 1),
			CASE WHEN f.unavailable_page THEN '' END)
		END AS fo
	FROM shorturl s
	LEFT JOIN health_link hl ON hl.key = s.key
	LEFT JOIN link_failover f ON f.key = s.key
	WHERE ($1::text[] IS NULL AND (hl.key IS NOT NULL OR s.failover IS NOT NULL)) OR s.key = ANY($1)
)
UPDATE shorturl s SET failover = c.fo FROM c WHERE s.key = c.key AND s.failover IS DISTINCT FROM c.fo
RETURNING s.key, s.failover`

// LinkChange is a monitored link whose status changed.
type LinkChange struct {
	Key        string
	OrgID      uuid.UUID
	Host       string
	Target     string
	From, To   State
	Cause      Cause
	HTTPStatus int
	Failover   *string // the redirect's failover after the change (nil = normal)
}

// refreshLinks recomputes the status and the failover of the links (nil = all) and publishes link.down /
// link.recovered for the changes between down and up, then touches the organizations (their inbox alerts).
func refreshLinks(ctx context.Context, keys []string) ([]LinkChange, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var arg any
	if keys != nil {
		arg = keys
	}
	rows, err := conn.Query(ctx, linkStatusSQL, arg)
	if err != nil {
		return nil, fmt.Errorf("failed to update link health: %w", err)
	}
	var changes []LinkChange
	for rows.Next() {
		var ch LinkChange
		var from, to, cause string
		if err := rows.Scan(&ch.Key, &ch.OrgID, &ch.Host, &ch.Target, &from, &to, &cause, &ch.HTTPStatus); err != nil {
			rows.Close()
			return nil, err
		}
		ch.From, ch.To, ch.Cause = State(from), State(to), Cause(cause)
		changes = append(changes, ch)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	fo := map[string]*string{}
	rows, err = conn.Query(ctx, failoverSQL, arg)
	if err != nil {
		return nil, fmt.Errorf("failed to update failover: %w", err)
	}
	for rows.Next() {
		var key string
		var f *string
		if err := rows.Scan(&key, &f); err != nil {
			rows.Close()
			return nil, err
		}
		fo[key] = f
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	orgs := map[uuid.UUID]bool{}
	for i := range changes {
		ch := &changes[i]
		if f, ok := fo[ch.Key]; ok {
			ch.Failover = f
		} else if err := conn.QueryRow(ctx, "SELECT failover FROM shorturl WHERE key = $1", ch.Key).Scan(&ch.Failover); err != nil {
			slog.Warn("link health: failed to read failover", "key", ch.Key, "error", err)
		}
		orgs[ch.OrgID] = true
		publishChange(ctx, *ch)
	}
	for org := range orgs {
		orgchange.Changed(org)
	}
	return changes, nil
}

// publishChange sends link.down (a link went down) or link.recovered (a down link is up again) to the
// organization's notification subscriptions. Other changes (unknown → up, unverifiable) are inbox alerts only.
func publishChange(ctx context.Context, ch LinkChange) {
	var typ string
	switch {
	case ch.To == StateDown && ch.From != StateDown:
		typ = notify.TypeLinkDown
	case ch.From == StateDown && ch.To == StateUp:
		typ = notify.TypeLinkRecovered
	default:
		return
	}
	data := notify.LinkHealthData{
		Link:   notify.Link{Key: ch.Key, ShortURL: shortURL(ch.Key), Target: ch.Target},
		Host:   ch.Host,
		Status: string(ch.To),
		Cause:  string(ch.Cause),
		HTTP:   ch.HTTPStatus,
	}
	if ch.Failover != nil {
		if *ch.Failover == FailoverUnavailable {
			data.Unavailable = true
		} else {
			data.Backup = *ch.Failover
		}
	}
	e, err := notify.NewEvent(typ, ch.OrgID, "/shorturls/"+ch.Key, data)
	if err == nil {
		err = notify.Publish(context.WithoutCancel(ctx), e)
	}
	if err != nil {
		slog.Warn("link health: failed to publish", "type", typ, "key", ch.Key, "error", err)
	}
}

// shortURL is the public short link of key (SHORT_URL_BASE, else the key alone).
func shortURL(key string) string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("SHORT_URL_BASE")), "/")
	if base == "" {
		return key
	}
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	return base + "/" + key
}

// affectedKeys lists the monitored links a set of target changes affects: links on a changed host, links whose
// target is a changed URL, and links using a changed URL as a backup.
func affectedKeys(ctx context.Context, changes []saved) ([]string, error) {
	var hosts, urls []string
	for _, c := range changes {
		if c.Kind == KindHost {
			hosts = append(hosts, c.Host)
		} else {
			urls = append(urls, c.URL)
		}
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT hl.key FROM health_link hl JOIN shorturl s ON s.key = hl.key
		LEFT JOIN link_failover f ON f.key = hl.key
		WHERE hl.host = ANY($1) OR s.target = ANY($2) OR f.backups && $2::text[]`, hosts, urls)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []string{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}
