// Package invitation is the first sealed-context flow: an org admin mints an invite
// token; the invitee accepts it to join the org with the sealed role. The org and role
// are read ONLY from the sealed payload — never from the request — so acceptance cannot
// be forged into a self-grant.
package invitation

import (
	"context"
	"fmt"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/sealedcontext"
	"github.com/lnk.by/shared/service/settings"
)

// DefaultTTL is the fallback invitation lifetime; the effective org-invite TTL is configurable
// via settings.KeyInviteTTLOrg (whose catalog default is the same 7 days).
const DefaultTTL = 7 * 24 * time.Hour

// Create mints an org invitation bound to email and returns its opaque token. The
// transport must ensure only an admin of orgID reaches this.
func Create(ctx context.Context, orgID, createdBy uuid.UUID, email, role string) (string, error) {
	switch role {
	case membership.RoleAdmin, membership.RoleMember:
	default:
		return "", fmt.Errorf("%w: role must be %q or %q", service.ErrValidation, membership.RoleAdmin, membership.RoleMember)
	}
	if email == "" {
		return "", fmt.Errorf("%w: email is required", service.ErrValidation)
	}
	payload := map[string]any{"organization_id": orgID.String(), "role": role}
	ttl := settings.Duration(ctx, settings.KeyInviteTTLOrg)
	return sealedcontext.Mint(ctx, sealedcontext.KindOrgInvite, payload, &email, &orgID, &createdBy, ttl, 1)
}

// Display is the display-safe view of an invitation — what the invitee is accepting.
// Visibility is intentional (transparency); the seal prevents *changing* it.
type Display struct {
	OrganizationID   uuid.UUID `json:"organizationId"`
	OrganizationName string    `json:"organizationName"`
	Role             string    `json:"role"`
	Email            string    `json:"email"`
	Expired          bool      `json:"expired"`
}

// Describe returns display info for an invitation token (does not consume it).
func Describe(ctx context.Context, token string) (*Display, error) {
	sc, err := sealedcontext.Get(ctx, token)
	if err != nil {
		return nil, err
	}
	if sc.Kind != sealedcontext.KindOrgInvite {
		return nil, sealedcontext.ErrNotFound
	}
	orgID, role, err := invitePayload(sc)
	if err != nil {
		return nil, err
	}

	d := &Display{OrganizationID: orgID, Role: role, Expired: sc.Expired()}
	if sc.Email != nil {
		d.Email = *sc.Email
	}
	// Best-effort org name (nil scope = unscoped lookup; the invitee is not a member yet).
	if org, err := service.Retrieve(ctx, organization.RetrieveSQL, orgID.String(), nil,
		func(o *organization.Organization) (*organization.Organization, error) { return o, nil }); err == nil {
		d.OrganizationName = org.Name
	}
	return d, nil
}

// Accept consumes the token and joins acceptor to the sealed org with the sealed role,
// atomically (consume + membership in one transaction). acceptorEmail must match an
// email-bound invitation. Returns the organization joined.
func Accept(ctx context.Context, token string, acceptor uuid.UUID, acceptorEmail string) (uuid.UUID, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return uuid.Nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	sc, err := sealedcontext.ConsumeTx(ctx, tx, token, acceptorEmail)
	if err != nil {
		return uuid.Nil, err
	}
	if sc.Kind != sealedcontext.KindOrgInvite {
		return uuid.Nil, sealedcontext.ErrNotFound
	}
	orgID, role, err := invitePayload(sc)
	if err != nil {
		return uuid.Nil, err
	}

	// Idempotent: accepting when already a member keeps the existing role.
	if _, err := tx.Exec(ctx, membership.InsertSQL+" ON CONFLICT (customer_id, organization_id) DO NOTHING", acceptor, orgID, role); err != nil {
		return uuid.Nil, fmt.Errorf("failed to create membership: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, fmt.Errorf("failed to commit invitation acceptance: %w", err)
	}
	return orgID, nil
}

// invitePayload extracts the org and role from the sealed payload ONLY (invariant:
// never trust the request for these).
func invitePayload(sc *sealedcontext.SealedContext) (uuid.UUID, string, error) {
	orgStr, _ := sc.Payload["organization_id"].(string)
	role, _ := sc.Payload["role"].(string)
	orgID, err := uuid.FromString(orgStr)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("%w: invalid invitation payload", service.ErrValidation)
	}
	return orgID, role, nil
}
