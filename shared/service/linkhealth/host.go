// Package linkhealth monitors the targets of short links and fails over to backup URLs while a target is
// down (docs/LINK_HEALTH.md).
//
//   - host.go      hosts and URLs as the checker and the quota see them
//   - classify.go  what one check found (status classification)
//   - checker.go   one check over the SSRF-guarded HTTP client
//   - state.go     confirmation: N failures to go down, M successes to come back
//   - store.go     claiming due targets (multi-node safe) and saving results
//   - status.go    link status and the redirect's failover column
//   - reconcile.go slots, quotas, coverage (own / gift / house) and the derived targets
//   - engine.go    the loop: claim → check (bounded, polite) → save → status
//   - api.go       what the HTTP API offers organizations
package linkhealth

import (
	"net/url"
	"strings"
)

// HostOf is the host of a target URL as monitoring sees it: lower case, without user info, port or a trailing
// dot; "" when target isn't an absolute http(s) URL with a host name (IPv6 literals included: not monitored).
// It mirrors the generated column shorturl.target_host (TestHostOfMatchesSQL keeps them in step).
func HostOf(target string) string {
	u, err := url.Parse(strings.TrimSpace(target))
	if err != nil || u.Host == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return ""
	}
	if strings.Contains(u.Host, "[") {
		return ""
	}
	return NormalizeHost(u.Hostname())
}

// NormalizeHost puts a host name typed by a user (or parsed from a URL) in canonical form: trimmed, lower
// case, no trailing dot. "" when it can't be a host name.
func NormalizeHost(h string) string {
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	if h == "" || strings.ContainsAny(h, "/?#@:[] \t") {
		return ""
	}
	return h
}

// rootURL is what a host check requests for a link target: the root of its origin (scheme, host and port,
// without user info), e.g. "https://shop.example.com/" or "http://intranet.example:8080/".
func rootURL(target string) string {
	u, err := url.Parse(strings.TrimSpace(target))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + "/"
}
