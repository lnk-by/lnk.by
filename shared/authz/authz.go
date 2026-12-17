// Package authz turns an authenticated Principal plus a requested active organization
// into a per-request authorization Context, and derives the scope value the service
// layer binds into its optional-filter clauses (AND ($N IS NULL OR <col> = $N)).
//
// A nil scope means "no filter" and is produced ONLY for a superadmin. The caller
// (middleware) must ensure a non-superadmin never reaches an org-scoped handler
// without a verified active-org membership — otherwise a nil OrgScope would wrongly
// bypass the filter. See the server's active-org middleware.
package authz

import (
	"context"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/platformrole"
	"github.com/lnk.by/shared/utils"
)

// Context is the resolved authorization state for one request.
type Context struct {
	Principal *auth.Principal
	OrgID     *uuid.UUID // active org (from X-Org-Id), membership verified; nil if none selected
	OrgRole   string     // caller's role in the active org; "" if none

	// Account moderation. CustomerStatus/StatusNote are the caller's own account state; OrgStatus is
	// the selected org's. Empty = unknown/no row (treated as active). The middleware rejects a
	// non-active account, and requireActiveOrg rejects a non-active org.
	CustomerStatus utils.Status
	StatusNote     string
	OrgStatus      utils.Status
}

// AccountBlocked reports whether the caller's own account is not active (blocked/cancelled/deleted).
func (a *Context) AccountBlocked() bool {
	return a.CustomerStatus != "" && a.CustomerStatus != utils.StatusActive
}

// OrgBlocked reports whether the selected org is not active (a superadmin is never org-blocked).
func (a *Context) OrgBlocked() bool {
	return !a.IsSuperadmin() && a.OrgStatus != "" && a.OrgStatus != utils.StatusActive
}

// IsSuperadmin reports the platform-level superadmin bypass.
func (a *Context) IsSuperadmin() bool {
	return a.Principal.HasRole(platformrole.RoleSuperadmin)
}

// IsOrgAdmin reports whether the caller may perform admin-only org operations.
func (a *Context) IsOrgAdmin() bool {
	return a.IsSuperadmin() || a.OrgRole == membership.RoleAdmin
}

// HasActiveOrg reports whether the caller has a verified membership in the active org.
func (a *Context) HasActiveOrg() bool {
	return a.OrgID != nil && a.OrgRole != ""
}

// OrgScope is the scope bound for org-owned resources (organization_id) and for
// organization subqueries keyed by the active org. nil = superadmin bypass.
func (a *Context) OrgScope() *uuid.UUID {
	if a.IsSuperadmin() {
		return nil
	}
	return a.OrgID
}

// OwnerOrg is the organization to stamp onto a newly created resource. It returns
// the active org only when the caller may legitimately own resources there (a
// verified member, or a superadmin); otherwise nil (e.g. an anonymous quick-shorten
// produces an ownerless link). Unlike OrgScope it is never nil-for-superadmin — a
// superadmin stamps the org it selected via X-Org-Id.
func (a *Context) OwnerOrg() *uuid.UUID {
	if a.IsSuperadmin() || a.HasActiveOrg() {
		return a.OrgID
	}
	return nil
}

// SelfScope is the scope bound for self-owned rows (customer.id) and membership
// subqueries keyed by the caller. nil = superadmin bypass.
func (a *Context) SelfScope() *uuid.UUID {
	if a.IsSuperadmin() {
		return nil
	}
	return a.Principal.UserID()
}

// AdminOrOwnerScope is the owner (customer.id) filter for member-destructive org operations
// (e.g. deleting a campaign or short URL): nil for an org admin or superadmin — who may act on
// any item in the org — otherwise the caller's own id, so a regular member can only act on
// items they created. Pair it with OrgScope() (organization_id) for org-owned resources.
func (a *Context) AdminOrOwnerScope() *uuid.UUID {
	if a.IsOrgAdmin() {
		return nil
	}
	return a.Principal.UserID()
}

// Resolve enriches the principal with its platform roles and, when an active org is
// requested, loads the caller's membership role in it. Anonymous principals get an
// empty context (no roles, no membership).
func Resolve(ctx context.Context, p *auth.Principal, orgID *uuid.UUID) (*Context, error) {
	ac := &Context{Principal: p, OrgID: orgID}
	if p.IsAnonymous() {
		return ac, nil
	}

	roles, err := platformrole.Roles(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	p.Roles = mergeRoles(p.Roles, roles)

	// Account moderation: load the caller's own status (a non-active account is rejected by the
	// middleware). An empty status (no row yet) is treated as active.
	if status, note, err := customer.StatusOf(ctx, p.ID); err == nil {
		ac.CustomerStatus = status
		ac.StatusNote = note
	}

	if orgID != nil {
		role, ok, err := membership.Role(ctx, p.ID, *orgID)
		if err != nil {
			return nil, err
		}
		if ok {
			ac.OrgRole = role
		}
		if status, _, err := organization.StatusOf(ctx, *orgID); err == nil {
			ac.OrgStatus = status
		}
	}
	return ac, nil
}

func mergeRoles(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, r := range append(append([]string{}, a...), b...) {
		if _, ok := seen[r]; ok {
			continue
		}
		seen[r] = struct{}{}
		out = append(out, r)
	}
	return out
}
