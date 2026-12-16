// Package membership models the many-to-many access relationship between a customer
// (user) and an organization, carrying the user's org-scoped role. It is the source
// of truth for "which orgs can this user act in, and as what".
package membership

import (
	"context"
	"errors"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Org-scoped roles. 'admin' additionally manages people and org settings; 'member'
// has full CRUD on the org's resources (shared workspace). 'viewer' is deliberately
// not modelled yet (read-only is not wired — a one-line CHECK migration later).
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// InsertSQL adds a membership. Used inside the create-org and accept-invite flows.
const InsertSQL = "INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $2, $3)"

const roleSQL = "SELECT role FROM membership WHERE customer_id = $1 AND organization_id = $2"

// Role returns the caller's role in the given org and whether a membership exists.
// A missing membership is not an error (ok == false).
func Role(ctx context.Context, customerID, orgID uuid.UUID) (role string, ok bool, err error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	switch err := conn.QueryRow(ctx, roleSQL, customerID, orgID).Scan(&role); {
	case err == nil:
		return role, true, nil
	case errors.Is(err, pgx.ErrNoRows):
		return "", false, nil
	default:
		return "", false, fmt.Errorf("failed to look up membership role: %w", err)
	}
}

// Member is a row of an organization's roster.
type Member struct {
	CustomerID uuid.UUID `json:"customerId"`
	Email      string    `json:"email"`
	Name       string    `json:"name"`
	Role       string    `json:"role"`
}

const listByOrgSQL = `SELECT m.customer_id, c.email, c.name, m.role
	FROM membership m JOIN customer c ON c.id = m.customer_id
	WHERE m.organization_id = $1 ORDER BY c.email`

// ListByOrg returns the organization's members.
func ListByOrg(ctx context.Context, orgID uuid.UUID) ([]Member, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, listByOrgSQL, orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to list members: %w", err)
	}
	defer rows.Close()

	members := make([]Member, 0)
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.CustomerID, &m.Email, &m.Name, &m.Role); err != nil {
			return members, fmt.Errorf("failed to scan member: %w", err)
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

const (
	updateRoleSQL  = "UPDATE membership SET role = $3 WHERE customer_id = $1 AND organization_id = $2"
	removeSQL      = "DELETE FROM membership WHERE customer_id = $1 AND organization_id = $2"
	countAdminsSQL = "SELECT count(*) FROM membership WHERE organization_id = $1 AND role = 'admin'"
)

// UpdateRole changes a member's role. Guard the last-admin case with
// EnsureNotLastAdmin before demoting.
func UpdateRole(ctx context.Context, customerID, orgID uuid.UUID, role string) error {
	switch role {
	case RoleAdmin, RoleMember:
	default:
		return fmt.Errorf("%w: role must be %q or %q", service.ErrValidation, RoleAdmin, RoleMember)
	}
	return exec(ctx, "update member role", updateRoleSQL, customerID, orgID, role)
}

// Remove deletes a membership. Guard the last-admin case with EnsureNotLastAdmin.
func Remove(ctx context.Context, customerID, orgID uuid.UUID) error {
	return exec(ctx, "remove member", removeSQL, customerID, orgID)
}

// CountAdmins returns how many admins the organization has.
func CountAdmins(ctx context.Context, orgID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var n int
	if err := conn.QueryRow(ctx, countAdminsSQL, orgID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count admins: %w", err)
	}
	return n, nil
}

// CountForOrg returns how many members (any role) the organization has — its seat count.
func CountForOrg(ctx context.Context, orgID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM membership WHERE organization_id = $1", orgID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count members: %w", err)
	}
	return n, nil
}

// CountAdminFor returns how many organizations a customer is an admin of — a proxy for "orgs this
// user created/owns", used to enforce the per-user organization-creation limit.
func CountAdminFor(ctx context.Context, customerID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM membership WHERE customer_id = $1 AND role = 'admin'", customerID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count admin memberships: %w", err)
	}
	return n, nil
}

// EnsureNotLastAdmin returns ErrConflict if removing or demoting customerID would leave
// orgID with no admin. A no-op for non-members and non-admins.
func EnsureNotLastAdmin(ctx context.Context, customerID, orgID uuid.UUID) error {
	role, ok, err := Role(ctx, customerID, orgID)
	if err != nil {
		return err
	}
	if !ok || role != RoleAdmin {
		return nil
	}
	n, err := CountAdmins(ctx, orgID)
	if err != nil {
		return err
	}
	if n <= 1 {
		return fmt.Errorf("%w: cannot remove or demote the last admin of the organization", service.ErrConflict)
	}
	return nil
}

func exec(ctx context.Context, action, sql string, args ...any) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("failed to %s: %w", action, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: membership not found", service.ErrNotFound)
	}
	return nil
}
