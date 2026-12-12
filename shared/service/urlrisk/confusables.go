package urlrisk

import "strings"

// confusable maps visually-confusable runes to a canonical ASCII letter — a trimmed-down
// version of the Unicode UTS #39 confusables idea, covering the characters actually used in
// homograph/typosquat attacks (Cyrillic/Greek look-alikes and digit-for-letter swaps).
var confusable = map[rune]rune{
	// Cyrillic → Latin
	'а': 'a', 'е': 'e', 'о': 'o', 'р': 'p', 'с': 'c', 'у': 'y', 'х': 'x',
	'і': 'i', 'ј': 'j', 'ѕ': 's', 'ԁ': 'd', 'ԍ': 'g', 'һ': 'h', 'ӏ': 'l', 'ո': 'n', 'м': 'm', 'т': 't', 'в': 'b', 'к': 'k',
	// Greek → Latin
	'ο': 'o', 'α': 'a', 'ρ': 'p', 'ε': 'e', 'ν': 'v', 'τ': 't', 'υ': 'u', 'ι': 'i', 'κ': 'k',
	// digit → letter
	'0': 'o', '1': 'l', '5': 's',
}

// Skeleton reduces a string to its confusable "skeleton": lowercase, common digraphs folded,
// each rune mapped through the confusable table, non-letters dropped. Two strings with the
// same skeleton look alike (e.g. "paypal", "pаypal", "paypa1" all → "paypal"). Exported so
// the protection service can compute the same skeleton it stores for matching.
func Skeleton(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "rn", "m")
	s = strings.ReplaceAll(s, "vv", "w")
	var b strings.Builder
	for _, r := range s {
		if m, ok := confusable[r]; ok {
			b.WriteRune(m)
			continue
		}
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Brand is a protected name (by its confusable skeleton) plus the registrable domains that
// legitimately own it — so the real domain and its subdomains are never flagged.
type Brand struct {
	Name  string
	Skel  string
	Legit map[string]bool
}

// NewBrand builds a Brand from a human name and its legitimate registrable domains (used for
// the built-in list). Customer-registered brands are built directly from a stored skeleton.
func NewBrand(name string, legit ...string) Brand {
	m := make(map[string]bool, len(legit))
	for _, d := range legit {
		m[d] = true
	}
	return Brand{Name: name, Skel: Skeleton(name), Legit: m}
}

// A small built-in list of frequent phishing targets. Customer-registered brands are added
// dynamically via Heuristic.Extra.
var brands = []Brand{
	NewBrand("google", "google.com"),
	NewBrand("paypal", "paypal.com"),
	NewBrand("apple", "apple.com"),
	NewBrand("microsoft", "microsoft.com"),
	NewBrand("amazon", "amazon.com"),
	NewBrand("facebook", "facebook.com"),
	NewBrand("instagram", "instagram.com"),
	NewBrand("netflix", "netflix.com"),
	NewBrand("whatsapp", "whatsapp.com"),
	NewBrand("linkedin", "linkedin.com"),
	NewBrand("github", "github.com"),
	NewBrand("dropbox", "dropbox.com"),
	NewBrand("coinbase", "coinbase.com"),
	NewBrand("binance", "binance.com"),
	NewBrand("wellsfargo", "wellsfargo.com"),
	NewBrand("chase", "chase.com"),
}

// matchesBrand returns a brand name if labelSkel is the skeleton of a protected brand (built-in
// or in extra) and registrable is not a domain that brand legitimately owns.
func matchesBrand(labelSkel, registrable string, extra []Brand) (string, bool) {
	for _, b := range brands {
		if labelSkel == b.Skel && !b.Legit[registrable] {
			return b.Name, true
		}
	}
	for _, b := range extra {
		if labelSkel == b.Skel && !b.Legit[registrable] {
			name := b.Name
			if name == "" {
				name = registrableOwner(b)
			}
			return name, true
		}
	}
	return "", false
}

func registrableOwner(b Brand) string {
	for d := range b.Legit {
		return d
	}
	return "a protected brand"
}

// sharedHosts: multi-tenant hosts where a host-scoped verdict must be demoted to URL-scoped
// (one bad link must never block the whole service). exactHosts match a host verbatim;
// suffixes match any host ending in them.
var sharedExactHosts = map[string]bool{
	"bit.ly": true, "t.co": true, "tinyurl.com": true, "ow.ly": true, "buff.ly": true,
	"goo.gl": true, "rebrand.ly": true, "cutt.ly": true, "is.gd": true,
	"sites.google.com": true, "docs.google.com": true, "drive.google.com": true,
	"forms.gle": true, "storage.googleapis.com": true, "firebasestorage.googleapis.com": true,
	"lnk.by": true, "302.ws": true,
}

var sharedHostSuffixes = []string{
	".github.io", ".blogspot.com", ".wordpress.com", ".web.app", ".firebaseapp.com",
	".vercel.app", ".netlify.app", ".pages.dev", ".r2.dev", ".cloudfront.net",
	".amazonaws.com", ".azurewebsites.net", ".herokuapp.com", ".notion.site",
}

func isSharedHost(host string) bool {
	if sharedExactHosts[host] {
		return true
	}
	for _, s := range sharedHostSuffixes {
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}
