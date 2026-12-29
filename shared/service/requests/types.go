package requests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/blocked"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/referral"
	"github.com/lnk.by/shared/service/usage"
)

// The built-in types (docs/REQUESTS.md, "Types").
const (
	TypeMoreCapacity  = "more_capacity"
	TypeCustomPlan    = "custom_plan"
	TypeBlockedAppeal = "blocked_appeal"
)

func init() {
	Register(&Type{Name: TypeMoreCapacity, Decider: DeciderOrgAdmins, Validate: validateMoreCapacity, Approve: approveMoreCapacity})
	Register(&Type{Name: TypeCustomPlan, Decider: DeciderSuperadmins, Validate: validateCustomPlan, Approve: approveCustomPlan})
	Register(&Type{Name: TypeBlockedAppeal, Decider: DeciderSuperadmins, Validate: validateBlockedAppeal, Approve: approveBlockedAppeal})
}

// decode reads a payload strictly (unknown fields are a mistake worth reporting).
func decode(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return validation("bad payload: %v", err)
	}
	return nil
}

// meterNames are the usage meters' English names (titles, Slack messages); the web translates from the type
// and payload.
var meterNames = map[string]string{
	"maxShortURLs": "short links", "maxCampaigns": "campaigns", "maxLandingPages": "pages", "maxRouters": "routers",
	"maxApiTokens": "API tokens", "maxSeats": "members", "maxNotificationSubscriptions": "notification channels",
	"maxBrandProtections": "brand protections", "storageMb": "MB of storage",
}

func isMeter(m string) bool {
	for _, f := range usage.Fields() {
		if f == m {
			return true
		}
	}
	return false
}

func activeOrg(a Asker) error {
	switch {
	case a.OrgID == nil:
		return validation("choose an organization first (X-Org-Id)")
	case a.OrgRole == "":
		return forbidden("you are not a member of this organization")
	case a.OrgStatus != "" && a.OrgStatus != "active":
		return forbidden("this organization is %s", a.OrgStatus)
	}
	return nil
}

// ---- more_capacity -------------------------------------------------------------------------------------

// MoreCapacity is the payload of more_capacity: a member asks their admins for more of a metered thing.
type MoreCapacity struct {
	Meter  string `json:"meter"`
	Amount int    `json:"amount"` // how many more (MB for storageMb)
	Reason string `json:"reason"`
}

func validateMoreCapacity(_ context.Context, _ Querier, a Asker, raw json.RawMessage) (Draft, error) {
	var p MoreCapacity
	if err := decode(raw, &p); err != nil {
		return Draft{}, err
	}
	if err := activeOrg(a); err != nil {
		return Draft{}, err
	}
	if a.OrgRole == "admin" {
		return Draft{}, validation("you administer this organization: upgrade the plan or ask lnk.by for a custom plan (custom_plan)")
	}
	if !isMeter(p.Meter) {
		return Draft{}, validation("meter must be one of %s", strings.Join(usage.Fields(), ", "))
	}
	if p.Amount < 1 || p.Amount > 1_000_000 {
		return Draft{}, validation("amount must be 1–1000000")
	}
	var err error
	if p.Reason, err = cleanText(p.Reason, "reason", false); err != nil {
		return Draft{}, err
	}
	return Draft{OrgID: a.OrgID, Title: fmt.Sprintf("More %s: +%d", meterNames[p.Meter], p.Amount), Payload: p, DedupKey: p.Meter}, nil
}

// MoreCapacityDecision: forward (default true) turns an approval without room into a custom_plan request.
type MoreCapacityDecision struct {
	Forward *bool `json:"forward"`
}

// approveMoreCapacity: org admins can't raise a meter (docs/REQUESTS.md): if the room is there now the approval
// records it; otherwise it forwards a custom_plan request to superadmins, or — forward: false — the admin
// takes it on ("I'll upgrade the plan").
func approveMoreCapacity(ctx context.Context, _ pgx.Tx, r *Request, d Decision) (Outcome, error) {
	var p MoreCapacity
	if err := json.Unmarshal(r.Payload, &p); err != nil {
		return Outcome{}, err
	}
	var opt MoreCapacityDecision
	if err := decode(d.Params, &opt); err != nil {
		return Outcome{}, err
	}
	u, err := usage.ForOrg(ctx, *r.OrgID, nil)
	if err != nil {
		return Outcome{}, err
	}
	m := u.Meters[p.Meter]
	res := map[string]any{"meter": p.Meter, "used": m.Used, "limit": m.Limit}
	if entitlement.Unlimited(m.Limit) || int64(m.Limit)-m.Used >= int64(p.Amount) {
		res["outcome"] = "capacity_available"
		return Outcome{Result: res, Note: "There is room for this now: no change needed."}, nil
	}
	if opt.Forward != nil && !*opt.Forward {
		res["outcome"] = "admin_upgrades"
		return Outcome{Result: res, Note: "An admin will upgrade the plan."}, nil
	}
	want := m.Used + int64(p.Amount)
	msg := fmt.Sprintf("Forwarded from a member's request: %d more %s (now %d of %d used).", p.Amount, meterNames[p.Meter], m.Used, m.Limit)
	if p.Reason != "" {
		msg += "\n\n“" + clip(p.Reason, MaxTextLen-len([]rune(msg))-8) + "”"
	}
	res["outcome"] = "forwarded"
	return Outcome{
		Result: res, Note: "Forwarded to lnk.by as a custom plan request.",
		Forward: &Forward{Type: TypeCustomPlan, Requester: d.By, OrgID: r.OrgID,
			Payload: CustomPlan{Limits: map[string]int{p.Meter: int(min(want, 1_000_000_000))}, Message: msg}},
	}, nil
}

// ---- custom_plan ---------------------------------------------------------------------------------------

// CustomPlan is the payload of custom_plan: an organization admin asks superadmins for a plan of its own.
type CustomPlan struct {
	Limits  map[string]int `json:"limits,omitempty"` // meter → the total wanted
	Budget  string         `json:"budget,omitempty"` // free text: "about $50 a month"
	Message string         `json:"message,omitempty"`
}

func validateCustomPlan(_ context.Context, _ Querier, a Asker, raw json.RawMessage) (Draft, error) {
	var p CustomPlan
	if err := decode(raw, &p); err != nil {
		return Draft{}, err
	}
	if err := activeOrg(a); err != nil {
		return Draft{}, err
	}
	if a.OrgRole != "admin" {
		return Draft{}, forbidden("only an admin of the organization can ask for a custom plan: ask an admin (more_capacity)")
	}
	for m, n := range p.Limits {
		if !isMeter(m) {
			return Draft{}, validation("limits: %q is not a meter (one of %s)", m, strings.Join(usage.Fields(), ", "))
		}
		if n < 1 || n > 1_000_000_000 {
			return Draft{}, validation("limits: %s must be 1–1000000000", m)
		}
	}
	var err error
	if p.Message, err = cleanText(p.Message, "message", false); err != nil {
		return Draft{}, err
	}
	if p.Budget = strings.TrimSpace(p.Budget); len([]rune(p.Budget)) > 200 {
		return Draft{}, validation("budget is at most 200 characters")
	}
	if len(p.Limits) == 0 && p.Message == "" {
		return Draft{}, validation("say what you need: limits or a message")
	}
	title := "Custom plan"
	if a.OrgName != "" {
		title += " for " + a.OrgName
	}
	return Draft{OrgID: a.OrgID, Title: title, Payload: p}, nil
}

// CustomPlanDecision is what a superadmin applies when approving: comps and/or a plan.
type CustomPlanDecision struct {
	Grants []referral.GrantInput `json:"grants,omitempty"`
	Plan   *int                  `json:"plan,omitempty"`
}

// approveCustomPlan applies the superadmin's comps (entitlement_grant, as Organizations → Limits → Grants) and
// plan (as the superadmin plan override) in the decision's transaction. Prices aren't built yet: without
// either the decision is recorded and followUp links point at the screens to finish it by hand.
func approveCustomPlan(ctx context.Context, tx pgx.Tx, r *Request, d Decision) (Outcome, error) {
	var opt CustomPlanDecision
	if err := decode(d.Params, &opt); err != nil {
		return Outcome{}, err
	}
	org := *r.OrgID
	res := map[string]any{}
	var notes []string
	if len(opt.Grants) > 10 {
		return Outcome{}, validation("at most 10 grants at once")
	}
	var grants []string
	for _, g := range opt.Grants {
		if strings.TrimSpace(g.Note) == "" {
			g.Note = "custom plan request " + r.ID.String()
		}
		id, err := referral.AddGrantTx(ctx, tx, org, g, d.By, d.Now)
		if err != nil {
			return Outcome{}, err
		}
		grants = append(grants, id.String())
		if g.Delta != nil {
			notes = append(notes, fmt.Sprintf("+%d %s", *g.Delta, g.Feature))
		} else {
			notes = append(notes, g.Feature+" on")
		}
	}
	if len(grants) > 0 {
		res["grants"] = grants
	}
	if opt.Plan != nil {
		info, err := entitlement.GetPlanIn(ctx, tx, *opt.Plan, false)
		if err != nil {
			return Outcome{}, err
		}
		if !info.VisibleTo(&org) {
			return Outcome{}, validation("plan %d is neither public nor made for this organization", *opt.Plan)
		}
		var before int
		if err := tx.QueryRow(ctx, `SELECT plan FROM organization WHERE id = $1`, org).Scan(&before); err != nil {
			return Outcome{}, err
		}
		if err := entitlement.SetOrgPlanTx(ctx, tx, org, *opt.Plan); err != nil {
			return Outcome{}, err
		}
		if err := audit.Record(ctx, tx, audit.Entry{Action: "org.plan_changed", OrgID: &org, ObjectType: "organization", ObjectID: org.String(),
			Changes: map[string]audit.Change{"plan": {Before: before, After: *opt.Plan, Note: "custom plan request " + r.ID.String()}}}); err != nil {
			return Outcome{}, err
		}
		res["plan"] = *opt.Plan
		notes = append(notes, fmt.Sprintf("plan → %s", info.Name))
	}
	res["followUp"] = map[string]string{
		"plans":    "/admin/plans",
		"limits":   "/organizations?org=" + org.String(),
		"payments": "/admin/payments?org=" + org.String(),
	}
	note := "Approved: the price or plan is arranged by hand (Plan catalog, Limits, Payments)."
	if len(notes) > 0 {
		note = "Applied: " + strings.Join(notes, ", ") + "."
	}
	return Outcome{Result: res, Note: note}, nil
}

// ---- blocked_appeal ------------------------------------------------------------------------------------

// Appeal kinds.
const (
	AppealTarget       = "target"
	AppealShortcode    = "shortcode"
	AppealAccount      = "account"
	AppealOrganization = "organization"
)

// BlockedAppeal is the payload of blocked_appeal.
type BlockedAppeal struct {
	Kind        string `json:"kind"`
	Value       string `json:"value,omitempty"` // the refused URL or short code
	Explanation string `json:"explanation"`
	AttemptID   string `json:"attemptId,omitempty"` // set by the server: the logged block
}

func validateBlockedAppeal(ctx context.Context, q Querier, a Asker, raw json.RawMessage) (Draft, error) {
	var p BlockedAppeal
	if err := decode(raw, &p); err != nil {
		return Draft{}, err
	}
	p.AttemptID = ""
	var err error
	if p.Explanation, err = cleanText(p.Explanation, "explanation", true); err != nil {
		return Draft{}, err
	}
	p.Value = strings.TrimSpace(p.Value)
	if a.BlockedAccount && p.Kind != AppealAccount {
		return Draft{}, forbidden("this account is blocked: only an appeal of the account is possible")
	}
	switch p.Kind {
	case AppealTarget, AppealShortcode:
		if p.Value == "" || len(p.Value) > 2048 {
			return Draft{}, validation("value is required (the refused URL or short code)")
		}
		if a.OrgID != nil && a.OrgRole == "" {
			return Draft{}, forbidden("you are not a member of this organization")
		}
		att, err := blocked.Find(ctx, q, p.Kind, p.Value)
		if errors.Is(err, service.ErrNotFound) {
			return Draft{}, validation("there is no block of this %s to appeal", p.Kind)
		}
		if err != nil {
			return Draft{}, err
		}
		if att.Status != blocked.StatusBlocked {
			return Draft{}, validation("this %s is already allowed: try again", p.Kind)
		}
		p.AttemptID = att.ID.String()
		what := map[string]string{AppealTarget: "link", AppealShortcode: "short code"}[p.Kind]
		return Draft{OrgID: a.OrgID, Title: clip(fmt.Sprintf("Appeal: blocked %s %s", what, p.Value), MaxTitleLen), Payload: p, DedupKey: p.Kind + ":" + att.ID.String()}, nil
	case AppealAccount:
		p.Value = ""
		var status string
		if err := q.QueryRow(ctx, `SELECT COALESCE(status, 'active') FROM customer WHERE id = $1`, a.UserID).Scan(&status); err != nil {
			return Draft{}, fmt.Errorf("failed to read the account: %w", err)
		}
		if status != "blocked" {
			return Draft{}, validation("your account isn't blocked")
		}
		return Draft{Title: "Appeal: blocked account", Payload: p, DedupKey: AppealAccount}, nil
	case AppealOrganization:
		p.Value = ""
		if a.OrgID == nil || a.OrgRole == "" {
			return Draft{}, forbidden("choose an organization you are a member of (X-Org-Id)")
		}
		if a.OrgStatus != "blocked" {
			return Draft{}, validation("this organization isn't blocked")
		}
		return Draft{OrgID: a.OrgID, Title: clip("Appeal: blocked organization "+a.OrgName, MaxTitleLen), Payload: p, DedupKey: AppealOrganization + ":" + a.OrgID.String()}, nil
	}
	return Draft{}, validation("kind must be target, shortcode, account or organization")
}

// approveBlockedAppeal allows the value (Moderation's Allow) or reactivates the account / organization.
func approveBlockedAppeal(ctx context.Context, tx pgx.Tx, r *Request, d Decision) (Outcome, error) {
	var p BlockedAppeal
	if err := json.Unmarshal(r.Payload, &p); err != nil {
		return Outcome{}, err
	}
	if err := decode(d.Params, &struct{}{}); err != nil {
		return Outcome{}, err
	}
	note := "appeal " + r.ID.String()
	if d.Comment != "" {
		note += ": " + clip(d.Comment, 300)
	}
	switch p.Kind {
	case AppealTarget, AppealShortcode:
		id, err := uuid.FromString(p.AttemptID)
		if err != nil {
			return Outcome{}, fmt.Errorf("appeal %s has no attempt id", r.ID)
		}
		if err := blocked.SetStatusIn(ctx, tx, id, blocked.StatusAllowed, d.By, note); err != nil {
			return Outcome{}, err
		}
		if err := audit.Record(ctx, tx, audit.Entry{Action: "moderation.allowed", ObjectType: "blocked_attempt", ObjectID: id.String(), ObjectLabel: p.Value,
			Changes: map[string]audit.Change{"status": {Before: blocked.StatusBlocked, After: blocked.StatusAllowed, Note: note}}}); err != nil {
			return Outcome{}, err
		}
		return Outcome{Result: map[string]any{"allowed": p.Kind, "attemptId": id.String()}, Note: "Allowed: it can be used now."}, nil
	case AppealAccount:
		if r.RequesterID == nil {
			return Outcome{}, conflict("the account no longer exists")
		}
		if err := customer.ReactivateTx(ctx, tx, *r.RequesterID); err != nil {
			return Outcome{}, notBlockedAnyMore(err, "account")
		}
		if err := audit.Record(ctx, tx, audit.Entry{Action: "user.reactivated", ObjectType: "user", ObjectID: r.RequesterID.String(),
			Changes: map[string]audit.Change{"status": {Before: "blocked", After: "active", Note: note}}}); err != nil {
			return Outcome{}, err
		}
		return Outcome{Result: map[string]any{"reactivated": "account"}, Note: "The account is active again."}, nil
	case AppealOrganization:
		if err := organization.ReactivateTx(ctx, tx, *r.OrgID); err != nil {
			return Outcome{}, notBlockedAnyMore(err, "organization")
		}
		if err := audit.Record(ctx, tx, audit.Entry{Action: "org.reactivated", OrgID: r.OrgID, ObjectType: "organization", ObjectID: r.OrgID.String(),
			Changes: map[string]audit.Change{"status": {Before: "blocked", After: "active", Note: note}}}); err != nil {
			return Outcome{}, err
		}
		return Outcome{Result: map[string]any{"reactivated": "organization"}, Note: "The organization is active again."}, nil
	}
	return Outcome{}, fmt.Errorf("appeal %s has an unknown kind %q", r.ID, p.Kind)
}

func notBlockedAnyMore(err error, what string) error {
	if errors.Is(err, service.ErrNotFound) {
		return conflict("the %s isn't blocked any more: reject or close the appeal", what)
	}
	return err
}


