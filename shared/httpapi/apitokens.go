package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/authz"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/apitoken"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/platformrole"
)

// API tokens (docs/API_TOKENS.md). A token calls the API as the member who created it, in its own
// organization only, with a member's rights (never an admin's or a superadmin's), and only the routes below:
// links, QR codes, campaigns, pages, routers and stats. Account, membership, organization, plan and token
// management stay with signed-in sessions.

const apiTokenContextKey = "apiToken"

// apiTokenRoutes are the route prefixes a token may call (matched against gin's route template).
var apiTokenRoutes = []string{
	"/shorturls", "/campaigns", "/landingpages", "/routers", "/stats/", "/images", "/uploads", "/link-previews",
	"/page-templates", "/page-preview", "/config", "/me", "/openapi.yaml", "/docs", "/go/", "/p/",
	"/notifications", // read-only in effect: managing subscriptions needs an admin, and a token is a member at most
	"/track/",        // conversion tracking from the customer's backend (docs/CONVERSIONS.md)
}

// apiTokenRouteAllowed reports whether a token may call the matched route ("" = no route: gin answers 404).
func apiTokenRouteAllowed(route string) bool {
	if route == "" {
		return true
	}
	return slices.ContainsFunc(apiTokenRoutes, func(p string) bool {
		return route == strings.TrimSuffix(p, "/") || strings.HasPrefix(route, strings.TrimSuffix(p, "/")+"/")
	})
}

// apiTokenFromRequest returns the bearer value when it is an API token, else "".
func apiTokenFromRequest(r *http.Request) string {
	h := r.Header.Get("Authorization")
	raw, ok := strings.CutPrefix(h, "Bearer ")
	if !ok {
		return ""
	}
	raw = strings.TrimSpace(raw)
	if !apitoken.Looks(raw) {
		return ""
	}
	return raw
}

// authenticateAPIToken handles a request carrying an API token: it sets the principal (the token's member)
// and the token's owner, or rejects the request. It reports whether the request carried a token at all.
func authenticateAPIToken(c *gin.Context) bool {
	raw := apiTokenFromRequest(c.Request)
	if raw == "" {
		return false
	}
	o, err := apitoken.Authenticate(c.Request.Context(), raw)
	switch {
	case errors.Is(err, apitoken.ErrUnknown):
		abort(c, http.StatusUnauthorized, "unknown or expired API token")
		return true
	case err != nil:
		slog.Error("failed to authenticate API token", "error", err)
		abort(c, http.StatusInternalServerError, "authentication error")
		return true
	}
	c.Set(principalContextKey, &auth.Principal{ID: o.CustomerID, Email: o.Email})
	c.Set(apiTokenContextKey, o)
	c.Next()
	return true
}

func apiTokenOf(c *gin.Context) *apitoken.Owner {
	if v, ok := c.Get(apiTokenContextKey); ok {
		if o, ok := v.(*apitoken.Owner); ok {
			return o
		}
	}
	return nil
}

// apiTokenOrg pins a token request to the token's organization: the X-Org-Id header may be left out, and
// naming another organization is refused. It returns false when it has answered the request.
func apiTokenOrg(c *gin.Context, o *apitoken.Owner) (*uuid.UUID, bool) {
	if !apiTokenRouteAllowed(c.FullPath()) {
		abort(c, http.StatusForbidden, "API tokens can't call this endpoint; sign in to the web app for it")
		return nil, false
	}
	if h := orgIDFromHeader(c); h != nil && *h != o.OrganizationID {
		abort(c, http.StatusForbidden, "this API token belongs to another organization")
		return nil, false
	}
	org := o.OrganizationID
	return &org, true
}

// limitAPITokenContext gives a token a member's rights at most, and checks that the organization's plan
// still includes API access. It returns false when it has answered the request.
func limitAPITokenContext(c *gin.Context, ac *authz.Context) bool {
	ac.Principal.Roles = slices.DeleteFunc(ac.Principal.Roles, func(r string) bool { return r == platformrole.RoleSuperadmin })
	if ac.OrgRole == membership.RoleAdmin {
		ac.OrgRole = membership.RoleMember
	}
	ent, err := entitlement.ForOrg(c.Request.Context(), *ac.OrgID)
	if err != nil {
		slog.Error("failed to resolve entitlements for an API token", "error", err)
		abort(c, http.StatusInternalServerError, "authorization error")
		return false
	}
	if ent.MaxAPITokens == 0 {
		abort(c, http.StatusForbidden, "API access is not included in this organization's plan")
		return false
	}
	return true
}

// ---- managing tokens (signed-in sessions only) ------------------------------------------------------

// tokenScope returns whose tokens the caller manages in the active org: everyone's for an admin (nil),
// otherwise their own.
func tokenScope(c *gin.Context) *uuid.UUID {
	ac := authzOf(c)
	if ac.IsSuperadmin() || ac.OrgRole == membership.RoleAdmin {
		return nil
	}
	id := principalOf(c).ID
	return &id
}

type apiTokenList struct {
	Tokens []apitoken.Token `json:"tokens"`
	Used   int              `json:"used"`  // the organization's tokens, all members
	Limit  int              `json:"limit"` // the plan's maxApiTokens: 0 = no API access, -1 = unlimited
	// Lifetimes a new token may get (the plan's apiTokenTtls): "12h", "30d" or "never"; the first is the default.
	Lifetimes []string `json:"lifetimes"`
}

// tokenLifetimes are the organization's offered API-token lifetimes.
func tokenLifetimes(ent entitlement.Entitlements) ([]entitlement.TokenTTL, error) {
	return entitlement.ParseTokenTTLs(ent.APITokenTTLs)
}

func listAPITokens(c *gin.Context) {
	ctx := c.Request.Context()
	org := *authzOf(c).OrgID
	ent, err := entitlement.ForOrg(ctx, org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	used, err := apitoken.Count(ctx, org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	ttls, err := tokenLifetimes(ent)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	lifetimes := make([]string, len(ttls))
	for i, t := range ttls {
		lifetimes[i] = t.Text
	}
	list, err := apitoken.List(ctx, org, tokenScope(c))
	respond(c, http.StatusOK, apiTokenList{Tokens: list, Used: used, Limit: ent.MaxAPITokens, Lifetimes: lifetimes}, err)
}

type createdAPIToken struct {
	apitoken.Token
	Secret string `json:"token"` // shown once
}

func createAPIToken(c *gin.Context) {
	var body struct {
		Name      string `json:"name"`
		ExpiresIn string `json:"expiresIn"` // one of the plan's lifetimes ("30d", "12h", "never"); empty = the plan's first
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		abort(c, http.StatusBadRequest, "invalid API token: "+err.Error())
		return
	}
	ctx := c.Request.Context()
	ac := authzOf(c)
	org := *ac.OrgID
	ent, err := entitlement.ForOrg(ctx, org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	ttl, err := pickTokenLifetime(ent, body.ExpiresIn, ac.IsSuperadmin())
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if !ac.IsSuperadmin() {
		if ent.MaxAPITokens == 0 {
			respond(c, http.StatusOK, nil, fmt.Errorf("%w: API tokens are not included in plan %s", service.ErrForbidden, ent.Name))
			return
		}
		if !entitlement.Unlimited(ent.MaxAPITokens) {
			n, err := apitoken.Count(ctx, org)
			if err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
			if n >= ent.MaxAPITokens {
				respond(c, http.StatusOK, nil, fmt.Errorf("%w: API tokens quota of %d reached for plan %s", service.ErrForbidden, ent.MaxAPITokens, ent.Name))
				return
			}
		}
	}
	t, raw, err := apitoken.Create(ctx, org, principalOf(c).ID, body.Name, ttl.Duration)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respond(c, http.StatusCreated, createdAPIToken{Token: *t, Secret: raw}, nil)
}

// pickTokenLifetime resolves a requested lifetime against the plan's list: empty picks the first; any
// other must be listed (a superadmin may give any valid one).
func pickTokenLifetime(ent entitlement.Entitlements, want string, superadmin bool) (entitlement.TokenTTL, error) {
	offered, err := tokenLifetimes(ent)
	if err != nil {
		return entitlement.TokenTTL{}, err
	}
	if strings.TrimSpace(want) == "" {
		return offered[0], nil
	}
	ttl, err := entitlement.ParseTokenTTL(want)
	if err != nil {
		return ttl, err
	}
	for _, o := range offered {
		if o.Text == ttl.Text {
			return ttl, nil
		}
	}
	if superadmin {
		return ttl, nil
	}
	texts := make([]string, len(offered))
	for i, o := range offered {
		texts[i] = o.Text
	}
	return ttl, fmt.Errorf("%w: token lifetime %s is not in plan %s (allowed: %s)", service.ErrForbidden, ttl.Text, ent.Name, strings.Join(texts, ", "))
}

func deleteAPIToken(c *gin.Context) {
	id, ok := parseUUIDParam(c, "id")
	if !ok {
		return
	}
	err := apitoken.Delete(c.Request.Context(), *authzOf(c).OrgID, id, tokenScope(c))
	respond(c, http.StatusNoContent, nil, err)
}

func registerAPITokenRoutes(router *gin.Engine) {
	router.GET("/apitokens", func(c *gin.Context) {
		if requireActiveOrg(c) && requireSelectedOrg(c) {
			listAPITokens(c)
		}
	})
	router.POST("/apitokens", func(c *gin.Context) {
		if requireActiveOrg(c) && requireSelectedOrg(c) {
			createAPIToken(c)
		}
	})
	router.DELETE("/apitokens/:id", func(c *gin.Context) {
		if requireActiveOrg(c) && requireSelectedOrg(c) {
			deleteAPIToken(c)
		}
	})
}

// requireSelectedOrg: token management needs an organization selected (a superadmin passes requireActiveOrg
// without one).
func requireSelectedOrg(c *gin.Context) bool {
	if authzOf(c).OrgID == nil {
		abort(c, http.StatusBadRequest, "select an organization ("+orgIDHeader+")")
		return false
	}
	return true
}
