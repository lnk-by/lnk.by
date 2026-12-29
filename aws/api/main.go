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
	"github.com/lnk.by/aws/s3client"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/payment"
	_ "github.com/lnk.by/shared/payment/cardcom"  // registers the Cardcom provider (CARDCOM_* env)
	_ "github.com/lnk.by/shared/payment/paddle"   // registers the Paddle provider (PADDLE_* env)
	_ "github.com/lnk.by/shared/payment/paypal"   // registers the PayPal provider (PAYPAL_* env)
	_ "github.com/lnk.by/shared/payment/tranzila" // registers the Tranzila provider (TRANZILA_* env)
	"github.com/lnk.by/shared/service/billing"
)

func main() {
	ctx := context.Background()
	if err := db.InitFromEnvironment(ctx); err != nil {
		slog.Error("Failed to connect to database", "error", err)
		os.Exit(1)
	}
	// The page store (landing pages, link-preview images) defaults to S3 (S3_BUCKET); its client must be
	// set up before the first request, as in the template lambdas.
	s3client.InitializeFromEnvironment(ctx)
	authenticator, err := auth.FromEnv(ctx)
	if err != nil {
		slog.Error("Failed to configure authenticator", "error", err)
		os.Exit(1)
	}
	// Every configured payment provider (docs/BILLING.md, "Payment providers"); a test provider refuses to
	// start when BILLING_LIVE=true (see shared/payment).
	providers, err := payment.BuildRegistry()
	if err != nil {
		slog.Error("Failed to configure the payment providers", "error", err)
		os.Exit(1)
	}
	billing.UseRegistry(providers)
	billing.LogProviderSetup(ctx)
	// Pages behind a password live in private storage (docs/LINK_PASSWORD.md): move any left behind (one
	// query when none is). After each write the API moves the pages it affected itself.
	httpapi.SyncPagePlacement(ctx)
	lambda.Start(adapter.Proxy(httpapi.BuildRouter(authenticator)))
}
