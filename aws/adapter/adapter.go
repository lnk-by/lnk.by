package adapter

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/transport"
)

var StandardHeaders = map[string]string{
	"Content-Type":                "application/json",
	"Access-Control-Allow-Origin": "*",
}

// respond maps a service (value, error) result to an API Gateway response.
func respond(successStatus int, value any, err error) events.APIGatewayV2HTTPResponse {
	if err != nil {
		slog.Warn("request failed", "error", err)
	}
	status, body := transport.Respond(successStatus, value, err)
	return events.APIGatewayV2HTTPResponse{StatusCode: status, Body: body, Headers: StandardHeaders}
}

func Create[T service.Creatable](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.CreateSQL[T]) events.APIGatewayV2HTTPResponse {
	value, err := service.Create(ctx, sql, []byte(request.Body))
	return respond(http.StatusCreated, value, err)
}

func Retrieve[K any, T service.Retrievable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.RetrieveSQL[T], idParam string) events.APIGatewayV2HTTPResponse {
	return RetrieveAndTransform(ctx, request, sql, idParam, func(t T) (T, error) { return t, nil })
}

func RetrieveAndTransform[K any, T service.Retrievable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.RetrieveSQL[T], idParam string, transformer func(t T) (T, error)) events.APIGatewayV2HTTPResponse {
	value, err := service.Retrieve(ctx, sql, request.PathParameters[idParam], transformer)
	return respond(http.StatusOK, value, err)
}

func Update[K any, T service.Updatable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.UpdateSQL[T], idParam string) events.APIGatewayV2HTTPResponse {
	return UpdateAndFinalize(ctx, request, sql, idParam, func(id K, t T) error { return nil })
}

func UpdateAndFinalize[K any, T service.Updatable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.UpdateSQL[T], idParam string, finalizer func(id K, t T) error) events.APIGatewayV2HTTPResponse {
	value, err := service.Update(ctx, sql, request.PathParameters[idParam], []byte(request.Body), finalizer)
	return respond(http.StatusOK, value, err)
}

func Delete[K any, T service.Identifiable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.DeleteSQL[T], idParam string) events.APIGatewayV2HTTPResponse {
	return DeleteAndFinalize(ctx, request, sql, idParam, func(id K) error { return nil })
}

func DeleteAndFinalize[K any, T service.Identifiable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.DeleteSQL[T], idParam string, finalizer func(id K) error) events.APIGatewayV2HTTPResponse {
	err := service.Delete(ctx, sql, request.PathParameters[idParam], finalizer)
	return respond(http.StatusNoContent, nil, err)
}

func List[K any, T service.Retrievable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, listSQL service.ListSQL[T]) events.APIGatewayV2HTTPResponse {
	return ListAndTransform(ctx, request, listSQL, func(t T) (T, error) { return t, nil })
}

func ListAndTransform[K any, T service.Retrievable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, listSQL service.ListSQL[T], transformer func(t T) (T, error)) events.APIGatewayV2HTTPResponse {
	params := request.QueryStringParameters
	offset, err := parseQueryInt(params, "offset", 0)
	if err != nil {
		return respond(http.StatusBadRequest, nil, err)
	}
	limit, err := parseQueryInt(params, "limit", math.MaxInt32)
	if err != nil {
		return respond(http.StatusBadRequest, nil, err)
	}
	userID := service.ToUUID(request.RequestContext.Authorizer.JWT.Claims["sub"])
	value, err := service.List(ctx, listSQL, userID, offset, limit, transformer)
	return respond(http.StatusOK, value, err)
}

func parseQueryInt(params map[string]string, key string, defaultValue int) (int, error) {
	valStr, ok := params[key]
	if !ok || valStr == "" {
		return defaultValue, nil
	}
	val, err := strconv.Atoi(valStr)
	if err != nil {
		return 0, fmt.Errorf("%w: %q is not an integer for %q", service.ErrInvalidInput, valStr, key)
	}
	return val, nil
}

func LambdaMain(handler interface{}) {
	ctx := context.Background()
	if err := db.InitFromEnvironment(ctx); err != nil {
		slog.Error("Failed to connect to database", "error", err)
		os.Exit(1)
	}
	lambda.StartWithOptions(handler, lambda.WithContext(ctx))
}
