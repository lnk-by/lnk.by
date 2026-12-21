// Package utm forwards campaign parameters from a short-link click to its destination (see docs/UTM.md).
//
// A click on /go/abc?utm_source=newsletter is already counted by lnk.by's own analytics, but the
// customer's analytics (Google Analytics etc.) only sees it if the parameters reach the target. Merge
// adds them to the target's query: values already on the target win, so only missing ones are filled.
// A QR scan (?qr=<ref>) becomes utm_medium=qr (+ utm_source=<ref> when the ref is one of the link's
// registered QR codes); qr itself, ref and via are never forwarded. Targets that look signed (S3/GCS/
// CloudFront/Azure SAS pre-signed URLs) are left untouched — an extra parameter breaks the signature.
//
// The package is pure (no DB): the caller supplies whether a qr ref is registered.
package utm

import (
	"net/url"
	"sort"
	"strings"
)

// Prefix is the parameter prefix that is forwarded.
const Prefix = "utm_"

// QRParam is the query parameter a QR code adds to the short URL (<short url>?qr=<ref>).
const QRParam = "qr"

// maxValueLen bounds a forwarded value so a hostile click can't bloat the Location header.
const maxValueLen = 256

// Params returns the parameters to forward for a click with query q: every non-empty utm_* value (the
// first one when repeated), plus the QR translation. qrKnown reports whether a qr ref is one of the
// link's registered QR codes; it is called only when q carries a qr value (and may be nil = unknown).
// A utm_* value on the click wins over the QR translation.
func Params(q url.Values, qrKnown func(ref string) bool) url.Values {
	out := url.Values{}
	for k, vs := range q {
		if !strings.HasPrefix(k, Prefix) || len(k) == len(Prefix) || !validKey(k) {
			continue
		}
		for _, v := range vs {
			if v = strings.TrimSpace(v); v != "" {
				if len(v) > maxValueLen {
					v = v[:maxValueLen]
				}
				out.Set(k, v)
				break
			}
		}
	}
	if ref := strings.TrimSpace(q.Get(QRParam)); ref != "" {
		if out.Get("utm_medium") == "" {
			out.Set("utm_medium", "qr")
		}
		if out.Get("utm_source") == "" && qrKnown != nil && qrKnown(ref) {
			out.Set("utm_source", ref)
		}
	}
	return out
}

// validKey keeps forwarded keys to a conservative charset (utm_source, utm_id, utm_source_platform…).
func validKey(k string) bool {
	if len(k) > 64 {
		return false
	}
	for _, r := range k {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// Merge returns target with params added to its query. A key already present on the target (with
// any value, even empty) is kept as is. The target's own query and fragment are preserved verbatim —
// it is not re-encoded — and new parameters are appended in key order. Targets that aren't http(s)
// or a site-relative path (mailto:, tel:, app deep links…), and targets that look signed, are
// returned unchanged.
func Merge(target string, params url.Values) string {
	if len(params) == 0 || !forwardable(target) || LooksSigned(target) {
		return target
	}
	base, frag, hasFrag := strings.Cut(target, "#")
	path, rawQuery, _ := strings.Cut(base, "?")
	existing, _ := url.ParseQuery(rawQuery) // best effort: a malformed pair just isn't seen as present

	keys := make([]string, 0, len(params))
	for k := range params {
		if _, ok := existing[k]; !ok && params.Get(k) != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return target
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(path)
	b.WriteByte('?')
	b.WriteString(rawQuery)
	for i, k := range keys {
		if i > 0 || (rawQuery != "" && !strings.HasSuffix(rawQuery, "&")) {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(k))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(params.Get(k)))
	}
	if hasFrag {
		b.WriteByte('#')
		b.WriteString(frag)
	}
	return b.String()
}

// forwardable reports whether target is a URL parameters can be appended to: absolute http(s), or a
// site-relative path such as a landing page (/landingpages/pages/<id>.html?s=<key>).
func forwardable(target string) bool {
	if strings.HasPrefix(target, "/") && !strings.HasPrefix(target, "//") {
		return true
	}
	u, err := url.Parse(target)
	if err != nil {
		return false
	}
	s := strings.ToLower(u.Scheme)
	return (s == "http" || s == "https") && u.Host != ""
}

// signatureKeys are query parameters that on their own mark a signed URL: AWS SigV4 (S3 pre-signed),
// Google Cloud Storage V4, and CloudFront signed URLs (Signature + Key-Pair-Id).
var signatureKeys = map[string]bool{
	"x-amz-signature":  true,
	"x-goog-signature": true,
	"signature":        true,
	"key-pair-id":      true,
}

// sigCompanions are the expiry/version parameters that, next to a bare "sig", mark a signed URL
// (Azure SAS: sig + se/sv; many CDNs/token schemes: sig + expires/exp).
var sigCompanions = []string{"se", "sv", "expires", "exp"}

// LooksSigned reports whether target's query looks like a signed URL, which an added parameter would
// invalidate. Keys are compared case-insensitively. Deliberately small: a miss means a signed link
// gets a utm parameter (and the owner can turn passthrough off for it); a false positive only means
// no parameters are forwarded.
func LooksSigned(target string) bool {
	base, _, _ := strings.Cut(target, "#")
	_, rawQuery, ok := strings.Cut(base, "?")
	if !ok || rawQuery == "" {
		return false
	}
	q, _ := url.ParseQuery(rawQuery)
	keys := make(map[string]bool, len(q))
	for k := range q {
		keys[strings.ToLower(k)] = true
	}
	for k := range keys {
		if signatureKeys[k] {
			return true
		}
	}
	if keys["sig"] {
		for _, c := range sigCompanions {
			if keys[c] {
				return true
			}
		}
	}
	return false
}
