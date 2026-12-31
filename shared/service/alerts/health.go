package alerts

import (
	"context"
	"fmt"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/notify"
)

// monitoringPage is the Monitored hosts screen.
const monitoringPage = "/monitoring"

// causeText says in English why a monitored link's target is down (docs/LINK_HEALTH.md, classification).
var causeText = map[string]string{
	"unreachable":  "the site can't be reached",
	"failing":      "the site answers with a server error",
	"gone":         "the page no longer exists",
	"unverifiable": "the site refuses automated checks",
}

// healthAlerts reports monitored links whose target is down or can't be verified, referral bonus slots not
// used yet, and shared monitoring that ended (docs/LINK_HEALTH.md, "Alerts").
func healthAlerts(ctx context.Context, now time.Time, orgScope *uuid.UUID) ([]notify.Alert, error) {
	var out []notify.Alert

	err := query(ctx, `SELECT hl.organization_id, hl.key, hl.status, hl.cause, hl.host,
			COALESCE(CASE WHEN ht.state = 'down' THEN ht.last_status ELSE ut.last_status END, 0), s.failover FROM health_link hl
		JOIN shorturl s ON s.key = hl.key
		LEFT JOIN health_target ht ON ht.kind = 'host' AND ht.host = hl.host
		LEFT JOIN health_target ut ON ut.kind = 'url' AND ut.url = s.target
		JOIN organization o ON o.id = hl.organization_id AND o.status = 'active'
		WHERE hl.status IN ('down', 'unverifiable') AND ($1::uuid IS NULL OR hl.organization_id = $1)
		ORDER BY hl.key`, []any{orgScope}, func(r pgx.Rows) error {
		var org uuid.UUID
		var key, status, cause, host string
		var httpStatus int
		var failover *string
		if err := r.Scan(&org, &key, &status, &cause, &host, &httpStatus, &failover); err != nil {
			return err
		}
		params := map[string]any{"key": key, "host": host, "cause": cause}
		if httpStatus > 0 {
			params["httpStatus"] = httpStatus
		}
		if status == "unverifiable" {
			out = append(out, notify.Alert{OrgID: org, Key: KeyTargetUnverifiable, Subject: key, Severity: notify.SeverityWarning, Audience: notify.AudienceMembers,
				Title: fmt.Sprintf("Link %s can't be checked", key),
				Body:  fmt.Sprintf("%s refuses automated checks (HTTP %d); open the link yourself to make sure it works.", host, httpStatus),
				Link:  focusLink(key), Params: params})
			return nil
		}
		body := fmt.Sprintf("The destination is down: %s.", causeText[cause])
		switch {
		case failover != nil && *failover != "":
			body += " Visitors go to the backup URL meanwhile."
			params["backup"] = *failover
		case failover != nil:
			body += ` Visitors see a "temporarily unavailable" page.`
			params["unavailable"] = true
		default:
			body += " Add a backup URL to keep visitors moving."
		}
		out = append(out, notify.Alert{OrgID: org, Key: KeyTargetDown, Subject: key, Severity: notify.SeverityProblem, Audience: notify.AudienceMembers,
			Title: fmt.Sprintf("Link %s is broken", key), Body: body, Link: focusLink(key), Params: params})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("broken links: %w", err)
	}

	// shared monitoring (a gift) that ended: monitor the host with a slot of your own
	err = query(ctx, `SELECT g.organization_id, g.host FROM health_gift g
		JOIN organization o ON o.id = g.organization_id AND o.status = 'active'
		WHERE g.stopped_at IS NOT NULL AND ($1::uuid IS NULL OR g.organization_id = $1) ORDER BY g.host`, []any{orgScope}, func(r pgx.Rows) error {
		var org uuid.UUID
		var host string
		if err := r.Scan(&org, &host); err != nil {
			return err
		}
		out = append(out, notify.Alert{OrgID: org, Key: KeyMonitoringStopped, Subject: host, Severity: notify.SeverityWarning, Audience: notify.AudienceMembers,
			Title: fmt.Sprintf("Monitoring of %s stopped", host),
			Body:  "It was monitored for free; keep it monitored with one of your slots.",
			Link:  monitoringPage, Params: map[string]any{"host": host}})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("stopped gifts: %w", err)
	}

	// bonus slots (the referral prize, docs/REFERRALS.md) not used yet
	type cand struct {
		org  uuid.UUID
		used int
	}
	var cands []cand
	err = query(ctx, `SELECT g.org_id, (SELECT count(*) FROM health_host_sub s WHERE s.organization_id = g.org_id) FROM entitlement_grant g
		JOIN organization o ON o.id = g.org_id AND o.status = 'active'
		WHERE g.feature = 'max_monitored_hosts' AND g.status = 'active' AND g.delta > 0 AND ($1::uuid IS NULL OR g.org_id = $1)
		GROUP BY g.org_id ORDER BY g.org_id`, []any{orgScope}, func(r pgx.Rows) error {
		var c cand
		if err := r.Scan(&c.org, &c.used); err != nil {
			return err
		}
		cands = append(cands, c)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("bonus slots: %w", err)
	}
	for _, c := range cands {
		ent, err := entitlement.ForOrg(ctx, c.org)
		if err != nil {
			return nil, fmt.Errorf("bonus slots: %w", err)
		}
		bonus := ent.Bonus["maxMonitoredHosts"]
		if bonus <= 0 || entitlement.Unlimited(ent.MaxMonitoredHosts) || c.used >= ent.MaxMonitoredHosts {
			continue
		}
		free := ent.MaxMonitoredHosts - c.used
		out = append(out, notify.Alert{OrgID: c.org, Key: KeyBonusSlot, Severity: notify.SeverityInfo, Audience: notify.AudienceMembers,
			Title: "🎁 You earned a monitored host",
			Body:  fmt.Sprintf("A friend you invited started paying: choose %d %s to monitor, and get alerted when its links break.", free, plural(free, "host", "hosts")),
			Link:  monitoringPage, Params: map[string]any{"bonus": bonus, "free": free}})
	}
	return out, nil
}
