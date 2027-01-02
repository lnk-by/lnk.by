// Package unavailable answers a short-link visit that can't redirect: an unknown code, an expired or
// not-yet-active link, a disabled one, a used-up click limit, or a server error (docs/CLICK_EVENTS.md,
// "Visitor page").
//
// The answer is content-negotiated. A browser (Accept names text/html) gets a small self-contained HTML
// page in its language that says what happened; everyone else (curl, API clients, integrations) gets
// the JSON body it always got. The status is the same either way: 404, 429 (with Retry-After when the
// limit resets) or 500. Every redirect entry point (the standalone server's gin route and the AWS
// redirect lambda) answers through this package, so they behave the same.
package unavailable

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/shorturl"
	"github.com/lnk.by/shared/service/visitorlang"
	"github.com/lnk.by/shared/transport"
	"github.com/lnk.by/shared/utils"
)

// Reason is why a link didn't redirect, as the visitor page tells it.
type Reason string

// The reasons the visitor page tells apart.
const (
	NotFound    Reason = "not_found"   // no such code (or a deleted one)
	Expired     Reason = "expired"     // past its valid_until
	NotYet      Reason = "not_yet"     // before its valid_from (the page shows when it starts)
	Disabled    Reason = "disabled"    // turned off: status cancelled (or blocked, should links ever get that state); worded neutrally
	HourLimit   Reason = "hour_limit"  // the hourly click limit is used up (the page shows when it resets)
	DayLimit    Reason = "day_limit"   // the daily click limit is used up (the page shows when it resets)
	Exhausted   Reason = "exhausted"   // the lifetime click limit is used up
	ServerError Reason = "error"       // something failed on our side
	TargetDown  Reason = "target_down" // the monitored target is down and no backup works (docs/LINK_HEALTH.md)
)

// Visitor is what of the request the answer depends on.
type Visitor struct {
	Accept         string // the Accept header
	AcceptLanguage string // the Accept-Language header
	AppBase        string // the web app's origin, the footer's link (see AppBase)
}

// WantsHTML says whether the visitor takes an HTML page (a browser) rather than JSON.
func (v Visitor) WantsHTML() bool {
	return strings.Contains(strings.ToLower(v.Accept), "text/html")
}

// Response is the HTTP answer to send: the status, the headers and the body.
type Response struct {
	Status  int
	Headers map[string]string
	Body    string
}

const (
	contentTypeJSON = "application/json"
	contentTypeHTML = "text/html; charset=utf-8"
)

// ForLookupError answers a redirect whose lookup of key (shorturl.RetrieveValidSQL) failed with err. A
// browser's not-found is classified with one more query (shorturl.LookupState) to tell an unknown code
// from an expired, not-yet-active or disabled link; that query runs only here, on the failure path, and
// only for a browser, so neither a working redirect nor an API client pays it.
func ForLookupError(ctx context.Context, key string, err error, v Visitor) Response {
	status, body := transport.Respond(http.StatusOK, nil, err)
	if !v.WantsHTML() {
		return jsonResponse(status, body)
	}
	reason, at := ServerError, time.Time{}
	if status == http.StatusNotFound {
		reason, at = Classify(ctx, key)
	}
	return htmlResponse(status, reason, at, v)
}

// ForError answers a redirect that failed with err after the link resolved (e.g. reading its password).
func ForError(err error, v Visitor) Response {
	status, body := transport.Respond(http.StatusOK, nil, err)
	if !v.WantsHTML() {
		return jsonResponse(status, body)
	}
	reason := ServerError
	if status == http.StatusNotFound {
		reason = NotFound
	}
	return htmlResponse(status, reason, time.Time{}, v)
}

// ForLimit answers a click on url (as RetrieveValidSQL reads it) that a used-up click limit refuses:
// 429 with Retry-After when the limit resets, and ok=false when no limit refuses it. The JSON body is
// {"error": shorturl.GetLimitExceededMessage}, as it always was.
func ForLimit(url *shorturl.ShortURL, v Visitor, now time.Time) (Response, bool) {
	period, reset := shorturl.LimitExceeded(url, now)
	if period == "" {
		return Response{}, false
	}
	var resp Response
	if v.WantsHTML() {
		reason := HourLimit
		switch period {
		case shorturl.LimitTotal:
			reason = Exhausted
		case shorturl.LimitDay:
			reason = DayLimit
		}
		resp = htmlResponse(http.StatusTooManyRequests, reason, reset, v)
	} else {
		msg, _ := shorturl.GetLimitExceededMessage(url, v.AcceptLanguage)
		b, _ := json.Marshal(map[string]string{"error": msg})
		resp = jsonResponse(http.StatusTooManyRequests, string(b))
	}
	if !reset.IsZero() { // the lifetime total never resets: no Retry-After
		resp.Headers["Retry-After"] = strconv.Itoa(max(1, int(reset.Sub(now).Seconds())))
	}
	return resp, true
}

// TargetDownRetry is the Retry-After of the "temporarily unavailable" answer, in seconds.
const TargetDownRetry = 300

// ForTargetDown answers a click on a monitored link whose target is down when no backup works and the link asks
// for the unavailable page (docs/LINK_HEALTH.md, "Failover"): 503 with Retry-After.
func ForTargetDown(v Visitor) Response {
	var resp Response
	if v.WantsHTML() {
		resp = htmlResponse(http.StatusServiceUnavailable, TargetDown, time.Time{}, v)
	} else {
		resp = jsonResponse(http.StatusServiceUnavailable, `{"error":"the link's destination is temporarily unavailable"}`)
	}
	resp.Headers["Retry-After"] = strconv.Itoa(TargetDownRetry)
	return resp
}

// Classify tells why key didn't resolve, and the instant that goes with it (when a not-yet-active link
// starts; zero otherwise). The target and the owner are never read.
func Classify(ctx context.Context, key string) (Reason, time.Time) {
	st, err := shorturl.LookupState(ctx, key)
	if err != nil {
		if !errors.Is(err, service.ErrNotFound) {
			slog.Warn("failed to classify an unresolved short URL", "key", key, "error", err)
		}
		return NotFound, time.Time{}
	}
	switch {
	case st.Status == utils.StatusCancelled || st.Status == utils.StatusBlocked:
		// A link has no moderation state today (URL risk screening refuses unsafe targets at creation;
		// the shorturl status CHECK has no 'blocked'), but a turned-off one is told apart, neutrally.
		return Disabled, time.Time{}
	case st.Status != utils.StatusActive:
		return NotFound, time.Time{}
	case st.Now.Before(st.ValidFrom):
		return NotYet, st.ValidFrom
	case st.Now.After(st.ValidUntil):
		return Expired, time.Time{}
	}
	return NotFound, time.Time{} // it became valid between the two reads: as good as unknown
}

// AppBase is the web app's origin the visitor page's footer links to: the first APP_BASE_URL entry
// (deployments may list several, comma-separated), else fallback (the request's own origin).
func AppBase(fallback string) string {
	first, _, _ := strings.Cut(os.Getenv("APP_BASE_URL"), ",")
	if b := strings.TrimRight(strings.TrimSpace(first), "/"); b != "" {
		return b
	}
	return strings.TrimRight(fallback, "/")
}

func jsonResponse(status int, body string) Response {
	return Response{Status: status, Headers: map[string]string{"Content-Type": contentTypeJSON}, Body: body}
}

func htmlResponse(status int, reason Reason, at time.Time, v Visitor) Response {
	return Response{
		Status: status,
		Headers: map[string]string{
			"Content-Type":  contentTypeHTML,
			"Cache-Control": "no-store",
			"X-Robots-Tag":  "noindex",
		},
		Body: Render(reason, at, visitorlang.Pick(v.AcceptLanguage), v.AppBase),
	}
}
