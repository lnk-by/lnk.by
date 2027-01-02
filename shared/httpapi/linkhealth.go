package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/linkhealth"
)

// Link health monitoring and failover (docs/LINK_HEALTH.md). Every route works in the selected organization:
// members read and take slots (within the plan's quota), stop monitoring a host they added (admins: any).

func registerLinkHealthRoutes(router *gin.Engine) {
	member := func(h func(c *gin.Context, org uuid.UUID)) gin.HandlerFunc {
		return func(c *gin.Context) {
			if org, ok := notificationOrg(c); ok {
				h(c, org)
			}
		}
	}
	router.GET("/monitoring/hosts", member(func(c *gin.Context, org uuid.UUID) {
		page, err := linkhealth.Hosts(c.Request.Context(), org)
		respond(c, http.StatusOK, page, err)
	}))
	router.POST("/monitoring/hosts", member(func(c *gin.Context, org uuid.UUID) {
		var in struct {
			Host string `json:"host"`
		}
		if !readJSON(c, &in) {
			return
		}
		ctx := c.Request.Context()
		if err := linkhealth.AddHost(ctx, org, principalOf(c).UserID(), in.Host); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		page, err := linkhealth.Hosts(ctx, org)
		respond(c, http.StatusCreated, page, err)
	}))
	router.DELETE("/monitoring/hosts/:host", member(func(c *gin.Context, org uuid.UUID) {
		err := linkhealth.RemoveHost(c.Request.Context(), org, principalOf(c).UserID(), authzOf(c).IsOrgAdmin(), c.Param("host"))
		respond(c, http.StatusNoContent, nil, err)
	}))
	router.GET("/monitoring/coverage", member(func(c *gin.Context, org uuid.UUID) {
		v, err := linkhealth.CoverageFor(c.Request.Context(), org, c.Query("target"))
		respond(c, http.StatusOK, v, err)
	}))
	router.GET("/link-health", member(func(c *gin.Context, org uuid.UUID) {
		badges, err := linkhealth.Badges(c.Request.Context(), org)
		respond(c, http.StatusOK, gin.H{"links": badges}, err)
	}))
	router.GET("/shorturls/:id/health", member(func(c *gin.Context, org uuid.UUID) {
		v, err := linkhealth.GetLinkHealth(c.Request.Context(), org, c.Param("id"))
		respond(c, http.StatusOK, v, err)
	}))
	router.PUT("/shorturls/:id/health", member(func(c *gin.Context, org uuid.UUID) {
		var in linkhealth.SetLinkHealthInput
		if !readJSON(c, &in) {
			return
		}
		v, err := linkhealth.SetLinkHealth(c.Request.Context(), org, principalOf(c).UserID(), c.Param("id"), in)
		respond(c, http.StatusOK, v, err)
	}))
}
