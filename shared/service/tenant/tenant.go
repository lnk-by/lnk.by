// Package tenant holds the multi-entity onboarding transactions: registering a
// customer (optionally bootstrapping a superadmin) and creating an organization
// together with the creator's admin membership. Both run in a single DB transaction
// so a half-provisioned tenant can never be observed.
package tenant

import (
	"context"
	"fmt"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/platformrole"
)

// RegisterCustomer creates a customer with a server-generated id and, when superadmin
// is true (genesis bootstrap via SUPERADMIN_EMAILS), grants it the platform superadmin
// role — atomically. The new user has no organization yet; it creates one or accepts
// an invite afterwards.
func RegisterCustomer(ctx context.Context, email, name string, superadmin bool) (*customer.Customer, error) {
	return RegisterCustomerWithID(ctx, uuid.Nil, email, name, superadmin)
}

// RegisterCustomerWithID is RegisterCustomer with a caller-provided id — used by the
// Cognito post-confirmation trigger, where the customer id must equal the Cognito
// "sub" (the Principal id). A Nil id means "generate one".
func RegisterCustomerWithID(ctx context.Context, id uuid.UUID, email, name string, superadmin bool) (*customer.Customer, error) {
	if name == "" {
		name = email
	}
	c := &customer.Customer{Email: email, Name: name}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	c.Generate()
	if id != uuid.Nil {
		c.ID = id
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	// Idempotent insert: the Cognito post-confirmation trigger can fire more than once for the
	// same sub (retries), so a duplicate must be a no-op, not a PK error that strands the user.
	tag, err := tx.Exec(ctx, "INSERT INTO customer (id, email, name, status) VALUES ($1, $2, $3, $4) ON CONFLICT (id) DO NOTHING", c.FieldsVals()...)
	if err != nil {
		return nil, fmt.Errorf("failed to insert customer: %w", err)
	}
	if tag.RowsAffected() > 0 {
		// Brand-new user: give them an (empty) personal override bundle on the free tier so a
		// superadmin can grant an org-less user extra capabilities later without a schema dance.
		if _, err := entitlement.ProvisionCustomerTx(ctx, tx, c.ID, 0); err != nil {
			return nil, fmt.Errorf("failed to provision customer entitlements: %w", err)
		}
	}
	if superadmin {
		if _, err := tx.Exec(ctx, platformrole.InsertSQL, c.ID, platformrole.RoleSuperadmin); err != nil {
			return nil, fmt.Errorf("failed to grant superadmin: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit registration: %w", err)
	}
	return c, nil
}

// CreateOrganizationWithOwner creates an organization and makes ownerID its admin —
// atomically. This is the "0 memberships → create mine" path.
func CreateOrganizationWithOwner(ctx context.Context, name string, ownerID uuid.UUID) (*organization.Organization, error) {
	o := &organization.Organization{Name: name}
	if err := o.Validate(); err != nil {
		return nil, err
	}
	o.Generate()

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	if _, err := tx.Exec(ctx, string(organization.CreateSQL), o.FieldsVals()...); err != nil {
		return nil, fmt.Errorf("failed to insert organization: %w", err)
	}
	// Give the new org an (empty) override bundle parented at the free tier default, so it can
	// be granted capabilities above its plan later (superadmin comps) without re-provisioning.
	if _, err := entitlement.ProvisionOrgTx(ctx, tx, o.ID, 0); err != nil {
		return nil, fmt.Errorf("failed to provision organization entitlements: %w", err)
	}
	if _, err := tx.Exec(ctx, membership.InsertSQL, ownerID, o.ID, membership.RoleAdmin); err != nil {
		return nil, fmt.Errorf("failed to insert owner membership: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit organization: %w", err)
	}
	return o, nil
}
