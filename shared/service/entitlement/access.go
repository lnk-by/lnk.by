package entitlement

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Plan access (docs/BILLING.md, "Who sees and edits a plan"). There are no plan kinds: a few columns say
// who owns a plan, who sees it, who edits it, where it is shown and how it is priced.
const (
	AudienceOwner    = "owner"    // only the owner organization (and superadmins) see it
	AudienceEveryone = "everyone" // on everyone's plans page

	EditorsOwner      = "owner"      // the owner organization's admins (and superadmins) change it
	EditorsSuperadmin = "superadmin" // superadmins only

	SectionMain = "main" // the main row of plan cards
	SectionMore = "more" // the collapsed "Custom plans" section

	PricingFixed    = "fixed"    // a price set by hand per currency (plan_price)
	PricingComposed = "composed" // the sum of its options' feature prices

	// FirstPlanID is where new plan ids start (plan_id_seq); the seeded plans keep 0–3.
	FirstPlanID = 1000
)

// Access is who owns, sees and edits a plan, where it is shown and how it is priced.
type Access struct {
	OwnerOrgID   *uuid.UUID `json:"ownerOrgId,omitempty"`   // nil = a platform plan; shown to superadmins only
	OwnerOrgName *string    `json:"ownerOrgName,omitempty"` // superadmins only
	Audience     string     `json:"audience"`
	Editors      string     `json:"editors"`
	Section      string     `json:"section"`
	Pricing      string     `json:"pricing"`
	Sort         int        `json:"sort"`
	ReplacedBy   *int       `json:"replacedBy,omitempty"` // an organization's newer version of this plan
}

// PlatformAccess is what plans had before access existed: a standard plan for everyone.
func PlatformAccess() Access {
	return Access{Audience: AudienceEveryone, Editors: EditorsSuperadmin, Section: SectionMain, Pricing: PricingFixed}
}

// PlanInfo is a plan with what its default bundle grants and its access.
type PlanInfo struct {
	Entitlements
	Access
}

// VisibleTo reports whether an organization (nil = nobody signed in) sees the plan on its plans page.
// Superadmins see every plan in the Plan catalog; the plans page shows them what their active
// organization sees.
func (a Access) VisibleTo(org *uuid.UUID) bool {
	if a.Audience == AudienceEveryone {
		return true
	}
	return org != nil && a.OwnerOrgID != nil && *a.OwnerOrgID == *org
}

// EditableBy reports whether an organization's admins may change the plan (superadmins always may).
func (a Access) EditableBy(org uuid.UUID) bool {
	return a.Editors == EditorsOwner && a.OwnerOrgID != nil && *a.OwnerOrgID == org
}

// normalizeAccess checks an access setting and fills the defaults of a platform plan.
func normalizeAccess(a *Access) error {
	def := PlatformAccess()
	trim := func(s *string, d string) {
		*s = strings.ToLower(strings.TrimSpace(*s))
		if *s == "" {
			*s = d
		}
	}
	trim(&a.Audience, def.Audience)
	trim(&a.Editors, def.Editors)
	trim(&a.Section, def.Section)
	trim(&a.Pricing, def.Pricing)
	switch {
	case a.Audience != AudienceOwner && a.Audience != AudienceEveryone:
		return fmt.Errorf("%w: audience must be owner or everyone", service.ErrValidation)
	case a.Editors != EditorsOwner && a.Editors != EditorsSuperadmin:
		return fmt.Errorf("%w: editors must be owner or superadmin", service.ErrValidation)
	case a.Section != SectionMain && a.Section != SectionMore:
		return fmt.Errorf("%w: section must be main or more", service.ErrValidation)
	case a.Pricing != PricingFixed && a.Pricing != PricingComposed:
		return fmt.Errorf("%w: pricing must be fixed or composed", service.ErrValidation)
	case a.Audience == AudienceEveryone && a.Editors != EditorsSuperadmin:
		return fmt.Errorf("%w: a plan for everyone is edited by superadmins only (others may be paying for it)", service.ErrValidation)
	case a.Editors == EditorsOwner && a.OwnerOrgID == nil:
		return fmt.Errorf("%w: a plan edited by its owner needs an owner organization", service.ErrValidation)
	}
	return nil
}

const planInfoCols = `p.plan, p.name, p.price_cents, p.currency, p.owner_org_id, o.name, p.audience, p.editors, p.section, p.pricing, p.sort, p.replaced_by`
const planInfoFrom = ` FROM plan p LEFT JOIN organization o ON o.id = p.owner_org_id`

func scanPlanInfo(row pgx.Row) (PlanInfo, error) {
	var p PlanInfo
	err := row.Scan(&p.Plan, &p.Name, &p.PriceCents, &p.Currency, &p.OwnerOrgID, &p.OwnerOrgName,
		&p.Audience, &p.Editors, &p.Section, &p.Pricing, &p.Sort, &p.ReplacedBy)
	return p, err
}

// ListPlans returns every plan with its access and what its org default bundle grants, by sort then id.
func ListPlans(ctx context.Context) ([]PlanInfo, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT "+planInfoCols+planInfoFrom+" ORDER BY p.sort, p.plan")
	if err != nil {
		return nil, fmt.Errorf("failed to list plans: %w", err)
	}
	out := []PlanInfo{}
	for rows.Next() {
		p, err := scanPlanInfo(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("failed to scan plan: %w", err)
		}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := resolveCaps(ctx, conn, OrgDefault(out[i].Plan), &out[i].Entitlements); err != nil {
			return nil, fmt.Errorf("failed to resolve plan %d: %w", out[i].Plan, err)
		}
	}
	return out, nil
}

// GetPlan loads one plan with its access and grants; ErrNotFound when there is no such plan.
func GetPlan(ctx context.Context, plan int) (PlanInfo, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return PlanInfo{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return GetPlanIn(ctx, conn, plan, false)
}

// Querier is satisfied by *pgxpool.Conn and pgx.Tx.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// GetPlanIn is GetPlan inside q; lock takes a row lock on the plan (q must be a transaction).
func GetPlanIn(ctx context.Context, q Querier, plan int, lock bool) (PlanInfo, error) {
	sql := "SELECT " + planInfoCols + planInfoFrom + " WHERE p.plan = $1"
	if lock {
		sql += " FOR UPDATE OF p"
	}
	p, err := scanPlanInfo(q.QueryRow(ctx, sql, plan))
	if errors.Is(err, pgx.ErrNoRows) {
		return PlanInfo{}, fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
	}
	if err != nil {
		return PlanInfo{}, fmt.Errorf("failed to load plan %d: %w", plan, err)
	}
	if err := resolveCaps(ctx, q, OrgDefault(plan), &p.Entitlements); err != nil {
		return PlanInfo{}, fmt.Errorf("failed to resolve plan %d: %w", plan, err)
	}
	return p, nil
}

// ResolveIn resolves the capabilities a bundle grants (walking its parents) inside q. Only the
// capability fields are filled.
func ResolveIn(ctx context.Context, q Querier, bundleID string) (Entitlements, error) {
	var e Entitlements
	if err := resolveCaps(ctx, q, bundleID, &e); err != nil {
		return Entitlements{}, fmt.Errorf("failed to resolve %q: %w", bundleID, err)
	}
	return e, nil
}

// SetAccess changes who owns, sees and edits a plan, where it is shown and how it is priced, and
// optionally its name (superadmin: publish, make standard, make special). Subscribers keep their
// locked price until renewal.
func SetAccess(ctx context.Context, plan int, name string, a Access) (PlanInfo, error) {
	if err := normalizeAccess(&a); err != nil {
		return PlanInfo{}, err
	}
	name = strings.TrimSpace(name)
	if len(name) > 64 {
		return PlanInfo{}, fmt.Errorf("%w: plan name is longer than 64 characters", service.ErrValidation)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return PlanInfo{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	if a.OwnerOrgID != nil {
		var exists bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM organization WHERE id = $1)", *a.OwnerOrgID).Scan(&exists); err != nil {
			return PlanInfo{}, err
		}
		if !exists {
			return PlanInfo{}, fmt.Errorf("%w: organization %v", service.ErrValidation, *a.OwnerOrgID)
		}
	}
	tag, err := conn.Exec(ctx, `UPDATE plan SET owner_org_id = $2, audience = $3, editors = $4, section = $5, pricing = $6,
			sort = $7, name = COALESCE(NULLIF($8, ''), name)
		WHERE plan = $1`, plan, a.OwnerOrgID, a.Audience, a.Editors, a.Section, a.Pricing, a.Sort, name)
	if err != nil {
		return PlanInfo{}, fmt.Errorf("failed to change plan access: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return PlanInfo{}, fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
	}
	return GetPlanIn(ctx, conn, plan, false)
}

// execQueryRower is what creating a plan needs from a transaction.
type execQueryRower interface {
	execQuerier
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// nextPlanID takes the next free id from plan_id_seq (skipping ids a superadmin created by hand).
func nextPlanID(ctx context.Context, q execQueryRower) (int, error) {
	for range 1000 {
		var id int
		if err := q.QueryRow(ctx, "SELECT nextval('plan_id_seq')").Scan(&id); err != nil {
			return 0, fmt.Errorf("failed to allocate a plan id: %w", err)
		}
		var taken bool
		if err := q.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM plan WHERE plan = $1) OR EXISTS (SELECT 1 FROM entitlement WHERE id = $2)",
			id, OrgDefault(id)).Scan(&taken); err != nil {
			return 0, err
		}
		if !taken {
			return id, nil
		}
	}
	return 0, fmt.Errorf("%w: no free plan id", service.ErrConflict)
}

// ComposedPlan is a plan built from feature options: its name, access and the values of the composable
// features it sets (entitlement column → value as text). Features it doesn't set inherit from root.
type ComposedPlan struct {
	Name   string
	Access Access
	Values map[string]string
}

// CreateComposedTx inserts a new plan (id from plan_id_seq) whose def:org:N / def:usr:N bundles hold
// only the given values, inside the caller's transaction. Values must already be validated.
func CreateComposedTx(ctx context.Context, tx pgx.Tx, p ComposedPlan) (int, error) {
	if err := normalizeAccess(&p.Access); err != nil {
		return 0, err
	}
	id, err := nextPlanID(ctx, tx)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO plan (plan, name, price_cents, currency, owner_org_id, audience, editors, section, pricing, sort)
		VALUES ($1, $2, 0, 'USD', $3, $4, $5, $6, $7, $8)`,
		id, p.Name, p.Access.OwnerOrgID, p.Access.Audience, p.Access.Editors, p.Access.Section, p.Access.Pricing, p.Access.Sort); err != nil {
		return 0, fmt.Errorf("failed to create plan: %w", err)
	}
	if err := writeValues(ctx, tx, id, p.Values, true); err != nil {
		return 0, err
	}
	return id, nil
}

// UpdateComposedTx replaces a plan's name and the values of its default bundles (features not given
// go back to inheriting from root), inside the caller's transaction.
func UpdateComposedTx(ctx context.Context, tx pgx.Tx, plan int, name string, values map[string]string) error {
	if _, err := tx.Exec(ctx, "UPDATE plan SET name = $2 WHERE plan = $1", plan, name); err != nil {
		return fmt.Errorf("failed to rename plan: %w", err)
	}
	return writeValues(ctx, tx, plan, values, false)
}

// composableColumns are the entitlement columns a composed plan may set, with their SQL type.
var composableColumns = map[string]string{
	"max_short_urls": "int", "custom_keys": "boolean", "max_campaigns": "int", "max_urls_per_campaign": "int",
	"max_ttl_seconds": "int", "stats_level": "int", "stats_history_days": "int", "qr_stats": "boolean",
	"smart_routing": "boolean", "max_seats": "int", "max_landing_pages": "int", "max_routers": "int",
	"form_relay": "boolean", "custom_qr": "boolean", "max_qr_codes_per_link": "int", "custom_qr_refs": "boolean",
	"brand_protection": "boolean", "max_brand_protections": "int", "max_api_tokens": "int", "api_token_ttls": "text",
	"preview_refresh_min_days":       "int",
	"link_passwords":                 "boolean",
	"max_notification_subscriptions": "int",
	"audit_days":                     "int",
	"max_visitor_period_days":        "int",
	"max_upload_mb":                  "int",
	"storage_mb":                     "int",
	"assistant_questions_monthly":    "int",
	"city_stats":                     "boolean",
	"conversions_monthly":            "int",
	"max_monitored_hosts":            "int",
	"health_check_minutes":           "int",
}

// writeValues writes a composed plan's values into its def:org:N and def:usr:N bundles: every
// composable column is set from values or cleared (NULL = inherit from root).
func writeValues(ctx context.Context, tx pgx.Tx, plan int, values map[string]string, create bool) error {
	for k := range values {
		if _, ok := composableColumns[k]; !ok {
			return fmt.Errorf("%w: %q is not a composable feature", service.ErrValidation, k)
		}
	}
	for _, id := range []string{OrgDefault(plan), PersonalDefault(plan)} {
		if create {
			if _, err := tx.Exec(ctx, "INSERT INTO entitlement (id, parent_id) VALUES ($1, 'root') ON CONFLICT (id) DO NOTHING", id); err != nil {
				return fmt.Errorf("failed to create bundle %q: %w", id, err)
			}
		}
		sets := make([]string, 0, len(composableColumns))
		args := []any{id}
		for col, typ := range composableColumns {
			v, ok := values[col]
			if !ok {
				sets = append(sets, col+" = NULL")
				continue
			}
			args = append(args, v)
			sets = append(sets, fmt.Sprintf("%s = $%d::%s", col, len(args), typ))
		}
		if _, err := tx.Exec(ctx, "UPDATE entitlement SET "+strings.Join(sets, ", ")+" WHERE id = $1", args...); err != nil {
			return fmt.Errorf("failed to write bundle %q: %w", id, err)
		}
	}
	return nil
}
