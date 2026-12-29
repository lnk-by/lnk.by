package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"
)

// listScopeAll is the ?scope= value that widens a resource list to every organization (superadmin only).
const listScopeAll = "all"

// listScope is the organization filter of a resource LIST endpoint (campaigns, short URLs, landing pages,
// routers): the active organization's items, the same scope as its usage meters, limits and inbox. A
// superadmin sees the active org's items too, and every organization's only with ?scope=all (nil = no
// filter) or when no organization is selected. Anyone else asking for scope=all gets 403, like the stats'
// platform=1; any other scope value is a 400. Retrieve/update/delete keep OrgScope(), so a superadmin
// still acts on any org's item (docs/AUTHZ.md, "Superadmin list scope"). ok=false: the response was written.
func listScope(c *gin.Context) (*uuid.UUID, bool) {
	ac := authzOf(c)
	switch c.Query("scope") {
	case "":
	case listScopeAll:
		if !ac.IsSuperadmin() {
			abort(c, http.StatusForbidden, "scope=all requires superadmin")
			return nil, false
		}
		return nil, true
	default:
		abort(c, http.StatusBadRequest, "scope must be 'all' or omitted")
		return nil, false
	}
	if ac.IsSuperadmin() {
		return ac.OrgID, true
	}
	return ac.OrgScope(), true
}
