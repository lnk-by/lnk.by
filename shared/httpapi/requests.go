package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/requests"
	"github.com/lnk.by/shared/utils"
)

// Requests with threads (docs/REQUESTS.md). Every route needs a signed-in user; who may see, comment on,
// withdraw and decide a request is checked by the service (requester / deciders). The organization of a new
// request is the active one (X-Org-Id). A blocked account reaches these routes too (authzMiddleware), for its
// own requests and an appeal of the account only.

const requestsPrefix = "/requests"

// blockedAccountAllowed reports whether a blocked (not cancelled or deleted) account may go on to this route:
// only the requests routes, so it can appeal (docs/REQUESTS.md, "Blocked accounts").
func blockedAccountAllowed(c *gin.Context, status utils.Status) bool {
	p := c.FullPath()
	return status == utils.StatusBlocked && (p == requestsPrefix || strings.HasPrefix(p, requestsPrefix+"/"))
}

func requestActor(c *gin.Context) (requests.Actor, bool) {
	if !requireUser(c) {
		return requests.Actor{}, false
	}
	ac := authzOf(c)
	p := principalOf(c)
	return requests.Actor{UserID: p.ID, Email: p.Email, Superadmin: ac.IsSuperadmin(), BlockedAccount: ac.AccountBlocked()}, true
}

// decisionBody is a decision: an optional comment, the rest are the type's options.
func decisionBody(c *gin.Context) (requests.DecideInput, bool) {
	var raw map[string]json.RawMessage
	if c.Request.ContentLength != 0 {
		if !readJSON(c, &raw) {
			return requests.DecideInput{}, false
		}
	}
	var in requests.DecideInput
	if v, ok := raw["comment"]; ok {
		_ = json.Unmarshal(v, &in.Comment)
		delete(raw, "comment")
	}
	if len(raw) > 0 {
		in.Params, _ = json.Marshal(raw)
	}
	return in, true
}

func registerRequestRoutes(router *gin.Engine) {
	g := router.Group(requestsPrefix)
	g.GET("", func(c *gin.Context) {
		a, ok := requestActor(c)
		if !ok {
			return
		}
		limit, _ := strconv.Atoi(c.Query("limit"))
		offset, _ := strconv.Atoi(c.Query("offset"))
		page, err := requests.List(c.Request.Context(), a, requests.ListQuery{
			Box: c.Query("box"), Status: c.Query("status"), Type: c.Query("type"), Limit: limit, Offset: offset,
		})
		respond(c, http.StatusOK, page, err)
	})
	g.GET("/summary", func(c *gin.Context) {
		if a, ok := requestActor(c); ok {
			s, err := requests.Summarize(c.Request.Context(), a)
			respond(c, http.StatusOK, s, err)
		}
	})
	g.POST("", func(c *gin.Context) {
		a, ok := requestActor(c)
		if !ok {
			return
		}
		var in requests.CreateInput
		if !readJSON(c, &in) {
			return
		}
		var org *uuid.UUID
		if ac := authzOf(c); !a.BlockedAccount {
			org = ac.OrgID
		}
		r, err := requests.Create(c.Request.Context(), a, org, in)
		respond(c, http.StatusCreated, r, err)
	})
	g.GET("/:id", func(c *gin.Context) {
		a, ok := requestActor(c)
		if !ok {
			return
		}
		if id, ok := parseUUIDParam(c, "id"); ok {
			th, err := requests.Get(c.Request.Context(), a, id)
			respond(c, http.StatusOK, th, err)
		}
	})
	g.POST("/:id/comments", func(c *gin.Context) {
		a, ok := requestActor(c)
		if !ok {
			return
		}
		id, ok := parseUUIDParam(c, "id")
		if !ok {
			return
		}
		var body struct {
			Body string `json:"body"`
		}
		if !readJSON(c, &body) {
			return
		}
		th, err := requests.AddComment(c.Request.Context(), a, id, body.Body)
		respond(c, http.StatusCreated, th, err)
	})
	g.POST("/:id/withdraw", func(c *gin.Context) {
		a, ok := requestActor(c)
		if !ok {
			return
		}
		if id, ok := parseUUIDParam(c, "id"); ok {
			th, err := requests.Withdraw(c.Request.Context(), a, id)
			respond(c, http.StatusOK, th, err)
		}
	})
	decide := func(approve bool) gin.HandlerFunc {
		return func(c *gin.Context) {
			a, ok := requestActor(c)
			if !ok {
				return
			}
			id, ok := parseUUIDParam(c, "id")
			if !ok {
				return
			}
			in, ok := decisionBody(c)
			if !ok {
				return
			}
			var th *requests.Thread
			var err error
			if approve {
				th, err = requests.Approve(c.Request.Context(), a, id, in)
			} else {
				th, err = requests.Reject(c.Request.Context(), a, id, in)
			}
			respond(c, http.StatusOK, th, err)
		}
	}
	g.POST("/:id/approve", decide(true))
	g.POST("/:id/reject", decide(false))
}
