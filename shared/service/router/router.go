// Package router implements the Router: a page-less decision graph that resolves to one of N
// short-URL targets. P2 ships mode=pick (a page renders the branches as buttons); conditions
// (condition_cel/condition_ui, mode=auto) arrive with P3. A router owns an ordered child
// collection of branches (router_branch), saved/loaded as one aggregate.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/routing"
	"github.com/lnk.by/shared/utils"
)

// Branch is one candidate exit: a short-URL target, optionally gated by a condition (P3).
type Branch struct {
	Position     int             `json:"position"`
	Label        string          `json:"label"`
	TargetKey    *string         `json:"targetKey"`
	ConditionCEL *string         `json:"conditionCel,omitempty"`
	ConditionUI  json.RawMessage `json:"conditionUi,omitempty"`
}

// Router is the decision graph: ordered branches + a default, chosen by condition (auto) or by the
// end user (pick). Branches live in router_branch and are saved/loaded with the router.
type Router struct {
	ID               uuid.UUID    `json:"id"`
	Name             string       `json:"name"`
	Mode             string       `json:"mode"` // auto | pick
	OrganizationID   *uuid.UUID   `json:"organizationId"`
	CustomerID       *uuid.UUID   `json:"customerId"`
	Status           utils.Status `json:"status"`
	DefaultTargetKey *string      `json:"defaultTargetKey"`
	Branches         []Branch     `json:"branches"`
	service.Timestamps
}

func (r *Router) SetOwner(orgID, customerID *uuid.UUID) { r.OrganizationID, r.CustomerID = orgID, customerID }
func (r *Router) Owner() (orgID, customerID *uuid.UUID) { return r.OrganizationID, r.CustomerID }

func (r *Router) validate() error {
	if r.Name == "" {
		return fmt.Errorf("%w: router name is required", service.ErrValidation)
	}
	if r.Mode == "" {
		r.Mode = "pick"
	}
	if r.Mode != "auto" && r.Mode != "pick" {
		return fmt.Errorf("%w: router mode must be 'auto' or 'pick'", service.ErrValidation)
	}
	// Reject a bad condition up front so it's a clean 400, not a branch that silently never matches.
	for i, b := range r.Branches {
		if b.ConditionCEL != nil && strings.TrimSpace(*b.ConditionCEL) != "" {
			if err := routing.Validate(*b.ConditionCEL); err != nil {
				return fmt.Errorf("%w: branch %d condition: %w", service.ErrValidation, i+1, err)
			}
		}
	}
	return nil
}

// needsSmartRouting reports whether a router uses the gated capability: transparent (auto) mode or
// any conditional branch. A plain pick hub with no conditions is free.
func needsSmartRouting(r *Router) bool {
	if r.Mode == "auto" {
		return true
	}
	for _, b := range r.Branches {
		if b.ConditionCEL != nil && strings.TrimSpace(*b.ConditionCEL) != "" {
			return true
		}
	}
	return false
}

// enforceSmartRouting rejects conditional/transparent routing when the owning org's plan doesn't
// include it. Ownerless (nil org) routers are not plan-gated.
func enforceSmartRouting(ctx context.Context, r *Router, orgID *uuid.UUID) error {
	if orgID == nil || !needsSmartRouting(r) {
		return nil
	}
	ent, err := entitlement.ForOrg(ctx, *orgID)
	if err != nil {
		return err
	}
	if !ent.SmartRouting {
		return fmt.Errorf("%w: conditional/transparent routing is not available on plan %d", service.ErrForbidden, ent.Plan)
	}
	return nil
}

// enforceRouterQuota rejects creating a router beyond the owning org's plan limit. Ownerless
// routers are not plan-gated.
func enforceRouterQuota(ctx context.Context, orgID *uuid.UUID) error {
	if orgID == nil {
		return nil
	}
	ent, err := entitlement.ForOrg(ctx, *orgID)
	if err != nil {
		return err
	}
	if entitlement.Unlimited(ent.MaxRouters) {
		return nil
	}
	n, err := CountForOrg(ctx, *orgID)
	if err != nil {
		return err
	}
	if n >= ent.MaxRouters {
		return fmt.Errorf("%w: router quota of %d reached for plan %d", service.ErrForbidden, ent.MaxRouters, ent.Plan)
	}
	return nil
}

const selectCols = "id, name, mode, organization_id, customer_id, status, default_target_key, created_at, updated_at"

func scanRouter(row pgx.Row, r *Router) error {
	return row.Scan(&r.ID, &r.Name, &r.Mode, &r.OrganizationID, &r.CustomerID, &r.Status, &r.DefaultTargetKey, &r.CreatedAt, &r.UpdatedAt)
}

// CreateRouter inserts a router and its branches atomically, stamping the owning org + creator.
func CreateRouter(ctx context.Context, r *Router, orgID, userID *uuid.UUID) (*Router, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if err := enforceSmartRouting(ctx, r, orgID); err != nil {
		return nil, err
	}
	if err := enforceRouterQuota(ctx, orgID); err != nil {
		return nil, err
	}
	r.ID = service.UUID()
	r.SetOwner(orgID, userID)
	if r.Status == "" {
		r.Status = utils.StatusActive
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		"INSERT INTO router (id, name, mode, organization_id, customer_id, status, default_target_key) VALUES ($1, $2, $3, $4, $5, $6, $7)",
		r.ID, r.Name, r.Mode, r.OrganizationID, r.CustomerID, r.Status, r.DefaultTargetKey); err != nil {
		return nil, fmt.Errorf("failed to insert router: %w", err)
	}
	if err := validateTargets(ctx, tx, r, r.OrganizationID); err != nil {
		return nil, err
	}
	if err := insertBranches(ctx, tx, r.ID, r.Branches); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit router: %w", err)
	}
	return GetRouter(ctx, r.ID.String(), orgID)
}

// validateTargets checks that every branch target and the default target is an active link of the router's
// own organization. A router may only send visitors to its organization's links: a routed visit counts as a
// click of the picked link (its statistics and click limits), so a link of another organization, or a guest
// link with none, must not be a target.
func validateTargets(ctx context.Context, tx pgx.Tx, r *Router, orgID *uuid.UUID) error {
	var keys []string
	seen := map[string]bool{}
	add := func(k *string) {
		if k != nil && *k != "" && !seen[*k] {
			seen[*k] = true
			keys = append(keys, *k)
		}
	}
	add(r.DefaultTargetKey)
	for _, b := range r.Branches {
		add(b.TargetKey)
	}
	if len(keys) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT key FROM shorturl WHERE key = ANY($1) AND status = 'active'
		AND organization_id IS NOT DISTINCT FROM $2`, keys, orgID)
	if err != nil {
		return fmt.Errorf("failed to check router targets: %w", err)
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return fmt.Errorf("failed to check router targets: %w", err)
		}
		found[k] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to check router targets: %w", err)
	}
	var bad []string
	for _, k := range keys {
		if !found[k] {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%w: a router can only send visitors to active links of its own organization; not one: %s",
			service.ErrValidation, strings.Join(bad, ", "))
	}
	return nil
}

// insertBranches writes the branch rows in slice order (position = index), so the caller's order
// is the resolution/display order.
func insertBranches(ctx context.Context, tx pgx.Tx, routerID uuid.UUID, branches []Branch) error {
	for i, b := range branches {
		var ui any
		if len(b.ConditionUI) > 0 {
			ui = []byte(b.ConditionUI)
		}
		if _, err := tx.Exec(ctx,
			"INSERT INTO router_branch (id, router_id, position, label, target_key, condition_cel, condition_ui) VALUES ($1, $2, $3, $4, $5, $6, $7)",
			service.UUID(), routerID, i, b.Label, b.TargetKey, b.ConditionCEL, ui); err != nil {
			return fmt.Errorf("failed to insert router branch: %w", err)
		}
	}
	return nil
}

func loadBranches(ctx context.Context, conn *pgxpool.Conn, routerID uuid.UUID) ([]Branch, error) {
	rows, err := conn.Query(ctx,
		"SELECT position, label, target_key, condition_cel, condition_ui FROM router_branch WHERE router_id = $1 ORDER BY position", routerID)
	if err != nil {
		return nil, fmt.Errorf("failed to read router branches: %w", err)
	}
	defer rows.Close()

	branches := []Branch{}
	for rows.Next() {
		var b Branch
		var ui []byte
		if err := rows.Scan(&b.Position, &b.Label, &b.TargetKey, &b.ConditionCEL, &ui); err != nil {
			return nil, fmt.Errorf("failed to scan router branch: %w", err)
		}
		if len(ui) > 0 {
			b.ConditionUI = json.RawMessage(ui)
		}
		branches = append(branches, b)
	}
	return branches, rows.Err()
}

// GetRouter returns a router with its branches, scoped to the org (nil scope = superadmin).
func GetRouter(ctx context.Context, id string, orgScope *uuid.UUID) (*Router, error) {
	rid, err := uuid.FromString(id)
	if err != nil {
		return nil, fmt.Errorf("%w: router %s", service.ErrNotFound, id)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var r Router
	switch err := scanRouter(conn.QueryRow(ctx,
		"SELECT "+selectCols+" FROM router WHERE id = $1 AND status != 'deleted' AND ($2::uuid IS NULL OR organization_id = $2)",
		rid, orgScope), &r); {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("%w: router %s", service.ErrNotFound, id)
	case err != nil:
		return nil, fmt.Errorf("failed to read router: %w", err)
	}

	r.Branches, err = loadBranches(ctx, conn, r.ID)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ListRouters returns the org's active routers (without branches — the editor Gets one for detail).
func ListRouters(ctx context.Context, orgScope *uuid.UUID) ([]*Router, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx,
		"SELECT "+selectCols+" FROM router WHERE status = 'active' AND ($1::uuid IS NULL OR organization_id = $1) ORDER BY created_at DESC", orgScope)
	if err != nil {
		return nil, fmt.Errorf("failed to list routers: %w", err)
	}
	defer rows.Close()

	routers := []*Router{}
	for rows.Next() {
		var r Router
		if err := scanRouter(rows, &r); err != nil {
			return nil, fmt.Errorf("failed to scan router: %w", err)
		}
		routers = append(routers, &r)
	}
	return routers, rows.Err()
}

// UpdateRouter updates the header and replaces the branch set atomically (org-scoped).
func UpdateRouter(ctx context.Context, id string, r *Router, orgScope *uuid.UUID) (*Router, error) {
	rid, err := uuid.FromString(id)
	if err != nil {
		return nil, fmt.Errorf("%w: router %s", service.ErrNotFound, id)
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	if err := enforceSmartRouting(ctx, r, orgScope); err != nil {
		return nil, err
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx,
		"UPDATE router SET name = $2, mode = $3, default_target_key = $4, updated_at = now() WHERE id = $1 AND ($5::uuid IS NULL OR organization_id = $5)",
		rid, r.Name, r.Mode, r.DefaultTargetKey, orgScope)
	if err != nil {
		return nil, fmt.Errorf("failed to update router: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, fmt.Errorf("%w: router %s", service.ErrNotFound, id)
	}
	var routerOrg *uuid.UUID // the router's own organization (orgScope is nil for a superadmin)
	if err := tx.QueryRow(ctx, "SELECT organization_id FROM router WHERE id = $1", rid).Scan(&routerOrg); err != nil {
		return nil, fmt.Errorf("failed to read router: %w", err)
	}
	if err := validateTargets(ctx, tx, r, routerOrg); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM router_branch WHERE router_id = $1", rid); err != nil {
		return nil, fmt.Errorf("failed to clear router branches: %w", err)
	}
	if err := insertBranches(ctx, tx, rid, r.Branches); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit router: %w", err)
	}
	return GetRouter(ctx, id, orgScope)
}

// DeleteRouter removes a router (branches cascade), org-scoped.
func DeleteRouter(ctx context.Context, id string, orgScope *uuid.UUID) error {
	rid, err := uuid.FromString(id)
	if err != nil {
		return fmt.Errorf("%w: router %s", service.ErrNotFound, id)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, "DELETE FROM router WHERE id = $1 AND ($2::uuid IS NULL OR organization_id = $2)", rid, orgScope)
	if err != nil {
		return fmt.Errorf("failed to delete router: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: router %s", service.ErrNotFound, id)
	}
	return nil
}

// CountForOrg returns how many active routers an organization has — for the plan quota.
func CountForOrg(ctx context.Context, orgID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM router WHERE organization_id = $1 AND status != 'deleted'", orgID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count routers for organization %v: %w", orgID, err)
	}
	return n, nil
}
