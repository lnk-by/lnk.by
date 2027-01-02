package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	neturl "net/url"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/linkpassword"
	"github.com/lnk.by/shared/service/preview"
	"github.com/lnk.by/shared/service/router"
	"github.com/lnk.by/shared/service/routing"
	"github.com/lnk.by/shared/service/shorturl"
	"github.com/lnk.by/shared/service/stats"
	"github.com/lnk.by/shared/service/unavailable"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	lambdasdk "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
)

var lambdaClient *lambdasdk.Client

func init() {
	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		panic("failed to load AWS config: " + err.Error())
	}
	lambdaClient = lambdasdk.NewFromConfig(cfg)
}

func redirect(ctx context.Context, req events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	key := req.PathParameters[service.IdParam]
	slog.Info("Handling redirect", "RawPath", req.RawPath, "param[key]", key)

	url, err := service.RetrieveValue(ctx, shorturl.RetrieveValidSQL, key)
	if err != nil {
		// A preview crawler hitting an EXPIRED link: drop its cached preview + thumbnail. Synchronous
		// (a lambda can't rely on a goroutine after it returns); only for crawlers, so it's rare.
		if preview.IsCrawler(req.Headers["user-agent"]) {
			preview.CleanupExpired(key)
		}
		// A browser gets a page saying why, the rest the JSON it always got (docs/CLICK_EVENTS.md).
		return lambdaResponse(unavailable.ForLookupError(ctx, key, err, redirectVisitor(req))), nil
	}
	if resp, refused := unavailable.ForLimit(url, redirectVisitor(req), time.Now()); refused {
		return lambdaResponse(resp), nil
	}

	// A password-protected link: a crawler gets a neutral card, a visitor the password form until they
	// unlock it (same gate as the standalone server, docs/LINK_PASSWORD.md). After validity and limits,
	// so an expired/exhausted link never shows a form.
	method := req.RequestContext.HTTP.Method
	var unlock linkpassword.Result
	if url.HasPassword {
		var resp *events.APIGatewayV2HTTPResponse
		if unlock, resp = gatePassword(ctx, req, url); resp != nil {
			return *resp, nil
		}
	} else if method != "" && method != http.MethodGet && method != http.MethodHead {
		return events.APIGatewayV2HTTPResponse{StatusCode: http.StatusMethodNotAllowed}, nil
	}

	// Messenger/social preview crawlers get the target's cached OG tags (if any), not a redirect, so a
	// shared short link shows a thumbnail. Not counted as a click.
	if !url.HasPassword && preview.IsCrawler(req.Headers["user-agent"]) {
		if meta, ok := preview.Load(ctx, key); ok {
			host := req.Headers["host"]
			if host == "" {
				host = req.RequestContext.DomainName
			}
			base := "https://" + host
			meta.Image = preview.AbsoluteImage(meta.Image, base)
			return events.APIGatewayV2HTTPResponse{
				StatusCode: http.StatusOK,
				Headers:    map[string]string{"Content-Type": "text/html; charset=utf-8", "Referrer-Policy": "no-referrer"},
				Body:       preview.HTML(meta, base+"/"+key, url.Destination()),
			}, nil
		}
	}

	location := url.Destination()
	var cookies []string
	var flow router.Resolution // the flow columns of the click (docs/FLOWS.md)
	switch {
	case url.RouterID != nil:
		// Transparent station: evaluate the router against this request and follow the chain.
		visitor := routing.VisitorFromCookieHeader(strings.Join(req.Cookies, "; ") + "; " + req.Headers["cookie"])
		fresh := visitor == ""
		if fresh {
			visitor = routing.NewVisitorID()
		}
		rc := routing.BuildContext(ctx, req.Headers["user-agent"], req.RequestContext.HTTP.SourceIP, req.Headers["accept-language"], time.Now())
		rc.Visitor = visitor
		flow = router.ResolveURL(ctx, url, rc)
		location = flow.URL
		if flow.UsedRnd && fresh {
			// a split router (docs/FLOWS.md): keep the visitor in the same branch on their next visit
			// (API Gateway is HTTPS-only)
			cookies = append(cookies, routing.VisitorCookieFor(visitor, true).String())
		}
	case url.LandingPageID != nil:
		// A private page (behind a password) is served by the app at /p, the rest statically. Carry the
		// entry key so an interstitial page can resolve its CTA's onward target (and, for a protected
		// link, the unlock token the target lookup and /p ask for).
		location = url.PageDestination(ctx)
		location += "?s=" + url.Key
		if unlock.Token != "" {
			location += "&u=" + neturl.QueryEscape(unlock.Token)
		}
		flow.ToPage = url.LandingPageID
	default:
		// Link health failover (docs/LINK_HEALTH.md): the monitored target is down — a backup, or the
		// "temporarily unavailable" page; read from the same row, no extra query.
		if fo := url.Failover(); fo != nil {
			if *fo == "" {
				return lambdaResponse(unavailable.ForTargetDown(redirectVisitor(req))), nil
			}
			location = *fo
		}
	}
	// UTM passthrough (docs/UTM.md), exactly as the standalone server's redirect does.
	if query, err := neturl.ParseQuery(req.RawQueryString); err == nil || len(query) > 0 {
		location = url.WithForwardedParams(ctx, location, query)
	}
	// Conversion tracking (docs/CONVERSIONS.md): the click id goes to the target as lnk_cid and, inside the
	// stats event, to the stats-record lambda that writes the click row.
	location, clickID := url.WithConversionClickID(location, req.Headers["user-agent"], time.Now())
	// After routing, so the router hops travel in the same stats event as the click.
	if err := sendStatistics(ctx, key, req, url, flow, clickID); err != nil {
		slog.Warn("Failed to send stats", "error", err)
	}

	status := http.StatusMovedPermanently // TODO: in future we can return 302 if the URL TTL is short or 307 or  308 if we will support methods other then GET
	switch {
	case method == http.MethodPost:
		status = http.StatusSeeOther // after the password form: GET the destination
	case url.HasPassword:
		status = http.StatusFound // never a permanent redirect for a protected link
	case url.Failover() != nil:
		status = http.StatusFound // a backup while the target is down: never permanent
	}
	resp := events.APIGatewayV2HTTPResponse{
		StatusCode: status,
		Headers: map[string]string{
			"Location":        location,
			"Cache-Control":   "no-store, no-cache, must-revalidate, max-age=0",
			"Referrer-Policy": "no-referrer", // don't leak the short-URL origin; some WAFs (Akamai) block on it
		},
	}
	if unlock.SetCookie != nil {
		cookies = append(cookies, unlock.SetCookie.String())
	}
	resp.Cookies = cookies
	return resp, nil
}

// gatePassword runs the password gate (linkpassword.Gate) for a protected link. A non-nil response is
// the page to return (form, crawler card or error); nil means the visitor is unlocked and the redirect
// continues (with Result.SetCookie to send after a successful form POST).
func gatePassword(ctx context.Context, req events.APIGatewayV2HTTPRequest, url *shorturl.ShortURL) (linkpassword.Result, *events.APIGatewayV2HTTPResponse) {
	lock, err := shorturl.PasswordLock(ctx, url.Key)
	if err != nil {
		resp := lambdaResponse(unavailable.ForError(err, redirectVisitor(req)))
		return linkpassword.Result{}, &resp
	}
	method := req.RequestContext.HTTP.Method
	password := ""
	if method == http.MethodPost {
		password = formPassword(req)
	}
	host := req.Headers["host"]
	if host == "" {
		host = req.RequestContext.DomainName
	}
	res := linkpassword.Gate(linkpassword.Visit{
		Method:         method,
		Key:            url.Key,
		ClientIP:       req.RequestContext.HTTP.SourceIP,
		AcceptLanguage: req.Headers["accept-language"],
		Crawler:        preview.IsCrawler(req.Headers["user-agent"]),
		Cookie:         requestCookie(req, linkpassword.CookieName(url.Key)),
		Password:       password,
		Secure:         true, // API Gateway is HTTPS-only
		ShortURL:       "https://" + host + req.RawPath,
	}, lock, time.Now())
	if res.Unlocked {
		return res, nil
	}
	return res, &events.APIGatewayV2HTTPResponse{StatusCode: res.Status, Headers: res.Headers, Body: res.Body}
}

// redirectVisitor is what of a redirect request its "can't redirect" answer depends on (unavailable).
func redirectVisitor(req events.APIGatewayV2HTTPRequest) unavailable.Visitor {
	host := req.Headers["host"]
	if host == "" {
		host = req.RequestContext.DomainName
	}
	return unavailable.Visitor{
		Accept:         req.Headers["accept"],
		AcceptLanguage: req.Headers["accept-language"],
		AppBase:        unavailable.AppBase("https://" + host), // APP_BASE_URL's first entry, else this origin
	}
}

// lambdaResponse turns a "can't redirect" answer into the API Gateway response.
func lambdaResponse(r unavailable.Response) events.APIGatewayV2HTTPResponse {
	return events.APIGatewayV2HTTPResponse{StatusCode: r.Status, Headers: r.Headers, Body: r.Body}
}

// requestCookie returns the value of the named cookie of an API Gateway v2 request ("" if absent).
func requestCookie(req events.APIGatewayV2HTTPRequest, name string) string {
	r := http.Request{Header: http.Header{"Cookie": req.Cookies}}
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

// formPassword reads the password field of the form POST body (possibly base64-encoded by API Gateway).
func formPassword(req events.APIGatewayV2HTTPRequest) string {
	body := req.Body
	if req.IsBase64Encoded {
		b, err := base64.StdEncoding.DecodeString(body)
		if err != nil {
			return ""
		}
		body = string(b)
	}
	if len(body) > 8<<10 {
		return ""
	}
	values, err := neturl.ParseQuery(body)
	if err != nil {
		return ""
	}
	return values.Get(linkpassword.FormField)
}

func sendStatistics(ctx context.Context, key string, req events.APIGatewayV2HTTPRequest, url *shorturl.ShortURL, flow router.Resolution, clickID int64) error {
	// The GeoIP database and the DB live in the stats-record lambda, not here, so we only pass through the
	// edge geo headers (GEO_COUNTRY_HEADER, GEO_REGION_HEADER, GEO_CITY_HEADER, when the deployment sets
	// them) and the org id; the stats lambda finishes the resolution (IP geo, org hint).
	edge := stats.EdgeLocation(func(h string) string { return req.Headers[strings.ToLower(h)] })
	event := stats.Event{
		Key:       key,
		IP:        req.RequestContext.HTTP.SourceIP,
		UserAgent: req.Headers["user-agent"],
		Referer:   req.Headers["referer"],
		Timestamp: time.Now().UTC(),
		Language:  req.Headers["accept-language"],
		OrgID:     url.OrganizationID,
		Country:   edge.Country,
		Region:    edge.Region,
		City:      edge.City,
		Host:      req.RequestContext.DomainName,
		// for notifications (link.clicked, link.limit_reached): a snapshot of the link and the limits this click uses up
		ShortURL:      shortURLBase(req) + "/" + key,
		Target:        url.Destination(),
		LimitsReached: shorturl.LimitsUsedUp(url),
		ClickID:       clickID,
	}
	event.SetQuery(req.QueryStringParameters)
	event.ToRouter, event.ToPage, event.Hops = flow.ToRouter, flow.ToPage, flow.Hops

	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal stats event %v: %w", event, err)
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	_, err = lambdaClient.Invoke(ctx, &lambdasdk.InvokeInput{
		FunctionName:   aws.String("aws_stats_record"),
		InvocationType: types.InvocationTypeEvent,
		Payload:        payload,
	})

	if err != nil {
		return fmt.Errorf("failed to invoke stats lambda: %w", err)
	}

	return nil
}

// shortURLBase is the public base of short links: SHORT_URL_BASE, else this request's own host.
func shortURLBase(req events.APIGatewayV2HTTPRequest) string {
	if base := strings.TrimRight(os.Getenv("SHORT_URL_BASE"), "/"); base != "" {
		return base
	}
	host := req.Headers["host"]
	if host == "" {
		host = req.RequestContext.DomainName
	}
	return "https://" + host
}

func main() {
	adapter.LambdaMain(redirect)
}
