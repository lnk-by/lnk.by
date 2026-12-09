package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/aws/aws-lambda-go/events"
	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/tenant"
	"github.com/lnk.by/shared/transport"
)

// Creating an organization is the "0 memberships → create mine" path: any
// authenticated user may create an org and becomes its admin (org + membership in one
// transaction).
func createOrganization(ctx context.Context, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	ac, err := adapter.AuthContext(ctx, request)
	if err != nil {
		return reply(http.StatusInternalServerError, nil, err)
	}
	if ac.Principal.IsAnonymous() {
		return adapter.Deny(http.StatusUnauthorized, "authentication required"), nil
	}

	var body struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil || body.Name == "" {
		return reply(http.StatusBadRequest, nil, fmt.Errorf("%w: name is required", service.ErrValidation))
	}

	org, err := tenant.CreateOrganizationWithOwner(ctx, body.Name, ac.Principal.ID)
	return reply(http.StatusCreated, org, err)
}

func reply(successStatus int, value any, err error) (events.APIGatewayV2HTTPResponse, error) {
	status, body := transport.Respond(successStatus, value, err)
	return events.APIGatewayV2HTTPResponse{StatusCode: status, Body: body, Headers: adapter.StandardHeaders}, nil
}

func main() {
	adapter.LambdaMain(createOrganization)
}
