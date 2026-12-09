// Package auth is the authentication seam: an Authenticator validates an HTTP
// request and produces a Principal, so the service layer never parses headers
// or trusts unverified tokens itself.
package auth

import "github.com/gofrs/uuid"

// Principal is the authenticated caller. ID is the user id used for
// multi-tenant scoping (the JWT "sub"); it is uuid.Nil for an anonymous caller.
// Roles is carried for the future authorization pass (nothing enforces it yet).
type Principal struct {
	ID    uuid.UUID
	Email string
	Roles []string
}

// Anonymous is the principal for an unauthenticated caller.
var Anonymous = &Principal{}

// IsAnonymous reports whether the principal has no authenticated user id.
func (p *Principal) IsAnonymous() bool {
	return p == nil || p.ID == uuid.Nil
}

// UserID returns the caller's id for query scoping, or nil when anonymous.
func (p *Principal) UserID() *uuid.UUID {
	if p.IsAnonymous() {
		return nil
	}
	id := p.ID
	return &id
}

// HasRole reports whether the principal has the given role.
func (p *Principal) HasRole(role string) bool {
	for _, r := range p.Roles {
		if r == role {
			return true
		}
	}
	return false
}
