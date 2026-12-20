package stats

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mileusna/useragent"

	"github.com/lnk.by/shared/db"
)

// Per-day click breakdowns (click_dim_daily), see docs/ANALYTICS.md. Written for human clicks only;
// a bot click goes to bot_hourly_count instead, so stats can subtract bots from the hourly series.

// Dimension names stored in click_dim_daily.dim.
const (
	DimReferrer    = "referrer"
	DimCountry     = "country"
	DimDevice      = "device"
	DimOS          = "os"
	DimBrowser     = "browser"
	DimSource      = "source" // qr | link
	DimQR          = "qr"     // the scanned QR code's ref
	DimRef         = "ref"    // ?ref= / ?via= on the short link
	DimUTMSource   = "utm_source"
	DimUTMMedium   = "utm_medium"
	DimUTMCampaign = "utm_campaign"
)

// Dims lists every dimension, in display order.
var Dims = []string{DimReferrer, DimSource, DimQR, DimRef, DimUTMSource, DimUTMMedium, DimUTMCampaign,
	DimCountry, DimDevice, DimOS, DimBrowser}

// Special values.
const (
	ValueDirect  = "(direct)"  // no referrer: typed, bookmarked, email/app, or a QR scan
	ValueOther   = "(other)"   // past the per-day distinct-value cap
	ValueUnknown = "(unknown)" // a QR ref that isn't registered on the link
)

// maxDistinctPerDay caps distinct values of one dimension for one link on one day. Referrer, ref and
// UTM come from the visitor, so without a cap one link could be made to fill the table with junk;
// past the cap new values are counted as (other).
const maxDistinctPerDay = 200

// maxValueLen bounds a stored value (the column allows 128).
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

// IsBot reports whether the user agent declares a bot/crawler.
func IsBot(userAgent string) bool { return useragent.Parse(userAgent).Bot }

// dimValues returns the (dim, value) pairs to record for a human click. A qr value is looked up
// against the link's registered QR codes in SQL (see dimStmt), so it is returned raw here.
func dimValues(e Event) [][2]string {
	ua := useragent.Parse(e.UserAgent)
	country := strings.ToUpper(strings.TrimSpace(e.Country))
	if country == "" {
		country = "UNKNOWN"
	}
	out := [][2]string{
		{DimReferrer, NormalizeReferrer(e.Referer, e.Host)},
		{DimCountry, country},
		{DimDevice, deviceOf(ua)},
		{DimOS, osOf(ua)},
		{DimBrowser, browserOf(ua)},
	}
	if e.QR != nil {
		out = append(out, [2]string{DimSource, "qr"}, [2]string{DimQR, Sanitize(*e.QR)})
	} else {
		out = append(out, [2]string{DimSource, "link"})
	}
	for _, kv := range [][2]string{{DimRef, e.Ref}, {DimUTMSource, e.UTMSource}, {DimUTMMedium, e.UTMMedium}, {DimUTMCampaign, e.UTMCampaign}} {
		if v := Sanitize(kv[1]); v != "" {
			out = append(out, [2]string{kv[0], v})
		}
	}
	return out
}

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

// HourlyDims are the breakdowns also kept per UTC hour (click_dim_hourly), for the time charts: the
// source (link vs QR), the QR code, and the campaign tags.
var HourlyDims = []string{DimSource, DimQR, DimRef, DimUTMSource, DimUTMMedium, DimUTMCampaign}

// dimStmt records one human click in click_dim_daily, and the HourlyDims of it in click_dim_hourly: +1
// for each (dim, value) of the click, all in one statement. Arguments: $1 key, $2 day, $3 dims[],
// $4 values[], $5 hour, $6 hourly dims[].
//
//  1. v: the click's pairs; a qr ref not registered on the link becomes (unknown).
//  2. f: a value new for the day becomes (other) once the dim already has maxDistinctPerDay values for
//     the link that day (tags come from the visitor; this bounds the hourly rows too).
//  3. up: bump the daily rows that already exist (the common case: an in-place UPDATE, no index insert).
//  4. hourly: upsert the hour's rows.
//  5. the rest are new daily rows: insert them. ON CONFLICT covers a concurrent first click and an
//     (other) row that already exists.
//
// Each dim appears once per click, so no row is touched twice in the statement.
func dimStmt(e Event) db.Stmt {
	pairs := dimValues(e)
	dims := make([]string, len(pairs))
	vals := make([]string, len(pairs))
	for i, p := range pairs {
		dims[i], vals[i] = p[0], p[1]
	}
	day := e.Timestamp.UTC().Format(time.DateOnly)
	sql := fmt.Sprintf(`
WITH v AS (
	SELECT d AS dim,
		CASE WHEN d = '%[1]s' AND NOT EXISTS (SELECT 1 FROM qr_code q WHERE q.key = $1 AND q.ref = x) THEN '%[2]s' ELSE x END AS value
	FROM unnest($3::text[], $4::text[]) AS t(d, x)
), f AS (
	SELECT v.dim,
		CASE WHEN EXISTS (SELECT 1 FROM click_dim_daily c WHERE c.key = $1 AND c.day = $2::date AND c.dim = v.dim AND c.value = v.value)
			OR (SELECT count(*) FROM click_dim_daily c WHERE c.key = $1 AND c.day = $2::date AND c.dim = v.dim) < %[3]d
		THEN v.value ELSE '%[4]s' END AS value
	FROM v
), up AS (
	UPDATE click_dim_daily c SET clicks = c.clicks + 1
	FROM f WHERE c.key = $1 AND c.day = $2::date AND c.dim = f.dim AND c.value = f.value
	RETURNING c.dim
), hourly AS (
	INSERT INTO click_dim_hourly (key, at, dim, value, clicks)
	SELECT $1, $5::timestamp, f.dim, f.value, 1 FROM f WHERE f.dim = ANY($6::text[])
	ON CONFLICT (key, at, dim, value) DO UPDATE SET clicks = click_dim_hourly.clicks + 1
)
INSERT INTO click_dim_daily (key, day, dim, value, clicks)
SELECT $1, $2::date, f.dim, f.value, 1
FROM f WHERE f.dim NOT IN (SELECT dim FROM up)
ON CONFLICT (key, day, dim, value) DO UPDATE SET clicks = click_dim_daily.clicks + 1`,
		DimQR, ValueUnknown, maxDistinctPerDay, ValueOther)
	hour := e.Timestamp.UTC().Truncate(time.Hour).Format("2006-01-02 15:04:05")
	return db.Stmt{SQL: sql, Args: []any{e.Key, day, dims, vals, hour, HourlyDims}}
}

// botHourlyStmt counts a bot click in bot_hourly_count (same shape and upsert as hourly_count).
func botHourlyStmt(e Event) db.Stmt {
	t := e.Timestamp.UTC()
	col := fmt.Sprintf("hour%02d", t.Hour())
	sql := fmt.Sprintf(
		"WITH up AS (UPDATE bot_hourly_count SET %[1]s = %[1]s + 1 WHERE key = $1 AND bucket_date = $2::date RETURNING 1) "+
			"INSERT INTO bot_hourly_count (key, bucket_date, %[1]s) SELECT $1, $2::date, 1 WHERE NOT EXISTS (SELECT 1 FROM up) "+
			"ON CONFLICT (key, bucket_date) DO UPDATE SET %[1]s = bot_hourly_count.%[1]s + 1", col)
	return db.Stmt{SQL: sql, Args: []any{e.Key, t.Format(time.DateOnly)}}
}
