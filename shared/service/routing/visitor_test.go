package routing

import (
	"fmt"
	"math/rand"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seededVisitors returns n visitor ids from a fixed seed, so the distribution checks are deterministic.
func seededVisitors(n int) []string {
	r := rand.New(rand.NewSource(42)) //nolint:gosec // test data, not security
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%016x%016x", r.Uint64(), r.Uint64())
	}
	return out
}

func TestRndCEL(t *testing.T) {
	assert.NoError(t, Validate(`rnd < 0.3`))
	assert.NoError(t, Validate(`country == "IL" && rnd < 0.5`))
	assert.NoError(t, Validate(`rnd >= 0.25 && rnd < 0.75`))
	assert.NoError(t, Validate(`rnd < 1`))    // an int literal compares too
	assert.Error(t, Validate(`rnd`))          // a number, not a condition
	assert.Error(t, Validate(`rnd == "0.3"`)) // wrong type

	prg, err := Compile(`country == "IL" && rnd < 0.5`)
	require.NoError(t, err)
	ok, err := Eval(prg, Context{Country: "IL", Rnd: 0.2})
	require.NoError(t, err)
	assert.True(t, ok)
	ok, _ = Eval(prg, Context{Country: "IL", Rnd: 0.7})
	assert.False(t, ok)
	ok, _ = Eval(prg, Context{Country: "DE", Rnd: 0.2})
	assert.False(t, ok)
}

func TestRndForIsStickyAndPerRouter(t *testing.T) {
	v := NewVisitorID()
	require.True(t, ValidVisitorID(v))
	a1, a2 := RndFor(v, "router-a"), RndFor(v, "router-a")
	assert.Equal(t, a1, a2, "same visitor, same router: same value on every visit")
	assert.GreaterOrEqual(t, a1, 0.0)
	assert.Less(t, a1, 1.0)

	// two routers split independently: over many visitors, being in the lower 30% of router A says
	// nothing about router B
	var inA, inBoth int
	for _, v := range seededVisitors(20000) {
		if RndFor(v, "router-a") < 0.3 {
			inA++
			if RndFor(v, "router-b") < 0.3 {
				inBoth++
			}
		}
	}
	assert.InDelta(t, 0.3, float64(inBoth)/float64(inA), 0.03)
}

func TestRndForDistribution(t *testing.T) {
	const n = 20000
	var buckets [10]int
	for _, v := range seededVisitors(n) {
		r := RndFor(v, "router")
		require.True(t, r >= 0 && r < 1)
		buckets[int(r*10)]++
	}
	for i, c := range buckets {
		assert.InDelta(t, n/10, c, n/10*0.1, "decile %d", i) // each decile within ±10% of 2000
	}
}

func TestUsesRnd(t *testing.T) {
	assert.True(t, UsesRnd(`rnd < 0.3`))
	assert.True(t, UsesRnd(`country == "IL" && rnd<0.5`))
	assert.True(t, UsesRnd(`(rnd < 0.5)`))
	assert.False(t, UsesRnd(`country == "IL"`))
	assert.False(t, UsesRnd(`browser == "rnd"`)) // inside a string
	assert.False(t, UsesRnd(`langs.exists(l, l == 'rnd')`))
	assert.False(t, UsesRnd(`rndx == 1`))
	assert.False(t, UsesRnd(`a.rnd == 1`))
	assert.False(t, UsesRnd(``))
}

func TestVisitorCookie(t *testing.T) {
	id := NewVisitorID()
	assert.Equal(t, id, VisitorFromCookieHeader("a=b; "+VisitorCookie+"="+id+"; c=d"))
	assert.Empty(t, VisitorFromCookieHeader(VisitorCookie+"=not-ours"))
	assert.Empty(t, VisitorFromCookieHeader(""))

	ck := VisitorCookieFor(id, true)
	assert.True(t, ck.HttpOnly)
	assert.True(t, ck.Secure)
	assert.Equal(t, http.SameSiteLaxMode, ck.SameSite)
	assert.Greater(t, ck.MaxAge, 300*24*3600)
	assert.False(t, VisitorCookieFor(id, false).Secure)
}
