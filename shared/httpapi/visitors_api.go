package httpapi

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/stats"
)

// The visitor counting period of an organization (docs/CLICK_EVENTS.md, "Visitors"):
//
//	GET /organizations/:id/visitor-settings  {period, platformDefault, planMax, effective, currentFrom?, currentTo?} — any member
//	PUT /organizations/:id/visitor-settings  {"period": null|"day"|"week"|"month"|"quarter"|"year"} — org admin or superadmin
func registerVisitorRoutes(router gin.IRouter) {
	router.GET("/organizations/:id/visitor-settings", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgMember(c, orgID) {
			p, err := stats.VisitorPolicyFor(c.Request.Context(), &orgID)
			respond(c, http.StatusOK, p, err)
		}
	})
	router.PUT("/organizations/:id/visitor-settings", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok || !requireOrgAdmin(c, orgID) {
			return
		}
		var body struct {
			Period *stats.Period `json:"period"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid visitor settings: %w", service.ErrValidation, err))
			return
		}
		p, err := stats.SetOrgVisitorPeriod(c.Request.Context(), orgID, body.Period)
		respond(c, http.StatusOK, p, err)
	})
}
