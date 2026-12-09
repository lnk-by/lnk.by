package authz

import (
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/platformrole"
	"github.com/stretchr/testify/assert"
)

func contextWith(roles []string, orgID *uuid.UUID, orgRole string) *Context {
	return &Context{
		Principal: &auth.Principal{ID: uuid.Must(uuid.NewV4()), Roles: roles},
		OrgID:     orgID,
		OrgRole:   orgRole,
	}
}

// A superadmin bypasses both org and self scoping (nil = no filter), but still
// stamps the org it selected via X-Org-Id when creating.
func TestSuperadminBypass(t *testing.T) {
	org := uuid.Must(uuid.NewV4())
	ac := contextWith([]string{platformrole.RoleSuperadmin}, &org, "")

	assert.True(t, ac.IsSuperadmin())
	assert.True(t, ac.IsOrgAdmin())
	assert.Nil(t, ac.OrgScope())         // bypass
	assert.Nil(t, ac.SelfScope())        // bypass
	assert.Equal(t, &org, ac.OwnerOrg()) // still stamps the selected org
}

// A plain member scopes to its active org (resources) and to itself (self-owned),
// and may own resources in that org.
func TestMemberScopes(t *testing.T) {
	org := uuid.Must(uuid.NewV4())
	ac := contextWith(nil, &org, membership.RoleMember)

	assert.False(t, ac.IsSuperadmin())
	assert.False(t, ac.IsOrgAdmin())
	assert.True(t, ac.HasActiveOrg())
	assert.Equal(t, &org, ac.OrgScope())
	assert.Equal(t, ac.Principal.ID, *ac.SelfScope())
	assert.Equal(t, &org, ac.OwnerOrg())
}

func TestAdminRole(t *testing.T) {
	org := uuid.Must(uuid.NewV4())
	ac := contextWith(nil, &org, membership.RoleAdmin)
	assert.True(t, ac.IsOrgAdmin())
}

// Without a verified active org a non-superadmin cannot own resources there, so
// OwnerOrg is nil. (OrgScope is also nil here, but the middleware blocks org-scoped
// handlers from running in this state — see requireActiveOrg.)
func TestNoActiveOrg(t *testing.T) {
	ac := contextWith(nil, nil, "")

	assert.False(t, ac.HasActiveOrg())
	assert.Nil(t, ac.OwnerOrg())
	assert.Equal(t, ac.Principal.ID, *ac.SelfScope())
}

// An X-Org-Id present but without a membership (OrgRole == "") is not an active org.
func TestOrgIDWithoutMembership(t *testing.T) {
	org := uuid.Must(uuid.NewV4())
	ac := contextWith(nil, &org, "")

	assert.False(t, ac.HasActiveOrg())
	assert.Nil(t, ac.OwnerOrg())
}
