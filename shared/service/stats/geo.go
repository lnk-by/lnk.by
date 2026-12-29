package stats

import (
	"context"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

// Location is a click's resolved place: the ISO-3166 alpha-2 country and, when known, the region (the
// first-level subdivision) and the city, English names. Never coordinates or anything more precise.
type Location = maxmind.Location

// Edge geo headers (docs/ANALYTICS.md, "Cities"): the request headers a trusted CDN uses to pass a place it
// already resolved, e.g. CloudFront-Viewer-Country / CloudFront-Viewer-Country-Region-Name /
// CloudFront-Viewer-City, or Cloudflare's CF-IPCountry / cf-region / cf-ipcity. Empty = no such header.
func EdgeCountryHeader() string { return os.Getenv("GEO_COUNTRY_HEADER") }
func EdgeRegionHeader() string  { return os.Getenv("GEO_REGION_HEADER") }
func EdgeCityHeader() string    { return os.Getenv("GEO_CITY_HEADER") }

// EdgeLocation reads the configured edge geo headers with get (a case-insensitive header getter). The
// region and city are read only when city collection is on (GEO_CITY) and are URL-decoded (CloudFront
// encodes non-ASCII names).
func EdgeLocation(get func(name string) string) Location {
	var loc Location
	if h := EdgeCountryHeader(); h != "" {
		loc.Country = strings.ToUpper(strings.TrimSpace(get(h)))
	}
	if !maxmind.CityEnabled() {
		return loc
	}
	if h := EdgeCityHeader(); h != "" {
		loc.City = decodeHeader(get(h))
	}
	if h := EdgeRegionHeader(); h != "" && loc.City != "" {
		loc.Region = decodeHeader(get(h))
	}
	return loc
}

func decodeHeader(v string) string {
	v = strings.TrimSpace(v)
	if d, err := url.QueryUnescape(v); err == nil {
		v = d
	}
	return strings.TrimSpace(v)
}

// ResolveCountry picks a visitor's ISO-3166 alpha-2 country, best source first (see ResolveLocation).
func ResolveCountry(ctx context.Context, edgeCountry, ip string, orgID *uuid.UUID) string {
	return ResolveLocation(ctx, Location{Country: edgeCountry}, ip, orgID).Country
}

// ResolveLocation picks a visitor's place, best source first. The transport boundary calls this once per
// click and stores the result on the Event.
//
//  1. edge — a place already resolved by a trusted upstream CDN and passed through as headers
//     (EdgeLocation). Authoritative and un-spoofable when the edge sets it, and it sidesteps the
//     proxy/CGNAT problem entirely.
//  2. the local GeoIP database on the client IP (maxmind.Lookup) — the default path without edge geo.
//     Its city is used only when its country agrees with the chosen one, so an edge country never gets a
//     city of another country.
//  3. the organization's expectedCountry hint — a coarse last resort for audiences whose IP geo is
//     unreliable (mobile CGNAT, corporate egress). Consulted only when 1 and 2 are empty, so it costs
//     a DB read only on the rare otherwise-UNKNOWN click, and never on the hot path. It has no city.
//
// An empty Country is stored as UNKNOWN.
func ResolveLocation(ctx context.Context, edge Location, ip string, orgID *uuid.UUID) Location {
	out := Location{Country: strings.ToUpper(strings.TrimSpace(edge.Country))}
	if out.Country != "" && edge.City != "" {
		out.Region, out.City = edge.Region, edge.City
		return out
	}
	db := maxmind.Lookup(ip)
	if out.Country == "" {
		out.Country = db.Country
	}
	if out.Country != "" {
		if db.Country == out.Country {
			out.Region, out.City = db.Region, db.City
		}
		return out
	}
	if orgID != nil {
		out.Country = strings.ToUpper(strings.TrimSpace(organization.ExpectedCountry(ctx, *orgID)))
	}
	return out
}

// maxPlaceLen bounds a stored region or city name (the columns allow 64 characters).
const maxPlaceLen = 64

// cleanPlace makes a region or city name safe to store and to use in a breakdown value: trimmed, control
// characters and the value separator "|" dropped, at most maxPlaceLen characters (runes, not bytes).
func cleanPlace(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || !utf8.ValidString(v) {
		return ""
	}
	var b strings.Builder
	n := 0
	for _, r := range v {
		if r == '|' || r < 0x20 || r == 0x7f {
			continue
		}
		if n == maxPlaceLen {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
