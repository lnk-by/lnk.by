package router

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lnk.by/shared/service/routing"
)

func sp(s string) *string { return &s }

func TestResolve(t *testing.T) {
	ios, and, web := "ios1", "and1", "web1"
	r := &Router{
		Mode:             "auto",
		DefaultTargetKey: &web,
		Branches: []Branch{
			{Label: "iOS", TargetKey: &ios, ConditionCEL: sp(`os == "ios"`)},
			{Label: "Android", TargetKey: &and, ConditionCEL: sp(`os == "android"`)},
		},
	}
	assert.Equal(t, "ios1", *Resolve(r, routing.Context{OS: "ios"}))
	assert.Equal(t, "and1", *Resolve(r, routing.Context{OS: "android"}))
	assert.Equal(t, "web1", *Resolve(r, routing.Context{OS: "windows"})) // first-match fails → default

	// an unconditional branch wins before the default
	assert.Equal(t, "ios1", *Resolve(&Router{Branches: []Branch{{TargetKey: &ios}}}, routing.Context{OS: "windows"}))

	// no match and no default → nil (dead end)
	assert.Nil(t, Resolve(&Router{Branches: []Branch{{TargetKey: &ios, ConditionCEL: sp(`os == "ios"`)}}}, routing.Context{OS: "android"}))

	// a broken condition is skipped, not fatal → falls through to the default
	assert.Equal(t, "web1", *Resolve(&Router{DefaultTargetKey: &web, Branches: []Branch{{TargetKey: &ios, ConditionCEL: sp(`os ===`)}}}, routing.Context{OS: "ios"}))

	// a branch whose target was deleted (nil key) is skipped
	assert.Equal(t, "web1", *Resolve(&Router{DefaultTargetKey: &web, Branches: []Branch{{TargetKey: nil}}}, routing.Context{}))
}
