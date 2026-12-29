package stats

import (
	"fmt"
	"sort"
	"strings"

	"github.com/lnk.by/shared/service"
)

// Drill-down filters (docs/ANALYTICS.md, "More analytics"): a statistic narrowed to some values of the
// breakdown dimensions, e.g. country DE or FR, and device mobile. Dimensions are ANDed, the values of one
// dimension ORed.
//
// SQL safety: a filter never becomes SQL text. The dimension name must be one of dimExprs (a fixed,
// whitelisted expression per dimension) and every value travels in one bind parameter, a text[] of
// "dim:value" strings, which each dimension's expression is compared with.

// Filters maps a dimension to the values it is narrowed to.
type Filters map[string][]string

// dimExprs is each dimension's value as SQL over click_event's columns, unqualified, so it reads the same
// inside clicksCTE (FROM click_event) and over its result c. The single source of truth for which
// dimensions can be filtered on or charted over time.
var dimExprs = map[string]string{
	DimReferrer:    "referrer::text",
	DimCountry:     "country::text",
	DimCity:        cityExpr,
	DimDevice:      "device::text",
	DimOS:          "os::text",
	DimBrowser:     "browser::text",
	DimSource:      "CASE WHEN qr IS NULL THEN 'link' ELSE 'qr' END",
	DimQR:          "qr::text",
	DimRef:         "ref::text",
	DimUTMSource:   "utm_source::text",
	DimUTMMedium:   "utm_medium::text",
	DimUTMCampaign: "utm_campaign::text",
}

// cityExpr is DimCity's value (CityValue in SQL); NULL for a click without a city.
const cityExpr = "CASE WHEN city IS NOT NULL THEN country || '" + CitySep + "' || COALESCE(region, '') || '" + CitySep + "' || city END"

// IsDim reports whether d is a breakdown dimension (one that can be filtered on or charted over time).
func IsDim(d string) bool {
	_, ok := dimExprs[d]
	return ok
}

// Bounds of a request's filters.
const (
	MaxFilters        = 20
	maxFilterValueLen = 100
)

// ParseFilters reads "dim:value" pairs (the ?filter= parameters). The value is everything after the first
// colon, so it may hold colons itself. An unknown dimension, an empty value or too many filters is a
// validation error; a repeated pair counts once.
func ParseFilters(raw []string) (Filters, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > MaxFilters {
		return nil, fmt.Errorf("%w: at most %d filters", service.ErrValidation, MaxFilters)
	}
	f := Filters{}
	for _, p := range raw {
		dim, value, ok := strings.Cut(p, ":")
		if !ok || value == "" {
			return nil, fmt.Errorf("%w: a filter is dimension:value, got %q", service.ErrValidation, p)
		}
		if !IsDim(dim) {
			return nil, fmt.Errorf("%w: unknown filter dimension %q", service.ErrValidation, dim)
		}
		if len(value) > maxFilterValueLen {
			return nil, fmt.Errorf("%w: filter value longer than %d", service.ErrValidation, maxFilterValueLen)
		}
		dup := false
		for _, v := range f[dim] {
			dup = dup || v == value
		}
		if !dup {
			f[dim] = append(f[dim], value)
		}
	}
	return f, nil
}

// dims lists the filtered dimensions, sorted (a stable SQL text for the same filters).
func (f Filters) dims() []string {
	out := make([]string, 0, len(f))
	for d, vs := range f {
		if len(vs) > 0 && IsDim(d) {
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

// clause is the WHERE condition of the filters over click_event's columns, comparing with the text[]
// parameter $param. Without filters it still names the parameter (Postgres must see every parameter it is
// given) and is always true.
func (f Filters) clause(param int) string {
	dims := f.dims()
	if len(dims) == 0 {
		return fmt.Sprintf(" AND $%d::text[] IS NULL", param)
	}
	var b strings.Builder
	for _, d := range dims {
		// d and its expression come from the whitelist; the values only from the parameter
		fmt.Fprintf(&b, " AND ('%s:' || COALESCE(%s, '')) = ANY($%d::text[])", d, dimExprs[d], param)
	}
	return b.String()
}

// arg is the filters' bind parameter: "dim:value" strings, or NULL without filters.
func (f Filters) arg() any {
	dims := f.dims()
	if len(dims) == 0 {
		return nil
	}
	var out []string
	for _, d := range dims {
		for _, v := range f[d] {
			out = append(out, d+":"+v)
		}
	}
	return out
}
