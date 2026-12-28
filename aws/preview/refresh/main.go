// Command refresh is the scheduled link-preview refresh lambda (docs/LINK_PREVIEW.md, "Automatic
// refresh"): an EventBridge schedule (rate(1 hour)) invokes it, and each invocation runs one
// preview.RefreshDue pass — the lambda counterpart of the standalone server's RunRefreshLoop.
// PREVIEW_REFRESH_BATCH (default 50) caps the links fetched per invocation; the pass stops early when
// the invocation's deadline comes.
package main

import (
	"context"
	"log/slog"
	"os"
	"strconv"

	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/aws/s3client"
	"github.com/lnk.by/shared/service/preview"
)

func refresh(ctx context.Context) (preview.RefreshSummary, error) {
	batch := 50
	if v, err := strconv.Atoi(os.Getenv("PREVIEW_REFRESH_BATCH")); err == nil && v > 0 {
		batch = v
	}
	sum, err := preview.RefreshDue(ctx, batch)
	if err != nil {
		slog.Error("preview refresh failed", "error", err, "summary", sum)
		return sum, err
	}
	slog.Info("preview refresh", "summary", sum)
	return sum, nil
}

func main() {
	// re-hosted preview images go to the page store, S3 (S3_BUCKET) by default
	s3client.InitializeFromEnvironment(context.Background())
	adapter.LambdaMain(refresh)
}
