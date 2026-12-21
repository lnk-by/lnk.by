package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	neturl "net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/preview"
	"github.com/lnk.by/shared/service/router"
	"github.com/lnk.by/shared/service/routing"
	"github.com/lnk.by/shared/service/shorturl"
	"github.com/lnk.by/shared/service/stats"
	"github.com/lnk.by/shared/transport"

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

	// UTC, to match stats.Process (which derives the day/hour counter columns from the
	// UTC event timestamp). Lambdas run in UTC so this is a no-op there, but it keeps the
	// limit-check column aligned with the increment column on any runtime.
	now := time.Now().UTC()
	dayCol := fmt.Sprintf("d%02d", now.Day())
	hourCol := fmt.Sprintf("hour%02d", now.Hour())
	year := strconv.Itoa(now.Year())
	month := strconv.Itoa(int(now.Month()))
	date := now.Format("2006-01-02")

	url, err := service.RetrieveValue(ctx, shorturl.RetrieveValidSQL, key, dayCol, hourCol, year, month, date)
	if err != nil {
		// A preview crawler hitting an EXPIRED link: drop its cached preview + thumbnail. Synchronous
		// (a lambda can't rely on a goroutine after it returns); only for crawlers, so it's rare.
		if preview.IsCrawler(req.Headers["user-agent"]) {
			preview.CleanupExpired(key)
		}
		status, body := transport.Respond(http.StatusOK, nil, err)
		return events.APIGatewayV2HTTPResponse{
			StatusCode: status,
			Headers:    map[string]string{"Content-Type": "application/json"},
			Body:       body,
		}, nil
	}
	if limitExceeded, retryAfter := shorturl.GetLimitExceededMessage(url); limitExceeded != "" {
		headers := map[string]string{"Content-Type": "application/json"}
		if retryAfter > 0 {
			headers["Retry-After"] = strconv.Itoa(retryAfter)
		}

		return events.APIGatewayV2HTTPResponse{
			StatusCode: http.StatusTooManyRequests,
			Headers:    headers,
			Body:       string(mustJSON(map[string]string{"error": limitExceeded})),
		}, nil
	}

	// Messenger/social preview crawlers get the target's cached OG tags (if any), not a redirect, so a
	// shared short link shows a thumbnail. Not counted as a click.
	if preview.IsCrawler(req.Headers["user-agent"]) {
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

	if err := sendStatistics(ctx, key, req, url); err != nil {
		slog.Warn("Failed to send stats", "error", err)
	}

	location := url.Destination()
	switch {
	case url.RouterID != nil:
		// Transparent station: evaluate the router against this request and follow the chain.
		rc := routing.BuildContext(ctx, req.Headers["user-agent"], req.RequestContext.HTTP.SourceIP, req.Headers["accept-language"], time.Now())
		location = router.ResolveURL(ctx, url, rc)
	case url.LandingPageID != nil:
		// Carry the entry key so an interstitial page can resolve its CTA's onward target.
		location += "?s=" + url.Key
	}
	// UTM passthrough (docs/UTM.md), exactly as the standalone server's redirect does.
	if query, err := neturl.ParseQuery(req.RawQueryString); err == nil || len(query) > 0 {
		location = url.WithForwardedParams(ctx, location, query)
	}

	return events.APIGatewayV2HTTPResponse{
		StatusCode: http.StatusMovedPermanently, // TODO: in future we can return 302 if the URL TTL is short or 307 or  308 if we will support methods other then GET
		Headers: map[string]string{
			"Location":        location,
			"Cache-Control":   "no-store, no-cache, must-revalidate, max-age=0",
			"Referrer-Policy": "no-referrer", // don't leak the short-URL origin; some WAFs (Akamai) block on it
		},
	}, nil
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic("failed to marshal JSON: " + err.Error())
	}
	return b
}

func sendStatistics(ctx context.Context, key string, req events.APIGatewayV2HTTPRequest, url *shorturl.ShortURL) error {
	// MaxMind + the DB live in the stats-record lambda, not here, so we only pass through an edge
	// geo header (if the deployment sets GEO_COUNTRY_HEADER) and the org id; the stats lambda
	// finishes the country resolution (IP geo, org hint) when Country is still empty.
	var edgeCountry string
	if h := os.Getenv("GEO_COUNTRY_HEADER"); h != "" {
		edgeCountry = strings.ToUpper(strings.TrimSpace(req.Headers[strings.ToLower(h)]))
	}
	event := stats.Event{
		Key:       key,
		IP:        req.RequestContext.HTTP.SourceIP,
		UserAgent: req.Headers["user-agent"],
		Referer:   req.Headers["referer"],
		Timestamp: time.Now().UTC(),
		Language:  req.Headers["accept-language"],
		OrgID:     url.OrganizationID,
		Country:   edgeCountry,
		Host:      req.RequestContext.DomainName,
	}
	event.SetQuery(req.QueryStringParameters)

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

func main() {
	adapter.LambdaMain(redirect)
}
