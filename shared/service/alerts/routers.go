package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/routing"
)

// target is a short link a router points to, as of now (nil fields: the link is gone).
type target struct {
	Key        *string
	Status     *string
	ValidUntil *time.Time
	RouterID   *uuid.UUID // the link itself goes through this router (a chain)
}

// problem says why the redirect can't use the link ("" = it can).
func (t target) problem(now time.Time) string {
	switch {
	case t.Key == nil || t.Status == nil || *t.Status == "deleted":
		return "deleted"
	case *t.Status != "active":
		return "cancelled"
	case t.ValidUntil != nil && !t.ValidUntil.After(now):
		return "expired"
	}
	return ""
}

type branch struct {
	Position  int
	Label     string
	Condition string
	UI        []byte
	Target    target
}

type routerRow struct {
	ID       uuid.UUID
	OrgID    uuid.UUID
	Name     string
	Mode     string
	Default  *target // nil: no fallback
	EntryKey *string // a link that goes through it
	PageID   *uuid.UUID
	Branches []branch
}

// link is where the router is edited: the link that uses it, else the page whose buttons it drives.
// "" = not in use (nobody reaches it, so its problems hurt no one).
func (r *routerRow) link() string {
	switch {
	case r.EntryKey != nil:
		return focusLink(*r.EntryKey)
	case r.PageID != nil:
		return "/pages/" + r.PageID.String()
	}
	return ""
}

func (r *routerRow) label() string {
	if r.Name != "" {
		return r.Name
	}
	return "Smart route"
}

func loadRouters(ctx context.Context, orgScope *uuid.UUID) (map[uuid.UUID]*routerRow, error) {
	out := map[uuid.UUID]*routerRow{}
	err := query(ctx, `SELECT r.id, r.organization_id, r.name, r.mode, r.default_target_key, d.status, d.valid_until, d.router_id,
			(SELECT s.key FROM shorturl s WHERE s.router_id = r.id AND s.status = 'active' ORDER BY s.created_at, s.key LIMIT 1),
			(SELECT p.id FROM landingpage p WHERE p.router_id = r.id AND p.status = 'active' ORDER BY p.created_at, p.id LIMIT 1)
		FROM router r
		JOIN organization o ON o.id = r.organization_id AND o.status = 'active'
		LEFT JOIN shorturl d ON d.key = r.default_target_key
		WHERE r.status = 'active' AND ($1::uuid IS NULL OR r.organization_id = $1)`, []any{orgScope}, func(rows pgx.Rows) error {
		r := &routerRow{}
		var def target
		if err := rows.Scan(&r.ID, &r.OrgID, &r.Name, &r.Mode, &def.Key, &def.Status, &def.ValidUntil, &def.RouterID, &r.EntryKey, &r.PageID); err != nil {
			return err
		}
		if def.Key != nil {
			r.Default = &def
		}
		out[r.ID] = r
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to load routers: %w", err)
	}
	err = query(ctx, `SELECT b.router_id, b.position, COALESCE(b.label, ''), COALESCE(b.condition_cel, ''), b.condition_ui,
			b.target_key, t.status, t.valid_until, t.router_id
		FROM router_branch b
		JOIN router r ON r.id = b.router_id AND r.status = 'active' AND ($1::uuid IS NULL OR r.organization_id = $1)
		LEFT JOIN shorturl t ON t.key = b.target_key
		ORDER BY b.router_id, b.position`, []any{orgScope}, func(rows pgx.Rows) error {
		var id uuid.UUID
		var b branch
		if err := rows.Scan(&id, &b.Position, &b.Label, &b.Condition, &b.UI, &b.Target.Key, &b.Target.Status, &b.Target.ValidUntil, &b.Target.RouterID); err != nil {
			return err
		}
		if r := out[id]; r != nil {
			r.Branches = append(r.Branches, b)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to load router rules: %w", err)
	}
	return out, nil
}

// routerAlerts checks the routers that are in use: dead targets, rules that can never match, traffic
// shares above 100 % and loops. A router's rules may only point to links of its own organization
// (router.validateTargets), so loops never cross organizations and one organization can be checked alone.
func routerAlerts(ctx context.Context, now time.Time, orgScope *uuid.UUID) ([]notify.Alert, error) {
	routers, err := loadRouters(ctx, orgScope)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(routers))
	for id := range routers {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	loops := routersOnLoops(routers)

	var out []notify.Alert
	for _, id := range ids {
		r := routers[id]
		link := r.link()
		if link == "" {
			continue
		}
		base := func(key, severity, title, body string, params map[string]any) notify.Alert {
			params["router"] = r.label()
			return notify.Alert{OrgID: r.OrgID, Key: key, Subject: r.ID.String(), Severity: severity, Audience: notify.AudienceMembers,
				Title: title, Body: body, Link: link, Params: params}
		}
		if dead := deadTargets(r, now); len(dead) > 0 {
			texts := make([]string, len(dead))
			for i, d := range dead {
				texts[i] = d.text()
			}
			out = append(out, base(KeyRouterDeadTarget, notify.SeverityProblem,
				fmt.Sprintf("“%s” points to a link that no longer works", r.label()),
				fmt.Sprintf("%s; the redirect skips %s.", strings.Join(texts, ", "), plural(len(dead), "it", "them")),
				map[string]any{"links": strings.Join(texts, ", "), "dead": dead, "count": len(dead)}))
		}
		if rules := unreachableRules(r); len(rules) > 0 {
			out = append(out, base(KeyRouterUnreachable, notify.SeverityWarning,
				fmt.Sprintf("“%s” has rules that never match", r.label()),
				fmt.Sprintf("%s %s: %s.", plural(len(rules), "Rule", "Rules"), joinInts(rules),
					plural(len(rules), "comes after a rule without a condition or has a broken condition", "come after a rule without a condition or have broken conditions")),
				map[string]any{"rules": joinInts(rules), "count": len(rules)}))
		}
		if total := splitOverflow(r); total > 100 {
			out = append(out, base(KeyRouterSplit, notify.SeverityWarning,
				fmt.Sprintf("“%s”: traffic shares add up to %d%%", r.label(), total),
				"Shares above 100% are cut off: the last rules of the split get less than set.",
				map[string]any{"total": total}))
		}
		if loops[id] {
			out = append(out, base(KeyRouterLoop, notify.SeverityProblem,
				fmt.Sprintf("“%s” sends visitors in a loop", r.label()),
				"Its rules lead back to it through other links; the redirect stops at the loop.",
				map[string]any{}))
		}
	}
	return out, nil
}

// deadLink is a rule's (or the fallback's) link the redirect can't use: Key "" = the link was deleted
// outright; Why is deleted | cancelled | expired.
type deadLink struct {
	Key string `json:"key"`
	Why string `json:"why"`
}

func (d deadLink) text() string {
	if d.Key == "" {
		return "a deleted link"
	}
	return fmt.Sprintf("%s (%s)", d.Key, d.Why)
}

// deadTargets lists the rules' (and the fallback's) links the redirect can't use.
func deadTargets(r *routerRow, now time.Time) []deadLink {
	var out []deadLink
	add := func(t target) {
		if why := t.problem(now); why != "" {
			d := deadLink{Why: why}
			if t.Key != nil {
				d.Key = *t.Key
			}
			out = append(out, d)
		}
	}
	for _, b := range r.Branches {
		add(b.Target)
	}
	if r.Default != nil {
		add(*r.Default)
	}
	return out
}

// unreachableRules lists (1-based) the rules that can never match: a broken condition, or — in an auto
// router, where the first matching rule wins — any rule after a rule without a condition.
func unreachableRules(r *routerRow) []int {
	var out []int
	shadowed := false
	for i, b := range r.Branches {
		cond := strings.TrimSpace(b.Condition)
		switch {
		case shadowed:
			out = append(out, i+1)
		case cond != "" && routing.Validate(cond) != nil:
			out = append(out, i+1)
		case cond == "" && b.Target.Key != nil && r.Mode == "auto":
			shadowed = true
		}
	}
	return out
}

// splitOverflow is the largest total of traffic shares among the auto router's split groups (rules with
// the same other conditions split together, as web/src/lib/split.ts groups them); 0 = no split.
func splitOverflow(r *routerRow) int {
	if r.Mode != "auto" {
		return 0
	}
	totals := map[string]float64{}
	maxTotal := 0.0
	for _, b := range r.Branches {
		var ui struct {
			Kind     string          `json:"kind"`
			AttrCel  string          `json:"attrCel"`
			Schedule json.RawMessage `json:"schedule"`
			Split    *float64        `json:"split"`
		}
		if len(b.UI) == 0 || json.Unmarshal(b.UI, &ui) != nil || ui.Kind != "branch" || ui.Split == nil {
			continue
		}
		sched := ""
		if len(ui.Schedule) > 0 && string(ui.Schedule) != "null" {
			sched = string(ui.Schedule)
		}
		group := strings.TrimSpace(ui.AttrCel) + "|" + sched
		totals[group] += max(0, *ui.Split)
		maxTotal = max(maxTotal, totals[group])
	}
	return int(maxTotal + 0.5)
}

// routersOnLoops finds the routers from which following rules (through links that themselves go through
// a router) comes back to the same router.
func routersOnLoops(routers map[uuid.UUID]*routerRow) map[uuid.UUID]bool {
	next := map[uuid.UUID][]uuid.UUID{}
	for id, r := range routers {
		targets := make([]target, 0, len(r.Branches)+1)
		for _, b := range r.Branches {
			targets = append(targets, b.Target)
		}
		if r.Default != nil {
			targets = append(targets, *r.Default)
		}
		for _, t := range targets {
			if t.RouterID != nil && t.Status != nil && *t.Status == "active" {
				if _, ok := routers[*t.RouterID]; ok {
					next[id] = append(next[id], *t.RouterID)
				}
			}
		}
	}
	out := map[uuid.UUID]bool{}
	for start := range routers {
		seen := map[uuid.UUID]bool{}
		stack := append([]uuid.UUID(nil), next[start]...)
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if cur == start {
				out[start] = true
				break
			}
			if seen[cur] {
				continue
			}
			seen[cur] = true
			stack = append(stack, next[cur]...)
		}
	}
	return out
}

func joinInts(v []int) string {
	s := make([]string, len(v))
	for i, n := range v {
		s[i] = fmt.Sprint(n)
	}
	return strings.Join(s, ", ")
}
