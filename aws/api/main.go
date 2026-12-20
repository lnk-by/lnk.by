// Command api is the single API lambda: it runs the shared router (shared/httpapi) —
// the exact router the standalone server serves — behind an API-Gateway proxy
// integration. It replaces the former per-entity CRUD lambdas. The hot redirect path
// (/go) stays its own lambda.
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service/billing"
)

func main() {
	ctx := context.Background()
	if err := db.InitFromEnvironment(ctx); err != nil {
		slog.Error("Failed to connect to database", "error", err)
		os.Exit(1)
	}
	authenticator, err := auth.FromEnv(ctx)
	if err != nil {
		slog.Error("Failed to configure authenticator", "error", err)
		os.Exit(1)
	}
	// A test payment provider refuses to start when BILLING_LIVE=true (see shared/payment).
	provider, err := payment.FromEnv()
	if err != nil {
		slog.Error("Failed to configure the payment provider", "error", err)
		os.Exit(1)
	}
	billing.UseProvider(provider)
	lambda.Start(adapter.Proxy(httpapi.BuildRouter(authenticator)))
}
