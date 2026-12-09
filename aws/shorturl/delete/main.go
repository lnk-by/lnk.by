package main

import (
	"context"

	"github.com/aws/aws-lambda-go/events"
	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/shorturl"
)

func deleteShortURL(ctx context.Context, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	return adapter.Delete(ctx, request, shorturl.DeleteSQL, service.IdParam, adapter.ScopeOrg), nil
}

func main() {
	adapter.LambdaMain(deleteShortURL)
}
