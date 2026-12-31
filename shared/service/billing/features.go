// Package billing decides what a customer pays: plan prices per currency, feature prices, the annual
// discount, the quote, subscriptions with their locked price, checkout, renewals and failed payments.
// Entitlements (what a plan grants) never look at prices; billing only chooses which plan an
// organization is on. Design: docs/BILLING.md.
package billing

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
)

// FeatureKind tells how a feature's values compare and are shown.
type FeatureKind string

const (
	KindCount FeatureKind = "count" // a limit; -1 = unlimited
	KindBool  FeatureKind = "bool"  // off / on
	KindLevel FeatureKind = "level" // 0..3, higher = more
	KindTTL   FeatureKind = "ttl"   // seconds; 0 = unlimited
	KindTTLs  FeatureKind = "ttls"  // a list of API-token lifetimes; more lifetimes = more
	KindDays  FeatureKind = "days"  // a minimum interval in days (>= 1); LOWER = more
	// KindMinutes is a minimum interval in minutes (>= 1); LOWER = more (health checks, docs/LINK_HEALTH.md)
	KindMinutes FeatureKind = "minutes"
)

// Feature is a capability that may be sold: an entitlement column plus how to read it from a plan.
type Feature struct {
	Key  string      `json:"feature"` // entitlement column, e.g. max_short_urls
	Kind FeatureKind `json:"kind"`
	get  func(e entitlement.Entitlements) string
}

func itoa(n int) string  { return strconv.Itoa(n) }
func btoa(b bool) string { return strconv.FormatBool(b) }

// Features are the composable capabilities, in display order. Not composable: max_owned_organizations
// (a per-user limit, not an organization's) and max_blocked_attempts (a safety setting).
var Features = []Feature{
	{"max_short_urls", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxShortURLs) }},
	{"custom_keys", KindBool, func(e entitlement.Entitlements) string { return btoa(e.CustomKeys) }},
	{"max_campaigns", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxCampaigns) }},
	{"max_urls_per_campaign", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxURLsPerCampaign) }},
	{"max_ttl_seconds", KindTTL, func(e entitlement.Entitlements) string { return itoa(e.MaxTTLSeconds) }},
	{"stats_level", KindLevel, func(e entitlement.Entitlements) string { return itoa(e.StatsLevel) }},
	{"stats_history_days", KindCount, func(e entitlement.Entitlements) string { return itoa(e.StatsHistoryDays) }},
	{"qr_stats", KindBool, func(e entitlement.Entitlements) string { return btoa(e.QRStats) }},
	{"city_stats", KindBool, func(e entitlement.Entitlements) string { return btoa(e.CityStats) }},
	{"smart_routing", KindBool, func(e entitlement.Entitlements) string { return btoa(e.SmartRouting) }},
	{"max_seats", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxSeats) }},
	{"max_landing_pages", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxLandingPages) }},
	{"max_routers", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxRouters) }},
	{"form_relay", KindBool, func(e entitlement.Entitlements) string { return btoa(e.FormRelay) }},
	{"custom_qr", KindBool, func(e entitlement.Entitlements) string { return btoa(e.CustomQR) }},
	{"max_qr_codes_per_link", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxQRCodesPerLink) }},
	{"custom_qr_refs", KindBool, func(e entitlement.Entitlements) string { return btoa(e.CustomQRRefs) }},
	{"link_passwords", KindBool, func(e entitlement.Entitlements) string { return btoa(e.LinkPasswords) }},
	{"brand_protection", KindBool, func(e entitlement.Entitlements) string { return btoa(e.BrandProtection) }},
	{"max_brand_protections", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxBrandProtections) }},
	{"max_api_tokens", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxAPITokens) }},
	{"api_token_ttls", KindTTLs, func(e entitlement.Entitlements) string { return e.APITokenTTLs }},
	{"preview_refresh_min_days", KindDays, func(e entitlement.Entitlements) string { return itoa(e.PreviewRefreshMinDays) }},
	{"max_notification_subscriptions", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxNotificationSubscriptions) }},
	{"audit_days", KindCount, func(e entitlement.Entitlements) string { return itoa(e.AuditDays) }},
	{"max_visitor_period_days", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxVisitorPeriodDays) }},
	{"max_upload_mb", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxUploadMB) }},
	{"storage_mb", KindCount, func(e entitlement.Entitlements) string { return itoa(e.StorageMB) }},
	{"assistant_questions_monthly", KindCount, func(e entitlement.Entitlements) string { return itoa(e.AssistantQuestionsMonthly) }},
	{"conversions_monthly", KindCount, func(e entitlement.Entitlements) string { return itoa(e.ConversionsMonthly) }},
	{"max_monitored_hosts", KindCount, func(e entitlement.Entitlements) string { return itoa(e.MaxMonitoredHosts) }},
	{"health_check_minutes", KindMinutes, func(e entitlement.Entitlements) string { return itoa(e.HealthCheckMinutes) }},
}

// FeatureByKey finds a composable feature.
func FeatureByKey(key string) (Feature, bool) {
	for _, f := range Features {
		if f.Key == key {
			return f, true
		}
	}
	return Feature{}, false
}

// ValueOf returns the feature's value in a plan's resolved entitlements, as option text.
func (f Feature) ValueOf(e entitlement.Entitlements) string { return f.get(e) }

// Normalize checks an option value for this feature and returns its canonical text.
func (f Feature) Normalize(v string) (string, error) {
	v = strings.TrimSpace(v)
	switch f.Kind {
	case KindBool:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return "", fmt.Errorf("%w: %s: %q is not true/false", service.ErrValidation, f.Key, v)
		}
		return btoa(b), nil
	case KindTTLs:
		norm, err := entitlement.NormalizeTokenTTLs(v)
		if err != nil {
			return "", err
		}
		return norm, nil
	default:
		n, err := strconv.Atoi(v)
		if err != nil {
			return "", fmt.Errorf("%w: %s: %q is not a whole number", service.ErrValidation, f.Key, v)
		}
		switch {
		case f.Kind == KindCount && n < -1:
			return "", fmt.Errorf("%w: %s: %d must be >= -1 (-1 = unlimited)", service.ErrValidation, f.Key, n)
		case f.Kind == KindLevel && (n < 0 || n > 3):
			return "", fmt.Errorf("%w: %s: %d must be between 0 and 3", service.ErrValidation, f.Key, n)
		case f.Kind == KindTTL && n < 0:
			return "", fmt.Errorf("%w: %s: %d must be >= 0 (0 = unlimited)", service.ErrValidation, f.Key, n)
		case (f.Kind == KindDays || f.Kind == KindMinutes) && n < 1:
			return "", fmt.Errorf("%w: %s: %d must be >= 1", service.ErrValidation, f.Key, n)
		}
		return itoa(n), nil
	}
}

// Covers reports whether option value `have` gives at least what `want` asks for (both canonical).
func (f Feature) Covers(have, want string) bool {
	if have == want {
		return true
	}
	switch f.Kind {
	case KindBool:
		return have == "true" || want == "false"
	case KindTTLs:
		set := map[string]bool{}
		for _, x := range strings.Split(have, ",") {
			set[x] = true
		}
		for _, x := range strings.Split(want, ",") {
			if !set[x] {
				return false
			}
		}
		return true
	}
	h, err1 := strconv.Atoi(have)
	w, err2 := strconv.Atoi(want)
	if err1 != nil || err2 != nil {
		return false
	}
	if f.Kind == KindDays || f.Kind == KindMinutes {
		return h <= w // a shorter minimum interval gives more
	}
	unlimited := -1
	if f.Kind == KindTTL {
		unlimited = 0
	}
	switch {
	case h == unlimited:
		return true
	case w == unlimited:
		return false
	default:
		return h >= w
	}
}
