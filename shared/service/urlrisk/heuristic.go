package urlrisk

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// Heuristic is a zero-dependency, offline detector for the structural and look-alike signals
// of phishing: credentials in the URL, bare-IP hosts, mixed-script homographs, and
// confusable typosquats of protected brands. It only ever returns up to Suspicious —
// heuristics warn (interstitial), they don't hard-block.
type Heuristic struct {
	// Extra, if set, returns customer-registered protected brands consulted alongside the
	// built-in list. Called per-check, so implementations should cache.
	Extra func(ctx context.Context) []Brand
}

func (Heuristic) Name() string { return "heuristic" }

func (h Heuristic) Check(ctx context.Context, u *url.URL) (Verdict, error) {
	// Credentials embedded in the URL — classic obfuscation (http://paypal.com@evil.com).
	if u.User != nil {
		return suspicious(ScopeURL, "the link embeds credentials (user@host), a common disguise"), nil
	}

	host := u.Hostname()
	if isIP(host) {
		return suspicious(ScopeHost, "the link points at a raw IP address rather than a domain"), nil
	}

	// Analyze the Unicode form (decode punycode so xn-- homographs are visible).
	uni := host
	if dec, err := idna.ToUnicode(host); err == nil {
		uni = dec
	}

	// Mixed scripts within one label (Latin + Cyrillic/Greek) — a strong homograph signal.
	if label, ok := mixedScriptLabel(uni); ok {
		return suspicious(ScopeHost, fmt.Sprintf("the domain mixes alphabets in %q (look-alike spoof)", label)), nil
	}

	// Confusable skeleton of the registrable label matches a protected brand it doesn't own.
	reg := registrableDomain(uni)
	label := registrableLabel(uni, reg)
	var extra []Brand
	if h.Extra != nil {
		extra = h.Extra(ctx)
	}
	if brand, ok := matchesBrand(Skeleton(label), reg, extra); ok {
		return suspicious(ScopeHost, fmt.Sprintf("the domain looks like %q but isn't (%s)", brand, reg)), nil
	}

	return Verdict{Risk: Unknown}, nil
}

// DomainSkeleton returns the registrable domain and the confusable skeleton of its brandable
// label for a domain or URL — used by the protection service to compute what to store so the
// heuristic can match look-alikes against it.
func DomainSkeleton(domainOrURL string) (registrable, skel string) {
	s := strings.ToLower(strings.TrimSpace(domainOrURL))
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		s = u.Hostname()
	}
	reg := registrableDomain(s)
	return reg, Skeleton(registrableLabel(s, reg))
}

func suspicious(scope Scope, reason string) Verdict {
	return Verdict{Risk: Suspicious, Scope: scope, Detector: "heuristic", Reason: reason}
}

// mixedScriptLabel returns the first host label that mixes Latin with Cyrillic or Greek.
func mixedScriptLabel(host string) (string, bool) {
	for _, label := range strings.Split(host, ".") {
		var latin, cyr, grk bool
		for _, r := range label {
			switch {
			case unicode.Is(unicode.Latin, r):
				latin = true
			case unicode.Is(unicode.Cyrillic, r):
				cyr = true
			case unicode.Is(unicode.Greek, r):
				grk = true
			}
		}
		if b2i(latin)+b2i(cyr)+b2i(grk) > 1 {
			return label, true
		}
	}
	return "", false
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// registrableDomain is the eTLD+1 (e.g. "sub.example.co.uk" -> "example.co.uk").
func registrableDomain(host string) string {
	if d, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return d
	}
	return host
}

// registrableLabel is the registrable domain minus its public suffix (the brandable part):
// "g00gle.com" -> "g00gle".
func registrableLabel(host, registrable string) string {
	suffix, _ := publicsuffix.PublicSuffix(host)
	return strings.TrimSuffix(registrable, "."+suffix)
}
