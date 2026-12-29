package httpapi

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/lnk.by/shared/service/notify"
)

// The in-app inbox (docs/INBOX.md). Every route needs a signed-in user; the active organization's items
// (X-Org-Id) are included when the caller is a member of it or a superadmin, plus their personal items and
// announcements. Read state and mutes are the caller's own.

func registerInboxRoutes(router *gin.Engine) {
	g := router.Group("/inbox")
	g.GET("", func(c *gin.Context) {
		r, ok := inboxReader(c)
		if !ok {
			return
		}
		limit, _ := strconv.Atoi(c.Query("limit"))
		page, err := notify.ListInbox(c.Request.Context(), r, notify.InboxQuery{
			UnreadOnly: c.Query("unread") == "true", Severity: c.Query("severity"), Before: c.Query("before"), Limit: limit,
		})
		respond(c, http.StatusOK, page, err)
	})
	g.GET("/unread-count", func(c *gin.Context) {
		if r, ok := inboxReader(c); ok {
			n, err := notify.UnreadCount(c.Request.Context(), r)
			respond(c, http.StatusOK, gin.H{"count": n}, err)
		}
	})
	g.POST("/:id/read", func(c *gin.Context) {
		r, ok := inboxReader(c)
		if !ok {
			return
		}
		if id, ok := parseUUIDParam(c, "id"); ok {
			respond(c, http.StatusNoContent, nil, notify.MarkRead(c.Request.Context(), r, id))
		}
	})
	g.POST("/read-all", func(c *gin.Context) {
		if r, ok := inboxReader(c); ok {
			respond(c, http.StatusNoContent, nil, notify.MarkAllRead(c.Request.Context(), r))
		}
	})
	g.GET("/mutes", func(c *gin.Context) {
		if requireUser(c) {
			keys, err := notify.InboxMutes(c.Request.Context(), principalOf(c).ID)
			respond(c, http.StatusOK, gin.H{"keys": keys}, err)
		}
	})
	mute := func(on bool) gin.HandlerFunc {
		return func(c *gin.Context) {
			if !requireUser(c) {
				return
			}
			var body struct {
				Key string `json:"key"`
			}
			if !readJSON(c, &body) {
				return
			}
			respond(c, http.StatusNoContent, nil, notify.SetInboxMute(c.Request.Context(), principalOf(c).ID, body.Key, on))
		}
	}
	g.POST("/mute", mute(true))
	g.POST("/unmute", mute(false))
	g.POST("/announcements", func(c *gin.Context) {
		if !requireSuperadmin(c) {
			return
		}
		var body notify.Announcement
		if !readJSON(c, &body) {
			return
		}
		it, err := notify.PostAnnouncement(c.Request.Context(), body)
		respond(c, http.StatusCreated, it, err)
	})
}

// inboxReader is the caller as an inbox reader: the active organization counts only when they are a
// member of it (or a superadmin) and it isn't blocked; without one they see their personal items and
// announcements.
func inboxReader(c *gin.Context) (notify.InboxReader, bool) {
	if !requireUser(c) {
		return notify.InboxReader{}, false
	}
	ac := authzOf(c)
	r := notify.InboxReader{UserID: principalOf(c).ID}
	if ac.OrgID != nil && (ac.HasActiveOrg() || ac.IsSuperadmin()) && !ac.OrgBlocked() {
		r.OrgID, r.Admin = ac.OrgID, ac.IsOrgAdmin()
	}
	return r, true
}
