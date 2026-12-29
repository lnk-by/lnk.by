package main

import (
	"context"
	"log/slog"

	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service/stats"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

func acceptStatistics(ctx context.Context, event stats.Event) error {
	// The redirect lambda can only pass through the edge geo headers; this lambda owns the GeoIP database
	// and the DB, so it finishes the resolution (IP geo, then the org's expectedCountry hint) where the edge
	// left the country or the city out.
	loc := stats.ResolveLocation(ctx, stats.Location{Country: event.Country, Region: event.Region, City: event.City}, event.IP, event.OrgID)
	event.Country, event.Region, event.City = loc.Country, loc.Region, loc.City
	return stats.Process(ctx, event)
}

func main() {
	if err := maxmind.Init(); err != nil {
		slog.Warn("no GeoIP database: clicks are stored without country and city", "error", err)
	}
	adapter.LambdaMain(acceptStatistics)
}
