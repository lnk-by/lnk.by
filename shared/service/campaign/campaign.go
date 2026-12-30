package campaign

import (
	"context"
	"fmt"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/utils"
)

type Campaign struct {
	ID             uuid.UUID    `json:"id"`
	Name           string       `json:"name"`
	ValidFrom      time.Time    `json:"validFrom"`
	ValidUntil     time.Time    `json:"validUntil"`
	OrganizationID *uuid.UUID   `json:"organizationId"`
	CustomerID     *uuid.UUID   `json:"customerId"`
	Status         utils.Status `json:"status"`
	service.Timestamps
}

func (c *Campaign) FieldsPtrs() []any {
	return []any{&c.ID, &c.Name, &c.ValidFrom, &c.ValidUntil, &c.OrganizationID, &c.CustomerID, &c.Status, &c.CreatedAt, &c.UpdatedAt}
}

// ReturningPtrs adds the validity window to the timestamps: the database fills it in too
// (valid_from defaults to now(), valid_until to the far future), so a create reads it back.
func (c *Campaign) ReturningPtrs() []any {
	return append([]any{&c.ValidFrom, &c.ValidUntil}, c.Timestamps.ReturningPtrs()...)
}

func (c *Campaign) FieldsVals() []any {
	return []any{c.ID, c.Name, c.OrganizationID, c.CustomerID, c.Status}
}

func (c *Campaign) ParseID(idString string) (uuid.UUID, error) {
	return uuid.FromString(idString)
}

func (c *Campaign) WithID(id uuid.UUID) {
	c.ID = id
}

func (c *Campaign) Validate() error {
	switch {
	case c.Name == "":
		return service.ErrNameRequired
	case c.ID != uuid.Nil:
		return service.ErrIDManagedByServer
	default:
		return nil
	}
}

func (c *Campaign) Generate() {
	c.ID = service.UUID()

	if c.Status == "" {
		c.Status = utils.StatusActive
	}
}

const returning = " RETURNING valid_from, valid_until, created_at, updated_at" // see ReturningPtrs

// The ($N::uuid IS NULL OR organization_id = $N) clause is the authorization scope:
// callers bind the active org (a nil scope, for superadmin, disables the filter).
var (
	CreateSQL   service.CreateSQL[*Campaign]   = "INSERT INTO campaign (id, name, organization_id, customer_id, status) VALUES ($1, $2, $3, $4, $5)" + returning
	RetrieveSQL service.RetrieveSQL[*Campaign] = "SELECT id, name, valid_from, valid_until, organization_id, customer_id, status, created_at, updated_at FROM campaign WHERE id = $1 AND status='active' AND now() BETWEEN valid_from AND valid_until AND ($2::uuid IS NULL OR organization_id = $2)"
	UpdateSQL   service.UpdateSQL[*Campaign]   = "UPDATE campaign SET name = $2, organization_id = $3, customer_id = $4, status = $5 WHERE id = $1 AND ($6::uuid IS NULL OR organization_id = $6)" + returning
	// $2 = org scope (organization_id); $3 = owner scope (customer_id) — nil for an org admin,
	// so only the creator or an admin can delete.
	DeleteSQL   service.DeleteSQL[*Campaign]   = "DELETE FROM campaign WHERE id = $1 AND ($2::uuid IS NULL OR organization_id = $2) AND ($3::uuid IS NULL OR customer_id = $3)"
	ListSQL     service.ListSQL[*Campaign]     = "SELECT id, name, valid_from, valid_until, organization_id, customer_id, status, created_at, updated_at FROM campaign WHERE status='active' AND ($1::uuid IS NULL OR organization_id = $1) OFFSET $2 LIMIT $3"
)

// SetOwner stamps the server-side owner (active org + creating user) on create,
// overriding any client-supplied values. customer_id is created_by metadata only.
func (c *Campaign) SetOwner(orgID, customerID *uuid.UUID) {
	c.OrganizationID = orgID
	c.CustomerID = customerID
}

func (c *Campaign) Owner() (orgID, customerID *uuid.UUID) {
	return c.OrganizationID, c.CustomerID
}

// CountForOrg returns the number of active campaigns owned by an organization — used to
// enforce the plan's campaign quota.
func CountForOrg(ctx context.Context, orgID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM campaign WHERE organization_id = $1 AND status = 'active'", orgID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count campaigns for organization %v: %w", orgID, err)
	}
	return n, nil
}
