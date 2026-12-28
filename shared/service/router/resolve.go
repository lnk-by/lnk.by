package router

import (
	"context"
	"net/url"
	"strings"

	"github.com/lnk.by/shared/service/routing"
	"github.com/lnk.by/shared/service/shorturl"
)

// MatchingBranches returns the branches whose condition passes for the given context (an empty or
// broken condition is treated as "always"/skip respectively) — used to decide which buttons a
// pick-mode page shows a given visitor.
func MatchingBranches(r *Router, rc routing.Context) []Branch {
	out := make([]Branch, 0, len(r.Branches))
	for _, b := range r.Branches {
		if b.TargetKey == nil || *b.TargetKey == "" {
			continue
		}
		if b.ConditionCEL == nil || strings.TrimSpace(*b.ConditionCEL) == "" {
			out = append(out, b)
			continue
		}
		prg, err := routing.Compile(*b.ConditionCEL)
		if err != nil {
			continue
		}
		if ok, err := routing.Eval(prg, rc); err == nil && ok {
			out = append(out, b)
		}
	}
	return out
}

// maxHops bounds a router chain (short → router → short → router → …) so a cycle or a very deep
// graph can't hang the redirect. Transparent stations are normally one or two hops deep.
const maxHops = 10

// Resolution is where a redirect through routers ends up.
type Resolution struct {
	URL string // where to redirect
	// UsedRnd is true when an evaluated router's conditions reference rnd: only then does the caller need
	// to keep the visitor id in the lnk_v cookie (a sticky split, docs/FLOWS.md).
	UsedRnd bool
}

// ResolveURL follows an entry short URL through any router hops to the URL to redirect to. At each
// hop, if the link resolves through a router, the router is evaluated against the request context
// to pick the next short URL; otherwise the link's own destination (its target, or a ?s=-tagged
// landing page) is returned. A dead end, missing/broken router, cycle, or the depth cap falls back
// to the current link's own destination — the redirect never fails because of routing.
//
// Each router gets its own rnd, derived from rc.Visitor and the router id (routing.RndFor), set once
// before its branches are evaluated so they all see the same value.
func ResolveURL(ctx context.Context, entry *shorturl.ShortURL, rc routing.Context) Resolution {
	var res Resolution
	su := entry
	visited := map[string]bool{su.Key: true}
	for depth := 0; su.RouterID != nil && depth < maxHops; depth++ {
		r, err := GetRouter(ctx, su.RouterID.String(), nil)
		if err != nil {
			break
		}
		if usesRnd(r) {
			res.UsedRnd = true
		}
		rc.Rnd = routing.RndFor(rc.Visitor, r.ID.String())
		targetKey := Resolve(r, rc)
		if targetKey == nil || visited[*targetKey] {
			break
		}
		visited[*targetKey] = true
		next, err := shorturl.LoadActive(ctx, *targetKey)
		if err != nil {
			break
		}
		if next.HasPassword {
			// A password-protected branch is never resolved past: send the visitor to that link itself,
			// so its own password page applies. Otherwise an unprotected entry link routed to it would
			// hand out the protected target without asking.
			res.URL = "/go/" + url.PathEscape(next.Key)
			return res
		}
		su = next
	}
	res.URL = su.Destination()
	if su.LandingPageID != nil {
		res.URL = su.PageDestination(ctx) // a page shared with a protected link is private: served at /p
		res.URL += "?s=" + su.Key
	}
	return res
}

// usesRnd reports whether any branch condition of the router references rnd.
func usesRnd(r *Router) bool {
	for _, b := range r.Branches {
		if b.ConditionCEL != nil && routing.UsesRnd(*b.ConditionCEL) {
			return true
		}
	}
	return false
}

// Resolve picks the target short-URL key for a router given the request context: the first branch
// whose condition passes (an empty condition always passes), else the default. Returns nil when
// nothing matches and there is no default — a dead end the caller treats as "no onward step".
//
// A branch with a broken or non-boolean condition is skipped rather than failing the whole redirect
// (conditions are validated on save, so this is only a defence-in-depth belt).
func Resolve(r *Router, rc routing.Context) *string {
	for _, b := range r.Branches {
		if b.TargetKey == nil || *b.TargetKey == "" {
			continue // its target link was deleted (SET NULL) — not a valid choice
		}
		if b.ConditionCEL == nil || strings.TrimSpace(*b.ConditionCEL) == "" {
			return b.TargetKey // unconditional branch
		}
		prg, err := routing.Compile(*b.ConditionCEL)
		if err != nil {
			continue
		}
		if ok, err := routing.Eval(prg, rc); err == nil && ok {
			return b.TargetKey
		}
	}
	if r.DefaultTargetKey != nil && *r.DefaultTargetKey != "" {
		return r.DefaultTargetKey
	}
	return nil
}
