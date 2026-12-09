package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/authz"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/transport"
)

// Deny returns a JSON error response with an exact HTTP status (bypassing the
// domain-error status mapping in respond, which would collapse auth failures to 400).
func Deny(status int, msg string) events.APIGatewayV2HTTPResponse {
	body, _ := json.Marshal(map[string]string{"error": msg})
	return events.APIGatewayV2HTTPResponse{StatusCode: status, Body: string(body), Headers: StandardHeaders}
}

// ScopeKind selects how a request is authorized: ScopeOrg for org-owned resources
// (campaign/shorturl/landingpage — scoped to the active org, which requires
// membership), ScopeSelf for self/membership-scoped entities (customer/organization).
type ScopeKind int

const (
	ScopeOrg ScopeKind = iota
	ScopeSelf
)

const orgIDHeader = "x-org-id" // API Gateway lowercases header keys

// AuthContext resolves the per-request authorization context from the API Gateway
// Cognito authorizer's VERIFIED claims plus the X-Org-Id header. It replaces the old
// unverified Authorization-header decode.
func AuthContext(ctx context.Context, request events.APIGatewayV2HTTPRequest) (*authz.Context, error) {
	return authz.Resolve(ctx, principalFromRequest(request), service.ToUUID(request.Headers[orgIDHeader]))
}

func principalFromRequest(request events.APIGatewayV2HTTPRequest) *auth.Principal {
	claims := request.RequestContext.Authorizer.JWT.Claims
	sub := service.ToUUID(claims["sub"])
	if sub == nil {
		return auth.Anonymous
	}
	return &auth.Principal{ID: *sub, Email: claims["email"]}
}

// gate resolves the authz context, enforces gating for the scope kind, and returns
// the scope to bind into the SQL. On denial it returns a non-nil response that the
// caller must return immediately.
func gate(ctx context.Context, request events.APIGatewayV2HTTPRequest, kind ScopeKind) (*uuid.UUID, *events.APIGatewayV2HTTPResponse) {
	p := principalFromRequest(request)
	if p.IsAnonymous() {
		r := Deny(http.StatusUnauthorized, "authentication required")
		return nil, &r
	}
	ac, err := authz.Resolve(ctx, p, service.ToUUID(request.Headers[orgIDHeader]))
	if err != nil {
		r := respond(http.StatusInternalServerError, nil, err)
		return nil, &r
	}
	if kind == ScopeOrg && !ac.IsSuperadmin() && !ac.HasActiveOrg() {
		r := Deny(http.StatusForbidden, "a valid X-Org-Id (membership) is required")
		return nil, &r
	}
	if kind == ScopeSelf {
		return ac.SelfScope(), nil
	}
	return ac.OrgScope(), nil
}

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

// Create inserts without owner stamping. It is gated to superadmin (its only use is
// platform-admin customer tooling — real signup is the Cognito post-confirmation
// trigger). Org-owned resources use CreateOwned instead.
func Create[T service.Creatable](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.CreateSQL[T]) events.APIGatewayV2HTTPResponse {
	ac, err := AuthContext(ctx, request)
	if err != nil {
		return respond(http.StatusInternalServerError, nil, err)
	}
	if !ac.IsSuperadmin() {
		return Deny(http.StatusForbidden, "superadmin required")
	}
	value, err := service.Create(ctx, sql, []byte(request.Body))
	return respond(http.StatusCreated, value, err)
}

// CreateOwned stamps the active org + creating user onto an org-owned resource.
func CreateOwned[T interface {
	service.Creatable
	service.OrgOwned
}](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.CreateSQL[T]) events.APIGatewayV2HTTPResponse {
	ac, err := AuthContext(ctx, request)
	if err != nil {
		return respond(http.StatusInternalServerError, nil, err)
	}
	if ac.Principal.IsAnonymous() {
		return Deny(http.StatusUnauthorized, "authentication required")
	}
	if !ac.IsSuperadmin() && !ac.HasActiveOrg() {
		return Deny(http.StatusForbidden, "a valid X-Org-Id (membership) is required")
	}
	value, err := service.CreateOwned(ctx, sql, []byte(request.Body), ac.OrgID, ac.Principal.UserID())
	return respond(http.StatusCreated, value, err)
}

func Retrieve[K any, T service.Retrievable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.RetrieveSQL[T], idParam string, kind ScopeKind) events.APIGatewayV2HTTPResponse {
	return RetrieveAndTransform(ctx, request, sql, idParam, kind, func(t T) (T, error) { return t, nil })
}

func RetrieveAndTransform[K any, T service.Retrievable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.RetrieveSQL[T], idParam string, kind ScopeKind, transformer func(t T) (T, error)) events.APIGatewayV2HTTPResponse {
	scope, denied := gate(ctx, request, kind)
	if denied != nil {
		return *denied
	}
	value, err := service.Retrieve(ctx, sql, request.PathParameters[idParam], scope, transformer)
	return respond(http.StatusOK, value, err)
}

func Update[K any, T service.Updatable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.UpdateSQL[T], idParam string, kind ScopeKind) events.APIGatewayV2HTTPResponse {
	return UpdateAndFinalize(ctx, request, sql, idParam, kind, func(id K, t T) error { return nil })
}

func UpdateAndFinalize[K any, T service.Updatable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.UpdateSQL[T], idParam string, kind ScopeKind, finalizer func(id K, t T) error) events.APIGatewayV2HTTPResponse {
	scope, denied := gate(ctx, request, kind)
	if denied != nil {
		return *denied
	}
	value, err := service.Update(ctx, sql, request.PathParameters[idParam], []byte(request.Body), scope, finalizer)
	return respond(http.StatusOK, value, err)
}

func Delete[K any, T service.Identifiable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.DeleteSQL[T], idParam string, kind ScopeKind) events.APIGatewayV2HTTPResponse {
	return DeleteAndFinalize(ctx, request, sql, idParam, kind, func(id K) error { return nil })
}

func DeleteAndFinalize[K any, T service.Identifiable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, sql service.DeleteSQL[T], idParam string, kind ScopeKind, finalizer func(id K) error) events.APIGatewayV2HTTPResponse {
	scope, denied := gate(ctx, request, kind)
	if denied != nil {
		return *denied
	}
	err := service.Delete(ctx, sql, request.PathParameters[idParam], scope, finalizer)
	return respond(http.StatusNoContent, nil, err)
}

func List[K any, T service.Retrievable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, listSQL service.ListSQL[T], kind ScopeKind) events.APIGatewayV2HTTPResponse {
	return ListAndTransform(ctx, request, listSQL, kind, func(t T) (T, error) { return t, nil })
}

func ListAndTransform[K any, T service.Retrievable[K]](ctx context.Context, request events.APIGatewayV2HTTPRequest, listSQL service.ListSQL[T], kind ScopeKind, transformer func(t T) (T, error)) events.APIGatewayV2HTTPResponse {
	scope, denied := gate(ctx, request, kind)
	if denied != nil {
		return *denied
	}
	params := request.QueryStringParameters
	offset, err := parseQueryInt(params, "offset", 0)
	if err != nil {
		return respond(http.StatusBadRequest, nil, err)
	}
	limit, err := parseQueryInt(params, "limit", math.MaxInt32)
	if err != nil {
		return respond(http.StatusBadRequest, nil, err)
	}
	value, err := service.List(ctx, listSQL, scope, offset, limit, transformer)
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
