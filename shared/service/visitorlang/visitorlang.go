// Package visitorlang picks the language of the server-rendered pages a visitor of a short link sees
// (the password form, the click-limit text, the "link unavailable" page) from Accept-Language.
//
// Server-side i18n (docs/I18N.md, phase I8) isn't built yet, so these pages carry small catalogs of
// their own in the languages the web app ships. Fold this into the shared server catalog when I8 lands.
package visitorlang

import (
	"sort"
	"strconv"
	"strings"
)

// Supported are the languages the visitor pages are translated to ("en" is the fallback).
var Supported = map[string]bool{"en": true, "ru": true, "he": true}

var rtl = map[string]bool{"he": true}

// Pick returns the best supported language for an Accept-Language header ("en" by default).
// Tags are ranked by q-value (ties keep header order); only the primary subtag is matched.
func Pick(acceptLanguage string) string {
	type cand struct {
		lang string
		q    float64
	}
	var cs []cand
	for _, part := range strings.Split(acceptLanguage, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		tag := strings.ToLower(strings.TrimSpace(fields[0]))
		if tag == "" {
			continue
		}
		q := 1.0
		for _, f := range fields[1:] {
			if v, ok := strings.CutPrefix(strings.TrimSpace(f), "q="); ok {
				if p, err := strconv.ParseFloat(v, 64); err == nil {
					q = p
				}
			}
		}
		primary, _, _ := strings.Cut(tag, "-")
		if primary == "iw" { // legacy code for Hebrew
			primary = "he"
		}
		cs = append(cs, cand{primary, q})
	}
	sort.SliceStable(cs, func(a, b int) bool { return cs[a].q > cs[b].q })
	for _, c := range cs {
		if Supported[c.lang] && c.q > 0 {
			return c.lang
		}
	}
	return "en"
}

// Dir is the text direction of lang: "rtl" or "ltr".
func Dir(lang string) string {
	if rtl[lang] {
		return "rtl"
	}
	return "ltr"
}
