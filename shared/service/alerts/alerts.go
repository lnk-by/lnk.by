// Package alerts holds the rule-based system alerts (docs/INBOX.md): deterministic checks over the
// application's data, run periodically (RunLoop) and for one organization right after a user's action
// changed it (Touch → RunOrg). Each rule reports the conditions it finds now; notify.SyncAlerts (and
// notify.SyncOrgAlerts for one organization) turns them into alerts (dedup, resolve, cool-down) delivered to
// the inbox and to subscriptions of system.alert.
package alerts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/notify"
)

// Rule checks one area. Eval returns the conditions of the keys the rule owns — of every active
// organization when org is nil, else of that organization only; every owned key is synced after a
// successful run (a key with no conditions resolves its open alerts, of org only when org is set). A
// failed run syncs nothing, so a broken rule never resolves alerts by mistake.
type Rule struct {
	Name string
	Keys []string
	Eval func(ctx context.Context, now time.Time, org *uuid.UUID) ([]notify.Alert, error)
}

// Rules are the rules RunOnce runs, in order.
var Rules = []Rule{
	{Name: "routers", Keys: []string{KeyRouterDeadTarget, KeyRouterUnreachable, KeyRouterSplit, KeyRouterLoop}, Eval: routerAlerts},
	{Name: "usage", Keys: []string{KeyUsageHigh, KeyUsageFull}, Eval: usageAlerts},
	{Name: "links", Keys: []string{KeyClickLimit, KeyLinksExpiring, KeyPreviewFailing}, Eval: linkAlerts},
	{Name: "api tokens", Keys: []string{KeyTokenExpiring}, Eval: tokenAlerts},
	{Name: "billing", Keys: []string{KeyPastDue, KeyCancelAtEnd, KeyTermEnding}, Eval: billingAlerts},
	{Name: "link health", Keys: []string{KeyTargetDown, KeyTargetUnverifiable, KeyBonusSlot, KeyMonitoringStopped}, Eval: healthAlerts},
}

// Alert keys (the catalogue: docs/INBOX.md).
const (
	KeyRouterDeadTarget  = "router.dead_target"
	KeyRouterUnreachable = "router.unreachable_rule"
	KeyRouterSplit       = "router.split_over_100"
	KeyRouterLoop        = "router.loop"
	KeyUsageHigh         = "usage.high"
	KeyUsageFull         = "usage.full"
	KeyClickLimit        = "link.click_limit_reached"
	KeyLinksExpiring     = "links.expiring"
	KeyPreviewFailing    = "preview.failing"
	KeyTokenExpiring     = "api_token.expiring"
	KeyPastDue           = "billing.past_due"
	KeyCancelAtEnd       = "billing.cancel_at_end"
	KeyTermEnding        = "billing.term_ending"
	// link health monitoring (docs/LINK_HEALTH.md)
	KeyTargetDown         = "link.target_down"
	KeyTargetUnverifiable = "link.target_unverifiable"
	KeyBonusSlot          = "health.bonus_slot"
	KeyMonitoringStopped  = "health.monitoring_stopped"
)

// Soon is how far ahead expiries are reported.
const Soon = 7 * 24 * time.Hour

// Report sums a RunOnce.
type Report struct {
	Raised, Reopened, Resolved, Open int
	Failed                           []string // rules that failed (logged)
}

// RunOnce runs every rule over every organization and syncs its keys. A failing rule is logged and
// skipped; the error joins them.
func RunOnce(ctx context.Context, now time.Time) (Report, error) {
	return run(ctx, now, nil)
}

// RunOrg is RunOnce for one organization: the same rules, raising and resolving only that organization's
// alerts (notify.SyncOrgAlerts), with the same events. Touch runs it after a user's action.
func RunOrg(ctx context.Context, now time.Time, org uuid.UUID) (Report, error) {
	if org == uuid.Nil {
		return Report{}, errors.New("alerts: organization required")
	}
	return run(ctx, now, &org)
}

func run(ctx context.Context, now time.Time, org *uuid.UUID) (Report, error) {
	var rep Report
	var errs []error
	for _, r := range Rules {
		if err := runRule(ctx, r, now, org, &rep); err != nil {
			rep.Failed = append(rep.Failed, r.Name)
			errs = append(errs, fmt.Errorf("%s: %w", r.Name, err))
		}
	}
	return rep, errors.Join(errs...)
}

func runRule(ctx context.Context, r Rule, now time.Time, org *uuid.UUID, rep *Report) error {
	found, err := r.Eval(ctx, now, org)
	if err != nil {
		return err
	}
	byKey := make(map[string][]notify.Alert, len(r.Keys))
	for _, k := range r.Keys {
		byKey[k] = nil
	}
	for _, a := range found {
		if _, owned := byKey[a.Key]; !owned {
			return fmt.Errorf("rule reported key %q it doesn't own", a.Key)
		}
		byKey[a.Key] = append(byKey[a.Key], a)
	}
	for _, key := range r.Keys {
		var res notify.SyncResult
		if org == nil {
			res, err = notify.SyncAlerts(ctx, now, key, byKey[key])
		} else {
			res, err = notify.SyncOrgAlerts(ctx, now, *org, key, byKey[key])
		}
		if err != nil {
			return err
		}
		rep.Raised += res.Raised
		rep.Reopened += res.Reopened
		rep.Resolved += res.Resolved
		rep.Open += res.Open
	}
	return nil
}

// RunLoop runs RunOnce now and then every interval until ctx is done. Errors are logged.
func RunLoop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if rep, err := RunOnce(ctx, time.Now()); err != nil {
			slog.Warn("system alerts failed", "error", err, "failed", rep.Failed)
		} else if rep.Raised+rep.Resolved > 0 {
			slog.Info("system alerts", "raised", rep.Raised, "resolved", rep.Resolved, "reopened", rep.Reopened, "open", rep.Open)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// query runs sql and scans every row with scan.
func query(ctx context.Context, sql string, args []any, scan func(pgx.Rows) error) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// activeOrgs lists the organizations that are checked (blocked/cancelled/deleted ones are not): every
// one, or only org when it is set (and active).
func activeOrgs(ctx context.Context, org *uuid.UUID) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := query(ctx, `SELECT id FROM organization WHERE status = 'active' AND ($1::uuid IS NULL OR id = $1) ORDER BY id`, []any{org}, func(r pgx.Rows) error {
		var id uuid.UUID
		if err := r.Scan(&id); err != nil {
			return err
		}
		out = append(out, id)
		return nil
	})
	return out, err
}

// focusLink is the Links screen with one link highlighted.
func focusLink(key string) string { return "/?focus=" + key }

// plural picks the singular or plural form for n.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// days is how many whole days from now until t, at least 0 (rounded up: "in 1 day" for 3 hours).
func days(now, t time.Time) int {
	d := t.Sub(now)
	if d <= 0 {
		return 0
	}
	return int((d + 24*time.Hour - 1) / (24 * time.Hour))
}

// inDays renders days(now, t) in English.
func inDays(n int) string {
	switch n {
	case 0:
		return "today"
	case 1:
		return "in 1 day"
	default:
		return fmt.Sprintf("in %d days", n)
	}
}
