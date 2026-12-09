package main

import (
	"context"
	"net/http"

	"github.com/aws/aws-lambda-go/events"
	"github.com/lnk.by/aws/adapter"
	shorturlservice "github.com/lnk.by/shared/service/shorturl"
	"github.com/lnk.by/shared/transport"
)

// Creating a short URL is public: an anonymous caller gets an ownerless link; an
// authenticated member gets the link stamped with their active org. The owner comes
// from the verified authorization context, never from client input.
func createShortURL(ctx context.Context, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	ac, err := adapter.AuthContext(ctx, request)
	if err != nil {
		status, body := transport.Respond(http.StatusInternalServerError, nil, err)
		return events.APIGatewayV2HTTPResponse{StatusCode: status, Body: body, Headers: adapter.StandardHeaders}, nil
	}
	url, err := shorturlservice.CreateShortURL(ctx, []byte(request.Body), ac.OwnerOrg(), ac.Principal.UserID())
	status, body := transport.Respond(http.StatusCreated, url, err)
	return events.APIGatewayV2HTTPResponse{StatusCode: status, Body: body, Headers: adapter.StandardHeaders}, nil
}

func main() {
	adapter.LambdaMain(createShortURL)
}
