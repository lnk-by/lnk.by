package stats

import (
	"net/url"
	"strings"

	"github.com/lnk.by/shared/service/botua"
	"github.com/mileusna/useragent"
)

// Click breakdowns (docs/ANALYTICS.md): the values a click is stored with in click_event and the
// dimensions the statistics group by.

// Dimension names (the summary's dims keys).
const (
	DimReferrer    = "referrer"
	DimCountry     = "country"
	// DimCity is the visitor's city (docs/ANALYTICS.md, "Cities"), a paid breakdown (the plan's cityStats).
	// Its value is CityValue(country, region, city): "IL|Tel Aviv District|Tel Aviv".
	DimCity        = "city"
	DimDevice      = "device"
	DimOS          = "os"
	DimBrowser     = "browser"
	DimSource      = "source" // qr | link
	DimQR          = "qr"     // the scanned QR code's ref
	DimRef         = "ref"    // ?ref= / ?via= on the short link
	DimUTMSource   = "utm_source"
	DimUTMMedium   = "utm_medium"
	DimUTMCampaign = "utm_campaign"

	// DimVisitors is not a breakdown of clicks but the visitor counts, shaped like one so the time charts
	// can show them as lines: values ValueUnique and ValueReturning (docs/CLICK_EVENTS.md, "Visitors").
	DimVisitors    = "visitors"
	ValueUnique    = "unique"
	ValueReturning = "returning"
)

// Dims lists every dimension, in display order.
var Dims = []string{DimReferrer, DimSource, DimQR, DimRef, DimUTMSource, DimUTMMedium, DimUTMCampaign,
	DimCountry, DimCity, DimDevice, DimOS, DimBrowser}

// Special values.
const (
	ValueDirect  = "(direct)"  // no referrer: typed, bookmarked, email/app, or a QR scan
	ValueOther   = "(other)"   // a referrer without a usable host; also the long tail past a breakdown's top values
	ValueUnknown = "(unknown)" // a QR ref that isn't registered on the link

	CountryUnknown = "UNKNOWN" // a click whose country could not be resolved
)

// CitySep separates the parts of a city breakdown value; it never occurs in a stored name (cleanPlace).
const CitySep = "|"

// CityValue is a city's breakdown value: country, region ("" when unknown) and city joined by CitySep. The
// country and region are part of it because a city name alone is ambiguous (Springfield).
func CityValue(country, region, city string) string {
	return country + CitySep + region + CitySep + city
}

// maxValueLen bounds a stored value (the columns allow 64).
const maxValueLen = 64

// referrerAliases merges a platform's many hosts into one source.
var referrerAliases = map[string]string{
	"l.facebook.com":        "facebook.com",
	"lm.facebook.com":       "facebook.com",
	"web.facebook.com":      "facebook.com",
	"fb.com":                "facebook.com",
	"fb.me":                 "facebook.com",
	"t.co":                  "x.com",
	"twitter.com":           "x.com",
	"mobile.twitter.com":    "x.com",
	"lnkd.in":               "linkedin.com",
	"out.reddit.com":        "reddit.com",
	"old.reddit.com":        "reddit.com",
	"l.instagram.com":       "instagram.com",
	"youtu.be":              "youtube.com",
	"t.me":                  "telegram.org",
	"web.telegram.org":      "telegram.org",
	"wa.me":                 "whatsapp.com",
	"web.whatsapp.com":      "whatsapp.com",
	"com.google.android.gm": "mail.google.com", // Gmail app sends android-app://com.google.android.gm
}

// NormalizeReferrer reduces a Referer header to the source host: no scheme, port, path or query;
// lowercase; without "www." / "m." / "mobile."; platform aliases merged ("t.co" -> "x.com", Google's
// country domains -> "google.com"). Empty, or our own host (an internal hop), is (direct).
func NormalizeReferrer(raw, ownHost string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ValueDirect
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		// android-app://com.google.android.gm/ parses with the package as the host; anything else
		// without a host is unusable.
		return ValueOther
	}
	host := strings.ToLower(u.Hostname())
	if own := strings.ToLower(hostOnly(ownHost)); own != "" && host == own {
		return ValueDirect
	}
	for _, p := range []string{"www.", "m.", "mobile."} {
		if strings.HasPrefix(host, p) && strings.Count(host, ".") > 1 {
			host = strings.TrimPrefix(host, p)
			break
		}
	}
	if a, ok := referrerAliases[host]; ok {
		return a
	}
	if isGoogleSearch(host) {
		return "google.com"
	}
	return Sanitize(host)
}

func hostOnly(h string) string {
	if i := strings.LastIndex(h, ":"); i >= 0 && !strings.Contains(h[i:], "]") {
		return h[:i]
	}
	return h
}

// isGoogleSearch matches google.<tld> and google.co(m).<cc> (google.de, google.co.uk, google.com.br).
func isGoogleSearch(host string) bool {
	parts := strings.Split(host, ".")
	if len(parts) < 2 || parts[0] != "google" {
		return false
	}
	switch len(parts) {
	case 2:
		return true
	case 3:
		return parts[1] == "co" || parts[1] == "com"
	}
	return false
}

// Sanitize makes a visitor-supplied value safe and compact to store: lowercase, trimmed, characters
// outside [a-z0-9._~-] become "-", at most maxValueLen long. Empty stays empty.
func Sanitize(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	var b strings.Builder
	for _, r := range v {
		if b.Len() >= maxValueLen {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '~', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// IsBot reports whether the user agent is a bot: a declared crawler, a link-preview fetcher, a script
// or HTTP library, or empty (botua.IsBot, the single source of truth).
func IsBot(userAgent string) bool { return botua.IsBot(userAgent) }

func deviceOf(ua useragent.UserAgent) string {
	switch {
	case ua.Mobile:
		return "mobile"
	case ua.Tablet:
		return "tablet"
	case ua.Desktop:
		return "desktop"
	}
	return "other"
}

func osOf(ua useragent.UserAgent) string {
	switch {
	case ua.IsWindows():
		return "windows"
	case ua.IsAndroid():
		return "android"
	case ua.IsIOS():
		return "ios"
	case ua.IsMacOS():
		return "macos"
	case ua.IsChromeOS():
		return "chromeos"
	case ua.IsLinux():
		return "linux"
	}
	return "other"
}

func browserOf(ua useragent.UserAgent) string {
	switch {
	case ua.IsEdge():
		return "edge"
	case ua.IsOpera() || ua.IsOperaMini():
		return "opera"
	case ua.IsChrome():
		return "chrome"
	case ua.IsFirefox():
		return "firefox"
	case ua.IsSafari():
		return "safari"
	case ua.IsInternetExplorer():
		return "ie"
	}
	return "other"
}

// HourlyDims are the breakdowns also returned per day and hour (DimsByDay, DimsByHourDate, DimsByHour), for
// the time charts: the source (link vs QR), the QR code, and the campaign tags.
var HourlyDims = []string{DimSource, DimQR, DimRef, DimUTMSource, DimUTMMedium, DimUTMCampaign}
