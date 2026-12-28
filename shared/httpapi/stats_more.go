package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/stats"
)

// Live view and link decay (docs/ANALYTICS.md, "More analytics"): scoped like /stats/summary (org, platform,
// campaign, keys) and narrowed by the same drill-down filters. Both need statsLevel 2 (the daily series);
// filters need 3.

// liveDecayLevel is the plan statsLevel the live view and the decay curve need.
const liveDecayLevel = 2

// statsLive serves GET /stats/live: the scope's clicks in the last 60 minutes, per minute. Polled by the
// dashboard while visible; the query reads the last hour only.
func statsLive(c *gin.Context, org *uuid.UUID) {
	scope, ok := statsScope(c, org)
	if !ok {
		return
	}
	level := 3
	if org != nil && !authzOf(c).IsSuperadmin() {
		ent, err := entitlement.ForOrg(c.Request.Context(), *org)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		level = ent.StatsLevel
	}
	if level < liveDecayLevel {
		abort(c, http.StatusForbidden, "your plan's statistics do not include the live view")
		return
	}
	if !statsFilters(c, &scope, level) {
		return
	}
	c.Header("Cache-Control", "no-store")
	out, err := stats.LiveClicks(c.Request.Context(), scope, time.Now())
	respond(c, http.StatusOK, out, err)
}

// statsDecay serves GET /stats/decay: the scope's clicks in the range (clamped to the plan's history) by the
// age of their link, ?maxAge=1..365 days (default 90).
func statsDecay(c *gin.Context, org *uuid.UUID) {
	q, level, ok := statsQuery(c, org)
	if !ok {
		return
	}
	if level < liveDecayLevel {
		abort(c, http.StatusForbidden, "your plan's statistics do not include link decay")
		return
	}
	if !statsFilters(c, &q.Scope, level) {
		return
	}
	maxAge := 0
	if s := c.Query("maxAge"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > stats.MaxDecayDays {
			abort(c, http.StatusBadRequest, "maxAge must be 1..365 days")
			return
		}
		maxAge = n
	}
	historyFrom := stats.ClampHistory(&q)
	out, err := stats.DecayCurve(c.Request.Context(), q, maxAge)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	respond(c, http.StatusOK, decayResponse{
		From: q.From.Format(time.DateOnly), To: q.To.Format(time.DateOnly), TZ: q.Loc.String(), HistoryFrom: historyFrom,
		Decay: out,
	}, nil)
}

// decayResponse is a Decay with its range, as the summary reports one.
type decayResponse struct {
	From        string `json:"from"`
	To          string `json:"to"`
	TZ          string `json:"tz"`
	HistoryFrom string `json:"historyFrom,omitempty"`
	*stats.Decay
}
