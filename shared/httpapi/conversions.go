package httpapi

// Conversion tracking (docs/CONVERSIONS.md): the organization's settings and publishable keys, the server API
// (/track/lead, /track/sale, /track/refund with an API token), the browser endpoint lnkby.js posts to with a
// publishable key, the script itself, and the funnel report.

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/ratelimit"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/conversion"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/stats"
)

//go:embed lnkby.js
var lnkbyJS []byte

// browserTrackPrefix is the browser endpoint's path; its preflight is answered by the route, not by the
// generic CORS middleware (which allows any origin).
const browserTrackPrefix = "/track/browser/"

// maxTrackBody bounds a track request body.
const maxTrackBody = 4 << 10

// Browser endpoint rate limits, per process (a shared store is needed once the API runs on many instances,
// see docs/CONVERSIONS.md): per publishable key and client IP, and per key.
var (
	browserIPLimiter  = ratelimit.New(60, time.Minute)
	browserKeyLimiter = ratelimit.New(1200, time.Minute)
)

// conversionNow is the clock of the track routes (tests move it).
var conversionNow = time.Now

// ConversionSettingsView is GET /organizations/:id/conversion-settings: the settings plus what the plan
// allows this month.
type ConversionSettingsView struct {
	conversion.Settings
	Available bool   `json:"available"` // the plan includes conversion tracking
	Limit     int    `json:"limit"`     // conversions a month; -1 = unlimited
	Used      int    `json:"used"`      // this month (UTC)
	Month     string `json:"month"`     // YYYY-MM
}

func registerConversionRoutes(router *gin.Engine) {
	router.GET("/organizations/:id/conversion-settings", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok || !requireOrgMember(c, orgID) {
			return
		}
		view, err := conversionSettingsView(c, orgID)
		respond(c, http.StatusOK, view, err)
	})
	router.PUT("/organizations/:id/conversion-settings", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok || !requireOrgAdmin(c, orgID) {
			return
		}
		var body conversion.Settings
		if err := c.ShouldBindJSON(&body); err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid conversion settings: %w", service.ErrValidation, err))
			return
		}
		if body.Enabled && !requireConversionsPlan(c, orgID) {
			return
		}
		if err := conversion.SetSettings(c.Request.Context(), orgID, body); err != nil {
			respond(c, http.StatusOK, nil, err)
			return
		}
		view, err := conversionSettingsView(c, orgID)
		respond(c, http.StatusOK, view, err)
	})

	router.GET("/organizations/:id/conversion-keys", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if ok && requireOrgAdmin(c, orgID) {
			keys, err := conversion.ListKeys(c.Request.Context(), orgID)
			respond(c, http.StatusOK, keys, err)
		}
	})
	router.POST("/organizations/:id/conversion-keys", func(c *gin.Context) {
		orgID, ok := parseUUIDParam(c, "id")
		if !ok || !requireOrgAdmin(c, orgID) || !requireConversionsPlan(c, orgID) {
			return
		}
		var body conversion.KeyInput
		if err := c.ShouldBindJSON(&body); err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid key: %w", service.ErrValidation, err))
			return
		}
		k, err := conversion.CreateKey(c.Request.Context(), orgID, &principalOf(c).ID, body)
		respond(c, http.StatusCreated, k, err)
	})
	router.PUT("/organizations/:id/conversion-keys/:kid", func(c *gin.Context) {
		orgID, kid, ok := conversionKeyParams(c)
		if !ok {
			return
		}
		var body conversion.KeyInput
		if err := c.ShouldBindJSON(&body); err != nil {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid key: %w", service.ErrValidation, err))
			return
		}
		k, err := conversion.UpdateKey(c.Request.Context(), orgID, kid, body)
		respond(c, http.StatusOK, k, err)
	})
	router.POST("/organizations/:id/conversion-keys/:kid/rotate", func(c *gin.Context) {
		orgID, kid, ok := conversionKeyParams(c)
		if !ok || !requireConversionsPlan(c, orgID) {
			return
		}
		k, err := conversion.RotateKey(c.Request.Context(), orgID, kid, &principalOf(c).ID)
		respond(c, http.StatusCreated, k, err)
	})
	router.DELETE("/organizations/:id/conversion-keys/:kid", func(c *gin.Context) {
		orgID, kid, ok := conversionKeyParams(c)
		if ok {
			respond(c, http.StatusNoContent, nil, conversion.RevokeKey(c.Request.Context(), orgID, kid))
		}
	})

	// Server-side API: an API token (or a signed-in member) of the organization.
	router.POST("/track/lead", func(c *gin.Context) {
		var body conversion.Lead
		if org, ok := trackRequest(c, &body); ok {
			res, err := conversion.TrackLead(c.Request.Context(), org, body, conversion.SourceServer, conversionNow())
			respondTrack(c, res, err)
		}
	})
	router.POST("/track/sale", func(c *gin.Context) {
		var body conversion.Sale
		if org, ok := trackRequest(c, &body); ok {
			res, err := conversion.TrackSale(c.Request.Context(), org, body, conversion.SourceServer, conversionNow())
			respondTrack(c, res, err)
		}
	})
	router.POST("/track/refund", func(c *gin.Context) {
		var body conversion.Refund
		if org, ok := trackRequest(c, &body); ok {
			res, err := conversion.TrackRefund(c.Request.Context(), org, body, conversion.SourceServer, conversionNow())
			respondTrack(c, res, err)
		}
	})

	// The browser endpoint: a publishable key, from one of its allowed origins.
	router.OPTIONS(browserTrackPrefix+":key", browserPreflight)
	router.POST(browserTrackPrefix+":key", browserTrack)

	// The script, served by the API (embedded in the binary).
	router.GET("/lnkby.js", func(c *gin.Context) {
		c.Header("Cache-Control", "public, max-age=3600")
		c.Header(accessControlAllowOriginHeader, allowAnyOrigin)
		c.Data(http.StatusOK, "application/javascript; charset=utf-8", lnkbyJS)
	})

	statsScopeRoute(router, "/stats/conversions", conversionReport)
	statsScopeRoute(router, "/stats/conversions/export", conversionExport)
}

func conversionKeyParams(c *gin.Context) (org, kid uuid.UUID, ok bool) {
	if org, ok = parseUUIDParam(c, "id"); !ok || !requireOrgAdmin(c, org) {
		return org, kid, false
	}
	kid, ok = parseUUIDParam(c, "kid")
	return org, kid, ok
}

func conversionSettingsView(c *gin.Context, org uuid.UUID) (*ConversionSettingsView, error) {
	ctx := c.Request.Context()
	s, err := conversion.GetSettings(ctx, org)
	if err != nil {
		return nil, err
	}
	ent, err := entitlement.ForOrg(ctx, org)
	if err != nil {
		return nil, err
	}
	now := conversionNow()
	used, err := conversion.Used(ctx, org, now)
	if err != nil {
		return nil, err
	}
	return &ConversionSettingsView{Settings: s, Available: ent.ConversionsMonthly != 0, Limit: ent.ConversionsMonthly, Used: used,
		Month: conversion.Month(now).Format("2006-01")}, nil
}

// requireConversionsPlan refuses (403) when the organization's plan has no conversion tracking; a superadmin
// may still configure it.
func requireConversionsPlan(c *gin.Context, org uuid.UUID) bool {
	if authzOf(c).IsSuperadmin() {
		return true
	}
	ent, err := entitlement.ForOrg(c.Request.Context(), org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return false
	}
	if ent.ConversionsMonthly == 0 {
		abort(c, http.StatusForbidden, "conversion tracking is not included in this organization's plan")
		return false
	}
	return true
}

// trackRequest admits a server-side track call (an API token or a member of the active organization) and
// reads its JSON body. ok=false: the response was written.
func trackRequest(c *gin.Context, body any) (uuid.UUID, bool) {
	if !requireActiveOrg(c) {
		return uuid.Nil, false
	}
	org := authzOf(c).OrgID
	if org == nil {
		abort(c, http.StatusBadRequest, "select an organization ("+orgIDHeader+")")
		return uuid.Nil, false
	}
	if !readTrackBody(c, body) {
		return uuid.Nil, false
	}
	return *org, true
}

func readTrackBody(c *gin.Context, body any) bool {
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, maxTrackBody+1))
	if err != nil {
		abort(c, http.StatusBadRequest, "failed to read the request body")
		return false
	}
	if len(data) > maxTrackBody {
		abort(c, http.StatusRequestEntityTooLarge, "the request body is too large")
		return false
	}
	if err := strictJSON(data, body); err != nil {
		abort(c, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

// strictJSON decodes one JSON object into v, refusing unknown fields (a misspelt "click_id" is an error, not
// a silently unattributed conversion) and trailing data.
func strictJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("unexpected data after the JSON object")
	}
	return nil
}

// respondTrack answers a track call: 201 for a new conversion, 200 for a duplicate (already recorded).
func respondTrack(c *gin.Context, res *conversion.Result, err error) {
	status := http.StatusCreated
	if res != nil && res.Duplicate {
		status = http.StatusOK
	}
	respond(c, status, res, err)
}

// browserBody is what lnkby.js posts.
type browserBody struct {
	Type       string `json:"type"` // lead | sale; empty: a sale when amount or invoiceId is given
	EventName  string `json:"eventName"`
	ClickID    string `json:"clickId"`
	CustomerID string `json:"customerId"`
	Amount     *int64 `json:"amount"`
	Currency   string `json:"currency"`
	InvoiceID  string `json:"invoiceId"`
}

// browserCORS checks the publishable key and the Origin and, when both pass, allows that origin (only). It
// writes the refusal itself and reports whether the request may go on.
func browserCORS(c *gin.Context) (*conversion.KeyOrg, bool) {
	origin := c.GetHeader("Origin")
	ko, err := conversion.Authenticate(c.Request.Context(), c.Param("key"), origin)
	switch {
	case errors.Is(err, conversion.ErrUnknownKey):
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
		return nil, false
	case errors.Is(err, conversion.ErrOriginNotAllowed):
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return nil, false
	case err != nil:
		respond(c, http.StatusOK, nil, err)
		return nil, false
	}
	c.Header(accessControlAllowOriginHeader, origin)
	c.Header("Vary", "Origin")
	return ko, true
}

func browserPreflight(c *gin.Context) {
	if _, ok := browserCORS(c); !ok {
		return
	}
	c.Header(accessControlAllowMethodsHeader, "POST, OPTIONS")
	c.Header(accessControlAllowHeadersHeader, contentTypeHeader)
	c.Header("Access-Control-Max-Age", "600")
	c.AbortWithStatus(http.StatusNoContent)
}

func browserTrack(c *gin.Context) {
	ko, ok := browserCORS(c)
	if !ok {
		return
	}
	if !throttle(c, browserKeyLimiter, ko.KeyID.String()) || !throttle(c, browserIPLimiter, ko.KeyID.String()+"|"+c.ClientIP()) {
		return
	}
	var body browserBody
	if !readTrackBody(c, &body) {
		return
	}
	ctx, now := c.Request.Context(), conversionNow()
	typ := strings.ToLower(strings.TrimSpace(body.Type))
	if typ == "" {
		typ = string(conversion.TypeLead)
		if body.Amount != nil || body.InvoiceID != "" {
			typ = string(conversion.TypeSale)
		}
	}
	var res *conversion.Result
	var err error
	switch conversion.Type(typ) {
	case conversion.TypeLead:
		res, err = conversion.TrackLead(ctx, ko.OrgID, conversion.Lead{ClickID: body.ClickID, CustomerID: body.CustomerID, EventName: body.EventName},
			conversion.SourceBrowser, now)
	case conversion.TypeSale:
		res, err = conversion.TrackSale(ctx, ko.OrgID, conversion.Sale{ClickID: body.ClickID, CustomerID: body.CustomerID, EventName: body.EventName,
			Amount: body.Amount, Currency: body.Currency, InvoiceID: body.InvoiceID}, conversion.SourceBrowser, now)
	default:
		abort(c, http.StatusBadRequest, `type must be "lead" or "sale" (refunds only through the server API)`)
		return
	}
	if err != nil {
		status, body := conversionError(err)
		c.AbortWithStatusJSON(status, gin.H{"error": body})
		return
	}
	status := http.StatusCreated
	if res.Duplicate {
		status = http.StatusOK
	}
	c.JSON(status, res)
}

// conversionError maps a track error for the browser endpoint (respond would set Allow-Origin: *).
func conversionError(err error) (int, string) {
	switch {
	case errors.Is(err, service.ErrValidation), errors.Is(err, service.ErrInvalidInput):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, service.ErrForbidden):
		return http.StatusForbidden, err.Error()
	case errors.Is(err, service.ErrNotFound):
		return http.StatusNotFound, err.Error()
	default:
		return http.StatusInternalServerError, "failed to record the conversion"
	}
}

// conversionAllowed reports whether a stats caller may see conversions: a superadmin or the platform view
// always, an organization when its plan includes conversion tracking. ok=false: the response was written.
func conversionAllowed(c *gin.Context, org *uuid.UUID) bool {
	if org == nil || authzOf(c).IsSuperadmin() {
		return true
	}
	return requireConversionsPlan(c, *org)
}

// conversionReport is GET /stats/conversions: the funnel and revenue of a scope (as /stats/summary's).
func conversionReport(c *gin.Context, org *uuid.UUID) {
	q, _, ok := statsQuery(c, org)
	if !ok || !conversionAllowed(c, org) {
		return
	}
	r, err := stats.ConversionsOf(c.Request.Context(), q)
	respond(c, http.StatusOK, r, err)
}

// conversionExport is GET /stats/conversions/export: one CSV row per conversion in the scope and range.
func conversionExport(c *gin.Context, org *uuid.UUID) {
	q, _, ok := statsQuery(c, org)
	if !ok || !conversionAllowed(c, org) {
		return
	}
	stats.ClampHistory(&q)
	attachment(c, "text/csv; charset=utf-8", fmt.Sprintf("lnkby-conversions_%s_%s.csv", q.From.Format(time.DateOnly), q.To.Format(time.DateOnly)))
	w := bufio.NewWriterSize(c.Writer, 64<<10)
	_, _ = w.WriteString(utf8BOM)
	cw := csv.NewWriter(w)
	err := stats.ExportConversions(c.Request.Context(), q, func(row []string) error { return cw.Write(row) })
	cw.Flush()
	if err == nil {
		err = cw.Error()
	}
	if err == nil {
		err = w.Flush()
	}
	if err != nil {
		_ = c.Error(err)
	}
}
