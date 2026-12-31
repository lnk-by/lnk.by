// Package httpapi is the single HTTP surface for the application: one gin router with
// all routes, middleware, gating and scope resolution. Both transports run it — the
// standalone server serves it directly, and the AWS API lambda wraps it — so they
// cannot drift and a single httptest suite covers both.
package httpapi

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net/http"
	neturl "net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/authz"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/mailer"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/blocked"
	"github.com/lnk.by/shared/service/campaign"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/invitation"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/linkpassword"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/platformrole"
	"github.com/lnk.by/shared/service/preview"
	"github.com/lnk.by/shared/service/protection"
	routersvc "github.com/lnk.by/shared/service/router"
	"github.com/lnk.by/shared/service/routing"
	"github.com/lnk.by/shared/service/settings"
	"github.com/lnk.by/shared/service/shorturl"
	"github.com/lnk.by/shared/service/stats"
	"github.com/lnk.by/shared/service/tenant"
	"github.com/lnk.by/shared/service/unavailable"
	"github.com/lnk.by/shared/service/usage"
	"github.com/lnk.by/shared/transport"
	"github.com/lnk.by/shared/utils"
)

const (
	accessControlAllowOriginHeader  = "Access-Control-Allow-Origin"
	accessControlAllowMethodsHeader = "Access-Control-Allow-Methods"
	accessControlAllowHeadersHeader = "Access-Control-Allow-Headers"
	authorizationHeader             = "Authorization"
	contentTypeHeader               = "Content-Type"
)

const contentTypeJSON = "application/json"
const allowAnyOrigin = "*"

const principalContextKey = "principal"
const authzContextKey = "authz"
const orgIDHeader = "X-Org-Id"

// authenticator validates incoming requests. Set by BuildRouter from the transport's
// configured Authenticator (AUTH_MODE).
var authenticator auth.Authenticator

// openapiSpec is the single API definition, served (with a Swagger UI) by whichever
// transport runs this router — so the server and the lambda document the same surface.
//
//go:embed openapi.yaml
var openapiSpec []byte

// swaggerUIHTML renders Swagger UI (from a CDN) against /openapi.yaml.
const swaggerUIHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>lnk.by API</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js" crossorigin></script>
  <script>
    window.onload = () => SwaggerUIBundle({ url: "/openapi.yaml", dom_id: "#swagger-ui" });
  </script>
</body>
</html>`

// configureTrustedProxies tells gin how to derive the real client IP, a deployment-topology concern
// set once at startup via env (not a tenant setting):
//
//	TRUSTED_PROXIES  — unset or "none" (default): trust no proxy, so ClientIP() is the real socket
//	                   peer and a client-supplied X-Forwarded-For can't spoof it. Correct for a bare
//	                   instance (e.g. Lightsail) with nothing in front. "all"/"*": trust every proxy
//	                   (only behind a load balancer/CDN that overwrites XFF). Otherwise a comma list
//	                   of proxy CIDRs/IPs to trust (the LB's subnet, "127.0.0.1" for a local nginx).
//	TRUSTED_PLATFORM — optional shortcut when a known CDN puts the real client IP in its own header:
//	                   "cloudflare" (CF-Connecting-IP), "google"/"gae", "flyio", or a raw header name.
//	                   When set, gin reads that header directly and TRUSTED_PROXIES no longer matters.
func configureTrustedProxies(router *gin.Engine) {
	switch tp := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); strings.ToLower(tp) {
	case "", "none":
		_ = router.SetTrustedProxies(nil)
	case "all", "*":
		_ = router.SetTrustedProxies([]string{"0.0.0.0/0", "::/0"})
	default:
		var list []string
		for _, p := range strings.Split(tp, ",") {
			if p = strings.TrimSpace(p); p != "" {
				list = append(list, p)
			}
		}
		if err := router.SetTrustedProxies(list); err != nil {
			slog.Warn("invalid TRUSTED_PROXIES; trusting none", "value", tp, "error", err)
			_ = router.SetTrustedProxies(nil)
		}
	}

	switch plat := strings.TrimSpace(os.Getenv("TRUSTED_PLATFORM")); strings.ToLower(plat) {
	case "":
		// leave gin's default (walk X-Forwarded-For within the trusted-proxy set above)
	case "cloudflare", "cf":
		router.TrustedPlatform = gin.PlatformCloudflare
	case "google", "gae", "appengine":
		router.TrustedPlatform = gin.PlatformGoogleAppEngine
	case "flyio", "fly":
		router.TrustedPlatform = gin.PlatformFlyIO
	default:
		router.TrustedPlatform = plat // treat an unrecognized value as a raw header name
	}
}

// BuildRouter constructs the full API router with the given authenticator. It does not
// init the DB, serve static assets, or listen — those are the transport's job (the
// server adds static routes and listens; the lambda wraps the router).
func BuildRouter(a auth.Authenticator) *gin.Engine {
	authenticator = a

	router := gin.New()
	configureTrustedProxies(router)
	router.Use(gin.LoggerWithConfig(gin.LoggerConfig{Skip: isInternal}), gin.Recovery(), auditRequestMiddleware,
		jsonErrorHandler, corsMiddleware, authMiddleware, authzMiddleware, auditExplicit(router), pagePlacementMiddleware, orgChangeMiddleware)
	router.RemoveExtraSlash = true

	if os.Getenv("AUTH_MODE") == "dev" {
		slog.Warn("AUTH_MODE=dev enabled — INSECURE local login at POST /dev/login")
		router.POST("/dev/login", devLogin)
	}
	if os.Getenv("AUTH_MODE") == "local" {
		registerLocalAuthRoutes(router)
	}
	// A longer-lived session token for the browser extension, minted by the signed-in web app on its
	// /extension/connect page and handed to the extension there (never through a URL). Local and dev modes
	// (lnk.by's own session tokens); with Cognito the extension would need its own OAuth client.
	if mode := os.Getenv("AUTH_MODE"); mode == "local" || mode == "dev" {
		router.POST("/auth/extension-token", func(c *gin.Context) {
			if requireUser(c) {
				extensionToken(c, mode)
			}
		})
	}

	// Customers (users) are scoped to self; creating/listing arbitrary customers is
	// platform-admin tooling (real signup is Cognito / dev login).
	router.POST("/customers", func(c *gin.Context) {
		if requireSuperadmin(c) {
			create(c, customer.CreateSQL)
		}
	})
	router.PUT("/customers/:id", func(c *gin.Context) {
		if requireUser(c) {
			update(c, customer.UpdateSQL, authzOf(c).SelfScope())
		}
	})
	router.GET("/customers", func(c *gin.Context) {
		if requireUser(c) {
			list(c, customer.ListSQL, authzOf(c).SelfScope())
		}
	})
	router.GET("/customers/:id", func(c *gin.Context) {
		if requireUser(c) {
			retrieve(c, customer.RetrieveSQL, authzOf(c).SelfScope())
		}
	})
	router.DELETE("/customers/:id", func(c *gin.Context) {
		if requireUser(c) {
			deleteEntity(c, customer.DeleteSQL, authzOf(c).SelfScope())
		}
	})
	// Superadmin moderation: list all accounts (optionally ?status=) with status + flagged-attempt count.
	router.GET("/admin/users", func(c *gin.Context) {
		if requireSuperadmin(c) {
			listAdminUsers(c)
		}
	})
	// Platform-wide daily flagged-attempt trend for the superadmin abuse chart (docs/FRAUD_EVENTS.md):
	// ?days=N (default 30), ?tz= (IANA, default UTC), ?by=detector|kind (a per-day breakdown).
	router.GET("/admin/fraud-trend", func(c *gin.Context) {
		if requireSuperadmin(c) {
			days, _ := strconv.Atoi(c.Query("days"))
			loc, err := time.LoadLocation(cmp.Or(c.Query("tz"), "UTC"))
			if err != nil {
				respond(c, http.StatusOK, nil, fmt.Errorf("%w: unknown time zone %q", service.ErrValidation, c.Query("tz")))
				return
			}
			series, err := blocked.Trend(c.Request.Context(), days, loc, c.Query("by"))
			respond(c, http.StatusOK, series, err)
		}
	})
	// Count of flagged attempts with no account (anonymous) — shown as a special row in moderation.
	router.GET("/admin/anonymous-flagged", func(c *gin.Context) {
		if requireSuperadmin(c) {
			n, err := blocked.AnonymousFlagged(c.Request.Context())
			respond(c, http.StatusOK, gin.H{"count": n}, err)
		}
	})
	// Superadmin moderation: list all organizations with status + flagged-attempt count.
	router.GET("/admin/organizations", func(c *gin.Context) {
		if requireSuperadmin(c) {
			listAdminOrgs(c)
		}
	})
	// Block / unblock / reactivate a user account (superadmin moderation). Soft — nothing is
	// deleted, so a blocked user's short links keep working.
	router.PUT("/customers/:id/status", func(c *gin.Context) {
		if cid, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			setCustomerStatus(c, cid)
		}
	})

	// Organizations are scoped by membership. Creating one makes the caller its admin;
	// read/list need any membership; update/delete need admin (enforced in the SQL).
	router.POST("/organizations", func(c *gin.Context) {
		if requireUser(c) {
			createOrganization(c)
		}
	})
	router.PUT("/organizations/:id", func(c *gin.Context) {
		if requireUser(c) {
			update(c, organization.UpdateSQL, authzOf(c).SelfScope())
		}
	})
	router.GET("/organizations", func(c *gin.Context) {
		if requireUser(c) {
			list(c, organization.ListSQL, authzOf(c).SelfScope())
		}
	})
	router.GET("/organizations/:id", func(c *gin.Context) {
		if requireUser(c) {
			retrieve(c, organization.RetrieveSQL, authzOf(c).SelfScope())
		}
	})
	// Deleting an org cascade-deletes its content and re-homes any member it would strand; the
	// confirmation/"move content first" flow lives in the UI. Admin (or superadmin) only.
	router.DELETE("/organizations/:id", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireOrgAdmin(c, orgID) {
			deleteOrganization(c, orgID)
		}
	})
	// Blast radius of deleting an org (members + content counts), for the confirmation dialog.
	router.GET("/organizations/:id/delete-impact", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireOrgAdmin(c, orgID) {
			impact, err := tenant.DeleteImpact(c.Request.Context(), orgID)
			respond(c, http.StatusOK, impact, err)
		}
	})
	// Move all of an org's content into another org (existing one you admin, or a new one created
	// inline) — the "preserve it instead of deleting" escape hatch.
	router.POST("/organizations/:id/move-content", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireOrgAdmin(c, orgID) {
			moveOrgContent(c, orgID)
		}
	})
	// Entitlements: any member may read what their org's plan allows; setting the plan
	// is a billing/superadmin action (Stripe wiring deferred).
	router.GET("/organizations/:id/entitlements", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgMember(c, orgID) {
			orgEntitlements(c, orgID)
		}
	})
	// The organization's storage use and its plan's upload limits (docs/UPLOADS.md) — any member.
	router.GET("/organizations/:id/storage", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgMember(c, orgID) {
			u, err := landingpage.Usage(c.Request.Context(), orgID)
			respond(c, http.StatusOK, u, err)
		}
	})
	// How much of its plan the organization has used, per countable limit (docs/USAGE.md) — any member;
	// ?campaign= adds "links in this campaign".
	router.GET("/organizations/:id/usage", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgMember(c, orgID) {
			orgUsage(c, orgID)
		}
	})
	// Set the org's plan directly, without payment: a superadmin override (comps, moving an org by
	// hand). Customers change plan through billing checkout (POST /billing/checkout).
	router.PUT("/organizations/:id/plan", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			setOrgPlan(c, orgID)
		}
	})
	// Block / unblock / reactivate an organization (superadmin moderation).
	router.PUT("/organizations/:id/status", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			setOrgStatus(c, orgID)
		}
	})
	// A per-org geo hint (ISO-3166 alpha-2) used as a last-resort fallback when a click's country
	// can't be resolved from an edge header or IP geo. A benign analytics preference, so an org
	// admin may set it for their own org (superadmin for any).
	router.GET("/organizations/:id/expected-country", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgMember(c, orgID) {
			respond(c, http.StatusOK, gin.H{"expectedCountry": organization.ExpectedCountry(c.Request.Context(), orgID)}, nil)
		}
	})
	router.PUT("/organizations/:id/expected-country", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgAdmin(c, orgID) {
			setOrgExpectedCountry(c, orgID)
		}
	})
	// Org-wide defaults for short links (today: the UTM passthrough default, docs/UTM.md). Any member
	// may read them (the link editor shows what "inherit" means); an org admin changes them.
	router.GET("/organizations/:id/link-settings", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgMember(c, orgID) {
			ls, err := organization.GetLinkSettings(c.Request.Context(), orgID)
			respond(c, http.StatusOK, ls, err)
		}
	})
	router.PUT("/organizations/:id/link-settings", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok || !requireOrgAdmin(c, orgID) {
			return
		}
		var body organization.LinkSettings
		if err := c.ShouldBindJSON(&body); err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid link settings: %w", service.ErrValidation, err))
			return
		}
		respond(c, http.StatusOK, body, organization.SetLinkSettings(c.Request.Context(), orgID, body))
	})
	// Caller's own effective entitlements (org context if an org is selected, else personal).
	router.GET("/me/entitlements", func(c *gin.Context) {
		if requireUser(c) {
			myEntitlements(c)
		}
	})
	// An org's own override bundle: grant the org above its plan. Superadmin only (comps).
	router.GET("/organizations/:id/entitlement-override", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			getOrgOverride(c, orgID)
		}
	})
	router.PUT("/organizations/:id/entitlement-override", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			putOrgOverride(c, orgID)
		}
	})
	// A member's effective entitlements (any member may read) and override bundle (org admin
	// manages, capped at the org's effective set; superadmin bypasses the cap).
	router.GET("/organizations/:id/members/:cid/entitlements", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok {
			return
		}
		if cid, ok := parseUUIDParam(c, "cid"); ok && requireOrgMember(c, orgID) {
			memberEntitlements(c, orgID, cid)
		}
	})
	router.GET("/organizations/:id/members/:cid/entitlement-override", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok {
			return
		}
		if cid, ok := parseUUIDParam(c, "cid"); ok && requireOrgAdmin(c, orgID) {
			getMemberOverride(c, orgID, cid)
		}
	})
	router.PUT("/organizations/:id/members/:cid/entitlement-override", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok {
			return
		}
		if cid, ok := parseUUIDParam(c, "cid"); ok && requireOrgAdmin(c, orgID) {
			putMemberOverride(c, orgID, cid)
		}
	})
	// Generic editor for the seed/default capability bundles (root, anon, def:org:N, def:usr:N).
	router.GET("/entitlements/:id", func(c *gin.Context) {
		if requireSuperadmin(c) {
			getBundle(c, c.Param("id"))
		}
	})
	router.PUT("/entitlements/:id", func(c *gin.Context) {
		if requireSuperadmin(c) {
			putBundle(c, c.Param("id"))
		}
	})
	// Personal (org-less) user entitlements — a superadmin comps an individual account's plan or
	// capabilities, independent of any organization.
	router.GET("/customers/:id/entitlements", func(c *gin.Context) {
		if cid, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			customerEntitlements(c, cid)
		}
	})
	router.GET("/customers/:id/entitlement-override", func(c *gin.Context) {
		if cid, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			getCustomerOverride(c, cid)
		}
	})
	router.PUT("/customers/:id/entitlement-override", func(c *gin.Context) {
		if cid, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			putCustomerOverride(c, cid)
		}
	})
	router.PUT("/customers/:id/plan", func(c *gin.Context) {
		if cid, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			setCustomerPlan(c, cid)
		}
	})

	// Public runtime config for the web app (notably how to build a shareable short URL).
	router.GET("/config", publicConfig)

	// Identity: who am I, and am I a superadmin? (the web app gates admin screens on this)
	router.GET("/me", func(c *gin.Context) {
		if requireUser(c) {
			whoami(c)
		}
	})

	// Plan catalog: reading is open (pricing page); the superadmin defines tiers at runtime.
	router.GET("/plans", listPlans)
	router.POST("/plans", func(c *gin.Context) {
		if requireSuperadmin(c) {
			createPlan(c)
		}
	})
	router.PUT("/plans/:plan", func(c *gin.Context) {
		if level, ok := parsePlanLevel(c); ok && requireSuperadmin(c) {
			updatePlan(c, level)
		}
	})
	router.DELETE("/plans/:plan", func(c *gin.Context) {
		if level, ok := parsePlanLevel(c); ok && requireSuperadmin(c) {
			deletePlan(c, level)
		}
	})

	registerBillingRoutes(router)
	registerBillingTermRoutes(router)
	registerReferralRoutes(router)
	registerReferralContestRoutes(router)

	// Brand/short-code protections. An org admin requests + views its own; a superadmin
	// reviews all and approves/rejects.
	router.POST("/protections", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if !authzOf(c).IsOrgAdmin() {
			abort(c, http.StatusForbidden, "organization admin required")
			return
		}
		requestProtection(c)
	})
	router.GET("/protections", func(c *gin.Context) {
		if requireActiveOrg(c) {
			listOrgProtections(c)
		}
	})
	router.DELETE("/protections/:id", func(c *gin.Context) {
		id, ok := parseUUIDParam(c, "id")
		if !ok || !requireActiveOrg(c) {
			return
		}
		if !authzOf(c).IsOrgAdmin() {
			abort(c, http.StatusForbidden, "organization admin required")
			return
		}
		deleteProtection(c, id)
	})
	router.GET("/admin/protections", func(c *gin.Context) {
		if requireSuperadmin(c) {
			listAllProtections(c)
		}
	})

	// Auto-blocked shorten attempts — superadmin review + override of false positives.
	router.GET("/admin/blocked", func(c *gin.Context) {
		if requireSuperadmin(c) {
			listBlocked(c)
		}
	})
	router.POST("/admin/blocked/:id/allow", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			reviewBlocked(c, id, true)
		}
	})
	router.POST("/admin/blocked/:id/block", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			reviewBlocked(c, id, false)
		}
	})
	router.POST("/protections/:id/approve", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			reviewProtection(c, id, true)
		}
	})
	router.POST("/protections/:id/reject", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			reviewProtection(c, id, false)
		}
	})

	// Campaigns are org-owned: any member of the active org has full CRUD.
	router.POST("/campaigns", func(c *gin.Context) {
		if requireActiveOrg(c) {
			if err := enforceCampaignQuota(c); err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
			createOwned(c, campaign.CreateSQL)
		}
	})
	router.PUT("/campaigns/:id", func(c *gin.Context) {
		if requireActiveOrg(c) {
			updateOwnedScoped(c, campaign.RetrieveSQL, campaign.UpdateSQL)
		}
	})
	router.GET("/campaigns", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if scope, ok := listScope(c); ok {
			list(c, campaign.ListSQL, scope)
		}
	})
	router.GET("/campaigns/:id", func(c *gin.Context) {
		if requireActiveOrg(c) {
			retrieve(c, campaign.RetrieveSQL, authzOf(c).OrgScope())
		}
	})
	router.DELETE("/campaigns/:id", func(c *gin.Context) {
		if requireActiveOrg(c) {
			// Owner-or-admin: the org scope plus an owner scope that is nil for an admin and the
			// caller's id otherwise, so a regular member can only delete campaigns they created.
			deleteEntityScoped(c, campaign.DeleteSQL, authzOf(c).OrgScope(), authzOf(c).AdminOrOwnerScope())
		}
	})

	// Creating a short URL is public (anonymous quick-shorten → ownerless link); an
	// authenticated caller's link is stamped with the active org. Managing short URLs
	// (list / get / update / delete) is org-scoped.
	router.POST("/shorturls", createShortURL)
	// Claim guest ("quick shorten") links made before signing in — assigns the given keys to the
	// caller's active org. Only still-ownerless links are claimed.
	router.POST("/shorturls/claim", func(c *gin.Context) {
		if requireActiveOrg(c) {
			claimShortURLs(c)
		}
	})
	// Move links between campaigns within the org (bulk). Owner-or-admin, like editing a link.
	router.POST("/shorturls/campaign", func(c *gin.Context) {
		if requireActiveOrg(c) {
			moveShortURLsCampaign(c)
		}
	})
	// Bulk import from CSV (dry run, then the real import) through the single-create rules; any org
	// member who may create links. See docs/CSV_IMPORT.md.
	router.POST("/shorturls/import", func(c *gin.Context) {
		if requireActiveOrg(c) {
			importShortURLs(c)
		}
	})
	router.GET("/shorturls/import/template", importTemplate)
	// Public: an interstitial landing page resolves its CTA's onward target by the entry key.
	router.GET("/shorturls/:id/target", resolveShortURLTarget)
	router.PUT("/shorturls/:id", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		// Validate an attached landing page before the generic update writes it: the page must
		// exist and belong to the caller's org (also avoids tripping the FK on a bad id). Peek the
		// body for landingPageId, then hand the same bytes to the shared update path.
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
			return
		}
		var peek struct {
			LandingPageID  *uuid.UUID       `json:"landingPageId"`
			Target         string           `json:"target"`
			Password       *string          `json:"password"`
			PasswordPageID shorturl.PageRef `json:"passwordPageId"`
			// conversion tracking turned on for this link needs the plan's conversionsMonthly
			ConversionTracking shorturl.Passthrough `json:"conversionTracking"`
		}
		_ = json.Unmarshal(body, &peek)
		if peek.LandingPageID != nil {
			if err := shorturl.ValidateLandingPage(c.Request.Context(), *peek.LandingPageID, authzOf(c).OrgScope()); err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
		}
		// Remember the current mapping so we only re-capture the preview when it actually changes
		// (not on a validity-only edit).
		oldTarget := ""
		var oldPageID *uuid.UUID
		var existing *shorturl.ShortURL
		if e, err := service.Retrieve(c.Request.Context(), shorturl.RetrieveSQL, c.Param("id"), authzOf(c).OrgScope(), func(u *shorturl.ShortURL) (*shorturl.ShortURL, error) { return u, nil }); err == nil {
			existing, oldTarget, oldPageID = e, e.Target, e.LandingPageID
		}
		// A chosen password page must be a Password page of the link's own org (400 otherwise).
		if id := peek.PasswordPageID.ID; id != nil && existing != nil {
			if err := shorturl.ValidatePasswordPage(c.Request.Context(), *id, existing.OrganizationID); err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
		}
		// Setting or changing a password needs the plan's link_passwords switch (removing never does).
		if peek.Password != nil && *peek.Password != "" && existing != nil {
			if err := shorturl.CheckPasswordAllowed(c.Request.Context(), existing.OrganizationID); err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
		}
		if peek.ConversionTracking == shorturl.PassthroughOn && existing != nil && existing.ConversionTracking != shorturl.PassthroughOn {
			if err := shorturl.CheckConversionsAllowed(c.Request.Context(), existing.OrganizationID); err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
		}
		// A changed target (e.g. edited in the link editor's UTM builder) is screened like a new link's,
		// so an edit can't swap a vetted target for a phishing/malware one.
		if peek.LandingPageID == nil && peek.Target != "" && peek.Target != oldTarget {
			if err := shorturl.ScreenTarget(c.Request.Context(), peek.Target, authzOf(c).OrgID, &principalOf(c).ID); err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
		}
		orgScope := authzOf(c).OrgScope()
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		updateOwnedScopedAndFinalize(c, shorturl.RetrieveSQL, shorturl.UpdateSQL, func(key string, su *shorturl.ShortURL) error {
			if !su.PasswordChanged() && existing != nil {
				su.HasPassword = existing.HasPassword // unchanged: report the stored state
			}
			if !su.PasswordPageID.Set && existing != nil {
				su.PasswordPageID = existing.PasswordPageID // omitted: unchanged
			}
			if !su.PasswordRemember.Set && existing != nil {
				su.PasswordRemember = existing.PasswordRemember // omitted: unchanged
			}
			if su.ConversionTracking == "" && existing != nil {
				su.ConversionTracking = existing.ConversionTracking // omitted: unchanged
			}
			publishLinkEvent(c, notify.TypeLinkUpdated, su, existing) // protected links too, before their early return
			if su.HasPassword {
				// A protected link has no target preview: drop any cached one, capture none.
				if su.PasswordChanged() {
					go forgetPreview(key)
				}
				return nil
			}
			switch {
			case su.LandingPageID != nil && (oldPageID == nil || *oldPageID != *su.LandingPageID):
				go captureLandingPagePreview(key, *su.LandingPageID, orgScope) // card from the newly-attached page
			case su.LandingPageID == nil && su.Target != "" && su.Target != oldTarget:
				go preview.Capture(key, su.Target) // re-host the new target's thumbnail (overwrites the old)
			}
			return nil
		})
	})
	router.GET("/shorturls", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if scope, ok := listScope(c); ok {
			list(c, shorturl.ListSQL, scope)
		}
	})
	router.GET("/shorturls/:id", func(c *gin.Context) {
		if requireActiveOrg(c) {
			retrieve(c, shorturl.RetrieveSQL, authzOf(c).OrgScope())
		}
	})
	router.DELETE("/shorturls/:id", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		key := c.Param("id")
		// the link as it was, for the link.deleted notification
		gone, _ := service.Retrieve(c.Request.Context(), shorturl.RetrieveSQL, key, authzOf(c).OrgScope(), func(u *shorturl.ShortURL) (*shorturl.ShortURL, error) { return u, nil })
		// Owner-or-admin: only the creator or an org admin may delete a short URL. The link_preview and
		// link_preview_override rows cascade via the FK. Delete the row first, then — post-commit and off
		// the DB connection — remove the re-hosted thumbnail and the custom preview image, so the
		// object-store round-trips don't hold a pooled conn.
		err := service.DeleteScoped(c.Request.Context(), shorturl.DeleteSQL, key, authzOf(c).OrgScope(), authzOf(c).AdminOrOwnerScope(), func(string) error { return nil })
		if err == nil {
			publishLinkEvent(c, notify.TypeLinkDeleted, gone, nil)
			deleteShortURLPreviewImages(c.Request.Context(), key)
		}
		respond(c, http.StatusNoContent, nil, err)
	})
	router.GET("/shorturls/:id/stats", func(c *gin.Context) {
		if requireActiveOrg(c) {
			shortURLStats(c)
		}
	})
	// Click statistics of the active org (or a campaign / set of links in it), or of the whole platform
	// (?platform=1, superadmin), over a date range in the viewer's time zone. See docs/ANALYTICS.md.
	statsScopeRoute(router, "/stats/summary", statsSummary)
	statsScopeRoute(router, "/stats/totals", statsTotals)
	// The last hour per minute (live view) and clicks by link age (decay), same scope and filters.
	statsScopeRoute(router, "/stats/live", statsLive)
	statsScopeRoute(router, "/stats/decay", statsDecay)
	// The same scope as granular rows (links, daily, hourly, breakdowns) as CSV, JSON or a ZIP of CSVs.
	statsScopeRoute(router, "/stats/export", statsExport)
	// Where the visits of a router or a landing page went: entries, each exit, no exit (docs/FLOWS.md).
	statsScopeRoute(router, "/stats/flows/:kind/:id", flowReport)
	// The GeoIP database behind country and city statistics (docs/ANALYTICS.md, "Cities"): whether cities
	// are collected, and whose data it is (the attribution its licence asks for).
	router.GET("/stats/geo", statsGeo)
	// Re-fetch a link's target preview now (any org member whose org owns the link).
	router.POST("/shorturls/:id/preview", func(c *gin.Context) {
		if requireActiveOrg(c) {
			refreshShortURLPreview(c)
		}
	})
	// The owner's custom preview (title/description/image) over the captured one.
	registerPreviewOverrideRoutes(router)
	registerVisitorRoutes(router)
	// Batch-read cached previews for the links on the Links page: GET /link-previews?keys=a,b,c
	router.GET("/link-previews", func(c *gin.Context) {
		if requireActiveOrg(c) {
			shortURLPreviews(c)
		}
	})
	// Per-link QR-code design: any org member may read it; owner-or-admin may change it.
	router.GET("/shorturls/:id/qr", func(c *gin.Context) {
		if requireActiveOrg(c) {
			getShortURLQR(c)
		}
	})
	router.PUT("/shorturls/:id/qr", func(c *gin.Context) {
		if requireActiveOrg(c) {
			setShortURLQR(c)
		}
	})
	// Several QR codes per link, each encoding <short url>?qr=<ref> (scans are counted per ref).
	router.GET("/shorturls/:id/qrcodes", func(c *gin.Context) {
		if requireActiveOrg(c) {
			listShortURLQRCodes(c)
		}
	})
	router.POST("/shorturls/:id/qrcodes", func(c *gin.Context) {
		if requireActiveOrg(c) {
			createShortURLQRCode(c)
		}
	})
	router.PUT("/shorturls/:id/qrcodes/:ref", func(c *gin.Context) {
		if requireActiveOrg(c) {
			updateShortURLQRCode(c)
		}
	})
	router.DELETE("/shorturls/:id/qrcodes/:ref", func(c *gin.Context) {
		if requireActiveOrg(c) {
			deleteShortURLQRCode(c)
		}
	})
	// Attach/detach the landing page a link resolves to: owner-or-admin, like the QR design.
	router.PUT("/shorturls/:id/landingpage", func(c *gin.Context) {
		if requireActiveOrg(c) {
			setShortURLLandingPage(c)
		}
	})
	// Attach/detach a router a link resolves through (a transparent station): owner-or-admin.
	router.PUT("/shorturls/:id/router", func(c *gin.Context) {
		if requireActiveOrg(c) {
			setShortURLRouter(c)
		}
	})

	// Landing pages are org-owned, like campaigns.
	router.POST("/landingpages", func(c *gin.Context) {
		if requireActiveOrg(c) {
			createLandingPage(c)
		}
	})
	router.PUT("/landingpages/:id", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		// config travels with the row; re-publish the baked HTML after the update, then refresh the
		// cached preview card of every short link pointing at this page (its content may have changed).
		orgScope := authzOf(c).OrgScope()
		updateOwnedScopedAndFinalize(c, landingpage.RetrieveSQL, landingpage.UpdateSQL, func(id uuid.UUID, p *landingpage.LandingPage) error {
			if err := landingpage.Publish(c.Request.Context(), p); err != nil {
				return err
			}
			p.URL = ownerPageURL(p)
			go refreshLandingPagePreviews(p, orgScope)
			if p.OrganizationID != nil { // images this page no longer shows stop counting (docs/UPLOADS.md)
				landingpage.ReleaseUnusedImages(c.Request.Context(), *p.OrganizationID)
			}
			return nil
		})
	})
	router.GET("/landingpages", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if scope, ok := listScope(c); ok {
			listAndTransform(c, landingpage.ListSQL, scope, withPageURL)
		}
	})
	router.GET("/landingpages/:id", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		retrieveAndTransform(c, landingpage.RetrieveSQL, authzOf(c).OrgScope(), withPageURL)
	})
	router.DELETE("/landingpages/:id", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		deleteEntityScopedAndFinalize(c, landingpage.DeleteSQL, authzOf(c).OrgScope(), authzOf(c).AdminOrOwnerScope(), func(id uuid.UUID) error {
			if err := landingpage.DeleteBaked(c.Request.Context(), id); err != nil {
				return err
			}
			if org := authzOf(c).OwnerOrg(); org != nil { // the page's images, unless another page shows them
				landingpage.ReleaseUnusedImages(c.Request.Context(), *org)
			}
			return nil
		})
	})
	// Attach/detach the router a page sources its buttons from (owner-or-admin).
	router.PUT("/landingpages/:id/router", func(c *gin.Context) {
		if requireActiveOrg(c) {
			setPageRouter(c)
		}
	})
	// Public: a baked page resolves its router-backed buttons by its own id.
	router.GET("/landingpages/:id/buttons", resolvePageButtons)
	// Public: a baked form page posts its answers here: stored, published as form.submitted, relayed to
	// the page's Submit URL when it has one (docs/NOTIFICATIONS.md).
	router.POST("/landingpages/:id/submit", submitPageForm)
	// Public: a baked page reports a click on an exit that is not a short link (docs/FLOWS.md).
	router.POST("/landingpages/:id/exit", pageExitBeacon)
	// A form page's stored submissions: members read (JSON, or ?format=csv); creator or admin deletes.
	router.GET("/landingpages/:id/submissions", func(c *gin.Context) {
		if requireActiveOrg(c) {
			listPageSubmissions(c)
		}
	})
	router.DELETE("/landingpages/:id/submissions", func(c *gin.Context) {
		if requireActiveOrg(c) {
			deletePageSubmissions(c)
		}
	})
	router.DELETE("/landingpages/:id/submissions/:sid", func(c *gin.Context) {
		if requireActiveOrg(c) {
			deletePageSubmissions(c)
		}
	})

	// Routers (P2): a page-less decision graph of short-URL targets. Org-scoped; owner-or-admin to
	// mutate. A page sources its buttons from one (pick); P3 adds conditions + transparent (auto).
	router.POST("/routers", func(c *gin.Context) {
		if requireActiveOrg(c) {
			createRouter(c)
		}
	})
	router.GET("/routers", func(c *gin.Context) {
		if requireActiveOrg(c) {
			listRouters(c)
		}
	})
	router.GET("/routers/:id", func(c *gin.Context) {
		if requireActiveOrg(c) {
			getRouter(c)
		}
	})
	router.PUT("/routers/:id", func(c *gin.Context) {
		if requireActiveOrg(c) {
			updateRouter(c)
		}
	})
	router.DELETE("/routers/:id", func(c *gin.Context) {
		if requireActiveOrg(c) {
			deleteRouter(c)
		}
	})

	// Image upload for pages: stores the file (filesystem or S3 per config) and returns its
	// path, which the caller drops into the page config like any other slot. Org-scoped.
	router.POST("/images", func(c *gin.Context) {
		if requireActiveOrg(c) {
			uploadImage(c)
		}
	})
	// Uploads of any purpose, direct to S3 when the page store is S3 (uploads.go, docs/UPLOADS.md).
	registerUploadRoutes(router)
	// A brochure's PDF: rendered to page images (docs/BROCHURE.md). Org-scoped.
	router.POST("/documents", func(c *gin.Context) {
		if requireActiveOrg(c) {
			uploadDocument(c)
		}
	})

	// Page editor support: the field schema per template, and a live preview (bakes HTML
	// from posted config without saving). Top-level paths to avoid clashing with
	// /landingpages/:id.
	router.GET("/page-templates", func(c *gin.Context) {
		if requireActiveOrg(c) {
			respond(c, http.StatusOK, landingpage.Templates, nil)
		}
	})
	router.POST("/page-preview", func(c *gin.Context) {
		if requireActiveOrg(c) {
			previewPage(c)
		}
	})

	// Invitations: admin mints an email-bound link into the active org; the token is
	// described publicly (display-only) and accepted by the authenticated invitee.
	router.POST("/invitations", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if !authzOf(c).IsOrgAdmin() {
			abort(c, http.StatusForbidden, "organization admin required")
			return
		}
		createInvitation(c)
	})
	router.GET("/invitations", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if !authzOf(c).IsOrgAdmin() {
			abort(c, http.StatusForbidden, "organization admin required")
			return
		}
		listInvitations(c)
	})
	router.GET("/invitations/:token", describeInvitation)
	// Server-side delivery of an org invite email (shown in the UI only when a mail transport is set).
	router.POST("/invitations/:token/send", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if !authzOf(c).IsOrgAdmin() {
			abort(c, http.StatusForbidden, "organization admin required")
			return
		}
		sendOrgInvite(c, c.Param("token"))
	})
	router.DELETE("/invitations/:token", func(c *gin.Context) {
		if !requireActiveOrg(c) {
			return
		}
		if !authzOf(c).IsOrgAdmin() {
			abort(c, http.StatusForbidden, "organization admin required")
			return
		}
		cancelInvitation(c)
	})
	router.POST("/invitations/accept", func(c *gin.Context) {
		if requireUser(c) {
			acceptInvitation(c)
		}
	})

	// Member management (scoped to the org in the path): any member may view the roster;
	// an admin may change roles or remove members; a member may remove themselves.
	router.GET("/organizations/:id/members", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgMember(c, orgID) {
			listMembers(c, orgID)
		}
	})
	router.PATCH("/organizations/:id/members/:cid", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok {
			return
		}
		cid, ok := parseUUIDParam(c, "cid")
		if ok && requireOrgAdmin(c, orgID) {
			updateMember(c, orgID, cid)
		}
	})
	router.DELETE("/organizations/:id/members/:cid", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok {
			return
		}
		cid, ok := parseUUIDParam(c, "cid")
		if !ok {
			return
		}
		// A member may always remove themselves (leave); removing others needs admin.
		allowed := false
		if principalOf(c).ID == cid {
			allowed = requireOrgMember(c, orgID)
		} else {
			allowed = requireOrgAdmin(c, orgID)
		}
		if allowed {
			removeMember(c, orgID, cid)
		}
	})

	// Superadmin management (platform superadmin only).
	router.GET("/superadmins", func(c *gin.Context) {
		if requireSuperadmin(c) {
			listSuperadmins(c)
		}
	})
	router.DELETE("/superadmins/:cid", func(c *gin.Context) {
		cid, ok := parseUUIDParam(c, "cid")
		if ok && requireSuperadmin(c) {
			revokeSuperadmin(c, cid)
		}
	})

	// Superadmin invitations: invite an email that may not have an account yet; the invitee
	// signs up normally, then accepts to be elevated (explicit acceptance, like org invites).
	router.GET("/superadmin-invites", func(c *gin.Context) {
		if requireSuperadmin(c) {
			listSuperadminInvites(c)
		}
	})
	router.POST("/superadmin-invites", func(c *gin.Context) {
		if requireSuperadmin(c) {
			inviteSuperadmin(c)
		}
	})
	router.GET("/superadmin-invites/:token", describeSuperadminInvite) // public (accept page)
	router.POST("/superadmin-invites/:token/send", func(c *gin.Context) {
		if requireSuperadmin(c) {
			sendSuperadminInvite(c, c.Param("token"))
		}
	})
	router.DELETE("/superadmin-invites/:token", func(c *gin.Context) {
		if requireSuperadmin(c) {
			cancelSuperadminInvite(c)
		}
	})
	router.POST("/superadmin-invites/accept", func(c *gin.Context) {
		if requireUser(c) {
			acceptSuperadminInvite(c)
		}
	})

	// Platform settings (superadmin only).
	router.GET("/settings", func(c *gin.Context) {
		if requireSuperadmin(c) {
			listSettings(c)
		}
	})
	router.PUT("/settings/:key", func(c *gin.Context) {
		if requireSuperadmin(c) {
			setSetting(c)
		}
	})

	// Notifications: webhooks and chat tools per organization (docs/NOTIFICATIONS.md).
	registerNotificationRoutes(router)
	// The in-app inbox: system alerts and announcements (docs/INBOX.md).
	registerInboxRoutes(router)
	// Requests with threads: more capacity, custom plans, appeals (docs/REQUESTS.md).
	registerRequestRoutes(router)
	// Link health monitoring and failover (docs/LINK_HEALTH.md).
	registerLinkHealthRoutes(router)

	router.GET("/go/:id", redirect)
	// A landing page behind a password, after the link's unlock (private_pages.go).
	registerPrivatePageRoutes(router)
	// The password form of a protected link posts back to the link itself (docs/LINK_PASSWORD.md).
	router.POST("/go/:id", redirect)

	registerAPITokenRoutes(router)
	registerAuditRoutes(router)
	registerAssistantRoutes(router)
	// Conversion tracking: settings, keys, the track API, the browser endpoint and lnkby.js (docs/CONVERSIONS.md).
	registerConversionRoutes(router)

	// API docs — served by every transport that runs this router (public).
	router.GET("/openapi.yaml", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/yaml; charset=utf-8", openapiSpec)
	})
	router.GET("/docs", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(swaggerUIHTML))
	})

	return router
}

// authMiddleware resolves the caller into a Principal and stores it in the gin context.
// A request with no credentials proceeds as anonymous; present-but-invalid credentials
// are rejected with 401.
func authMiddleware(c *gin.Context) {
	if authenticateAPIToken(c) { // an API token (lnk_…), in every AUTH_MODE
		return
	}
	p, err := authenticator.Authenticate(c.Request)
	switch {
	case err == nil:
		c.Set(principalContextKey, p)
	case errors.Is(err, auth.ErrNoCredentials):
		c.Set(principalContextKey, auth.Anonymous)
	default:
		slog.Warn("authentication failed", "error", err)
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	c.Next()
}

func principalOf(c *gin.Context) *auth.Principal {
	if v, ok := c.Get(principalContextKey); ok {
		if p, ok := v.(*auth.Principal); ok {
			return p
		}
	}
	return auth.Anonymous
}

// authzMiddleware resolves the per-request authorization context: it enriches the
// principal with its platform roles and, when an X-Org-Id header is present, loads the
// caller's membership role in that org. It never rejects — gating is per-route.
func authzMiddleware(c *gin.Context) {
	orgID := orgIDFromHeader(c)
	tok := apiTokenOf(c)
	if tok != nil {
		var ok bool
		if orgID, ok = apiTokenOrg(c, tok); !ok {
			return
		}
	}
	ac, err := authz.Resolve(c.Request.Context(), principalOf(c), orgID)
	if err != nil {
		slog.Error("failed to resolve authorization context", "error", err)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "authorization error"})
		return
	}
	setAuditActor(c, ac)
	// A blocked/cancelled/deleted account is disabled everywhere; surface why so the UI can show it. The one
	// exception: a blocked account may use the requests routes to appeal (docs/REQUESTS.md).
	if ac.AccountBlocked() && !blockedAccountAllowed(c, ac.CustomerStatus) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "account " + string(ac.CustomerStatus), "note": ac.StatusNote})
		return
	}
	if tok != nil && !limitAPITokenContext(c, ac) {
		return
	}
	c.Set(authzContextKey, ac)
	c.Next()
}

func orgIDFromHeader(c *gin.Context) *uuid.UUID {
	return service.ToUUID(strings.TrimSpace(c.GetHeader(orgIDHeader)))
}

func authzOf(c *gin.Context) *authz.Context {
	if v, ok := c.Get(authzContextKey); ok {
		if ac, ok := v.(*authz.Context); ok {
			return ac
		}
	}
	return &authz.Context{Principal: principalOf(c)}
}

// abort writes a JSON error with an exact HTTP status (bypassing the domain-error
// status mapping in respond, which would collapse auth failures to 400).
func abort(c *gin.Context, status int, msg string) {
	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	c.AbortWithStatusJSON(status, gin.H{"error": msg})
}

func requireUser(c *gin.Context) bool {
	if principalOf(c).IsAnonymous() {
		abort(c, http.StatusUnauthorized, "authentication required")
		return false
	}
	return true
}

// requireActiveOrg aborts with 403 unless the caller is a superadmin or a verified
// member of the active org (X-Org-Id). It guarantees a non-superadmin never reaches an
// org-scoped handler with a nil (bypassing) scope.
func requireActiveOrg(c *gin.Context) bool {
	if !requireUser(c) {
		return false
	}
	ac := authzOf(c)
	if ac.OrgBlocked() {
		abort(c, http.StatusForbidden, "this organization is "+string(ac.OrgStatus))
		return false
	}
	if ac.IsSuperadmin() || ac.HasActiveOrg() {
		return true
	}
	abort(c, http.StatusForbidden, "a valid "+orgIDHeader+" (membership) is required")
	return false
}

func requireSuperadmin(c *gin.Context) bool {
	if !requireUser(c) {
		return false
	}
	if !authzOf(c).IsSuperadmin() {
		abort(c, http.StatusForbidden, "superadmin required")
		return false
	}
	return true
}

// orgRoleOf returns the caller's role in orgID (from the path, which may differ from the
// active org), reusing the already-resolved role when it matches.
func orgRoleOf(c *gin.Context, orgID uuid.UUID) (string, bool) {
	ac := authzOf(c)
	if ac.OrgID != nil && *ac.OrgID == orgID {
		return ac.OrgRole, ac.OrgRole != ""
	}
	role, ok, err := membership.Role(c.Request.Context(), principalOf(c).ID, orgID)
	if err != nil {
		slog.Warn("failed to look up membership role", "error", err)
		return "", false
	}
	return role, ok
}

func requireOrgAdmin(c *gin.Context, orgID uuid.UUID) bool {
	if !requireUser(c) {
		return false
	}
	if authzOf(c).IsSuperadmin() {
		return true
	}
	if role, ok := orgRoleOf(c, orgID); ok && role == membership.RoleAdmin {
		return true
	}
	abort(c, http.StatusForbidden, "organization admin required")
	return false
}

func requireOrgMember(c *gin.Context, orgID uuid.UUID) bool {
	if !requireUser(c) {
		return false
	}
	if authzOf(c).IsSuperadmin() {
		return true
	}
	if _, ok := orgRoleOf(c, orgID); ok {
		return true
	}
	abort(c, http.StatusForbidden, "organization membership required")
	return false
}

func parseUUIDParam(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.FromString(c.Param(name))
	if err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: %q is not a valid id", service.ErrValidation, c.Param(name)))
		return uuid.Nil, false
	}
	return id, true
}

func list[K any, T service.Retrievable[K]](c *gin.Context, sql service.ListSQL[T], scope *uuid.UUID) {
	listAndTransform(c, sql, scope, func(t T) (T, error) { return t, nil })
}

func listAndTransform[K any, T service.Retrievable[K]](c *gin.Context, sql service.ListSQL[T], scope *uuid.UUID, transformer func(t T) (T, error)) {
	offset, err := parseQueryInt(c, "offset", 0)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	limit, err := parseQueryInt(c, "limit", math.MaxInt32)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	value, err := service.List(c.Request.Context(), sql, scope, offset, limit, transformer)
	respond(c, http.StatusOK, value, err)
}

func parseQueryInt(c *gin.Context, key string, defaultValue int) (int, error) {
	valStr := c.Query(key)
	if valStr == "" {
		return defaultValue, nil
	}
	val, err := strconv.Atoi(valStr)
	if err != nil {
		return 0, fmt.Errorf("%w: %q is not an integer for %q", service.ErrInvalidInput, valStr, key)
	}
	return val, nil
}

func retrieve[K any, T service.Retrievable[K]](c *gin.Context, sql service.RetrieveSQL[T], scope *uuid.UUID) {
	retrieveAndTransform(c, sql, scope, func(t T) (T, error) { return t, nil })
}

func retrieveAndTransform[K any, T service.Retrievable[K]](c *gin.Context, sql service.RetrieveSQL[T], scope *uuid.UUID, transformer func(t T) (T, error)) {
	value, err := service.Retrieve(c.Request.Context(), sql, c.Param("id"), scope, transformer)
	respond(c, http.StatusOK, value, err)
}

func update[K any, T service.Updatable[K]](c *gin.Context, sql service.UpdateSQL[T], scope *uuid.UUID) {
	updateAndFinalize(c, sql, scope, func(id K, t T) error { return nil })
}

// updateOwned updates an org-owned resource while preserving its owner (org + created_by)
// from the existing row, so a partial body cannot move or orphan it.
func updateOwned[K any, T interface {
	service.Retrievable[K]
	service.Updatable[K]
	service.OrgOwned
}](c *gin.Context, retrieveSQL service.RetrieveSQL[T], updateSQL service.UpdateSQL[T]) {
	updateOwnedAndFinalize(c, retrieveSQL, updateSQL, func(id K, t T) error { return nil })
}

// updateOwnedScoped is updateOwned with an owner-or-admin gate: a non-admin may only edit a
// resource they created; an org admin or superadmin may edit any resource in the org.
func updateOwnedScoped[K any, T interface {
	service.Retrievable[K]
	service.Updatable[K]
	service.OrgOwned
}](c *gin.Context, retrieveSQL service.RetrieveSQL[T], updateSQL service.UpdateSQL[T]) {
	ac := authzOf(c)
	if !ac.IsOrgAdmin() {
		existing, err := service.Retrieve(c.Request.Context(), retrieveSQL, c.Param("id"), ac.OrgScope(), func(t T) (T, error) { return t, nil })
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		if _, ownerID := existing.Owner(); ownerID == nil || *ownerID != principalOf(c).ID {
			abort(c, http.StatusForbidden, "only the creator or an organization admin can edit this")
			return
		}
	}
	updateOwned(c, retrieveSQL, updateSQL)
}

func updateOwnedAndFinalize[K any, T interface {
	service.Retrievable[K]
	service.Updatable[K]
	service.OrgOwned
}](c *gin.Context, retrieveSQL service.RetrieveSQL[T], updateSQL service.UpdateSQL[T], finalizer func(id K, t T) error) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	value, err := service.UpdateOwned(c.Request.Context(), retrieveSQL, updateSQL, c.Param("id"), body, authzOf(c).OrgScope(), finalizer)
	respond(c, http.StatusOK, value, err)
}

func updateAndFinalize[K any, T service.Updatable[K]](c *gin.Context, sql service.UpdateSQL[T], scope *uuid.UUID, finalizer func(id K, t T) error) {
	value, err := service.UpdateFromReqBody(c.Request.Context(), sql, c.Param("id"), c.Request.Body, scope, finalizer)
	respond(c, http.StatusOK, value, err)
}

func deleteEntity[K any, T service.Retrievable[K]](c *gin.Context, sql service.DeleteSQL[T], scope *uuid.UUID) {
	deleteEntityAndFinalize(c, sql, scope, func(id K) error { return nil })
}

// deleteEntityScoped deletes with an org scope AND an owner scope ($3) — for resources where a
// regular member may only delete their own rows while an admin may delete any in the org.
func deleteEntityScoped[K any, T service.Retrievable[K]](c *gin.Context, sql service.DeleteSQL[T], scope, ownerScope *uuid.UUID) {
	err := service.DeleteScoped(c.Request.Context(), sql, c.Param("id"), scope, ownerScope, func(id K) error { return nil })
	respond(c, http.StatusNoContent, nil, err)
}

func deleteEntityAndFinalize[K any, T service.Retrievable[K]](c *gin.Context, sql service.DeleteSQL[T], scope *uuid.UUID, finalizer func(id K) error) {
	err := service.Delete(c.Request.Context(), sql, c.Param("id"), scope, finalizer)
	respond(c, http.StatusNoContent, nil, err)
}

// deleteEntityScopedAndFinalize deletes with an org scope AND an owner scope ($3, owner-or-admin),
// plus a finalizer — for resources (e.g. landing pages) where only the creator or an admin may delete.
func deleteEntityScopedAndFinalize[K any, T service.Retrievable[K]](c *gin.Context, sql service.DeleteSQL[T], scope, ownerScope *uuid.UUID, finalizer func(id K) error) {
	err := service.DeleteScoped(c.Request.Context(), sql, c.Param("id"), scope, ownerScope, finalizer)
	respond(c, http.StatusNoContent, nil, err)
}

// updateOwnedScopedAndFinalize is updateOwnedScoped (org scope + owner-or-admin check) plus a finalizer
// that receives the updated entity — used to react to a short URL's new target.
func updateOwnedScopedAndFinalize[K any, T interface {
	service.Retrievable[K]
	service.Updatable[K]
	service.OrgOwned
}](c *gin.Context, retrieveSQL service.RetrieveSQL[T], updateSQL service.UpdateSQL[T], finalizer func(id K, t T) error) {
	ac := authzOf(c)
	if !ac.IsOrgAdmin() {
		existing, err := service.Retrieve(c.Request.Context(), retrieveSQL, c.Param("id"), ac.OrgScope(), func(t T) (T, error) { return t, nil })
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		if _, ownerID := existing.Owner(); ownerID == nil || *ownerID != principalOf(c).ID {
			abort(c, http.StatusForbidden, "only the creator or an organization admin can edit this")
			return
		}
	}
	updateOwnedAndFinalize(c, retrieveSQL, updateSQL, finalizer)
}

func create[T service.Creatable](c *gin.Context, sql service.CreateSQL[T]) {
	value, err := service.CreateFromReqBody(c.Request.Context(), sql, c.Request.Body)
	respond(c, http.StatusCreated, value, err)
}

// createOwned stamps the active org and the creating user onto the new resource,
// overriding any client-supplied owner fields.
func createOwned[T interface {
	service.Creatable
	service.OrgOwned
}](c *gin.Context, sql service.CreateSQL[T]) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	value, err := service.CreateOwned(c.Request.Context(), sql, body, authzOf(c).OwnerOrg(), principalOf(c).UserID())
	respond(c, http.StatusCreated, value, err)
}

func respond(c *gin.Context, successStatus int, value any, err error) {
	if err != nil {
		slog.Warn("request failed", "error", err)
	}
	status, body := transport.Respond(successStatus, value, err)
	c.Header(contentTypeHeader, contentTypeJSON)
	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	c.String(status, body)
}

// enforceOrgLimit rejects creating one more of something when the owning org is at its plan cap.
// Ownerless context (e.g. a superadmin with no selected org) has no plan to enforce.
func enforceOrgLimit(ctx context.Context, org *uuid.UUID, limit func(entitlement.Entitlements) int, count func(context.Context, uuid.UUID) (int, error), what string) error {
	if org == nil {
		return nil
	}
	ent, err := entitlement.ForOrg(ctx, *org)
	if err != nil {
		return err
	}
	l := limit(ent)
	if entitlement.Unlimited(l) {
		return nil
	}
	n, err := count(ctx, *org)
	if err != nil {
		return err
	}
	if n >= l {
		return fmt.Errorf("%w: %s quota of %d reached for plan %d", service.ErrForbidden, what, l, ent.Plan)
	}
	return nil
}

func createLandingPage(c *gin.Context) {
	org := authzOf(c).OwnerOrg()
	if err := enforceOrgLimit(c.Request.Context(), org, func(e entitlement.Entitlements) int { return e.MaxLandingPages }, landingpage.CountForOrg, "landing-page"); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	content, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	page, err := landingpage.CreateLandingPage(c.Request.Context(), string(content), org, principalOf(c).UserID())
	respond(c, http.StatusCreated, page, err)
}

// withPageURL annotates a retrieved page with the public path to its baked static HTML (no
// I/O — the config now travels with the row, so reads need no store round-trip).
func withPageURL(p *landingpage.LandingPage) (*landingpage.LandingPage, error) {
	p.URL = ownerPageURL(p) // a private page: the owners' view path with a view token
	return p, nil
}

// previewPage bakes HTML from a posted template + config without persisting anything — the
// editor uses it to show a live preview of unsaved edits.
func previewPage(c *gin.Context) {
	var body struct {
		Template      string             `json:"template"`
		Configuration landingpage.Config `json:"configuration"`
		Lang          string             `json:"lang"` // which of the page's languages; "" = its default
		// Editing renders the editor's in-place editing marks and placeholders (never in published pages).
		Editing bool `json:"editing"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid preview request", service.ErrValidation))
		return
	}
	render := landingpage.GenerateLang
	if body.Editing {
		render = landingpage.GenerateEditing
	}
	html, err := render(&landingpage.LandingPage{Template: body.Template, Configuration: body.Configuration}, body.Lang)
	if err != nil {
		respond(c, http.StatusOK, nil, err) // maps ErrValidation -> 400
		return
	}
	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(html))
}

// uploadImage stores a multipart "file" image for the active org and returns its path.
func uploadImage(c *gin.Context) {
	org := authzOf(c).OwnerOrg()
	if org == nil {
		abort(c, http.StatusForbidden, "an active organization is required to upload images")
		return
	}
	fileHeader, content, ok := readUploadedFile(c, org)
	if !ok {
		return
	}
	processImageUpload(c, uploadedFile{Org: *org, Filename: fileHeader.Filename, Content: content})
}

// uploadOverhead is the room a multipart request needs around the file itself (boundaries, headers).
const uploadOverhead = 64 << 10

// readUploadedFile reads the multipart "file" field of an upload within the per-file limit of org's plan
// (nil: the platform ceiling): a request that is larger is refused (413) before its body is read
// (docs/UPLOADS.md). On failure it has responded and returns ok = false.
func readUploadedFile(c *gin.Context, org *uuid.UUID) (*multipart.FileHeader, []byte, bool) {
	maxMB, _, err := landingpage.UploadLimits(c.Request.Context(), org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return nil, nil, false
	}
	limit := int64(maxMB) * landingpage.MB
	if c.Request.ContentLength > limit+uploadOverhead {
		respond(c, http.StatusOK, nil, landingpage.CheckFileSize(c.Request.ContentLength-uploadOverhead, maxMB))
		return nil, nil, false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit+uploadOverhead)
	fileHeader, err := c.FormFile("file")
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) || strings.Contains(err.Error(), "request body too large") {
			respond(c, http.StatusOK, nil, fmt.Errorf("%w: this file is larger than your plan's %d MB per file", service.ErrTooLarge, maxMB))
			return nil, nil, false
		}
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: a multipart 'file' field is required", service.ErrValidation))
		return nil, nil, false
	}
	if err := landingpage.CheckFileSize(fileHeader.Size, maxMB); err != nil {
		respond(c, http.StatusOK, nil, err)
		return nil, nil, false
	}
	f, err := fileHeader.Open()
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to open uploaded file: %w", err))
		return nil, nil, false
	}
	defer func() { _ = f.Close() }()
	content, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read uploaded file: %w", err))
		return nil, nil, false
	}
	return fileHeader, content, true
}

// captureLandingPagePreview renders a preview card for a short link that points to a landing page,
// from the page's own content, and caches it under the link's key. Runs in a goroutine; panic-safe.
func captureLandingPagePreview(key string, pageID uuid.UUID, orgScope *uuid.UUID) {
	defer func() { _ = recover() }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := service.Retrieve(ctx, landingpage.RetrieveSQL, pageID.String(), orgScope,
		func(p *landingpage.LandingPage) (*landingpage.LandingPage, error) { return p, nil })
	if err != nil {
		slog.Debug("landing-page preview skipped", "page", pageID, "error", err)
		return
	}
	preview.CaptureLandingPage(ctx, key, p)
}

// refreshLandingPagePreviews re-renders the cached preview of every short link pointing at a page after
// its content changed (an editor save). Runs in a goroutine; panic-safe.
func refreshLandingPagePreviews(p *landingpage.LandingPage, orgScope *uuid.UUID) {
	defer func() { _ = recover() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	keys, err := shorturl.KeysForLandingPage(ctx, p.ID, orgScope)
	if err != nil || len(keys) == 0 {
		return
	}
	for _, key := range keys {
		preview.CaptureLandingPage(ctx, key, p)
	}
}

// forgetPreview drops a newly protected link's cached preview. Runs in a goroutine; panic-safe.
func forgetPreview(key string) {
	defer func() { _ = recover() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	preview.Forget(ctx, key)
}

func createShortURL(c *gin.Context) {
	requestBody, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	url, err := shorturl.CreateShortURL(c.Request.Context(), requestBody, authzOf(c).OwnerOrg(), principalOf(c).UserID())
	// Build the link's preview card in the background so a shared link shows a thumbnail: a landing-page
	// link renders a card from the page's own content; a plain-target link fetches the target's OG tags.
	if err == nil && url != nil && !url.HasPassword { // a protected link gets no target preview
		orgScope := authzOf(c).OrgScope()
		switch {
		case url.LandingPageID != nil:
			go captureLandingPagePreview(url.Key, *url.LandingPageID, orgScope)
		case url.Target != "":
			go preview.Capture(url.Key, url.Target)
		}
		publishLinkEvent(c, notify.TypeLinkCreated, url, nil)
	}
	respond(c, http.StatusCreated, url, err)
}

// claimShortURLs assigns the caller's guest ("quick shorten") links — created ownerless before they
// signed in and tracked in the browser — to their active org. Only still-ownerless links are
// claimed; the keys (and any clicks already collected) are preserved. Not quota-gated: these links
// already exist, so claiming them never fails on the plan's short-URL cap.
func claimShortURLs(c *gin.Context) {
	var body struct {
		Keys []string `json:"keys"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: keys are required", service.ErrValidation))
		return
	}
	org := authzOf(c).OwnerOrg()
	if org == nil {
		abort(c, http.StatusForbidden, "an active organization is required")
		return
	}
	var uid uuid.UUID
	if id := principalOf(c).UserID(); id != nil {
		uid = *id
	}
	n, err := shorturl.ClaimOwnerless(c.Request.Context(), body.Keys, *org, uid)
	respond(c, http.StatusOK, gin.H{"claimed": n}, err)
}

// moveShortURLsCampaign reassigns links to a campaign (or detaches them, campaignId omitted/empty)
// within the caller's org. The target campaign must belong to the org; a regular member may only
// move their own links, an admin any. Returns how many were moved.
func moveShortURLsCampaign(c *gin.Context) {
	var body struct {
		Keys       []string `json:"keys"`
		CampaignID *string  `json:"campaignId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: keys are required", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	var campID *uuid.UUID
	if body.CampaignID != nil && strings.TrimSpace(*body.CampaignID) != "" {
		cid, err := uuid.FromString(strings.TrimSpace(*body.CampaignID))
		if err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid campaignId", service.ErrValidation))
			return
		}
		// The target campaign must belong to the caller's org (can't move links into another org's).
		if _, err := service.Retrieve(ctx, campaign.RetrieveSQL, cid.String(), authzOf(c).OrgScope(),
			func(x *campaign.Campaign) (*campaign.Campaign, error) { return x, nil }); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		campID = &cid
	}
	n, err := shorturl.MoveToCampaign(ctx, body.Keys, campID, authzOf(c).OrgScope(), authzOf(c).AdminOrOwnerScope())
	respond(c, http.StatusOK, gin.H{"moved": n}, err)
}

// shortURLStats returns click statistics for a short URL owned by the active org, as JSON
// (default, for charts) or CSV (?format=csv, for download). Only members of the owning org
// may read them — the ownership check reuses the org-scoped retrieve.
func shortURLStats(c *gin.Context) {
	key := c.Param("id")
	ctx := c.Request.Context()
	su, err := service.Retrieve(ctx, shorturl.RetrieveSQL, key, authzOf(c).OrgScope(),
		func(u *shorturl.ShortURL) (*shorturl.ShortURL, error) { return u, nil })
	if err != nil {
		respond(c, http.StatusOK, nil, err) // 404 if not owned by the active org / not found
		return
	}
	// Enforce the plan SERVER-SIDE (the UI gate alone is bypassable via the API): the series start at the
	// org's history limit (statsHistoryDays) and detail above its statsLevel is stripped. Superadmin and
	// personal links are ungated.
	level, since, cities := 3, time.Time{}, true
	if !authzOf(c).IsSuperadmin() && su.OrganizationID != nil {
		if ent, e := entitlement.ForOrg(ctx, *su.OrganizationID); e == nil {
			level, cities = ent.StatsLevel, ent.CityStats
			if !entitlement.Unlimited(ent.StatsHistoryDays) {
				since = time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -ent.StatsHistoryDays)
			}
		}
	}
	st, err := stats.Retrieve(ctx, key, since)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	gateStats(st, level, cities)
	if c.Query("format") == "csv" {
		data, err := stats.CSV(st)
		if err != nil {
			respond(c, http.StatusInternalServerError, nil, err)
			return
		}
		c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="stats-%s.csv"`, key))
		c.Data(http.StatusOK, "text/csv; charset=utf-8", []byte(data))
		return
	}
	respond(c, http.StatusOK, st, nil)
}

// maxSummaryKeys bounds ?keys= on /stats/summary.
const maxSummaryKeys = 200

// statsSummary serves GET /stats/summary for org (nil = the whole platform, superadmin only). The org's
// plan sets the depth (statsLevel) and how far back it may look (statsHistoryDays); a superadmin sees all.
// statsQuery reads the scope, range and time zone shared by /stats/summary and /stats/export, and the
// caller's stats depth (plan statsLevel, or 3 for a superadmin / the platform view). ok=false: the response
// was written.
func statsQuery(c *gin.Context, org *uuid.UUID) (q stats.SummaryQuery, level int, ok bool) {
	from, to, loc, err := stats.ParseRange(c.Query("from"), c.Query("to"), c.Query("tz"))
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return q, 0, false
	}
	scope, ok := statsScope(c, org)
	if !ok {
		return q, 0, false
	}
	q = stats.SummaryQuery{Scope: scope, From: from, To: to, Loc: loc, HistoryDays: -1}
	level, q.QRStats, q.CityStats = 3, true, true
	if org != nil && !authzOf(c).IsSuperadmin() {
		ent, err := entitlement.ForOrg(c.Request.Context(), *org)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return q, 0, false
		}
		level, q.HistoryDays, q.QRStats, q.CityStats = ent.StatsLevel, ent.StatsHistoryDays, ent.QRStats, ent.CityStats
	}
	return q, level, true
}

// errNoCityStats refuses a request that asks for cities (a city filter or series) on a plan without the
// cityStats switch: 403, the usual plan refusal.
var errNoCityStats = fmt.Errorf("%w: city statistics are not available on your plan", service.ErrForbidden)

// statsFilters reads the drill-down filters (?filter=dim:value, repeated; docs/ANALYTICS.md) into s. An
// unknown dimension or a malformed filter is a 400; filters need the breakdowns, so statsLevel 3 (403
// below), and a city filter the cityStats switch (403 without). ok=false: the response was written.
func statsFilters(c *gin.Context, s *stats.Scope, level int, cities bool) bool {
	f, err := stats.ParseFilters(c.QueryArray("filter"))
	if err != nil {
		abort(c, http.StatusBadRequest, err.Error())
		return false
	}
	if len(f) > 0 && level < 3 {
		abort(c, http.StatusForbidden, "your plan's statistics do not include filtering by breakdowns")
		return false
	}
	if len(f[stats.DimCity]) > 0 && !cities {
		respond(c, http.StatusOK, nil, errNoCityStats)
		return false
	}
	s.Filters = f
	return true
}

// statsScope reads the narrowing of a stats scope: ?campaign=<uuid>|none and ?keys=a,b (at most
// maxSummaryKeys), within org (nil = the platform).
func statsScope(c *gin.Context, org *uuid.UUID) (stats.Scope, bool) {
	s := stats.Scope{OrgID: org}
	switch camp := c.Query("campaign"); camp {
	case "":
	case "none":
		s.NoCampaign = true
	default:
		id, err := uuid.FromString(camp)
		if err != nil {
			abort(c, http.StatusBadRequest, "campaign must be a UUID or 'none'")
			return s, false
		}
		s.CampaignID = &id
	}
	if keys := strings.TrimSpace(c.Query("keys")); keys != "" {
		s.Keys = strings.Split(keys, ",")
		if len(s.Keys) > maxSummaryKeys {
			abort(c, http.StatusBadRequest, fmt.Sprintf("at most %d keys", maxSummaryKeys))
			return s, false
		}
	}
	return s, true
}

// statsTotals returns every link of the scope (as /stats/summary's) with its human clicks, in one call
// (stats.Counts, one query): for link lists. "totals" is the lifetime count GET /shorturls/:id/stats reports
// as total (plan statsLevel 1; below it an empty map, as the per-link endpoint reports 0); "today" and
// "hour" are the clicks since the start of the UTC day / hour, the click-limit windows, sent only to a plan
// with daily (statsLevel 2) / hourly (3) stats, like the Analytics series (gateStats). "limits" holds the
// click-limit use of the links that have a limit: it is the link's own setting, not a statistic, so every
// plan gets it for every period with a limit. A superadmin (and the platform view) sees everything.
func statsTotals(c *gin.Context, org *uuid.UUID) {
	scope, ok := statsScope(c, org)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	level := 3
	if org != nil && !authzOf(c).IsSuperadmin() {
		ent, err := entitlement.ForOrg(ctx, *org)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		level = ent.StatsLevel
	}
	counts, err := stats.Counts(ctx, scope)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	totals, limits := map[string]int{}, map[string]stats.LimitUsage{}
	out := gin.H{"totals": totals, "limits": limits}
	var today, hour map[string]int
	if level >= 2 {
		today = map[string]int{}
		out["today"] = today
	}
	if level >= 3 {
		hour = map[string]int{}
		out["hour"] = hour
	}
	for key, n := range counts {
		if level >= 1 {
			totals[key] = n.Total
		}
		if today != nil {
			today[key] = n.Today
		}
		if hour != nil {
			hour[key] = n.Hour
		}
		if n.Limits.Any() {
			limits[key] = n.Limits
		}
	}
	respond(c, http.StatusOK, out, nil)
}

func statsSummary(c *gin.Context, org *uuid.UUID) {
	q, level, ok := statsQuery(c, org)
	if !ok || !statsFilters(c, &q.Scope, level, q.CityStats) {
		return
	}
	if top, err := strconv.Atoi(c.Query("top")); err == nil && top > 0 {
		q.TopLinks = min(top, 1000)
	}
	// one breakdown over time (level 3; below it the summary has no series, as it has no breakdowns)
	if dim := c.Query("series"); dim != "" {
		if !stats.IsDim(dim) {
			abort(c, http.StatusBadRequest, fmt.Sprintf("unknown series dimension %q", dim))
			return
		}
		if dim == stats.DimCity && !q.CityStats {
			respond(c, http.StatusOK, nil, errNoCityStats)
			return
		}
		q.Series = dim
		if n, err := strconv.Atoi(c.Query("seriesTop")); err == nil {
			q.SeriesTop = n
		}
	}
	out, err := stats.Summarize(c.Request.Context(), q, level)
	respond(c, http.StatusOK, out, err)
}

// statsScopeRoute registers a GET stats route scoped like /stats/summary: the active org, or the whole
// platform with ?platform=1 (superadmin); a superadmin without a selected org must say which.
func statsScopeRoute(router gin.IRoutes, path string, handle func(c *gin.Context, org *uuid.UUID)) {
	router.GET(path, func(c *gin.Context) {
		if c.Query("platform") == "1" {
			if requireSuperadmin(c) {
				handle(c, nil)
			}
			return
		}
		if !requireActiveOrg(c) {
			return
		}
		org := authzOf(c).OrgID
		if org == nil {
			abort(c, http.StatusBadRequest, "select an organization ("+orgIDHeader+") or ask for platform=1")
			return
		}
		handle(c, org)
	})
}

// gateStats strips detail above a plan's stats depth: 0 none, 1 total, 2 +daily, 3 +hourly/geo.
func gateStats(st *stats.Stats, level int, cities bool) {
	if !cities || len(st.ByCity) == 0 {
		st.ByCity = nil // the Cities breakdown is the plan's cityStats switch, at any level
	}
	if level < 3 {
		st.ByHour, st.ByHourDate, st.ByAgent, st.ByCountry = nil, nil, nil, nil
	}
	if level < 2 {
		st.ByDay = nil
	}
	if level < 1 {
		st.Total, st.Bots = 0, 0 // a plan without stats sees no counts at all
	}
}

// refreshShortURLPreview re-captures the automatic preview of a link the active org owns — a landing-page
// link's card from the page's content, a plain link's from its target's Open Graph tags — and returns
// the fresh effective preview (the owner's overrides still win).
func refreshShortURLPreview(c *gin.Context) {
	su, ok := retrieveShortURLInOrg(c)
	if !ok {
		return
	}
	if err := recaptureShortURLPreview(c, su); err != nil {
		respond(c, http.StatusOK, preview.Meta{}, err)
		return
	}
	m, _ := preview.Load(c.Request.Context(), su.Key)
	respond(c, http.StatusOK, m, nil)
}

// shortURLPreviews returns cached previews for the requested keys (?keys=a,b,c), scoped to the org.
func shortURLPreviews(c *gin.Context) {
	var keys []string
	for _, k := range strings.Split(c.Query("keys"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			keys = append(keys, k)
		}
		if len(keys) >= 500 { // sanity cap
			break
		}
	}
	previews, err := preview.LoadMany(c.Request.Context(), keys, authzOf(c).OrgScope())
	respond(c, http.StatusOK, previews, err)
}

// retrieveShortURLInOrg returns the short URL if the caller can access it in the active org
// (404 via respond otherwise). Used by the QR endpoints to gate access to a link.
func retrieveShortURLInOrg(c *gin.Context) (*shorturl.ShortURL, bool) {
	return retrieveShortURLInOrgByID(c, c.Param("id"))
}

// retrieveShortURLInOrgByID is retrieveShortURLInOrg of the link id (key or id).
func retrieveShortURLInOrgByID(c *gin.Context, id string) (*shorturl.ShortURL, bool) {
	su, err := service.Retrieve(c.Request.Context(), shorturl.RetrieveSQL, id, authzOf(c).OrgScope(),
		func(u *shorturl.ShortURL) (*shorturl.ShortURL, error) { return u, nil })
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return nil, false
	}
	return su, true
}

// getShortURLQR returns the saved QR design for a link (any member of its org).
func getShortURLQR(c *gin.Context) {
	su, ok := retrieveShortURLInOrg(c)
	if !ok {
		return
	}
	cfg, err := shorturl.GetQR(c.Request.Context(), su.Key)
	respond(c, http.StatusOK, cfg, err)
}

// setShortURLQR saves the QR design for a link (owner or org admin only).
func setShortURLQR(c *gin.Context) {
	su, ok := editableShortURLQR(c)
	if !ok {
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	if err := checkBrandedQR(c, su, body); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respond(c, http.StatusOK, nil, shorturl.SetQR(c.Request.Context(), su.Key, body))
}

// editableShortURLQR loads a link of the active org whose QR codes the caller may change: its creator or
// an org admin. It has already responded when it returns false.
func editableShortURLQR(c *gin.Context) (*shorturl.ShortURL, bool) {
	su, ok := retrieveShortURLInOrg(c)
	if !ok {
		return nil, false
	}
	if !authzOf(c).IsOrgAdmin() {
		if _, ownerID := su.Owner(); ownerID == nil || *ownerID != principalOf(c).ID {
			abort(c, http.StatusForbidden, "only the creator or an organization admin can change the QR codes")
			return nil, false
		}
	}
	return su, true
}

// checkBrandedQR: a plain QR is free; a BRANDED QR (center logo) is a plan feature. Gates org-owned links
// on customQR (personal links and superadmins are not gated).
func checkBrandedQR(c *gin.Context, su *shorturl.ShortURL, config []byte) error {
	if !qrHasLogo(config) || authzOf(c).IsSuperadmin() || su.OrganizationID == nil {
		return nil
	}
	ent, err := entitlement.ForOrg(c.Request.Context(), *su.OrganizationID)
	if err != nil {
		return err
	}
	if !ent.CustomQR {
		return fmt.Errorf("%w: a branded QR (logo) is not available on plan %d", service.ErrForbidden, ent.Plan)
	}
	return nil
}

// qrCodeBody is the body of POST/PUT /shorturls/:id/qrcodes. Config is the design (JSON object).
type qrCodeBody struct {
	Ref    string          `json:"ref"`
	Name   *string         `json:"name"`
	Config json.RawMessage `json:"config"`
}

func listShortURLQRCodes(c *gin.Context) {
	su, ok := retrieveShortURLInOrg(c)
	if !ok {
		return
	}
	list, err := shorturl.ListQRCodes(c.Request.Context(), su.Key)
	respond(c, http.StatusOK, list, err)
}

// createShortURLQRCode adds a QR code to a link, within the plan's maxQRCodesPerLink and customQRRefs
// (superadmins and personal links are not limited).
func createShortURLQRCode(c *gin.Context) {
	su, ok := editableShortURLQR(c)
	if !ok {
		return
	}
	var body qrCodeBody
	if err := c.ShouldBindJSON(&body); err != nil {
		abort(c, http.StatusBadRequest, "invalid QR code: "+err.Error())
		return
	}
	ctx := c.Request.Context()
	if err := checkBrandedQR(c, su, body.Config); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	customRefs := true // personal links and superadmins are not limited
	if su.OrganizationID != nil && !authzOf(c).IsSuperadmin() {
		ent, err := entitlement.ForOrg(ctx, *su.OrganizationID)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		customRefs = ent.CustomQRRefs
		if !entitlement.Unlimited(ent.MaxQRCodesPerLink) {
			n, err := shorturl.CountQRCodes(ctx, su.Key)
			if err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
			if n >= ent.MaxQRCodesPerLink {
				respond(c, http.StatusOK, nil, fmt.Errorf("%w: QR codes per link quota of %d reached for plan %d",
					service.ErrForbidden, ent.MaxQRCodesPerLink, ent.Plan))
				return
			}
		}
	}
	name := ""
	if body.Name != nil {
		name = *body.Name
	}
	q, err := shorturl.CreateQRCode(ctx, su.Key, body.Ref, name, body.Config, customRefs)
	respond(c, http.StatusCreated, q, err)
}

func updateShortURLQRCode(c *gin.Context) {
	su, ok := editableShortURLQR(c)
	if !ok {
		return
	}
	var body qrCodeBody
	if err := c.ShouldBindJSON(&body); err != nil {
		abort(c, http.StatusBadRequest, "invalid QR code: "+err.Error())
		return
	}
	if err := checkBrandedQR(c, su, body.Config); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	var cfg []byte
	if len(body.Config) > 0 {
		cfg = body.Config
	}
	q, err := shorturl.UpdateQRCode(c.Request.Context(), su.Key, c.Param("ref"), body.Name, cfg)
	respond(c, http.StatusOK, q, err)
}

func deleteShortURLQRCode(c *gin.Context) {
	su, ok := editableShortURLQR(c)
	if !ok {
		return
	}
	respond(c, http.StatusNoContent, nil, shorturl.DeleteQRCode(c.Request.Context(), su.Key, c.Param("ref")))
}

// qrHasLogo reports whether a QR design embeds a center logo/image — the "branded" signal.
func qrHasLogo(config []byte) bool {
	var m map[string]any
	if json.Unmarshal(config, &m) != nil {
		return false
	}
	for _, k := range []string{"logo", "image"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return true
		}
	}
	return false
}

// resolveShortURLTarget returns the onward target for an interstitial landing page's CTA. Public:
// the entry key rides on the redirect to the page, whose CTA/splash fetches its destination here.
// Empty target = no onward step (hide the CTA); 404 = unknown key.
//
// A password-protected link reveals its target only with a valid unlock token (?u=, which the redirect
// appends for the page after the visitor unlocked the link) — otherwise the lookup would bypass the
// password.
func resolveShortURLTarget(c *gin.Context) {
	key := c.Param("id")
	target, found, err := shorturl.OnwardTarget(c.Request.Context(), key, c.Request.URL.Query())
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, err)
		return
	}
	if !found {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: short URL", service.ErrNotFound))
		return
	}
	if target != "" {
		lock, err := shorturl.PasswordLock(c.Request.Context(), key)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		if lock.Hash != "" && !linkpassword.Verify(c.Query("u"), key, lock.Version, time.Now()) {
			abort(c, http.StatusForbidden, "this link is password-protected")
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"target": target})
}

// setShortURLLandingPage attaches or detaches the landing page a link resolves to (owner or org
// admin only). Body: {"landingPageId": "<uuid>"} to attach, {"landingPageId": null} to detach.
func setShortURLLandingPage(c *gin.Context) {
	su, ok := retrieveShortURLInOrg(c)
	if !ok {
		return
	}
	if !authzOf(c).IsOrgAdmin() {
		if _, ownerID := su.Owner(); ownerID == nil || *ownerID != principalOf(c).ID {
			abort(c, http.StatusForbidden, "only the creator or an organization admin can change this link's page")
			return
		}
	}
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	var body struct {
		LandingPageID *uuid.UUID `json:"landingPageId"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: %w", service.ErrInvalidInput, err))
		return
	}
	if body.LandingPageID != nil {
		if err := shorturl.ValidateLandingPage(c.Request.Context(), *body.LandingPageID, authzOf(c).OrgScope()); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
	}
	respond(c, http.StatusOK, nil, shorturl.SetLandingPage(c.Request.Context(), su.Key, body.LandingPageID))
}

// setShortURLRouter attaches or detaches the router a link resolves through (owner or org admin
// only). Body: {"routerId": "<uuid>"} to attach, {"routerId": null} to detach. A transparent
// station: the link evaluates the router per request instead of redirecting to a fixed target.
func setShortURLRouter(c *gin.Context) {
	su, ok := retrieveShortURLInOrg(c)
	if !ok {
		return
	}
	if !authzOf(c).IsOrgAdmin() {
		if _, ownerID := su.Owner(); ownerID == nil || *ownerID != principalOf(c).ID {
			abort(c, http.StatusForbidden, "only the creator or an organization admin can change this link's router")
			return
		}
	}
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	var body struct {
		RouterID *uuid.UUID `json:"routerId"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: %w", service.ErrInvalidInput, err))
		return
	}
	if body.RouterID != nil {
		if _, err := routersvc.GetRouter(c.Request.Context(), body.RouterID.String(), authzOf(c).OrgScope()); err != nil {
			respond(c, http.StatusOK, nil, err) // router not in the caller's org -> 404
			return
		}
	}
	respond(c, http.StatusOK, nil, shorturl.SetRouter(c.Request.Context(), su.Key, body.RouterID))
}

// --- routers (P2: a page-less decision graph of short-URL targets) ---

// gatherRouterTargets collects the short-URL keys a router references (branch targets + default).
func gatherRouterTargets(r *routersvc.Router) []string {
	var keys []string
	for _, b := range r.Branches {
		if b.TargetKey != nil && *b.TargetKey != "" {
			keys = append(keys, *b.TargetKey)
		}
	}
	if r.DefaultTargetKey != nil && *r.DefaultTargetKey != "" {
		keys = append(keys, *r.DefaultTargetKey)
	}
	return keys
}

// parseRouterBody reads a router payload and confirms its targets are the caller's own short URLs
// (screened + tracked; no cross-org routing). Responds + returns false on any problem.
func parseRouterBody(c *gin.Context) (*routersvc.Router, bool) {
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return nil, false
	}
	var r routersvc.Router
	if err := json.Unmarshal(raw, &r); err != nil {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: %w", service.ErrInvalidInput, err))
		return nil, false
	}
	if err := shorturl.ValidateKeysInOrg(c.Request.Context(), gatherRouterTargets(&r), authzOf(c).OrgScope()); err != nil {
		respond(c, http.StatusOK, nil, err)
		return nil, false
	}
	return &r, true
}

func createRouter(c *gin.Context) {
	r, ok := parseRouterBody(c)
	if !ok {
		return
	}
	created, err := routersvc.CreateRouter(c.Request.Context(), r, authzOf(c).OwnerOrg(), principalOf(c).UserID())
	respond(c, http.StatusCreated, created, err)
}

func listRouters(c *gin.Context) {
	scope, ok := listScope(c)
	if !ok {
		return
	}
	routers, err := routersvc.ListRouters(c.Request.Context(), scope)
	respond(c, http.StatusOK, routers, err)
}

func getRouter(c *gin.Context) {
	r, err := routersvc.GetRouter(c.Request.Context(), c.Param("id"), authzOf(c).OrgScope())
	respond(c, http.StatusOK, r, err)
}

// routerOwnerOrAdmin loads the router in the org and enforces that a non-admin edits only their own.
func routerOwnerOrAdmin(c *gin.Context) bool {
	existing, err := routersvc.GetRouter(c.Request.Context(), c.Param("id"), authzOf(c).OrgScope())
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return false
	}
	if !authzOf(c).IsOrgAdmin() {
		if _, ownerID := existing.Owner(); ownerID == nil || *ownerID != principalOf(c).ID {
			abort(c, http.StatusForbidden, "only the creator or an organization admin can change this router")
			return false
		}
	}
	return true
}

func updateRouter(c *gin.Context) {
	if !routerOwnerOrAdmin(c) {
		return
	}
	r, ok := parseRouterBody(c)
	if !ok {
		return
	}
	updated, err := routersvc.UpdateRouter(c.Request.Context(), c.Param("id"), r, authzOf(c).OrgScope())
	respond(c, http.StatusOK, updated, err)
}

func deleteRouter(c *gin.Context) {
	if !routerOwnerOrAdmin(c) {
		return
	}
	respond(c, http.StatusNoContent, nil, routersvc.DeleteRouter(c.Request.Context(), c.Param("id"), authzOf(c).OrgScope()))
}

func identityPage(p *landingpage.LandingPage) (*landingpage.LandingPage, error) { return p, nil }

const formThanksHTML = `<!doctype html><html lang="en"><head><meta charset="utf-8">` +
	`<meta name="viewport" content="width=device-width, initial-scale=1"><title>Thanks</title>` +
	`<style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;` +
	`font-family:system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;background:#f6f7f9;color:#15171c}` +
	`.c{text-align:center;padding:40px}.c h1{font-size:24px;margin:0 0 6px}.c p{opacity:.7}</style></head>` +
	`<body><div class="c"><h1>Thank you! 🎉</h1><p>Your response has been recorded.</p></div></body></html>`

const formErrorHTML = `<!doctype html><html lang="en"><head><meta charset="utf-8">` +
	`<meta name="viewport" content="width=device-width, initial-scale=1"><title>Couldn't submit</title>` +
	`<style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;` +
	`font-family:system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;background:#f6f7f9;color:#15171c}` +
	`.c{text-align:center;padding:40px}.c h1{font-size:24px;margin:0 0 6px}.c p{opacity:.7}</style></head>` +
	`<body><div class="c"><h1>Something went wrong</h1><p>Your response couldn't be delivered. Please try again later.</p></div></body></html>`

// resolvePageButtons returns a page's action buttons (label + public short URL), sourced from its
// attached router. Public: the baked page fetches this by its own id to render buttons live, so
// changing the router needs no re-bake.
func resolvePageButtons(c *gin.Context) {
	page, err := service.Retrieve(c.Request.Context(), landingpage.RetrieveSQL, c.Param("id"), nil, identityPage)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	type button struct {
		Label string `json:"label"`
		Href  string `json:"href"`
	}
	buttons := []button{}
	if page.RouterID != nil {
		if r, err := routersvc.GetRouter(c.Request.Context(), page.RouterID.String(), nil); err == nil {
			base := shortURLBase(c)
			// Evaluate each branch's condition against this visitor so a button shows only to those
			// it targets (e.g. an "iPhone" button appears only on iOS).
			rc := routing.BuildContext(c.Request.Context(), c.Request.UserAgent(), c.ClientIP(), c.GetHeader("Accept-Language"), time.Now())
			for _, b := range routersvc.MatchingBranches(r, rc) {
				// tagged as an exit of this page (the redirect consumes the tag, docs/FLOWS.md)
				buttons = append(buttons, button{Label: b.Label, Href: base + "/" + *b.TargetKey + "?" + stats.FromParam + "=p." + page.ID.String()})
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"buttons": buttons})
}

// setPageRouter attaches or detaches the router a page sources its buttons from (owner or org admin
// only). Body: {"routerId": "<uuid>"} to attach, {"routerId": null} to detach.
func setPageRouter(c *gin.Context) {
	page, err := service.Retrieve(c.Request.Context(), landingpage.RetrieveSQL, c.Param("id"), authzOf(c).OrgScope(), identityPage)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if !authzOf(c).IsOrgAdmin() {
		if _, ownerID := page.Owner(); ownerID == nil || *ownerID != principalOf(c).ID {
			abort(c, http.StatusForbidden, "only the creator or an organization admin can change this page's router")
			return
		}
	}
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, fmt.Errorf("failed to read request body: %w", err))
		return
	}
	var body struct {
		RouterID *uuid.UUID `json:"routerId"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: %w", service.ErrInvalidInput, err))
		return
	}
	if body.RouterID != nil {
		if _, err := routersvc.GetRouter(c.Request.Context(), body.RouterID.String(), authzOf(c).OrgScope()); err != nil {
			respond(c, http.StatusOK, nil, err) // router not in the caller's org -> 404
			return
		}
	}
	respond(c, http.StatusOK, nil, landingpage.SetRouter(c.Request.Context(), page.ID.String(), body.RouterID, authzOf(c).OrgScope()))
}

// createOrganization is the "0 memberships → create mine" path: any authenticated user
// may create an org and becomes its admin (org + membership in one transaction).
func createOrganization(c *gin.Context) {
	var body struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Name == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: name is required", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	uid := principalOf(c).ID
	if !authzOf(c).IsSuperadmin() {
		if err := orgCreateLimitErr(ctx, uid); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
	}
	org, err := tenant.CreateOrganizationWithOwner(ctx, body.Name, uid)
	respond(c, http.StatusCreated, org, err)
}

// orgCreateLimitErr returns ErrForbidden if uid is at their per-user organization-creation limit
// (maxOwnedOrganizations, resolved from their personal bundle). How many orgs a user may create is a
// PER-USER entitlement, not an org one. Returns nil when under the limit or unlimited.
func orgCreateLimitErr(ctx context.Context, uid uuid.UUID) error {
	ent, err := entitlement.ForCustomer(ctx, uid)
	if err != nil {
		return err
	}
	if entitlement.Unlimited(ent.MaxOwnedOrganizations) {
		return nil
	}
	n, err := membership.CountAdminFor(ctx, uid)
	if err != nil {
		return err
	}
	if n >= ent.MaxOwnedOrganizations {
		return fmt.Errorf("%w: you can create at most %d organizations on your plan", service.ErrForbidden, ent.MaxOwnedOrganizations)
	}
	return nil
}

// orgEntitlements returns the capabilities unlocked by the organization's current plan.
func orgEntitlements(c *gin.Context, orgID uuid.UUID) {
	ent, err := entitlement.ForOrg(c.Request.Context(), orgID)
	respond(c, http.StatusOK, ent, err)
}

// orgUsage answers GET /organizations/:id/usage.
func orgUsage(c *gin.Context, orgID uuid.UUID) {
	var campaign *uuid.UUID
	if q := c.Query("campaign"); q != "" {
		id, err := uuid.FromString(q)
		if err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: %q is not a valid campaign id", service.ErrValidation, q))
			return
		}
		campaign = &id
	}
	u, err := usage.ForOrg(c.Request.Context(), orgID, campaign)
	if u != nil {
		// a superadmin administers every organization, member of it or not (no "Ask an admin" for them)
		role, _ := orgRoleOf(c, orgID)
		u.IsAdmin = authzOf(c).IsSuperadmin() || role == membership.RoleAdmin
	}
	respond(c, http.StatusOK, u, err)
}

// setOrgPlan changes an organization's plan level (superadmin only; customers go through billing
// checkout) and returns the resulting entitlements. Repoints
// the org's override bundle at the new tier default so inherited capabilities follow.
func setOrgPlan(c *gin.Context, orgID uuid.UUID) {
	var body struct {
		Plan int `json:"plan"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: plan is required", service.ErrValidation))
		return
	}
	ent, err := entitlement.ChangeOrgPlan(c.Request.Context(), orgID, body.Plan)
	respond(c, http.StatusOK, ent, err)
}

// listAdminUsers returns all accounts (optionally ?status=) for the superadmin Users screen.
func listAdminUsers(c *gin.Context) {
	users, err := customer.ListForAdmin(c.Request.Context(), strings.TrimSpace(c.Query("status")))
	respond(c, http.StatusOK, users, err)
}

// listAdminOrgs returns all organizations (optionally ?status=) for superadmin moderation.
func listAdminOrgs(c *gin.Context) {
	orgs, err := organization.ListForAdmin(c.Request.Context(), strings.TrimSpace(c.Query("status")))
	respond(c, http.StatusOK, orgs, err)
}

// setCustomerStatus / setOrgStatus block, unblock (→ active) or cancel an account/org and record a
// moderation note. Superadmin only (gated at the route).
func setCustomerStatus(c *gin.Context, cid uuid.UUID) {
	var body struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: status is required", service.ErrValidation))
		return
	}
	note := strings.TrimSpace(body.Note)
	err := customer.SetStatus(c.Request.Context(), cid, utils.Status(body.Status), note)
	respond(c, http.StatusOK, gin.H{"status": body.Status, "note": note}, err)
}

func setOrgStatus(c *gin.Context, orgID uuid.UUID) {
	var body struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: status is required", service.ErrValidation))
		return
	}
	note := strings.TrimSpace(body.Note)
	err := organization.SetStatus(c.Request.Context(), orgID, utils.Status(body.Status), note)
	respond(c, http.StatusOK, gin.H{"status": body.Status, "note": note}, err)
}

// deleteOrganization cascade-deletes an org (content + the org) and re-homes any stranded member.
// Guard: a non-superadmin may not delete an org under moderation (blocked/cancelled) — that would
// erase the moderation record and let an abuser escape a manual org block.
func deleteOrganization(c *gin.Context, orgID uuid.UUID) {
	ctx := c.Request.Context()
	if !authzOf(c).IsSuperadmin() {
		status, _, err := organization.StatusOf(ctx, orgID)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		if status != utils.StatusActive {
			respond(c, http.StatusForbidden, nil, fmt.Errorf("%w: an organization under moderation can only be removed by a platform admin", service.ErrForbidden))
			return
		}
	}
	uploads, err := landingpage.UploadKeys(ctx, orgID) // their rows go with the organization; the files after it
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	healed, err := tenant.DeleteCascade(ctx, orgID)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	landingpage.DeleteStored(ctx, uploads)
	// the notification module keeps its own data (no FK to the organization): drop it too
	if err := notify.DeleteOrg(ctx, orgID); err != nil {
		slog.Warn("failed to delete the organization's notification data", "org", orgID, "error", err)
	}
	// If the acting user was re-homed, hand back their new org so the UI can switch to it.
	var newOrgID *uuid.UUID
	uid := principalOf(c).ID
	for _, h := range healed {
		if h.CustomerID == uid {
			id := h.NewOrgID
			newOrgID = &id
		}
	}
	respond(c, http.StatusOK, gin.H{"rehomed": len(healed), "newOrgId": newOrgID}, nil)
}

// moveOrgContent re-parents sourceID's content into a target org — either an existing one the caller
// administers (targetOrgId) or a new one created inline (newOrgName, which counts against the
// caller's org-creation limit).
func moveOrgContent(c *gin.Context, sourceID uuid.UUID) {
	var body struct {
		TargetOrgID string `json:"targetOrgId"`
		NewOrgName  string `json:"newOrgName"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: targetOrgId or newOrgName is required", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	uid := principalOf(c).ID

	var targetID uuid.UUID
	switch {
	case strings.TrimSpace(body.NewOrgName) != "":
		if !authzOf(c).IsSuperadmin() {
			if err := orgCreateLimitErr(ctx, uid); err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
		}
		org, err := tenant.CreateOrganizationWithOwner(ctx, strings.TrimSpace(body.NewOrgName), uid)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		targetID = org.ID
	case strings.TrimSpace(body.TargetOrgID) != "":
		id, err := uuid.FromString(strings.TrimSpace(body.TargetOrgID))
		if err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid targetOrgId", service.ErrValidation))
			return
		}
		if !requireOrgAdmin(c, id) { // you must administer the destination too
			return
		}
		targetID = id
	default:
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: targetOrgId or newOrgName is required", service.ErrValidation))
		return
	}

	counts, err := tenant.MoveContent(ctx, sourceID, targetID)
	respond(c, http.StatusOK, gin.H{"targetOrgId": targetID, "moved": counts}, err)
}

func setOrgExpectedCountry(c *gin.Context, orgID uuid.UUID) {
	var body struct {
		ExpectedCountry string `json:"expectedCountry"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: expectedCountry is required", service.ErrValidation))
		return
	}
	code := strings.ToUpper(strings.TrimSpace(body.ExpectedCountry))
	err := organization.SetExpectedCountry(c.Request.Context(), orgID, code)
	respond(c, http.StatusOK, gin.H{"expectedCountry": code}, err)
}

// myEntitlements returns the caller's EFFECTIVE entitlements: within the selected org if one is
// active (member override -> org -> plan), else their personal (org-less) resolution.
func myEntitlements(c *gin.Context) {
	ctx := c.Request.Context()
	ac := authzOf(c)
	if ac.OrgID != nil {
		ent, err := entitlement.ForMember(ctx, *ac.OrgID, principalOf(c).ID)
		respond(c, http.StatusOK, ent, err)
		return
	}
	ent, err := entitlement.ForCustomer(ctx, principalOf(c).ID)
	respond(c, http.StatusOK, ent, err)
}

// memberEntitlements returns a member's EFFECTIVE entitlements within an org.
func memberEntitlements(c *gin.Context, orgID, customerID uuid.UUID) {
	ent, err := entitlement.ForMember(c.Request.Context(), orgID, customerID)
	respond(c, http.StatusOK, ent, err)
}

// getOrgOverride / putOrgOverride read & write an organization's own override bundle (superadmin:
// grant an org above its plan). PUT returns the resulting effective entitlements.
func getOrgOverride(c *gin.Context, orgID uuid.UUID) {
	id, err := entitlement.OrgBundleID(c.Request.Context(), orgID)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	b, err := entitlement.GetBundle(c.Request.Context(), id)
	respond(c, http.StatusOK, b, err)
}

func putOrgOverride(c *gin.Context, orgID uuid.UUID) {
	var b entitlement.Bundle
	if err := c.ShouldBindJSON(&b); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid entitlement override", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	id, err := entitlement.OrgBundleID(ctx, orgID)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if err := entitlement.UpdateBundle(ctx, id, &b); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	ent, err := entitlement.ForOrg(ctx, orgID)
	respond(c, http.StatusOK, ent, err)
}

// getMemberOverride / putMemberOverride read & write a member's override bundle. A non-superadmin
// org admin may only distribute/restrict within the org's effective entitlements — not grant a
// member MORE than the org has (that would be revenue leakage); superadmin bypasses the cap.
func getMemberOverride(c *gin.Context, orgID, customerID uuid.UUID) {
	id, err := entitlement.MemberBundleID(c.Request.Context(), orgID, customerID)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	b, err := entitlement.GetBundle(c.Request.Context(), id)
	respond(c, http.StatusOK, b, err)
}

func putMemberOverride(c *gin.Context, orgID, customerID uuid.UUID) {
	var b entitlement.Bundle
	if err := c.ShouldBindJSON(&b); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid entitlement override", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	if !authzOf(c).IsSuperadmin() {
		orgEff, err := entitlement.ForOrg(ctx, orgID)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		if err := capMemberOverride(&b, orgEff); err != nil {
			respond(c, http.StatusForbidden, nil, err)
			return
		}
	}
	id, err := entitlement.MemberBundleID(ctx, orgID, customerID)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if err := entitlement.UpdateBundle(ctx, id, &b); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	ent, err := entitlement.ForMember(ctx, orgID, customerID)
	respond(c, http.StatusOK, ent, err)
}

// getBundle / putBundle are the generic editor for the seed/default bundles (root, anon,
// def:org:N, def:usr:N) — superadmin only (gated at the route).
func getBundle(c *gin.Context, id string) {
	b, err := entitlement.GetBundle(c.Request.Context(), id)
	respond(c, http.StatusOK, b, err)
}

func putBundle(c *gin.Context, id string) {
	var b entitlement.Bundle
	if err := c.ShouldBindJSON(&b); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid entitlement bundle", service.ErrValidation))
		return
	}
	if err := entitlement.UpdateBundle(c.Request.Context(), id, &b); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	out, err := entitlement.GetBundle(c.Request.Context(), id)
	respond(c, http.StatusOK, out, err)
}

// customerEntitlements / getCustomerOverride / putCustomerOverride / setCustomerPlan manage an
// org-less user's PERSONAL entitlements — superadmin-gated (comps for an individual account).
func customerEntitlements(c *gin.Context, cid uuid.UUID) {
	ent, err := entitlement.ForCustomer(c.Request.Context(), cid)
	respond(c, http.StatusOK, ent, err)
}

func getCustomerOverride(c *gin.Context, cid uuid.UUID) {
	id, err := entitlement.CustomerBundleID(c.Request.Context(), cid)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	b, err := entitlement.GetBundle(c.Request.Context(), id)
	respond(c, http.StatusOK, b, err)
}

func putCustomerOverride(c *gin.Context, cid uuid.UUID) {
	var b entitlement.Bundle
	if err := c.ShouldBindJSON(&b); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid entitlement override", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	id, err := entitlement.CustomerBundleID(ctx, cid)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if err := entitlement.UpdateBundle(ctx, id, &b); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	ent, err := entitlement.ForCustomer(ctx, cid)
	respond(c, http.StatusOK, ent, err)
}

func setCustomerPlan(c *gin.Context, cid uuid.UUID) {
	var body struct {
		Plan int `json:"plan"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: plan is required", service.ErrValidation))
		return
	}
	ent, err := entitlement.ChangeCustomerPlan(c.Request.Context(), cid, body.Plan)
	respond(c, http.StatusOK, ent, err)
}

// capMemberOverride rejects an org-admin override that would grant a member more than the org's
// own effective entitlements. nil (inherited) fields are ignored; superadmin callers skip this.
func capMemberOverride(b *entitlement.Bundle, org entitlement.Entitlements) error {
	over := func(name string, v *int, orgVal int) error {
		if v == nil || entitlement.Unlimited(orgVal) {
			return nil
		}
		if entitlement.Unlimited(*v) || *v > orgVal {
			return fmt.Errorf("%w: %s above the organization's limit of %d", service.ErrForbidden, name, orgVal)
		}
		return nil
	}
	grant := func(name string, v *bool, orgVal bool) error {
		if v != nil && *v && !orgVal {
			return fmt.Errorf("%w: cannot grant %s a member — the organization does not have it", service.ErrForbidden, name)
		}
		return nil
	}
	for _, err := range []error{
		over("maxShortURLs", b.MaxShortURLs, org.MaxShortURLs),
		over("maxCampaigns", b.MaxCampaigns, org.MaxCampaigns),
		over("maxUrlsPerCampaign", b.MaxURLsPerCampaign, org.MaxURLsPerCampaign),
		over("statsLevel", b.StatsLevel, org.StatsLevel),
		over("maxSeats", b.MaxSeats, org.MaxSeats),
		over("maxOwnedOrganizations", b.MaxOwnedOrganizations, org.MaxOwnedOrganizations),
		over("maxLandingPages", b.MaxLandingPages, org.MaxLandingPages),
		over("maxRouters", b.MaxRouters, org.MaxRouters),
		over("maxBrandProtections", b.MaxBrandProtections, org.MaxBrandProtections),
		over("maxBlockedAttempts", b.MaxBlockedAttempts, org.MaxBlockedAttempts),
		over("maxQRCodesPerLink", b.MaxQRCodesPerLink, org.MaxQRCodesPerLink),
		over("statsHistoryDays", b.StatsHistoryDays, org.StatsHistoryDays),
		over("maxApiTokens", b.MaxAPITokens, org.MaxAPITokens),
		over("maxNotificationSubscriptions", b.MaxNotificationSubscriptions, org.MaxNotificationSubscriptions),
		over("auditDays", b.AuditDays, org.AuditDays),
		over("maxVisitorPeriodDays", b.MaxVisitorPeriodDays, org.MaxVisitorPeriodDays),
		over("maxUploadMb", b.MaxUploadMB, org.MaxUploadMB),
		over("storageMb", b.StorageMB, org.StorageMB),
		over("assistantQuestionsMonthly", b.AssistantQuestionsMonthly, org.AssistantQuestionsMonthly),
		grant("customQRRefs", b.CustomQRRefs, org.CustomQRRefs),
		narrowTTLs(b.APITokenTTLs, org.APITokenTTLs),
		grant("qrStats", b.QRStats, org.QRStats),
		grant("cityStats", b.CityStats, org.CityStats),
		notFaster(b.PreviewRefreshMinDays, org.PreviewRefreshMinDays),
		grant("linkPasswords", b.LinkPasswords, org.LinkPasswords),
		grant("customKeys", b.CustomKeys, org.CustomKeys),
		grant("smartRouting", b.SmartRouting, org.SmartRouting),
		grant("customQR", b.CustomQR, org.CustomQR),
		grant("formRelay", b.FormRelay, org.FormRelay),
		grant("brandProtection", b.BrandProtection, org.BrandProtection),
	} {
		if err != nil {
			return err
		}
	}
	return nil
}

// notFaster lets a member override only a preview-refresh minimum at or above the organization's
// (lower = more).
func notFaster(v *int, orgVal int) error {
	if v != nil && *v < orgVal {
		return fmt.Errorf("%w: previewRefreshMinDays below the organization's minimum of %d", service.ErrForbidden, orgVal)
	}
	return nil
}

// narrowTTLs lets a member override only offer API-token lifetimes the organization has.
func narrowTTLs(v *string, orgVal string) error {
	if v == nil {
		return nil
	}
	mine, err := entitlement.ParseTokenTTLs(*v)
	if err != nil {
		return err
	}
	allowed := map[string]bool{}
	if org, err := entitlement.ParseTokenTTLs(orgVal); err == nil {
		for _, t := range org {
			allowed[t.Text] = true
		}
	}
	for _, t := range mine {
		if !allowed[t.Text] {
			return fmt.Errorf("%w: apiTokenTtls: the organization does not offer %s", service.ErrForbidden, t.Text)
		}
	}
	return nil
}

// enforceCampaignQuota rejects creating a campaign beyond the owning org's plan limit.
// An ownerless context (e.g. a superadmin with no selected org) has no plan to enforce.
func enforceCampaignQuota(c *gin.Context) error {
	org := authzOf(c).OwnerOrg()
	if org == nil {
		return nil
	}
	ctx := c.Request.Context()
	ent, err := entitlement.ForOrg(ctx, *org)
	if err != nil {
		return err
	}
	if entitlement.Unlimited(ent.MaxCampaigns) {
		return nil
	}
	n, err := campaign.CountForOrg(ctx, *org)
	if err != nil {
		return err
	}
	if n >= ent.MaxCampaigns {
		return fmt.Errorf("%w: campaign quota of %d reached for plan %d", service.ErrForbidden, ent.MaxCampaigns, ent.Plan)
	}
	return nil
}

// publicConfig returns environment-specific settings the web app needs without auth —
// chiefly the base for building a shareable short URL. In the standalone server redirects
// live under /go (so the default is scheme://host/go); in production the redirect service
// owns its own domain, so set SHORT_URL_BASE to it (e.g. https://302.ws, no /go prefix).
func shortURLBase(c *gin.Context) string {
	base := strings.TrimRight(os.Getenv("SHORT_URL_BASE"), "/")
	if base == "" {
		scheme := "http"
		if proto := c.GetHeader("X-Forwarded-Proto"); proto != "" {
			scheme = proto
		} else if c.Request.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + c.Request.Host + "/go"
	}
	return base
}

func publicConfig(c *gin.Context) {
	// authMode tells the web app which sign-in UI to render (local password forms, dev email-only, or
	// an external IdP). oauthProviders lists enabled social logins for the "Continue with X" buttons.
	pol := auth.Policy()
	respond(c, http.StatusOK, gin.H{
		"shortUrlBase":         shortURLBase(c),
		"authMode":             os.Getenv("AUTH_MODE"),
		"oauthProviders":       enabledOAuthProviders(),
		"passwordMinLength":    pol.MinLen,
		"passwordRequireMixed": pol.RequireMixed,
		"mailEnabled":          mailer.HasRealTransport(), // server can send email → offer server-send on invites
		// the unlock duration of a password-protected link that doesn't choose its own (LINK_PASSWORD_REMEMBER)
		"linkPasswordRememberSeconds": int(linkpassword.DefaultRemember().Seconds()),
	}, nil)
}

// whoami returns the authenticated caller's identity and whether they are a platform
// superadmin — the web app uses it to decide whether to show admin-only screens.
func whoami(c *gin.Context) {
	p := principalOf(c)
	ctx := c.Request.Context()
	// Best-effort display name for the avatar/greeting; falls back to the email.
	name := p.Email
	found := false
	if conn, err := db.Get(ctx); err == nil {
		var n string
		if err := conn.QueryRow(ctx, "SELECT name FROM customer WHERE id = $1", p.ID).Scan(&n); err == nil {
			found = true
			if n != "" {
				name = n
			}
		}
		conn.Release()
	}
	// Self-heal: an authenticated user with no customer row (e.g. a failed/half-run Cognito
	// post-confirmation trigger) is lazily registered + provisioned, so the app isn't stuck.
	if !found && p.UserID() != nil {
		if cu, err := tenant.RegisterCustomerWithID(ctx, p.ID, p.Email, p.Email, auth.IsSuperadminEmail(p.Email)); err == nil && cu.Name != "" {
			name = cu.Name
		}
	}
	respond(c, http.StatusOK, gin.H{
		"userId":     p.UserID(),
		"email":      p.Email,
		"name":       name,
		"superadmin": authzOf(c).IsSuperadmin(),
	}, nil)
}

// --- Plan catalog (superadmin-managed) ---
// Plan tiers are data: a superadmin defines their names, prices and limits at runtime via
// these endpoints, so nothing about the catalog is hardcoded. Reading the catalog is open
// (a pricing page needs it); mutating it is superadmin-only.

// listPlans returns the full plan catalog, ascending by level.
// listPlans: superadmins get every plan with its access; everyone else the plans for everyone plus
// the active organization's own, without who owns them.
func listPlans(c *gin.Context) {
	plans, err := entitlement.ListPlans(c.Request.Context())
	if err != nil || authzOf(c).IsSuperadmin() {
		respond(c, http.StatusOK, plans, err)
		return
	}
	var org *uuid.UUID
	if !principalOf(c).IsAnonymous() {
		org = authzOf(c).OwnerOrg()
	}
	out := []entitlement.PlanInfo{}
	for _, p := range plans {
		if p.VisibleTo(org) {
			p.OwnerOrgID, p.OwnerOrgName, p.ReplacedBy = nil, nil, nil
			out = append(out, p)
		}
	}
	respond(c, http.StatusOK, out, nil)
}

// createPlan adds a new plan (superadmin): with a "plan" id that must not exist yet, or without one to
// take the next id from 1000 up. Access fields (ownerOrgId, audience, editors, section, pricing, sort)
// default to a standard plan; an owner with editors=superadmin makes a special plan for one organization.
func createPlan(c *gin.Context) {
	var body struct {
		entitlement.Entitlements
		entitlement.Access
		Plan *int `json:"plan"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid plan", service.ErrValidation))
		return
	}
	if body.Plan != nil {
		body.Entitlements.Plan = *body.Plan
	}
	body.OwnerOrgName, body.ReplacedBy = nil, nil
	created, err := entitlement.Create(c.Request.Context(), body.Entitlements, body.Access, body.Plan == nil)
	respond(c, http.StatusCreated, created, err)
}

// updatePlan replaces an existing plan tier's fields (superadmin). The URL level is authoritative.
func updatePlan(c *gin.Context, level int) {
	var e entitlement.Entitlements
	if err := c.ShouldBindJSON(&e); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid plan", service.ErrValidation))
		return
	}
	updated, err := entitlement.Update(c.Request.Context(), level, e)
	respond(c, http.StatusOK, updated, err)
}

// deletePlan removes a plan tier (superadmin).
func deletePlan(c *gin.Context, level int) {
	err := entitlement.Delete(c.Request.Context(), level)
	respond(c, http.StatusNoContent, nil, err)
}

// parsePlanLevel reads the integer :plan path param, aborting with 400 if it is not a number.
func parsePlanLevel(c *gin.Context) (int, bool) {
	level, err := strconv.Atoi(c.Param("plan"))
	if err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: %q is not a valid plan level", service.ErrValidation, c.Param("plan")))
		return 0, false
	}
	return level, true
}

// --- Brand / short-code protections ---

func requestProtection(c *gin.Context) {
	var body struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: kind and value are required", service.ErrValidation))
		return
	}
	org := authzOf(c).OwnerOrg()
	if org == nil {
		abort(c, http.StatusForbidden, "an active organization is required")
		return
	}
	ctx := c.Request.Context()
	// Brand protection is a plan feature; the number of protected entries is capped.
	ent, err := entitlement.ForOrg(ctx, *org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if !ent.BrandProtection {
		respond(c, http.StatusForbidden, nil, fmt.Errorf("%w: brand protection is not available on plan %d", service.ErrForbidden, ent.Plan))
		return
	}
	if err := enforceOrgLimit(ctx, org, func(e entitlement.Entitlements) int { return e.MaxBrandProtections }, protection.CountForOrg, "protected-entry"); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	var reqBy uuid.UUID
	if id := principalOf(c).UserID(); id != nil {
		reqBy = *id
	}
	e, err := protection.Request(ctx, *org, reqBy, body.Kind, body.Value)
	respond(c, http.StatusCreated, e, err)
}

func listOrgProtections(c *gin.Context) {
	org := authzOf(c).OwnerOrg()
	if org == nil {
		respond(c, http.StatusOK, []any{}, nil)
		return
	}
	list, err := protection.ListForOrg(c.Request.Context(), *org)
	respond(c, http.StatusOK, list, err)
}

func deleteProtection(c *gin.Context, id uuid.UUID) {
	err := protection.Delete(c.Request.Context(), id, authzOf(c).OrgScope())
	respond(c, http.StatusNoContent, nil, err)
}

func listAllProtections(c *gin.Context) {
	list, err := protection.ListByStatus(c.Request.Context(), c.Query("status"))
	respond(c, http.StatusOK, list, err)
}

func listBlocked(c *gin.Context) {
	list, err := blocked.List(c.Request.Context(), c.Query("status"))
	respond(c, http.StatusOK, list, err)
}

func reviewBlocked(c *gin.Context, id uuid.UUID, allow bool) {
	var reviewer uuid.UUID
	if pid := principalOf(c).UserID(); pid != nil {
		reviewer = *pid
	}
	var body struct {
		Note string `json:"note"`
	}
	_ = c.ShouldBindJSON(&body)
	status := blocked.StatusBlocked
	if allow {
		status = blocked.StatusAllowed
	}
	respond(c, http.StatusOK, nil, blocked.SetStatus(c.Request.Context(), id, status, reviewer, body.Note))
}

func reviewProtection(c *gin.Context, id uuid.UUID, approve bool) {
	var reviewer uuid.UUID
	if pid := principalOf(c).UserID(); pid != nil {
		reviewer = *pid
	}
	if approve {
		respond(c, http.StatusOK, nil, protection.Approve(c.Request.Context(), id, reviewer))
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	_ = c.ShouldBindJSON(&body)
	respond(c, http.StatusOK, nil, protection.Reject(c.Request.Context(), id, reviewer, body.Note))
}

// createInvitation mints an email-bound invite into the caller's active org. Admin-gated.
func createInvitation(c *gin.Context) {
	var body struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email and role are required", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	orgID := *authzOf(c).OrgID
	// Seats cap: current members + outstanding invites may not exceed the org's maxSeats (so you
	// can't invite past the seats you've paid for). Superadmin is unlimited.
	if !authzOf(c).IsSuperadmin() {
		ent, err := entitlement.ForOrg(ctx, orgID)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		if !entitlement.Unlimited(ent.MaxSeats) {
			members, err := membership.CountForOrg(ctx, orgID)
			if err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
			pending, err := invitation.List(ctx, orgID)
			if err != nil {
				respond(c, http.StatusOK, nil, err)
				return
			}
			if members+len(pending) >= ent.MaxSeats {
				respond(c, http.StatusForbidden, nil, fmt.Errorf("%w: seat limit of %d reached for plan %d (members + pending invites)", service.ErrForbidden, ent.MaxSeats, ent.Plan))
				return
			}
		}
	}
	token, err := invitation.Create(ctx, orgID, principalOf(c).ID, body.Email, body.Role)
	if err != nil {
		respond(c, http.StatusCreated, nil, err)
		return
	}
	respond(c, http.StatusCreated, gin.H{"token": token}, nil)
}

// listInvitations returns the active org's outstanding invitations (org admin only).
func listInvitations(c *gin.Context) {
	items, err := invitation.List(c.Request.Context(), *authzOf(c).OrgID)
	respond(c, http.StatusOK, items, err)
}

// cancelInvitation revokes an outstanding invitation in the active org (org admin only).
func cancelInvitation(c *gin.Context) {
	err := invitation.Cancel(c.Request.Context(), c.Param("token"), *authzOf(c).OrgID)
	respond(c, http.StatusNoContent, nil, err)
}

func describeInvitation(c *gin.Context) {
	d, err := invitation.Describe(c.Request.Context(), c.Param("token"))
	respond(c, http.StatusOK, d, err)
}

func acceptInvitation(c *gin.Context) {
	var body struct {
		Token string `json:"token"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Token == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: token is required", service.ErrValidation))
		return
	}
	p := principalOf(c)
	orgID, err := invitation.Accept(c.Request.Context(), body.Token, p.ID, p.Email)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respond(c, http.StatusOK, gin.H{"organizationId": orgID.String()}, nil)
}

func listMembers(c *gin.Context, orgID uuid.UUID) {
	members, err := membership.ListByOrg(c.Request.Context(), orgID)
	respond(c, http.StatusOK, members, err)
}

func updateMember(c *gin.Context, orgID, customerID uuid.UUID) {
	var body struct {
		Role string `json:"role"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: role is required", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	if body.Role == membership.RoleMember { // a demotion
		if customerID == principalOf(c).ID {
			respond(c, http.StatusOK, nil, fmt.Errorf("%w: you cannot remove your own admin role — ask another admin", service.ErrConflict))
			return
		}
		if err := membership.EnsureNotLastAdmin(ctx, customerID, orgID); err != nil { // could orphan the org
			respond(c, http.StatusOK, nil, err)
			return
		}
	}
	respond(c, http.StatusOK, nil, membership.UpdateRole(ctx, customerID, orgID, body.Role))
}

func removeMember(c *gin.Context, orgID, customerID uuid.UUID) {
	ctx := c.Request.Context()
	if err := membership.EnsureNotLastAdmin(ctx, customerID, orgID); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respond(c, http.StatusNoContent, nil, membership.Remove(ctx, customerID, orgID))
}

// listSuperadmins returns the current platform superadmins.
func listSuperadmins(c *gin.Context) {
	items, err := platformrole.ListSuperadmins(c.Request.Context())
	respond(c, http.StatusOK, items, err)
}

// inviteSuperadmin adds a superadmin by email: grants immediately if the account already exists
// (or reports they already are one), otherwise mints an invitation for them to accept.
func inviteSuperadmin(c *gin.Context) {
	var body struct {
		Email string `json:"email"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.Email) == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email is required", service.ErrValidation))
		return
	}
	res, err := platformrole.AddByEmail(c.Request.Context(), principalOf(c).ID, body.Email)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	out := gin.H{"status": res.Status}
	if res.Token != "" {
		out["token"] = res.Token
	}
	respond(c, http.StatusOK, out, nil)
}

// listSuperadminInvites returns outstanding superadmin invitations.
func listSuperadminInvites(c *gin.Context) {
	items, err := platformrole.ListPendingInvites(c.Request.Context())
	respond(c, http.StatusOK, items, err)
}

// cancelSuperadminInvite revokes an outstanding superadmin invitation.
func cancelSuperadminInvite(c *gin.Context) {
	respond(c, http.StatusNoContent, nil, platformrole.CancelInvite(c.Request.Context(), c.Param("token")))
}

// describeSuperadminInvite returns display info for a superadmin invite (public accept page).
func describeSuperadminInvite(c *gin.Context) {
	email, expired, err := platformrole.DescribeInvite(c.Request.Context(), c.Param("token"))
	respond(c, http.StatusOK, gin.H{"email": email, "expired": expired}, err)
}

// acceptSuperadminInvite consumes a superadmin invite and elevates the authenticated caller.
func acceptSuperadminInvite(c *gin.Context) {
	var body struct {
		Token string `json:"token"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Token == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: token is required", service.ErrValidation))
		return
	}
	p := principalOf(c)
	respond(c, http.StatusOK, gin.H{"ok": true}, platformrole.AcceptInvite(c.Request.Context(), body.Token, p.ID, p.Email))
}

func revokeSuperadmin(c *gin.Context, customerID uuid.UUID) {
	ctx := c.Request.Context()
	if customerID == principalOf(c).ID {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: you cannot revoke your own superadmin role — ask another superadmin", service.ErrConflict))
		return
	}
	if err := platformrole.EnsureNotLastSuperadmin(ctx, customerID); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respond(c, http.StatusNoContent, nil, platformrole.Revoke(ctx, customerID))
}

// listSettings returns the platform-setting catalog with each entry's effective value.
func listSettings(c *gin.Context) {
	items, err := settings.List(c.Request.Context())
	respond(c, http.StatusOK, items, err)
}

// setSetting upserts one platform setting (validated against the catalog).
func setSetting(c *gin.Context) {
	var body struct {
		Value string `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: value is required", service.ErrValidation))
		return
	}
	if settings.IsHidden(c.Param("key")) {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: %q has its own screen in System settings", service.ErrValidation, c.Param("key")))
		return
	}
	if err := settings.Set(c.Request.Context(), c.Param("key"), body.Value, principalOf(c).ID); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respond(c, http.StatusOK, gin.H{"key": c.Param("key"), "value": body.Value}, nil)
}

// devLogin is mounted only in AUTH_MODE=dev. It finds-or-creates a local customer by
// email and returns a locally-signed token the DevAuthenticator accepts, so the full
// authenticated flow works offline. INSECURE — local development only.
func devLogin(c *gin.Context) {
	var body struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Email == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email is required", service.ErrValidation))
		return
	}

	id, err := findOrCreateCustomer(c.Request.Context(), body.Email, body.Name)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, err)
		authFailure(c, "auth.login.failed", body.Email, "dev_login_refused", http.StatusInternalServerError, map[string]any{"method": "dev"})
		return
	}

	token, err := auth.GenerateDevToken(auth.DevSecret(), id, body.Email, nil, 24*time.Hour)
	if err != nil {
		respond(c, http.StatusInternalServerError, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"accessToken": token, "idToken": token, "sub": id.String(), "email": body.Email})
	authSuccess(c, "auth.login", id, body.Email, map[string]any{"method": "dev"})
}

func findOrCreateCustomer(ctx context.Context, email, name string) (uuid.UUID, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	defer conn.Release()

	var id uuid.UUID
	var status string
	// Match any existing account for this email (not only active) so a blocked/cancelled account
	// isn't silently recreated as a fresh one; prefer the active row if there are several.
	err = conn.QueryRow(ctx, "SELECT id, status FROM customer WHERE email=$1 ORDER BY (status='active') DESC LIMIT 1", email).Scan(&id, &status)
	switch {
	case err == nil:
		if status != string(utils.StatusActive) {
			return uuid.Nil, fmt.Errorf("%w: this account is %s", service.ErrForbidden, status)
		}
		return id, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return uuid.Nil, fmt.Errorf("lookup customer by email: %w", err)
	}

	created, err := tenant.RegisterCustomer(ctx, email, name, auth.IsSuperadminEmail(email))
	if err != nil {
		return uuid.Nil, err
	}
	return created.ID, nil
}

var (
	allowedMethods = strings.Join([]string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}, ",")
	allowedHeaders = strings.Join([]string{authorizationHeader, contentTypeHeader}, ",")
)

func corsMiddleware(c *gin.Context) {
	// The browser conversion endpoint answers its own preflight: only a publishable key's allowed origins.
	if c.Request.Method != "OPTIONS" || strings.HasPrefix(c.Request.URL.Path, browserTrackPrefix) {
		c.Next()
		return
	}
	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	c.Header(accessControlAllowMethodsHeader, allowedMethods)
	c.Header(accessControlAllowHeadersHeader, allowedHeaders)
	c.AbortWithStatus(http.StatusNoContent)
}

func jsonErrorHandler(c *gin.Context) {
	c.Next()

	if c.Writer.Written() {
		return
	}
	if len(c.Errors) > 0 {
		err := c.Errors[0].Err
		c.JSON(-1, gin.H{"error": err.Error()})
		return
	}
	if c.Writer.Status() >= http.StatusBadRequest {
		c.JSON(c.Writer.Status(), gin.H{"error": http.StatusText(c.Writer.Status())})
	}
}

func redirect(c *gin.Context) {
	key := c.Param("id")
	url, err := service.RetrieveValue(c.Request.Context(), shorturl.RetrieveValidSQL, key)
	if err != nil {
		// The link didn't resolve. If a preview crawler hit an EXPIRED link, drop its cached preview +
		// thumbnail (lazy storage hygiene for links still being shared). Crawler-gated so bogus-key /
		// human 404s don't add a query each.
		if preview.IsCrawler(c.Request.UserAgent()) {
			go preview.CleanupExpired(key)
		}
		// A browser gets a page saying why (unknown, expired, not active yet, disabled), the rest the
		// JSON it always got; the extra lookup that tells them apart runs only here (docs/CLICK_EVENTS.md).
		slog.Warn("request failed", "error", err)
		writeUnavailable(c, unavailable.ForLookupError(c.Request.Context(), key, err, redirectVisitor(c)))
		return
	}

	if resp, refused := unavailable.ForLimit(url, redirectVisitor(c), time.Now()); refused {
		writeUnavailable(c, resp)
		return
	}

	// A password-protected link: a crawler gets a neutral card, a visitor the password form until they
	// unlock it. Checked after validity and limits, so an expired/exhausted link never shows a form.
	unlockToken := ""
	if url.HasPassword {
		res, ok := gatePassword(c, url)
		if !ok {
			return
		}
		unlockToken = res.Token
	} else if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		c.Status(http.StatusMethodNotAllowed)
		return
	}

	// Messenger/social preview crawlers get the target's cached OG tags (if any) instead of a redirect,
	// so a shared short link shows a thumbnail card. Not counted as a click.
	if !url.HasPassword && preview.IsCrawler(c.Request.UserAgent()) {
		if meta, ok := preview.Load(c.Request.Context(), key); ok {
			base := "https://" + c.Request.Host
			meta.Image = preview.AbsoluteImage(meta.Image, base)
			c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(preview.HTML(meta, base+c.Request.URL.Path, url.Destination())))
			return
		}
	}

	// Don't leak the short-URL origin as the Referer to the destination. Besides being good
	// privacy hygiene for a shortener, many WAFs (e.g. Akamai in front of nba.com) return an
	// "Access Denied" when the Referer is an unexpected/localhost origin.
	c.Header("Referrer-Policy", "no-referrer")
	dest := url.Destination()
	var flow routersvc.Resolution // the flow columns of the click (docs/FLOWS.md)
	switch {
	case url.RouterID != nil:
		// Transparent station: evaluate the router against this request and follow the chain.
		visitor, fresh := visitorID(c)
		rc := routing.BuildContext(c.Request.Context(), c.Request.UserAgent(), c.ClientIP(), c.GetHeader("Accept-Language"), time.Now())
		rc.Visitor = visitor
		flow = routersvc.ResolveURL(c.Request.Context(), url, rc)
		dest = flow.URL
		if flow.UsedRnd && fresh {
			// a split router (docs/FLOWS.md): keep the visitor in the same branch on their next visit
			http.SetCookie(c.Writer, routing.VisitorCookieFor(visitor, isHTTPS(c)))
		}
	case url.LandingPageID != nil:
		// A private page (behind a password) is served by the app at /p, the rest statically. Carry the
		// entry key so an interstitial page can resolve its CTA's onward target (and, for a protected
		// link, the unlock token the target lookup and /p ask for).
		dest = url.PageDestination(c.Request.Context())
		dest += "?s=" + url.Key
		if unlockToken != "" {
			dest += "&u=" + neturl.QueryEscape(unlockToken)
		}
		flow.ToPage = url.LandingPageID
	default:
		// Link health failover (docs/LINK_HEALTH.md): the monitored target is down — a backup, or the
		// "temporarily unavailable" page; read from the same row, no extra query.
		if fo := url.Failover(); fo != nil {
			if *fo == "" {
				writeUnavailable(c, unavailable.ForTargetDown(redirectVisitor(c)))
				return
			}
			dest = *fo
		}
	}
	// UTM passthrough (docs/UTM.md): forward the click's utm_* (+ a QR scan's translation) when the
	// link — or its org default — has it on. The entry link's setting and QR codes apply, also when a
	// router picked the destination.
	dest = url.WithForwardedParams(c.Request.Context(), dest, c.Request.URL.Query())
	// Conversion tracking (docs/CONVERSIONS.md): a fresh click id goes to the target as lnk_cid and into the
	// click row. Pure (no DB): the setting came with the lookup above.
	dest, clickID := url.WithConversionClickID(dest, c.Request.UserAgent(), time.Now())
	// Recorded after routing, so the router hops go in the same round trip as the click.
	if err := sendStatistics(c, key, url, flow, clickID); err != nil {
		slog.Warn("Failed to send stats", "error", err)
	}
	status := http.StatusFound
	if c.Request.Method == http.MethodPost {
		status = http.StatusSeeOther // after the password form: GET the destination
	}
	c.Redirect(status, dest)
}

// redirectVisitor is what of a redirect request its "can't redirect" answer depends on (unavailable).
func redirectVisitor(c *gin.Context) unavailable.Visitor {
	return unavailable.Visitor{
		Accept:         c.GetHeader("Accept"),
		AcceptLanguage: c.GetHeader("Accept-Language"),
		AppBase:        unavailable.AppBase(appBaseURL(c)), // APP_BASE_URL's first entry, else this origin
	}
}

// writeUnavailable sends a redirect's "can't redirect" answer (a visitor page or the JSON error).
func writeUnavailable(c *gin.Context, resp unavailable.Response) {
	for k, v := range resp.Headers {
		c.Header(k, v)
	}
	c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
	c.String(resp.Status, resp.Body)
}

// visitorID returns the visitor id from the lnk_v cookie, or a fresh one (fresh=true) when there is none.
func visitorID(c *gin.Context) (id string, fresh bool) {
	if v, err := c.Cookie(routing.VisitorCookie); err == nil && routing.ValidVisitorID(v) {
		return v, false
	}
	return routing.NewVisitorID(), true
}

// isHTTPS reports whether the client reached us over HTTPS (directly or through a TLS-terminating proxy).
func isHTTPS(c *gin.Context) bool {
	return c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
}

// gatePassword runs the password gate (linkpassword.Gate) for a protected link. ok=false means the
// response (form, crawler card or error) has been written; ok=true means the visitor is unlocked and
// the redirect continues — with the unlock cookie already set after a successful form POST.
func gatePassword(c *gin.Context, url *shorturl.ShortURL) (linkpassword.Result, bool) {
	lock, err := shorturl.PasswordLock(c.Request.Context(), url.Key)
	if err != nil {
		slog.Warn("request failed", "error", err)
		writeUnavailable(c, unavailable.ForError(err, redirectVisitor(c)))
		return linkpassword.Result{}, false
	}
	cookie, _ := c.Cookie(linkpassword.CookieName(url.Key))
	password := ""
	if c.Request.Method == http.MethodPost {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10)
		password = c.PostForm(linkpassword.FormField)
	}
	secure := isHTTPS(c)
	scheme := "http"
	if secure {
		scheme = "https"
	}
	res := linkpassword.Gate(linkpassword.Visit{
		Method:         c.Request.Method,
		Key:            url.Key,
		ClientIP:       c.ClientIP(),
		AcceptLanguage: c.GetHeader("Accept-Language"),
		Crawler:        preview.IsCrawler(c.Request.UserAgent()),
		Cookie:         cookie,
		Password:       password,
		Secure:         secure,
		ShortURL:       scheme + "://" + c.Request.Host + c.Request.URL.Path,
	}, lock, time.Now())
	if !res.Unlocked {
		for k, v := range res.Headers {
			c.Header(k, v)
		}
		c.Data(res.Status, res.Headers["Content-Type"], []byte(res.Body))
		return res, false
	}
	if res.SetCookie != nil {
		http.SetCookie(c.Writer, res.SetCookie)
	}
	c.Header("Cache-Control", "no-store")
	return res, true
}

func sendStatistics(c *gin.Context, key string, url *shorturl.ShortURL, flow routersvc.Resolution, clickID int64) error {
	header := c.Request.Header
	ip := c.ClientIP()
	ctx := c.Request.Context()
	loc := stats.ResolveLocation(ctx, stats.EdgeLocation(header.Get), ip, url.OrganizationID)
	event := stats.Event{
		Key:       key,
		IP:        ip,
		UserAgent: header.Get("user-agent"),
		Referer:   header.Get("referer"),
		Timestamp: time.Now().UTC(),
		Language:  header.Get("accept-language"),
		OrgID:     url.OrganizationID,
		Country:   loc.Country,
		Region:    loc.Region,
		City:      loc.City,
		Host:      c.Request.Host,
		// for notifications (link.clicked, link.limit_reached): a snapshot of the link and the limits this click uses up
		ShortURL:      shortURLBase(c) + "/" + key,
		Target:        url.Destination(),
		LimitsReached: shorturl.LimitsUsedUp(url),
		ClickID:       clickID,
	}
	q := map[string]string{}
	for k, v := range c.Request.URL.Query() {
		q[k] = v[0]
	}
	event.SetQuery(q)
	event.ToRouter, event.ToPage, event.Hops = flow.ToRouter, flow.ToPage, flow.Hops
	return stats.Process(ctx, event)
}

