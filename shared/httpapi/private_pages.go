package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/linkpassword"
	"github.com/lnk.by/shared/service/shorturl"
)

// Landing pages behind a password (docs/LINK_PASSWORD.md, "Landing pages behind a password"): a page
// that a password-protected link points at is kept out of public storage and served here, at
// /p/<key>/<file>, only to a visitor who unlocked link <key> (its cookie, or the fresh token the
// redirect puts in the address), or to the page's owners with a view token (/p/-/<file>?t=…). <file>
// is the page's baked file ("<id>.html" or "<id>.<lang>.html"), so the language bar's relative links
// stay inside /p/<key>/.

func registerPrivatePageRoutes(router *gin.Engine) {
	router.GET("/p/:key/:file", servePrivatePage)
}

func servePrivatePage(c *gin.Context) {
	ctx := c.Request.Context()
	file := c.Param("file")
	id, ok := landingpage.ParseFile(file)
	if !ok {
		c.Status(http.StatusNotFound)
		return
	}
	now := time.Now()
	if t := c.Query("t"); t != "" {
		// the owners' view link from the API
		if !linkpassword.VerifyPageView(t, id, now) {
			privatePageMessage(c, http.StatusForbidden, "This preview link has expired. Open the page again from the app.")
			return
		}
		writePrivatePage(c, file)
		return
	}
	key := c.Param("key")
	url, err := service.RetrieveValue(ctx, shorturl.RetrieveValidSQL, key)
	if err != nil || url.LandingPageID == nil || *url.LandingPageID != id {
		// not this link's page, or the link no longer resolves (expired, deleted, blocked)
		c.Status(http.StatusNotFound)
		return
	}
	if url.HasPassword {
		lock, err := shorturl.PasswordLock(ctx, key)
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		cookie, _ := c.Cookie(linkpassword.CookieName(key))
		if !linkpassword.Unlocked(key, lock, cookie, c.Query("u"), now) {
			// back to the link: its password form, then here again
			c.Header("Cache-Control", "no-store")
			c.Redirect(http.StatusFound, "/go/"+neturl.PathEscape(key))
			return
		}
	}
	writePrivatePage(c, file)
}

// writePrivatePage sends a page file with headers that keep it out of shared caches and search
// engines, and keep the address (with its token) out of the Referer sent to the page's own links.
func writePrivatePage(c *gin.Context, file string) {
	b, err := landingpage.LoadFile(c.Request.Context(), file)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	privateHeaders(c)
	c.Data(http.StatusOK, "text/html; charset=utf-8", b)
}

func privateHeaders(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Robots-Tag", "noindex, nofollow")
	c.Header("X-Content-Type-Options", "nosniff")
}

func privatePageMessage(c *gin.Context, status int, msg string) {
	privateHeaders(c)
	c.Data(status, "text/html; charset=utf-8", []byte(`<!DOCTYPE html><html><head><meta charset="utf-8">`+
		`<meta name="viewport" content="width=device-width,initial-scale=1"><title>lnk.by</title></head>`+
		`<body style="font:16px system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem">`+
		`<p>`+msg+`</p></body></html>`))
}

// ownerPageURL is where the page's owners open a page: its public path, or for a private page the
// view path with a view token (an "Open" link in a new tab carries no sign-in).
func ownerPageURL(p *landingpage.LandingPage) string {
	if !p.Private {
		return landingpage.BakedURL(p.ID)
	}
	return landingpage.OwnerViewPath(p.ID) + "?t=" + linkpassword.SignPageView(p.ID, time.Now().Add(linkpassword.PageViewTTL))
}

// placementRoutes are the route prefixes whose writes can change which pages must be private: links and
// pages themselves, and the bulk paths (campaigns, organization deletion and moves, moderation, user
// removal) that change or remove links.
var placementRoutes = []string{"/shorturls", "/landingpages", "/campaigns", "/organizations", "/admin", "/protections", "/customers"}

// orgScopedPlacement are the placementRoutes that only touch the active organization's links.
var orgScopedPlacement = []string{"/shorturls", "/landingpages", "/campaigns"}

// pagePlacementMiddleware moves pages between public and private storage after a successful write that
// may have changed what their links need (landingpage.SyncPlacement: one query when nothing moved).
// Synchronous, so a password set on a link takes its page out of public storage before the response
// (and the lambda never freezes with a move half done).
func pagePlacementMiddleware(c *gin.Context) {
	c.Next()
	switch c.Request.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return
	}
	if c.Writer.Status() >= http.StatusBadRequest {
		return
	}
	route := c.FullPath()
	if !hasRoutePrefix(route, placementRoutes) {
		return
	}
	var org *uuid.UUID
	if hasRoutePrefix(route, orgScopedPlacement) {
		org = authzOf(c).OrgScope()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 20*time.Second)
	defer cancel()
	if n, err := landingpage.SyncPlacement(ctx, org); err != nil {
		slog.Error("Failed to move landing pages between public and private storage", "route", route, "error", err)
	} else if n > 0 {
		slog.Info("Moved landing pages between public and private storage", "pages", n, "route", route)
	}
}

func hasRoutePrefix(route string, prefixes []string) bool {
	for _, p := range prefixes {
		if route == p || strings.HasPrefix(route, p+"/") {
			return true
		}
	}
	return false
}

// SyncPagePlacement moves every page whose storage differs from what its links need (for server start
// and the API lambda's cold start: catches pages left behind by a failed move or written before this
// existed, e.g. the pages of links protected before migration 0047).
func SyncPagePlacement(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	n, err := landingpage.SyncPlacement(ctx, nil)
	if err != nil {
		slog.Error("Failed to move landing pages between public and private storage", "error", err)
	}
	if n > 0 {
		slog.Info("Moved landing pages between public and private storage", "pages", n)
	}
}
