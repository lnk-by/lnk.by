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

// skeleton reduces a string to its confusable "skeleton": lowercase, common digraphs folded,
// each rune mapped through the confusable table, non-letters dropped. Two strings with the
// same skeleton look alike (e.g. "paypal", "pаypal", "paypa1" all → "paypal").
func skeleton(s string) string {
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

// brand is a protected name plus the registrable domains that legitimately own it.
type brand struct {
	name  string
	skel  string
	legit map[string]bool
}

func mkBrand(name string, legit ...string) brand {
	m := make(map[string]bool, len(legit))
	for _, d := range legit {
		m[d] = true
	}
	return brand{name: name, skel: skeleton(name), legit: m}
}

// A small list of frequent phishing targets. Extend as needed (or make it data-driven).
var brands = []brand{
	mkBrand("google", "google.com"),
	mkBrand("paypal", "paypal.com"),
	mkBrand("apple", "apple.com"),
	mkBrand("microsoft", "microsoft.com"),
	mkBrand("amazon", "amazon.com"),
	mkBrand("facebook", "facebook.com"),
	mkBrand("instagram", "instagram.com"),
	mkBrand("netflix", "netflix.com"),
	mkBrand("whatsapp", "whatsapp.com"),
	mkBrand("linkedin", "linkedin.com"),
	mkBrand("github", "github.com"),
	mkBrand("dropbox", "dropbox.com"),
	mkBrand("coinbase", "coinbase.com"),
	mkBrand("binance", "binance.com"),
	mkBrand("wellsfargo", "wellsfargo.com"),
	mkBrand("chase", "chase.com"),
}

// matchesBrand returns a brand name if labelSkel is the skeleton of a protected brand and
// the registrable domain is not one the brand legitimately owns (so the real domain and its
// subdomains are never flagged).
func matchesBrand(labelSkel, registrable string) (string, bool) {
	for _, b := range brands {
		if labelSkel == b.skel && !b.legit[registrable] {
			return b.name, true
		}
	}
	return "", false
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
