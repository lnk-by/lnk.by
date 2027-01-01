package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/stats"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

// Live view and link decay (docs/ANALYTICS.md, "More analytics"): scoped like /stats/summary (org, platform,
// campaign, keys) and narrowed by the same drill-down filters. The live view needs statsLevel 3, the decay
// curve 2; filters need 3.

// liveLevel is the plan statsLevel the live view needs: per-minute detail, finer than level 3's hours (and a
// reason to upgrade during a launch); decayLevel is the decay curve's, a day-resolution series like level 2's.
const (
	liveLevel  = 3
	decayLevel = 2
)

// statsLive serves GET /stats/live: the scope's clicks in the last 60 minutes, per minute. Polled by the
// dashboard while visible; the query reads the last hour only.
func statsLive(c *gin.Context, org *uuid.UUID) {
	scope, ok := statsScope(c, org)
	if !ok {
		return
	}
	level, cities := 3, true
	if org != nil && !authzOf(c).IsSuperadmin() {
		ent, err := entitlement.ForOrg(c.Request.Context(), *org)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		level, cities = ent.StatsLevel, ent.CityStats
	}
	if level < liveLevel {
		abort(c, http.StatusForbidden, "your plan's statistics do not include the live view")
		return
	}
	if !statsFilters(c, &scope, level, cities) {
		return
	}
	c.Header("Cache-Control", "no-store")
	out, err := stats.LiveClicks(c.Request.Context(), scope, time.Now())
	respond(c, http.StatusOK, out, err)
}

// statsDecay serves GET /stats/decay: the scope's clicks in the range (clamped to the plan's history) by the
// age of their link, ?maxAge=1..365 days (default 90). ?since=created ignores the range: links created in the
// last year (within the plan's history), each followed from its day 0 (stats.DecayCurve).
func statsDecay(c *gin.Context, org *uuid.UUID) {
	q, level, ok := statsQuery(c, org)
	if !ok {
		return
	}
	if level < decayLevel {
		abort(c, http.StatusForbidden, "your plan's statistics do not include link decay")
		return
	}
	sinceCreation := false
	switch c.Query("since") {
	case "", "range":
	case "created":
		sinceCreation = true
		today := time.Now().In(q.Loc)
		q.To = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, q.Loc)
		q.From = q.To.AddDate(0, 0, -stats.DecaySinceCreationDays)
	default:
		abort(c, http.StatusBadRequest, "since must be created or range")
		return
	}
	if !statsFilters(c, &q.Scope, level, q.CityStats) {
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
	out, err := stats.DecayCurve(c.Request.Context(), q, maxAge, sinceCreation)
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

// statsGeo serves GET /stats/geo: the GeoIP database behind the country and city statistics
// (maxmind.Status). The file path is shown to a superadmin only.
func statsGeo(c *gin.Context) {
	info := maxmind.Status()
	if !authzOf(c).IsSuperadmin() {
		info.Path = ""
	}
	respond(c, http.StatusOK, info, nil)
}
