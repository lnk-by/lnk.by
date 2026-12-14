package router

import (
	"strings"

	"github.com/lnk.by/shared/service/routing"
)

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
