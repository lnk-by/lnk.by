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
