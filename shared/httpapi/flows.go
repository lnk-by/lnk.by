package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/ratelimit"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/preview"
	"github.com/lnk.by/shared/service/stats"
)

// Flows (docs/FLOWS.md): a page's beacon for exits that are not short links, and the flow report of a
// router or a page.

// exitLimiter bounds the exit beacons one client address may send: a visitor taps a few exits; more is
// a script. Per process, like the other limiters.
var exitLimiter = ratelimit.New(30, time.Minute)

// maxBeaconBody bounds a beacon's body (an id, a link and a short label).
const maxBeaconBody = 4 << 10

// pageExitBeacon serves POST /landingpages/:id/exit (public): a published page reports a click on one of
// its exits that is not a short link — {"id": "<stable id, optional>", "href": "<link>", "label": "…"}.
// Sent with navigator.sendBeacon as text/plain (no CORS preflight), so the body is parsed as JSON
// whatever its content type. Always answers 204: the page never reads the answer, and an ignored beacon
// (a bot, over the rate limit, an unknown page, a link that isn't an exit) should look the same.
func pageExitBeacon(c *gin.Context) {
	defer c.Status(http.StatusNoContent)
	ua := c.Request.UserAgent()
	if ua == "" || stats.IsBot(ua) || preview.IsCrawler(ua) {
		return
	}
	if ok, _ := exitLimiter.Allow(c.ClientIP()); !ok {
		return
	}
	var body struct {
		ID    string `json:"id"`
		Href  string `json:"href"`
		Label string `json:"label"`
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBeaconBody+1))
	if err != nil || len(raw) > maxBeaconBody || json.Unmarshal(raw, &body) != nil {
		return
	}
	exitID, ok := stats.NormalizeExit(body.ID, body.Href)
	if !ok {
		return
	}
	page, err := service.Retrieve(c.Request.Context(), landingpage.RetrieveSQL, c.Param("id"), nil, identityPage)
	if err != nil {
		return
	}
	if err := stats.RecordPageExit(c.Request.Context(), page.ID, exitID, body.Label, time.Now().UTC()); err != nil {
		slog.Warn("failed to record a page exit", "page", page.ID, "error", err)
	}
}

// flowReport serves GET /stats/flows/:kind/:id: where the visits of a router or a landing page went, over
// a date range in the viewer's zone (from, to, tz as /stats/summary). ?format=csv for CSV.
func flowReport(c *gin.Context, org *uuid.UUID) {
	if c.Query("campaign") != "" || c.Query("keys") != "" {
		// a flow is one router / page; its entry links may be in several campaigns, and an exit can't be
		// traced back to the entry link it came through (docs/FLOWS.md)
		abort(c, http.StatusBadRequest, "a flow is not narrowed by campaign or keys")
		return
	}
	q, level, ok := statsQuery(c, org)
	if !ok {
		return
	}
	id, err := uuid.FromString(c.Param("id"))
	if err != nil {
		abort(c, http.StatusBadRequest, "id must be a UUID")
		return
	}
	if level < 1 {
		abort(c, http.StatusForbidden, "statistics are not available on this plan")
		return
	}
	r, err := stats.FlowOf(c.Request.Context(), stats.FlowQuery{
		Kind: c.Param("kind"), ID: id, OrgID: org, From: q.From, To: q.To, Loc: q.Loc, HistoryDays: q.HistoryDays,
	}, level)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if c.Query("format") == "csv" {
		data, err := stats.FlowCSV(r)
		if err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		c.Header("Content-Disposition", `attachment; filename="flow-`+r.Kind+`-`+r.ID+`.csv"`)
		c.Data(http.StatusOK, "text/csv; charset=utf-8", []byte(data))
		return
	}
	respond(c, http.StatusOK, r, nil)
}
