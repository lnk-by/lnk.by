package httpapi

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/orgchange"
)

// orgChangeMiddleware reports a successful change of an organization's content made through the API to
// orgchange (on the server: an instant, debounced re-check of the organization's system alerts,
// docs/INBOX.md "Instant re-check"). It runs after the handler and never changes the response.
//
// It lives here rather than in the services because a delete doesn't know the item's organization there
// (a superadmin's scope is nil); the request does: the active organization (X-Org-Id), or the
// organization in the path of /organizations/:id/…. Billing, invitations and the plan report themselves
// from the service layer (they also change outside a request: the renewal loop, provider webhooks).
func orgChangeMiddleware(c *gin.Context) {
	c.Next()
	switch c.Request.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return
	}
	if s := c.Writer.Status(); s < 200 || s >= 300 {
		return
	}
	orgchange.ChangedPtr(changedOrg(c))
}

// orgContentRoutes are the route prefixes whose changes can raise or clear an alert of the active
// organization: usage meters (links, campaigns, pages, routers, tokens, subscriptions, storage), router
// targets, click limits, expiries.
var orgContentRoutes = []string{"/shorturls", "/campaigns", "/landingpages", "/routers", "/apitokens",
	"/notifications/subscriptions", "/uploads", "/documents", "/images"}

// visitorRoutes are a page visitor's actions: nothing of the organization's that an alert counts.
var visitorRoutes = map[string]bool{"/landingpages/:id/submit": true, "/landingpages/:id/exit": true}

// changedOrg is the organization a successful change request changed, or nil.
func changedOrg(c *gin.Context) *uuid.UUID {
	route := c.FullPath()
	if strings.HasPrefix(route, "/organizations/:id") || strings.HasPrefix(route, "/admin/organizations/:id") {
		if id, err := uuid.FromString(c.Param("id")); err == nil {
			return &id
		}
		return nil
	}
	if visitorRoutes[route] {
		return nil
	}
	for _, p := range orgContentRoutes {
		if route == p || strings.HasPrefix(route, p+"/") {
			return authzOf(c).OwnerOrg()
		}
	}
	return nil
}
