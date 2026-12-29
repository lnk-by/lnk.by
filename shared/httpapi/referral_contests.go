package httpapi

// Referral contest routes (docs/REFERRAL_CONTESTS.md): the public rules and leaderboard (no emails, names
// only with consent), an organization's own ranks, prizes and announcement consent, and the superadmin
// review (closed contests, live standings, approve / reject, revoke a prize, "close period now" for tests).

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/referral"
)

func registerReferralContestRoutes(router *gin.Engine) {
	// --- public ---
	router.GET("/referral-contests/rules", func(c *gin.Context) {
		v, err := referral.ContestRulesFor(c.Request.Context())
		respond(c, http.StatusOK, v, err)
	})
	router.GET("/referral-contests/leaderboard", func(c *gin.Context) {
		lb, err := referral.LeaderboardFor(c.Request.Context(), c.Query("period"), c.Query("country"), time.Now())
		respond(c, http.StatusOK, lb, err)
	})

	// --- an organization's own ---
	router.GET("/referral-contests/me", func(c *gin.Context) {
		if !requireUser(c) {
			return
		}
		org, ok := referralOrg(c, false)
		if !ok {
			return
		}
		if org == nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: orgId is required", service.ErrValidation))
			return
		}
		v, err := referral.MyContestFor(c.Request.Context(), *org, time.Now())
		respond(c, http.StatusOK, v, err)
	})
	router.PUT("/referral-contests/consent", func(c *gin.Context) {
		if !requireUser(c) {
			return
		}
		org, ok := referralOrg(c, false)
		if !ok {
			return
		}
		if org == nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: orgId is required", service.ErrValidation))
			return
		}
		if !requireOrgAdmin(c, *org) {
			return
		}
		var in referral.ConsentInput
		if err := c.ShouldBindJSON(&in); err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: %v", service.ErrValidation, err))
			return
		}
		ctx := c.Request.Context()
		if err := referral.SetConsent(ctx, *org, principalOf(c).ID, in); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		v, err := referral.MyContestFor(ctx, *org, time.Now())
		respond(c, http.StatusOK, v, err)
	})

	// --- superadmin ---
	router.GET("/admin/referral-contests", func(c *gin.Context) {
		if !requireSuperadmin(c) {
			return
		}
		limit, _ := strconv.Atoi(c.Query("limit"))
		list, err := referral.AdminContests(c.Request.Context(), c.Query("status"), limit)
		respond(c, http.StatusOK, list, err)
	})
	router.GET("/admin/referral-contests/standings", func(c *gin.Context) {
		if requireSuperadmin(c) {
			v, err := referral.AdminStandingsFor(c.Request.Context(), c.Query("period"), time.Now())
			respond(c, http.StatusOK, v, err)
		}
	})
	router.POST("/admin/referral-contests/:id/approve", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			respond(c, http.StatusNoContent, nil, referral.ApproveContest(c.Request.Context(), id, principalOf(c).ID, time.Now()))
		}
	})
	router.POST("/admin/referral-contests/:id/reject", func(c *gin.Context) {
		if id, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			respond(c, http.StatusNoContent, nil, referral.RejectContest(c.Request.Context(), id, principalOf(c).ID, time.Now()))
		}
	})
	router.POST("/admin/referral-contests/:id/entries/:org/revoke", func(c *gin.Context) {
		id, ok := parseUUIDParam(c, "id")
		if !ok {
			return
		}
		if org, ok := parseUUIDParam(c, "org"); ok && requireSuperadmin(c) {
			respond(c, http.StatusNoContent, nil, referral.RevokePrize(c.Request.Context(), id, org, time.Now()))
		}
	})
	// development aid with the fake payment provider: close the running period now
	router.POST("/admin/referral-contests/close-now", func(c *gin.Context) {
		if !requireSuperadmin(c) || !requireTestProvider(c) {
			return
		}
		var body struct {
			Period string `json:"period"`
		}
		_ = c.ShouldBindJSON(&body)
		if body.Period == "" {
			body.Period = referral.PeriodMonth
		}
		respond(c, http.StatusNoContent, nil, referral.CloseNow(c.Request.Context(), body.Period, time.Now()))
	})
}
