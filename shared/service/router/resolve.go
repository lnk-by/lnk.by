package router

import (
	"context"
	"net/url"
	"strings"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/routing"
	"github.com/lnk.by/shared/service/shorturl"
	"github.com/lnk.by/shared/service/stats"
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

// Resolution is where a redirect through routers ends up, and how it got there.
type Resolution struct {
	URL string // where to redirect
	// UsedRnd is true when an evaluated router's conditions reference rnd: only then does the caller need
	// to keep the visitor id in the lnk_v cookie (a sticky split, docs/FLOWS.md).
	UsedRnd bool
	// ToRouter is the router the entry link went through (nil: none was evaluated) and ToPage the landing
	// page the entry link itself opened; Hops are the router steps after it, in order. The redirect records
	// them with the click (stats.Event) for the flow report.
	ToRouter *uuid.UUID
	ToPage   *uuid.UUID
	Hops     []stats.Hop
}

// ResolveURL follows an entry short URL through any router hops to the URL to redirect to. At each
// hop, if the link resolves through a router, the router is evaluated against the request context
// to pick the next short URL; otherwise the link's own destination (its target, or a ?s=-tagged
// landing page) is returned. A dead end, missing/broken router, cycle, or the depth cap falls back
// to the current link's own destination — the redirect never fails because of routing.
//
// Each router gets its own rnd, derived from rc.Visitor and the router id (routing.RndFor), set once
// before its branches are evaluated so they all see the same value.
//
// A picked link's own click limits are not enforced on a hop (LoadActive checks status and validity
// only): the visitor's click was admitted by the entry link. The hop is still recorded as a click of the
// picked link, so it counts toward that link's limits when it is opened directly. See docs/FLOWS.md.
func ResolveURL(ctx context.Context, entry *shorturl.ShortURL, rc routing.Context) Resolution {
	var res Resolution
	// the flow columns of the current click row: the entry's, or the last hop's
	current := func() (toRouter, toPage **uuid.UUID) {
		if n := len(res.Hops); n > 0 {
			return &res.Hops[n-1].ToRouter, &res.Hops[n-1].ToPage
		}
		return &res.ToRouter, &res.ToPage
	}
	su := entry
	visited := map[string]bool{su.Key: true}
	for depth := 0; su.RouterID != nil && depth < maxHops; depth++ {
		r, err := GetRouter(ctx, su.RouterID.String(), nil)
		if err != nil {
			break
		}
		id := r.ID
		toRouter, _ := current()
		*toRouter = &id
		if usesRnd(r) {
			res.UsedRnd = true
		}
		rc.Rnd = routing.RndFor(rc.Visitor, r.ID.String())
		b := resolveBranch(r, rc)
		if b == nil || visited[*b.TargetKey] {
			break
		}
		visited[*b.TargetKey] = true
		next, err := shorturl.LoadActive(ctx, *b.TargetKey)
		if err != nil {
			break
		}
		if next.HasPassword {
			// A password-protected branch is never resolved past: send the visitor to that link itself,
			// so its own password page applies. Otherwise an unprotected entry link routed to it would
			// hand out the protected target without asking.
			res.Hops = append(res.Hops, stats.Hop{Router: r.ID, Key: next.Key, Label: b.Label, Protected: true})
			res.URL = "/go/" + url.PathEscape(next.Key)
			return res
		}
		res.Hops = append(res.Hops, stats.Hop{Router: r.ID, Key: next.Key, Label: b.Label})
		su = next
	}
	res.URL = su.Destination()
	if su.LandingPageID != nil {
		res.URL = su.PageDestination(ctx) // a page shared with a protected link is private: served at /p
		res.URL += "?s=" + su.Key
		page := *su.LandingPageID
		_, toPage := current()
		*toPage = &page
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
	if b := resolveBranch(r, rc); b != nil {
		return b.TargetKey
	}
	return nil
}

// resolveBranch is Resolve returning the picked branch (the default as a label-less branch).
func resolveBranch(r *Router, rc routing.Context) *Branch {
	for i, b := range r.Branches {
		if b.TargetKey == nil || *b.TargetKey == "" {
			continue // its target link was deleted (SET NULL) — not a valid choice
		}
		if b.ConditionCEL == nil || strings.TrimSpace(*b.ConditionCEL) == "" {
			return &r.Branches[i] // unconditional branch
		}
		prg, err := routing.Compile(*b.ConditionCEL)
		if err != nil {
			continue
		}
		if ok, err := routing.Eval(prg, rc); err == nil && ok {
			return &r.Branches[i]
		}
	}
	if r.DefaultTargetKey != nil && *r.DefaultTargetKey != "" {
		return &Branch{TargetKey: r.DefaultTargetKey}
	}
	return nil
}
