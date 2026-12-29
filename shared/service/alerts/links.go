package alerts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/service/notify"
)

// noLimit is a click limit that isn't set (the column default).
const noLimit = 2147483647

// PreviewFailedRuns: a link preview that failed to refresh this many times in a row is reported.
const PreviewFailedRuns = 3

// linkAlerts reports links out of clicks (their total limit, per link), links about to expire and link
// previews that keep failing (one item per organization each).
func linkAlerts(ctx context.Context, now time.Time, orgScope *uuid.UUID) ([]notify.Alert, error) {
	var out []notify.Alert

	// total click limit used up: human clicks, as the redirect counts them (shorturl.RetrieveValidSQL)
	err := query(ctx, `SELECT s.organization_id, s.key, s.total_limit, u.used FROM shorturl s
		JOIN organization o ON o.id = s.organization_id AND o.status = 'active'
		CROSS JOIN LATERAL (SELECT s.archived_clicks - s.archived_bot_clicks
			+ (SELECT count(*) FROM click_event c WHERE c.key = s.key AND NOT c.bot) AS used) u
		WHERE s.status = 'active' AND s.total_limit <> $1 AND s.valid_until > $2 AND u.used >= s.total_limit
			AND ($3::uuid IS NULL OR s.organization_id = $3)
		ORDER BY s.key`, []any{noLimit, now, orgScope}, func(r pgx.Rows) error {
		var org uuid.UUID
		var key string
		var limit int
		var used int64
		if err := r.Scan(&org, &key, &limit, &used); err != nil {
			return err
		}
		out = append(out, notify.Alert{OrgID: org, Key: KeyClickLimit, Subject: key, Severity: notify.SeverityWarning, Audience: notify.AudienceMembers,
			Title: fmt.Sprintf("Link %s reached its click limit", key),
			Body:  fmt.Sprintf("All %d clicks are used; visitors now see the link as unavailable.", limit),
			Link:  focusLink(key), Params: map[string]any{"key": key, "limit": limit}})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("click limits: %w", err)
	}

	// links that expire within Soon: one alert per organization, the soonest first. Not on the Free plan
	// (plan 0): its links all expire after 30 days, so the alert would always be there and mean nothing.
	err = query(ctx, `SELECT s.organization_id, count(*), array_agg(s.key ORDER BY s.valid_until, s.key), min(s.valid_until) FROM shorturl s
		JOIN organization o ON o.id = s.organization_id AND o.status = 'active' AND o.plan <> 0
		WHERE s.status = 'active' AND s.valid_until > $1 AND s.valid_until <= $2 AND ($3::uuid IS NULL OR s.organization_id = $3)
		GROUP BY s.organization_id`, []any{now, now.Add(Soon), orgScope}, func(r pgx.Rows) error {
		var org uuid.UUID
		var n int
		var keys []string
		var first time.Time
		if err := r.Scan(&org, &n, &keys, &first); err != nil {
			return err
		}
		a := notify.Alert{OrgID: org, Key: KeyLinksExpiring, Severity: notify.SeverityInfo, Audience: notify.AudienceMembers, Link: "/",
			Params: map[string]any{"count": n, "keys": sample(keys), "days": days(now, first), "date": first.UTC().Format(time.RFC3339)}}
		if n == 1 {
			a.Title = fmt.Sprintf("Link %s expires %s", keys[0], inDays(days(now, first)))
			a.Link = focusLink(keys[0])
		} else {
			a.Title = fmt.Sprintf("%d links expire within 7 days", n)
		}
		a.Body = "Extend them in the link's schedule if they should keep working."
		out = append(out, a)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("expiring links: %w", err)
	}

	// previews that failed to refresh PreviewFailedRuns times in a row
	err = query(ctx, `SELECT s.organization_id, count(*), array_agg(s.key ORDER BY s.key) FROM link_preview p
		JOIN shorturl s ON s.key = p.key AND s.status = 'active'
		JOIN organization o ON o.id = s.organization_id AND o.status = 'active'
		WHERE p.auto_refresh AND p.failed_runs >= $1 AND ($2::uuid IS NULL OR s.organization_id = $2)
		GROUP BY s.organization_id`, []any{PreviewFailedRuns, orgScope}, func(r pgx.Rows) error {
		var org uuid.UUID
		var n int
		var keys []string
		if err := r.Scan(&org, &n, &keys); err != nil {
			return err
		}
		a := notify.Alert{OrgID: org, Key: KeyPreviewFailing, Severity: notify.SeverityInfo, Audience: notify.AudienceMembers, Link: "/",
			Body:   "Their target pages couldn't be read; shared links may show an old preview.",
			Params: map[string]any{"count": n, "keys": sample(keys)}}
		if n == 1 {
			a.Title = fmt.Sprintf("The preview of %s can't be refreshed", keys[0])
			a.Link = focusLink(keys[0])
		} else {
			a.Title = fmt.Sprintf("%d link previews can't be refreshed", n)
		}
		out = append(out, a)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("previews: %w", err)
	}
	return out, nil
}

// sample is the first few keys, for the message.
func sample(keys []string) string {
	if len(keys) > 5 {
		return strings.Join(keys[:5], ", ") + ", …"
	}
	return strings.Join(keys, ", ")
}

// tokenAlerts reports API tokens that expire within Soon, to their owner with the organization's admins in copy.
func tokenAlerts(ctx context.Context, now time.Time, orgScope *uuid.UUID) ([]notify.Alert, error) {
	var out []notify.Alert
	err := query(ctx, `SELECT t.id, t.organization_id, t.customer_id, t.name, t.prefix, t.expires_at FROM api_token t
		JOIN organization o ON o.id = t.organization_id AND o.status = 'active'
		WHERE t.expires_at > $1 AND t.expires_at <= $2 AND ($3::uuid IS NULL OR t.organization_id = $3) ORDER BY t.id`, []any{now, now.Add(Soon), orgScope}, func(r pgx.Rows) error {
		var id, org, owner uuid.UUID
		var name, prefix string
		var expires time.Time
		if err := r.Scan(&id, &org, &owner, &name, &prefix, &expires); err != nil {
			return err
		}
		d := days(now, expires)
		out = append(out, notify.Alert{OrgID: org, Key: KeyTokenExpiring, Subject: id.String(), Severity: notify.SeverityWarning,
			Audience: notify.AudienceUserAdmins, UserID: &owner,
			Title: fmt.Sprintf("API token “%s” expires %s", name, inDays(d)),
			Body:  "Create a new token and switch your integration to it before then.",
			Link:  "/api-tokens", Params: map[string]any{"name": name, "prefix": prefix, "days": d, "date": expires.UTC().Format(time.RFC3339)}})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("api tokens: %w", err)
	}
	return out, nil
}
