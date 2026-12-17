package main

import (
	"context"
	"log/slog"

	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service/stats"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

func acceptStatistics(ctx context.Context, event stats.Event) error {
	// The redirect lambda can only pass through an edge geo header; this lambda owns the mmdb and DB,
	// so it finishes country resolution (IP geo, then the org's expectedCountry hint) when the edge
	// header didn't already set it.
	if event.Country == "" {
		event.Country = stats.ResolveCountry(ctx, "", event.IP, event.OrgID)
	}
	return stats.Process(ctx, event)
}

func main() {
	if err := maxmind.Init(); err != nil {
		slog.Error("Failed to intialize mixmind", "error", err)
	}
	adapter.LambdaMain(acceptStatistics)
}
