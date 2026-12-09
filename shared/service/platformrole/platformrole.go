// Package platformrole models platform-scoped roles — roles that are not tied to any
// organization (a superadmin has power over orgs that do not exist yet, so it cannot
// be a membership). superadmin is the only platform role today; support/billing may
// follow.
package platformrole

import (
	"context"
	"fmt"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

const RoleSuperadmin = "superadmin"

// InsertSQL grants a platform role. Used by the register (genesis bootstrap) and the
// superadmin-grant flows. ON CONFLICT DO NOTHING makes re-granting idempotent.
const InsertSQL = "INSERT INTO platform_role (customer_id, role) VALUES ($1, $2) ON CONFLICT DO NOTHING"

const listSQL = "SELECT role FROM platform_role WHERE customer_id = $1"

// Roles returns the platform roles held by the customer (empty if none).
func Roles(ctx context.Context, customerID uuid.UUID) ([]string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, listSQL, customerID)
	if err != nil {
		return nil, fmt.Errorf("failed to query platform roles: %w", err)
	}
	defer rows.Close()

	roles := make([]string, 0)
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			return roles, fmt.Errorf("failed to scan platform role: %w", err)
		}
		roles = append(roles, role)
	}
	return roles, rows.Err()
}

const (
	revokeSQL           = "DELETE FROM platform_role WHERE customer_id = $1 AND role = $2"
	countSuperadminsSQL = "SELECT count(*) FROM platform_role WHERE role = $1"
)

// Grant gives customerID the superadmin platform role (idempotent). Only an existing
// superadmin should reach this (enforced by the transport) — that is how superadmins
// beyond the genesis bootstrap are added.
func Grant(ctx context.Context, customerID uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, InsertSQL, customerID, RoleSuperadmin); err != nil {
		return fmt.Errorf("failed to grant superadmin: %w", err)
	}
	return nil
}

// Revoke removes customerID's superadmin role. Guard the last-superadmin case with
// EnsureNotLastSuperadmin first.
func Revoke(ctx context.Context, customerID uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, revokeSQL, customerID, RoleSuperadmin)
	if err != nil {
		return fmt.Errorf("failed to revoke superadmin: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: superadmin role not found", service.ErrNotFound)
	}
	return nil
}

// EnsureNotLastSuperadmin returns ErrConflict if revoking customerID would leave the
// platform with no superadmin.
func EnsureNotLastSuperadmin(ctx context.Context, customerID uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var n int
	if err := conn.QueryRow(ctx, countSuperadminsSQL, RoleSuperadmin).Scan(&n); err != nil {
		return fmt.Errorf("failed to count superadmins: %w", err)
	}
	if n <= 1 {
		return fmt.Errorf("%w: cannot revoke the last superadmin", service.ErrConflict)
	}
	return nil
}
