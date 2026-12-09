package main

import (
	"context"
	"net/http"

	"github.com/aws/aws-lambda-go/events"
	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/aws/s3client"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/transport"
)

// Landing pages are org-owned: the caller must be a verified member of the active org
// (or a superadmin). The owner is stamped from the authorization context.
func createLandingPage(ctx context.Context, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	ac, err := adapter.AuthContext(ctx, request)
	if err != nil {
		return reply(http.StatusInternalServerError, nil, err)
	}
	switch {
	case ac.Principal.IsAnonymous():
		return adapter.Deny(http.StatusUnauthorized, "authentication required"), nil
	case !ac.IsSuperadmin() && !ac.HasActiveOrg():
		return adapter.Deny(http.StatusForbidden, "a valid X-Org-Id (membership) is required"), nil
	}
	page, err := landingpage.CreateLandingPage(ctx, request.Body, ac.OwnerOrg(), ac.Principal.UserID())
	return reply(http.StatusCreated, page, err)
}

func reply(successStatus int, value any, err error) (events.APIGatewayV2HTTPResponse, error) {
	status, body := transport.Respond(successStatus, value, err)
	return events.APIGatewayV2HTTPResponse{StatusCode: status, Body: body, Headers: adapter.StandardHeaders}, nil
}

func main() {
	s3client.InitializeFromEnvironment(context.Background())
	adapter.LambdaMain(createLandingPage)
}
