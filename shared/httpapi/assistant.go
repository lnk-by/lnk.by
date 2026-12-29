package httpapi

// "Ask lnk.by", the AI help assistant (docs/HELP_ASSISTANT.md): a signed-in member of the active
// organization asks a question; the organization's monthly allowance (entitlement
// assistantQuestionsMonthly) is counted per calendar month (UTC). No transcript is stored.

import (
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lnk.by/shared/ratelimit"
	"github.com/lnk.by/shared/service/assistant"
)

// assistantLimiter: questions per user per minute (ASSISTANT_RATE_PER_MINUTE, default 10), per process.
var assistantLimiter = sync.OnceValue(func() *ratelimit.Limiter {
	return ratelimit.New(assistant.CurrentSettings().RatePerMinute, time.Minute)
})

// assistantNow is the clock of the assistant routes (tests move it across a month).
var assistantNow = time.Now

// requireAssistantMember lets a signed-in person (not an API token) with an active organization through.
func requireAssistantMember(c *gin.Context) bool {
	if !requireActiveOrg(c) {
		return false
	}
	if apiTokenOf(c) != nil {
		abort(c, http.StatusForbidden, "the assistant is for signed-in members, not API tokens")
		return false
	}
	if authzOf(c).OrgID == nil {
		abort(c, http.StatusBadRequest, "select an organization ("+orgIDHeader+")")
		return false
	}
	return true
}

func registerAssistantRoutes(router *gin.Engine) {
	// The organization's allowance this month and whether the assistant is configured at all.
	router.GET("/assistant/usage", func(c *gin.Context) {
		if !requireAssistantMember(c) {
			return
		}
		a, err := assistant.AllowanceFor(c.Request.Context(), *authzOf(c).OrgID, assistantNow())
		respond(c, http.StatusOK, a, err)
	})
	// Ask one question (with the conversation so far, kept by the browser).
	router.POST("/assistant/ask", func(c *gin.Context) {
		if !requireAssistantMember(c) {
			return
		}
		if !assistant.Configured() {
			abort(c, http.StatusServiceUnavailable, assistant.ErrUnavailable.Error())
			return
		}
		if !throttle(c, assistantLimiter(), principalOf(c).ID.String()) {
			return
		}
		var req assistant.Request
		if err := c.ShouldBindJSON(&req); err != nil {
			abort(c, http.StatusBadRequest, "invalid request body")
			return
		}
		ans, err := assistant.Ask(c.Request.Context(), *authzOf(c).OrgID, req, assistantNow())
		switch {
		case errors.Is(err, assistant.ErrUnavailable):
			abort(c, http.StatusServiceUnavailable, err.Error())
		case errors.Is(err, assistant.ErrUpstream):
			abort(c, http.StatusBadGateway, assistant.ErrUpstream.Error()+"; the question was not counted — try again")
		default:
			respond(c, http.StatusOK, ans, err)
		}
	})
	// Superadmin: questions this month across the platform (System settings).
	router.GET("/admin/assistant-usage", func(c *gin.Context) {
		if requireSuperadmin(c) {
			p, err := assistant.PlatformUsage(c.Request.Context(), assistantNow())
			respond(c, http.StatusOK, p, err)
		}
	})
}
