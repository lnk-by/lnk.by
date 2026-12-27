package landingpage

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PasswordTemplate is the page type of a custom password page: the page a password-protected short
// link shows instead of the built-in password form (docs/LINK_PASSWORD.md, "Custom password page").
// Unlike the other types it is not served as a baked static page: the password gate renders it per
// request (RenderPasswordGate), with the gate's state, at the link's own address.
const PasswordTemplate = "password"

// GateState is what the password gate adds to a Password page: the outcome of the last attempt.
type GateState struct {
	// Error is "" (no message), "wrong" (a wrong password) or "throttled" (too many attempts).
	Error string
	// RetryMinutes is when a throttled visitor may try again, in whole minutes (at least 1).
	RetryMinutes int
}

// Gate errors.
const (
	GateWrong     = "wrong"
	GateThrottled = "throttled"
)

// RetryMinutes rounds a Retry-After duration up to whole minutes (at least 1) for the throttled message.
func RetryMinutes(d time.Duration) int {
	m := int((d + time.Minute - 1) / time.Minute)
	if m < 1 {
		m = 1
	}
	return m
}

// RenderPasswordGate renders a Password page for a visitor of a protected link: the page's content
// and styling in lang (one of its languages, else its default) plus the gate's state. The form has no
// action, so it posts back to the address it was served at.
func RenderPasswordGate(p *LandingPage, lang string, st GateState) (string, error) {
	return render(p, lang, false, &st)
}

// PickPageLanguage picks the page language for an Accept-Language header: the visitor's best-ranked
// language the page has (an exact tag, else the same primary language: "pt-BR" → "pt", "en" → "en-gb"),
// else the page's default (first) language.
func PickPageLanguage(cfg Config, acceptLanguage string) string {
	langs := Languages(cfg)
	type cand struct {
		tag string
		q   float64
	}
	var cs []cand
	for _, part := range strings.Split(acceptLanguage, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		tag := strings.ToLower(strings.TrimSpace(fields[0]))
		if tag == "" || tag == "*" {
			continue
		}
		q := 1.0
		for _, f := range fields[1:] {
			if v, ok := strings.CutPrefix(strings.TrimSpace(f), "q="); ok {
				if x, err := strconv.ParseFloat(v, 64); err == nil {
					q = x
				}
			}
		}
		if q > 0 {
			cs = append(cs, cand{tag, q})
		}
	}
	sort.SliceStable(cs, func(a, b int) bool { return cs[a].q > cs[b].q })
	primary := func(s string) string {
		p, _, _ := strings.Cut(s, "-")
		if p == "iw" { // legacy code for Hebrew
			return "he"
		}
		return p
	}
	for _, c := range cs {
		if slices.Contains(langs, c.tag) {
			return c.tag
		}
		for _, l := range langs {
			if primary(l) == primary(c.tag) {
				return l
			}
		}
	}
	return langs[0]
}

// PasswordCard is the owner-chosen heading and logo (root-relative path or URL, "" if none) of a
// Password page in its default language — what a preview crawler's card for the protected link may
// show. Neither says anything about the link's target.
func PasswordCard(p *LandingPage) (heading, image string) {
	get := func(k string) string {
		s, _ := p.Configuration[k].(string)
		return strings.TrimSpace(s)
	}
	return get("headline"), get("logo")
}
