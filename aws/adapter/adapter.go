package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/lnk.by/shared/db"
)

var StandardHeaders = map[string]string{
	"Content-Type":                "application/json",
	"Access-Control-Allow-Origin": "*",
}

// LambdaMain initializes the DB from the environment and starts the given handler. Used
// by the event-driven and S3-backed lambdas (redirect, stats, user-created, templates).
func LambdaMain(handler interface{}) {
	ctx := context.Background()
	if err := db.InitFromEnvironment(ctx); err != nil {
		slog.Error("Failed to connect to database", "error", err)
		os.Exit(1)
	}
	lambda.StartWithOptions(handler, lambda.WithContext(ctx))
}

// Proxy adapts an http.Handler (the shared gin router from shared/httpapi) to an API
// Gateway v2 Lambda handler, so the single API lambda runs the EXACT same router as the
// standalone server. API Gateway must route to this lambda via a proxy ($default)
// integration. Auth is performed by the router (AUTH_MODE) — no API-Gateway authorizer
// is required.
func Proxy(h http.Handler) func(context.Context, events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	return func(ctx context.Context, req events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
		target := req.RawPath
		if req.RawQueryString != "" {
			target += "?" + req.RawQueryString
		}

		var body io.Reader = strings.NewReader(req.Body)
		if req.IsBase64Encoded {
			decoded, err := base64.StdEncoding.DecodeString(req.Body)
			if err != nil {
				return events.APIGatewayV2HTTPResponse{StatusCode: http.StatusBadRequest, Headers: StandardHeaders, Body: `{"error":"invalid body encoding"}`}, nil
			}
			body = bytes.NewReader(decoded)
		}

		httpReq, err := http.NewRequestWithContext(ctx, req.RequestContext.HTTP.Method, target, body)
		if err != nil {
			return events.APIGatewayV2HTTPResponse{StatusCode: http.StatusBadRequest, Headers: StandardHeaders, Body: `{"error":"bad request"}`}, nil
		}
		for k, v := range req.Headers {
			httpReq.Header.Set(k, v)
		}
		if len(req.Cookies) > 0 {
			httpReq.Header.Set("Cookie", strings.Join(req.Cookies, "; "))
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httpReq)

		headers := make(map[string]string, len(rec.Header()))
		for k := range rec.Header() {
			headers[k] = rec.Header().Get(k)
		}
		return events.APIGatewayV2HTTPResponse{
			StatusCode: rec.Code,
			Headers:    headers,
			Body:       rec.Body.String(),
		}, nil
	}
}
