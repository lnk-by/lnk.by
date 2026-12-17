package stats

import (
	"context"
	"fmt"
	"strings"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

// ResolveCountry picks a visitor's ISO-3166 alpha-2 country, best source first. The transport
// boundary calls this once per click and stores the result on Event.Country; the geo receiver then
// just increments the matching counter column.
//
//  1. edgeCountry — a country already resolved by a trusted upstream CDN and passed through as a
//     header (e.g. CloudFront-Viewer-Country, CF-IPCountry). Authoritative and un-spoofable when the
//     edge sets it, and it sidesteps the proxy/CGNAT problem entirely. Configured via GEO_COUNTRY_HEADER.
//  2. MaxMind GeoLite2 on the client IP — the default path when there's no edge geo.
//  3. the organization's expectedCountry hint — a coarse last resort for audiences whose IP geo is
//     unreliable (mobile CGNAT, corporate egress). Consulted only when 1 and 2 are empty, so it costs
//     a DB read only on the rare otherwise-UNKNOWN click, and never on the hot path.
//
// Returns "" when nothing resolves; the caller records that as UNKNOWN.
func ResolveCountry(ctx context.Context, edgeCountry, ip string, orgID *uuid.UUID) string {
	if c := strings.ToUpper(strings.TrimSpace(edgeCountry)); c != "" {
		return c
	}
	if c := maxmind.IPToCountry(ctx, ip); c != "" {
		return c
	}
	if orgID != nil {
		if c := strings.ToUpper(strings.TrimSpace(organization.ExpectedCountry(ctx, *orgID))); c != "" {
			return c
		}
	}
	return ""
}

// geoReceiver increments the per-country counter for the click, using the country already resolved
// onto the event by ResolveCountry (UNKNOWN when unset).
func geoReceiver(ctx context.Context, e Event) string {
	country := e.Country
	if country == "" {
		country = "UNKNOWN"
	}
	country = "C_" + country
	return fmt.Sprintf("UPDATE country_count SET %[1]s = %[1]s + 1 WHERE key = $1", country)
}
