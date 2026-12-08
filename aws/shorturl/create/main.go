package main

import (
	"context"
	"net/http"

	"github.com/aws/aws-lambda-go/events"
	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service"
	shorturlservice "github.com/lnk.by/shared/service/shorturl"
	"github.com/lnk.by/shared/transport"
)

func createShortURL(ctx context.Context, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	userID := service.GetUUIDFromAuthorization(request.Headers["authorization"])
	url, err := shorturlservice.CreateShortURL(ctx, []byte(request.Body), userID)
	status, body := transport.Respond(http.StatusCreated, url, err)
	return events.APIGatewayV2HTTPResponse{StatusCode: status, Body: body, Headers: adapter.StandardHeaders}, nil
}

func main() {
	adapter.LambdaMain(createShortURL)
}
