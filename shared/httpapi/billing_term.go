package httpapi

// Fixed-term subscriptions (docs/BILLING.md, "Fixed-term subscriptions"): a superadmin sets, changes or
// removes the term of an organization's subscription.

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/billing"
)

func registerBillingTermRoutes(router *gin.Engine) {
	router.PUT("/admin/organizations/:id/subscription/term", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			var body billing.TermInput
			if err := c.ShouldBindJSON(&body); err != nil {
				respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: termPeriods is required", service.ErrValidation))
				return
			}
			sub, err := billing.SetTerm(c.Request.Context(), orgID, body, time.Now())
			respond(c, http.StatusOK, gin.H{"subscription": sub}, err)
		}
	})
	router.DELETE("/admin/organizations/:id/subscription/term", func(c *gin.Context) {
		if orgID, ok := parseUUIDParam(c, "id"); ok && requireSuperadmin(c) {
			sub, err := billing.RemoveTerm(c.Request.Context(), orgID)
			respond(c, http.StatusOK, gin.H{"subscription": sub}, err)
		}
	})
}
