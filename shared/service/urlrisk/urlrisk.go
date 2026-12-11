// Package urlrisk screens a target URL for phishing/malware signals. It runs a chain of
// Detectors (cheap heuristics first, external reputation services later) and combines their
// verdicts, caching the result. Each verdict carries a Scope — some signals condemn a whole
// host (a homograph domain), others only a single URL (one bad link on a shared host) — and
// host-level verdicts are demoted to URL-level for known multi-tenant hosts (shorteners,
// SaaS, cloud storage) so one bad link never blocks an entire shared service.
package urlrisk

import (
	"context"
	"net"
	"net/url"
	"strings"
)

// Risk is an ordered severity. The combiner keeps the maximum across detectors.
type Risk int

const (
	Unknown    Risk = iota // no detector had an opinion
	Safe                   // affirmatively checked and clean (only reputation detectors assert this)
	Suspicious             // likely bad — warn (interstitial), don't hard-block
	Malicious              // known bad — block
)

func (r Risk) String() string {
	switch r {
	case Safe:
		return "safe"
	case Suspicious:
		return "suspicious"
	case Malicious:
		return "malicious"
	default:
		return "unknown"
	}
}

// Scope says how widely a verdict applies.
type Scope int

const (
	ScopeURL  Scope = iota // this exact URL only
	ScopeHost              // the whole host
)

// Verdict is one detector's finding (or the combined result).
type Verdict struct {
	Risk     Risk   `json:"risk"`
	Scope    Scope  `json:"-"`
	Detector string `json:"detector,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Flagged reports whether the verdict warrants action (warn or block).
func (v Verdict) Flagged() bool { return v.Risk >= Suspicious }

// Detector inspects a normalized URL. It returns Risk=Unknown when it has no opinion. A
// non-nil error means the detector could not run (e.g. a network failure) — the checker
// skips it rather than failing closed.
type Detector interface {
	Name() string
	Check(ctx context.Context, u *url.URL) (Verdict, error)
}

// Checker runs the detector chain with caching and shared-host demotion.
type Checker struct {
	detectors []Detector
	cache     Cache
}

func NewChecker(cache Cache, detectors ...Detector) *Checker {
	if cache == nil {
		cache = NoCache{}
	}
	return &Checker{detectors: detectors, cache: cache}
}

// Check normalizes the raw URL, consults the cache, then runs the detectors and caches the
// combined verdict. An unparseable URL is itself Suspicious.
func (c *Checker) Check(ctx context.Context, rawURL string) Verdict {
	u, err := normalize(rawURL)
	if err != nil {
		return Verdict{Risk: Suspicious, Scope: ScopeURL, Detector: "parse", Reason: "the target is not a valid URL"}
	}
	host := u.Hostname()

	// A cached host verdict wins (covers every URL on that host); else a cached URL verdict.
	if v, ok := c.cache.Get(ctx, hostKey(host)); ok && v.Flagged() {
		return v
	}
	if v, ok := c.cache.Get(ctx, urlKey(u)); ok {
		return v
	}

	// Detectors run cheap-first (heuristics before paid reputation lookups).
	worst := Verdict{Risk: Unknown, Scope: ScopeURL, Detector: "none"}
	for _, d := range c.detectors {
		v, err := d.Check(ctx, u)
		if err != nil || v.Risk == Unknown {
			continue
		}
		// Never condemn a whole shared/multi-tenant host on one signal.
		if v.Scope == ScopeHost && isSharedHost(host) {
			v.Scope = ScopeURL
		}
		if v.Risk > worst.Risk {
			worst = v
		}
		if worst.Risk == Malicious {
			break // definitive — no later detector can raise it, and it saves paid calls
		}
	}

	key := urlKey(u)
	if worst.Scope == ScopeHost {
		key = hostKey(host)
	}
	c.cache.Set(ctx, key, worst)
	return worst
}

// normalize parses and lightly canonicalizes the URL (lowercased host, scheme required).
func normalize(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, errInvalidURL
	}
	u.Host = strings.ToLower(u.Host)
	return u, nil
}

var errInvalidURL = &urlError{"missing scheme or host"}

type urlError struct{ msg string }

func (e *urlError) Error() string { return e.msg }

func hostKey(host string) string { return "h:" + host }

func urlKey(u *url.URL) string {
	// scheme is ignored for keying (http/https of the same resource share a verdict).
	return "u:" + u.Host + u.EscapedPath() + "?" + u.RawQuery
}

// isIP reports whether host is a bare IP literal (stripping any :port).
func isIP(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return net.ParseIP(host) != nil
}
