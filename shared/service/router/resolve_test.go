package router

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

// TestResolveSplit: a cumulative split (A: rnd < 0.3, B: rnd < 0.6, else the default) gives 30/30/40,
// because every branch of one router sees the same rnd. Were rnd drawn per condition, B would get
// 0.7 × 0.6 = 42% and the default 28%.
func TestResolveSplit(t *testing.T) {
	a, b, def := "a1", "b1", "def1"
	r := &Router{
		DefaultTargetKey: &def,
		Branches: []Branch{
			{Label: "A", TargetKey: &a, ConditionCEL: sp(`rnd < 0.3`)},
			{Label: "B", TargetKey: &b, ConditionCEL: sp(`rnd < 0.6`)},
		},
	}
	require.True(t, usesRnd(r))
	assert.False(t, usesRnd(&Router{Branches: []Branch{{TargetKey: &a, ConditionCEL: sp(`os == "ios"`)}}}))

	rng := rand.New(rand.NewSource(7)) //nolint:gosec // test data
	const n = 20000
	got := map[string]int{}
	for i := 0; i < n; i++ {
		visitor := fmt.Sprintf("%016x%016x", rng.Uint64(), rng.Uint64())
		rc := routing.Context{Visitor: visitor, Rnd: routing.RndFor(visitor, "router-1")}
		k := *Resolve(r, rc)
		got[k]++
		// sticky: the same visitor resolves the same way again
		if i < 50 {
			assert.Equal(t, k, *Resolve(r, routing.Context{Visitor: visitor, Rnd: routing.RndFor(visitor, "router-1")}))
		}
	}
	assert.InDelta(t, 0.30, float64(got[a])/n, 0.02)
	assert.InDelta(t, 0.30, float64(got[b])/n, 0.02)
	assert.InDelta(t, 0.40, float64(got[def])/n, 0.02)

	// combined with another condition: only Israeli visitors are split
	il := &Router{DefaultTargetKey: &def, Branches: []Branch{{TargetKey: &a, ConditionCEL: sp(`country == "IL" && rnd < 0.5`)}}}
	assert.Equal(t, def, *Resolve(il, routing.Context{Country: "DE", Rnd: 0.1}))
	assert.Equal(t, a, *Resolve(il, routing.Context{Country: "IL", Rnd: 0.1}))
	assert.Equal(t, def, *Resolve(il, routing.Context{Country: "IL", Rnd: 0.9}))
}
